// Package arq implements the IonLink stop-and-wait ARQ engine with adaptive
// gear selection, Chase-combining HARQ, and an in-memory PCM loopback path.
package arq

import (
	"errors"
	"math/rand"
	randv2 "math/rand/v2"
	"sync"
	"time"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/fec"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
	syncx "github.com/e14tech/ionlink/internal/sync"
)

// State is the ARQ link state.
type State int

const (
	StateDisc State = iota
	StateCalling
	StateConnected
	StateDisconnecting
)

func (s State) String() string {
	switch s {
	case StateCalling:
		return "CALLING"
	case StateConnected:
		return "CONNECTED"
	case StateDisconnecting:
		return "DISCONNECTING"
	default:
		return "DISC"
	}
}

// Event is an asynchronous status notification.
type Event struct {
	Line string
}

// Config holds engine parameters.
type Config struct {
	MyCall     string
	Bandwidth  int // 500 or 2300
	Listen     bool
	LeadIn     time.Duration
	AudioDrain time.Duration
	AGCBlank   time.Duration
	// MaxRetry is the data-burst retry limit. CONNECT repeats use
	// proto.CallMaxRetry and are independent of this value.
	MaxRetry   int
	StartGear  int
	Session    byte // non-zero fixes the session id; zero picks one at CONNECT
	OnEvent    func(Event)
	Compress   bool // per-frame zstd; default true when New fills a zero Config
	NoCompress bool // set true to force COMP=0
	MaxBurst   int  // 0 = adaptive burst size; 1 forces single-codeword ARQ
	// ReplyWait is the live-audio turnaround timeout after a local burst.
	// Zero keeps the deterministic two-idle-PullTX retry used by Loopback tests.
	ReplyWait time.Duration
	// Now, if set, replaces time.Now so paced simulators can scale time.
	Now func() time.Time
	// LiveTiming enables busy-detector gating and computed ReplyWait.
	LiveTiming bool
	// IdleLimit is how long the holder waits with no host data before
	// ending the link. Zero or unset means the 10 minute default. Negative means never.
	IdleLimit time.Duration
	// RandSeed seeds retry jitter. Zero derives a seed from Session and MyCall.
	RandSeed int64
}

// Engine is one side of an IonLink ARQ session.
type Engine struct {
	mu sync.Mutex

	cfg     Config
	state   State
	session byte
	seq     byte
	rxSeq   byte
	gear    int
	peer    string

	txPCM       []float64
	rxPCM       []float64
	txData      []byte
	rxData      []byte
	pending     []byte // unacked user payload (first outstanding codeword)
	pendingAir  []byte // on-air bytes of the first outstanding codeword
	pendingComp bool
	txGear      int // gear used for the in-flight burst
	rv          int
	harq        fec.HARQBuffer
	burst       []txCodeword
	LastBurst   int

	rxHold     map[byte][]byte
	rxHARQ     map[byte]*fec.HARQBuffer
	rxGuessed  map[byte]bool // HARQ bits placed by A1 before any frame decoded
	rxHARQLeft map[byte]int  // FramesLeft stored with HARQ bits for that seq
	rxGood     int
	// gotData is set once this session has accepted a data frame.
	gotData bool
	// lastHeard is when a valid frame of this session last arrived.
	lastHeard time.Time
	// discSince is when teardown started and discTries counts DISC frames sent.
	discSince time.Time
	discTries int
	// endedID is the session this station last ended on the peer's DISC.
	// During the 40 s hold B answers a repeated DISC, whose first echo was lost.
	endedID        byte
	endedPeer      string
	endedHoldStart int64
	endedHoldOn    bool
	endedHoldArmed bool
	// staleCtrl marks a control frame that was combined with audio heard
	// before the latest burst, so it may describe an earlier burst.
	staleCtrl bool
	rxIdle    int
	rxOpen    bool
	// onControl, when set, sees each control frame as it is queued.
	// Production leaves it nil.
	onControl func(ctrlFrame)

	snr          float64 // localSNR: our measured chirp SNR
	snrValid     bool
	snrEventSent bool // one SNR event per locked data frame
	peerSNR      int
	peerSNRValid bool
	ctrlSNR      float64
	ctrlSNRValid bool
	appSig       bool
	peerSig      bool
	retries      int
	ptt          bool
	ackRun       int
	ackWait      int
	HARQCombines int
	GearLog      []int

	// half-duplex turn: true when we owe the peer a response window
	awaitAck     bool
	blankLeft    int // RX samples to discard for AGC recovery
	callWait     int
	waitSince    time.Time
	rxLock       bool
	rxLockChirp  bool
	rxLockGearL  bool
	rxGearLHold  []float64
	rxLockSince  time.Time
	rxLockOff    int
	rxLockCFO    float64
	rxLockPeak   float64
	rxLockDouble bool
	rxLockBW     int // 500 or 2300 chirp band that locked
	rxLockEnergy float64
	rxExpectGear int // next upshift gear after a recommending ACK; -1 if unset
	rxWaitLen    int
	rxBulk       bool // true when the last PushRX carried a whole-frame buffer
	rxCtrlFail   int
	rxTriedLen   int
	rxScanLen    int
	rxPreambleOK bool
	rxPendOff    int
	rxPendLen    int
	rxCtrlRetry  bool
	rxCtrlTried  bool   // one-shot control decode already tried on a connected data lock
	rxTriedGears uint16 // in-band gears already tried once on the current lock
	rxRedetected bool   // full-frame redetect already used on the current buffer

	role          role
	busy          *dsp.BusyDetector
	rxFilt        *dsp.RXFilter
	lastBusy      bool // last Busy() value announced as BUSY ON/OFF
	replyTX       bool
	lastTXOver    bool
	incomingG     int // last decoded data gear; -1 until known
	awaitOver     bool
	overSent      bool
	overIdle      int
	lastTXSamples int
	txDone        bool
	hostQueued    bool
	fskRx         *phy.FSKCtrlReceiver
	fskFed        int64
	fskOffset     int64
	fskEvents     []phy.FSKCtrlEvent
	fskHeard      []fskHeard
	fskLock       bool
	fskLockStart  int
	fskLockLen    phy.FSKCtrlLength
	fskLockUntil  int64
	fskFrameEnd   int64
	fskCandLong   bool
	lastFSKEnd    int64
	rxLockInside  bool
	timedArmed    bool
	preBurst      syncx.PreBurstNoise
	preBurstOK    bool

	turn            turnState
	turnN           byte
	overTurn        byte
	overGear        byte
	caller          bool
	sentData        bool
	decodedPeer     bool
	lastDecodedG    int
	awaitStatus     bool
	statusLimit     int
	statusIdle      bool
	statusTries     int
	idleStatusN     int
	idleSinceSamp   int64
	idleHeardSamp   int64
	tries           int
	unansTries      int
	gear0Tries      int
	lastAnswered    bool
	lastSACK        byte
	lastAnsSeq      byte
	lastTXFirst     bool
	waitKind        waitKind
	waitNeed        int64
	jitterLeft      int64
	rxSamples       int64
	txSamples       int64
	heardSamples    int64
	rxBurstEnd      int64
	rxBurstKnown    bool
	rxReplyAt       int64
	rxLastLeft      int
	rxBurstGear     int
	rxBurstDecoded  bool
	rxBurstActive   bool
	rxFirstExpect   byte
	rxBurstList     []byte
	rxBurstHeld     map[byte]bool
	rxFirstLock     int64
	rxFirstLockOK   bool
	rxPendSoft      []softPend
	decodeFrameEnd  int64
	rxLockAbs       int64 // absolute receive-sample start of the current lock's chirp
	rxDecodeAbs     int64 // absolute chirp start of the frame being accepted
	rxLastDecodeAbs int64 // absolute chirp start of the latest decoded frame in this burst
	rxLastDecodeSeq byte
	rxBurstEarliest int64
	rxBurstLastEnd  int64
	rxGuessGear     int
	rxWholeList     bool
	rxListAmbiguous bool
	rxSeen          []rxBurstSeen
	rxPrevList      []byte
	rxRecovering    bool
	rxFailDec       phy.DecodeResult
	rxFailNeed      int
	rxFailGear      int
	rxFailHave      bool
	statusHost      bool
	discQuietSamp   int64
	discJitter      int64
	discJitterOn    bool
	holdSNR         float64
	holdSNROn       bool
	replyReadySamp  int64
	waitElapsed     int64
	waitPaused      int64
	waitLastSamp    int64
	waitArmed       bool
	sentThisTurn    bool
	issAtSamp       int64
	discSinceSamp   int64
	heardClock      time.Time
	connWaitSamp    int64
	discWanted      bool
	refillOK        bool // accepted answer allows appending new codewords
	breakWanted     bool // peer asked for the turn while codewords remain
	noRefillDrop    bool // skip refill on the burst after a gear drop
	discEchoSeq     byte
	pollGear        int
	rng             *rand.Rand
	writtenBytes    int
	confirmedBytes  int
	furthestSent    int
	txBurstUsers    int
	lockStartSamp   int64

	lastOwnID     int64
	lastOwnIDSet  bool
	lastPeerID    int64
	lastPeerIDSet bool
	sentSinceID   bool

	txKind txKind
	txCtrl ctrlFrame

	lastTXWasDISC bool
	finalPending  bool
	finalOnAir    bool
	finalSess     byte
	finalPeer     string
	finalCaller   bool
	finalReady    int64
	finalWaitSaid bool
	finalDelaySet bool
	finalReason   finalReason
	radioFault    bool
}

type txKind int

const (
	txNone txKind = iota
	txCtrl
	txData
)

type finalReason int

const (
	finalNone finalReason = iota
	finalFade
	finalAbort
	finalClose
	finalPeer
	finalTeardown
)

// New creates an engine.
func New(cfg Config) *Engine {
	if cfg.Bandwidth == 0 {
		cfg.Bandwidth = 2300
	}
	if cfg.MaxRetry == 0 {
		cfg.MaxRetry = 8
	}
	// StartGear 0 means unset, so a session does not start on gear L.
	// ForceGear(0) is what selects gear L.
	if cfg.StartGear == 0 && cfg.Bandwidth == 500 {
		cfg.StartGear = 2
	}
	if cfg.StartGear == 0 {
		cfg.StartGear = 5
	}
	cfg.StartGear = proto.ClampGear(cfg.StartGear, cfg.Bandwidth)
	if !cfg.NoCompress {
		cfg.Compress = true
	}
	if cfg.IdleLimit == 0 {
		cfg.IdleLimit = time.Duration(proto.IdleLimitSec) * time.Second
	}
	seed := cfg.RandSeed
	if seed == 0 {
		seed = int64(cfg.Session) + 1
		for i := 0; i < len(cfg.MyCall); i++ {
			seed = seed*33 + int64(cfg.MyCall[i])
		}
	}
	return &Engine{
		cfg: cfg, gear: cfg.StartGear, state: StateDisc, snr: 0,
		rxHold:       map[byte][]byte{},
		rxHARQ:       map[byte]*fec.HARQBuffer{},
		rxGuessed:    map[byte]bool{},
		rxHARQLeft:   map[byte]int{},
		busy:         dsp.NewBusyDetector(),
		rxFilt:       dsp.NewRXFilter(),
		fskRx:        phy.NewFSKCtrlReceiver(),
		lastBusy:     false,
		incomingG:    -1,
		rxExpectGear: -1,
		lastDecodedG: -1,
		pollGear:     -1,
		rxBurstGear:  -1,
		rxGuessGear:  -1,
		rxLastLeft:   -1,
		rng:          rand.New(rand.NewSource(seed)),
	}
}

func (e *Engine) pickSession() byte {
	prev := e.session
	if prev == 0 {
		prev = e.endedID
	}
	for {
		var s byte
		if e.cfg.RandSeed != 0 && e.rng != nil {
			s = byte(e.rng.Intn(255) + 1)
		} else {
			s = byte(randv2.IntN(255) + 1)
		}
		if s != 0 && s != prev && s != e.endedID {
			return s
		}
	}
}

func (e *Engine) now() time.Time {
	if e.cfg.Now != nil {
		return e.cfg.Now()
	}
	return time.Now()
}

func (e *Engine) live() bool {
	return e.cfg.LiveTiming || e.cfg.ReplyWait > 0
}

func (e *Engine) emit(line string) {
	if e.cfg.OnEvent != nil {
		e.cfg.OnEvent(Event{Line: line})
	}
}

// State returns the current ARQ state.
func (e *Engine) State() State {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state
}

// Gear returns the current speed-ladder gear.
func (e *Engine) Gear() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.gear
}

// SNR returns the last measured SNR in dB.
func (e *Engine) SNR() float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snr
}

// SetListen enables or disables answering inbound CONNECT frames.
func (e *Engine) SetListen(on bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg.Listen = on
}

// SetCall sets MYCALL.
func (e *Engine) SetCall(call string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg.MyCall = call
}

// SetOnEvent replaces the asynchronous status callback.
func (e *Engine) SetOnEvent(fn func(Event)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg.OnEvent = fn
}

// SetBandwidth selects 500 or 2300 Hz.
func (e *Engine) SetBandwidth(bw int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg.Bandwidth = bw
	e.gear = proto.ClampGear(e.gear, bw)
	e.txGear = proto.ClampGear(e.txGear, bw)
}

// ErrNotIdle is returned by Connect while another session is open or closing.
var ErrNotIdle = errors.New("session in progress")

// ErrRadioFault is returned by Connect after RadioFault.
var ErrRadioFault = errors.New("radio fault")

// Connect starts a session toward dst. It refuses unless the station is idle:
// replacing a live session would leave the other side connected and could send
// its unsent bytes to dst.
func (e *Engine) Connect(src, dst string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.radioFault {
		return ErrRadioFault
	}
	if e.state != StateDisc || e.finalPending || e.finalOnAir {
		return ErrNotIdle
	}
	e.clearDiscHold()
	if src != "" {
		e.cfg.MyCall = src
	}
	e.peer = dst
	if _, err := phy.PackFSKCtrlCallsign(e.cfg.MyCall); err != nil {
		return err
	}
	if _, err := phy.PackFSKCtrlCallsign(dst); err != nil {
		return err
	}
	if e.cfg.Session != 0 {
		e.session = e.cfg.Session
	} else {
		e.session = e.pickSession()
	}
	e.resetSessionFields()
	e.state = StateCalling
	e.caller = true
	e.queueControl(ctrlFrame{Type: proto.FrameCONNECT, Session: e.session, To: dst, From: e.cfg.MyCall, Long: true})
	e.callWait = 0
	e.waitSince = time.Time{}
	e.connWaitSamp = e.samplesNow()
	e.armTimedReply()
	return nil
}

// Disconnect starts an orderly teardown. DISC waits until a receive lock or
// an outstanding answer wait has finished.
func (e *Engine) Disconnect() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state == StateDisc || e.state == StateDisconnecting {
		return
	}
	e.discWanted = true
	if e.rxLockHolding() || e.rxOpen || e.awaitAck || e.awaitStatus {
		return
	}
	if e.turn == turnHanding {
		return
	}
	if e.turn == turnListener {
		e.discQuietSamp = e.samplesNow()
		e.discJitterOn = false
		return
	}
	e.sendDISC()
}

// endSession drops everything that belongs to the session, so unsent or
// unacknowledged bytes can never reach the next station.
func (e *Engine) reportEnd() {
	unknown := e.furthestSent - e.confirmedBytes
	if unknown < 0 {
		unknown = 0
	}
	unsent := e.writtenBytes - e.furthestSent
	if unsent < 0 {
		unsent = 0
	}
	e.emit("DELIVERED " + itoa(e.confirmedBytes))
	e.emit("UNKNOWN " + itoa(unknown))
	e.emit("UNSENT " + itoa(unsent))
}

func (e *Engine) resetSessionFields() {
	e.seq = 0
	e.rxSeq = 0
	e.burst = nil
	e.pending = nil
	e.pendingAir = nil
	e.pendingComp = false
	e.rv = 0
	e.awaitAck = false
	e.ackWait = 0
	e.awaitOver = false
	e.overSent = false
	e.awaitStatus = false
	e.statusLimit = 0
	e.statusIdle = false
	e.statusTries = 0
	e.tries = 0
	e.unansTries = 0
	e.gear0Tries = 0
	e.retries = 0
	e.role = roleNone
	e.turn = turnNone
	e.turnN = 0
	e.overTurn = 0
	e.overGear = 0
	e.incomingG = -1
	e.writtenBytes = 0
	e.confirmedBytes = 0
	e.furthestSent = 0
	e.txBurstUsers = 0
	e.sentData = false
	e.sentThisTurn = false
	e.decodedPeer = false
	e.lastDecodedG = -1
	e.pollGear = -1
	e.statusHost = false
	e.discWanted = false
	e.refillOK = false
	e.breakWanted = false
	e.noRefillDrop = false
	e.discQuietSamp = 0
	e.discJitter = 0
	e.discJitterOn = false
	e.gear = proto.ClampGear(e.cfg.StartGear, e.cfg.Bandwidth)
	e.txGear = e.gear
	e.heardClock = time.Time{}
	e.lastTXOver = false
	e.clearPreBurst()
	e.clearFSKSession()
	e.snrValid = false
	e.snrEventSent = false
	e.peerSNRValid = false
	e.ctrlSNRValid = false
	e.clearPeerSig()
	e.connWaitSamp = 0
	e.callWait = 0
	e.discSince = time.Time{}
	e.discSinceSamp = 0
	e.discTries = 0
	e.clearBurstRX()
	e.lastAnswered = false
	e.lastSACK = 0
	e.lastAnsSeq = 0
	e.lastTXFirst = false
	e.idleStatusN = 0
	e.overIdle = 0
	e.hostQueued = false
	e.endWait()
	e.waitSince = time.Time{}
	e.lastHeard = time.Time{}
	e.heardSamples = 0
	e.idleHeardSamp = e.samplesNow()
	e.idleSinceSamp = e.samplesNow()
	e.issAtSamp = 0
	e.replyReadySamp = 0
	e.rxReplyAt = 0
	e.rxBurstGear = -1
	e.decodeFrameEnd = 0
	e.rxFirstLock = 0
	e.rxFirstLockOK = false
	e.rxFirstExpect = 0
	e.staleCtrl = false
	e.rxCtrlFail = 0
	e.rxScanLen = 0
	e.rxPendLen = 0
	e.rxTriedLen = 0
	e.rxWaitLen = 0
	e.rxLockAbs = 0
	e.rxDecodeAbs = 0
	e.rxLastDecodeAbs = 0
	e.rxBurstEarliest = 0
	e.rxBurstLastEnd = 0
	e.rxGuessGear = -1
	e.rxWholeList = false
	e.rxListAmbiguous = false
	e.rxSeen = nil
	e.rxPrevList = nil
	e.rxCtrlTried = false
	e.rxTriedGears = 0
	e.rxLockChirp = false
	e.rxFailHave = false
	e.rxFailDec = phy.DecodeResult{}
	e.rxFailNeed = 0
	e.rxFailGear = -1
	e.lastOwnID = 0
	e.lastOwnIDSet = false
	e.lastPeerID = 0
	e.lastPeerIDSet = false
	e.sentSinceID = false
	e.txKind = txNone
	e.txCtrl = ctrlFrame{}
	e.lastTXWasDISC = false
	e.resetRXSession()
}

func (e *Engine) endSession() {
	if e.state == StateConnected || e.state == StateDisconnecting {
		e.reportEnd()
	}
	if len(e.txData) > 0 {
		e.txData = nil
		e.emit("BUFFER 0")
	} else if e.writtenBytes > e.confirmedBytes {
		e.emit("BUFFER 0")
	}
	e.txData = nil
	e.state = StateDisc
	e.resetSessionFields()
}

// dropSilentSession ends a transfer whose peer stopped answering.
func (e *Engine) dropSilentSession() {
	if e.finalPending || e.finalOnAir {
		return
	}
	if e.state == StateDisconnecting {
		lastDISC := e.lastTXWasDISC
		e.endSession()
		e.clearTXPCM()
		e.replyTX = false
		e.setRXLock(false)
		e.emit("DISCONNECTED")
		if !lastDISC {
			e.beginFinalID(finalTeardown, 0)
		}
		return
	}
	if e.state == StateConnected {
		e.beginFinalID(finalFade, e.fadeFinalDelay())
		return
	}
	e.endSession()
	e.clearTXPCM()
	e.replyTX = false
	e.setRXLock(false)
	e.emit("DISCONNECTED")
}

// Abort drops the session. The first Abort of a connected session queues one
// final ID. A second Abort while a final ID is pending or on air stays silent.
func (e *Engine) Abort() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.finalPending || e.finalOnAir {
		e.finalPending = false
		e.finalOnAir = false
		e.finalDelaySet = false
		e.clearTXPCM()
		e.replyTX = false
		return
	}
	if e.state == StateDisc {
		return
	}
	if e.state == StateCalling {
		e.endSession()
		e.clearTXPCM()
		e.replyTX = false
		e.setRXLock(false)
		e.emit("DISCONNECTED")
		return
	}
	e.beginFinalID(finalAbort, 0)
}

// Close ends the session for app shutdown. A pending final ID is kept.
// Otherwise one final ID is sent only if something was transmitted since
// the last ID.
func (e *Engine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.finalPending || e.finalOnAir {
		return
	}
	if e.state == StateDisc {
		return
	}
	if e.state == StateCalling {
		e.endSession()
		e.clearTXPCM()
		e.replyTX = false
		e.setRXLock(false)
		e.emit("DISCONNECTED")
		return
	}
	if e.sentSinceID {
		e.beginFinalID(finalClose, 0)
		return
	}
	e.endSession()
	e.clearTXPCM()
	e.replyTX = false
	e.setRXLock(false)
	e.emit("DISCONNECTED")
}

// RadioFault ends the session with no further transmission.
func (e *Engine) RadioFault() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.radioFault = true
	e.finalPending = false
	e.finalOnAir = false
	e.finalDelaySet = false
	if e.state != StateDisc {
		e.endSession()
	}
	e.clearTXPCM()
	e.replyTX = false
	e.setRXLock(false)
	e.emit("ERR radio fault: identify by hand")
}

// FinalIDPending reports whether a final ID is waiting to be sent or is on air.
func (e *Engine) FinalIDPending() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.finalPending || e.finalOnAir
}

func (e *Engine) clearTXPCM() {
	e.txPCM = nil
	e.txKind = txNone
	e.txCtrl = ctrlFrame{}
}

func (e *Engine) clearDiscHold() {
	e.endedHoldOn = false
	e.endedHoldArmed = false
	e.endedHoldStart = 0
	e.endedPeer = ""
}

func (e *Engine) discHoldActive() bool {
	if !e.endedHoldArmed && !e.endedHoldOn {
		return false
	}
	if e.endedHoldOn && e.samplesNow()-e.endedHoldStart >= secSamples(proto.DiscHoldSec) {
		e.clearDiscHold()
		return false
	}
	return e.endedID != 0
}

func (e *Engine) fadeFinalDelay() int64 {
	if !e.live() {
		return 0
	}
	if e.rng == nil {
		if e.caller {
			return 0
		}
		return msSamples(11000)
	}
	if e.caller {
		return msSamples(e.rng.Intn(2001))
	}
	return msSamples(11000 + e.rng.Intn(2001))
}

func (e *Engine) beginFinalID(reason finalReason, delay int64) {
	sess := e.session
	peer := e.peer
	caller := e.caller
	if e.state == StateConnected || e.state == StateDisconnecting || e.state == StateCalling {
		e.endSession()
		e.emit("DISCONNECTED")
	}
	e.clearTXPCM()
	e.replyTX = false
	e.setRXLock(false)
	e.finalPending = true
	e.finalOnAir = false
	e.finalSess = sess
	e.finalPeer = peer
	e.finalCaller = caller
	e.finalReason = reason
	e.finalReady = e.samplesNow() + delay
	e.finalDelaySet = true
	e.finalWaitSaid = false
}

func (e *Engine) channelQuiet() bool {
	if e.rxLockHolding() || e.rxOpen {
		return false
	}
	if e.busy != nil && e.busy.Busy() {
		return false
	}
	return true
}

func (e *Engine) maybeQueueFinalID() {
	if !e.finalPending || len(e.txPCM) > 0 {
		return
	}
	if e.samplesNow() < e.finalReady {
		return
	}
	if !e.channelQuiet() {
		if e.finalReason == finalFade && !e.finalWaitSaid {
			e.emit("FINAL_ID WAITING")
			e.finalWaitSaid = true
		}
		return
	}
	e.session = e.finalSess
	e.queueControl(ctrlFrame{
		Type: ctrlID, Session: e.finalSess, Long: true, Final: true,
		To: e.finalPeer, From: e.cfg.MyCall, StationID: true,
	})
	e.session = 0
	e.replyTX = true
	if e.live() && e.finalReason == finalPeer {
		e.replyReadySamp = e.samplesNow() + msSamples(proto.ReplyDelayMs)
	}
}

func (e *Engine) notePeerID() {
	e.lastPeerID = e.samplesNow()
	e.lastPeerIDSet = true
}

func (e *Engine) idDue() bool {
	return e.state == StateConnected && e.lastOwnIDSet && e.samplesNow()-e.lastOwnID >= secSamples(proto.IDDueSec)
}

func (e *Engine) identifyingTX() bool {
	if e.txKind != txCtrl {
		return false
	}
	c := e.txCtrl
	if c.Type == proto.FrameCONNECT || c.Type == proto.FrameCONACK || c.Type == ctrlRefuse || c.Type == proto.FrameDISC || c.Type == ctrlID {
		return true
	}
	return c.Long && ackIDInnerType(c.Type)
}

func (e *Engine) recordTXID(start int64) {
	if e.identifyingTX() {
		e.lastOwnID = start
		e.lastOwnIDSet = true
		e.sentSinceID = false
		e.lastTXWasDISC = e.txCtrl.Type == proto.FrameDISC
		if e.txCtrl.Type == proto.FrameDISC && e.txCtrl.Echo && e.endedHoldArmed && !e.endedHoldOn {
			e.endedHoldOn = true
			e.endedHoldStart = start
		}
		if e.txCtrl.Type == ctrlID && e.txCtrl.Final {
			e.finalPending = false
			if e.live() {
				e.finalOnAir = true
			}
		}
		return
	}
	if e.state == StateConnected || e.state == StateDisconnecting || e.state == StateCalling {
		e.sentSinceID = true
		e.lastTXWasDISC = false
	}
}

func (e *Engine) upgradeQueuedTX() {
	if len(e.txPCM) == 0 || e.state != StateConnected || !e.idDue() || e.discWanted {
		return
	}
	if e.txKind == txData {
		gear := e.gear
		e.clearTXPCM()
		e.awaitAck = false
		e.queueSTATUS(gear, false)
		return
	}
	if e.txKind != txCtrl {
		return
	}
	c := e.txCtrl
	if c.Type == proto.FrameACKOVER || c.Long {
		return
	}
	switch c.Type {
	case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK, proto.FrameSTATUS, proto.FrameOVER:
		c.Long = true
		c.StationID = true
		e.clearTXPCM()
		pcm, err := e.packAndModulate(c)
		if err != nil {
			e.emit("ERR " + err.Error())
			return
		}
		e.txPCM = pcm
		e.txKind = txCtrl
		e.txCtrl = c
		e.lastTXOver = c.Type == proto.FrameOVER
	}
}

func (e *Engine) maybeForcedListenerID() {
	if e.state != StateConnected || e.turn != turnListener || !e.lastOwnIDSet {
		return
	}
	age := e.samplesNow() - e.lastOwnID
	if age < secSamples(proto.IDForceQuietSec) {
		return
	}
	if age >= secSamples(proto.IDForceAnySec) {
		if len(e.txPCM) > 0 {
			e.upgradeQueuedTX()
			if e.txKind == txCtrl && (e.txCtrl.Long || e.txCtrl.Type == ctrlID) {
				return
			}
			if len(e.txPCM) > 0 && e.txKind == txCtrl && e.txCtrl.Type == proto.FrameACKOVER {
				return
			}
			if len(e.txPCM) > 0 {
				e.upgradeQueuedTX()
				return
			}
		}
		e.queueControl(ctrlFrame{
			Type: ctrlID, Session: e.session, Long: true, Final: false,
			To: e.peer, From: e.cfg.MyCall, StationID: true,
		})
		return
	}
	if len(e.txPCM) > 0 || !e.channelQuiet() {
		return
	}
	e.queueControl(ctrlFrame{
		Type: ctrlID, Session: e.session, Long: true, Final: false,
		To: e.peer, From: e.cfg.MyCall, StationID: true,
	})
}

func (e *Engine) maybeHolderDueID() {
	if e.state != StateConnected || e.turn != turnHolder || !e.idDue() {
		return
	}
	if e.discWanted || e.awaitAck || e.awaitStatus || e.waitArmed {
		return
	}
	if e.rxOpen || e.rxLockHolding() || len(e.txPCM) > 0 {
		return
	}
	idle := e.outstanding() == 0 && len(e.txData) == 0 && !e.burstOpen()
	e.queueSTATUS(e.gear, idle)
}

// Ping sends STATUS now when this station can poll. It returns an error
// with the reason when it cannot. It does not reset the idle limit.
func (e *Engine) Ping() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state != StateConnected {
		return errPing("not connected")
	}
	if e.turn != turnHolder {
		return errPing("not holding the turn")
	}
	if e.outstanding() > 0 || len(e.txData) > 0 || e.burstOpen() {
		return errPing("data outstanding or queued")
	}
	if e.waitArmed || e.awaitAck || e.awaitStatus {
		return errPing("wait running")
	}
	if e.discWanted {
		return errPing("hang-up wanted")
	}
	if e.rxLockHolding() || e.rxOpen {
		return errPing("receive lock or open burst")
	}
	if len(e.txPCM) > 0 {
		return errPing("audio already queued")
	}
	e.statusHost = true
	e.queueSTATUS(e.gear, true)
	return nil
}

func errPing(reason string) error {
	return errors.New("ping: " + reason)
}

// Write queues outbound user bytes. Data is segmented to the current gear.
func (e *Engine) Write(p []byte) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state == StateDisc || e.state == StateDisconnecting {
		// These bytes have no session. Keeping them would send them to
		// whichever station connects next.
		if len(p) > 0 {
			e.emit("BUFFER " + itoa(len(e.txData)))
		}
		return 0
	}
	e.txData = append(e.txData, p...)
	if len(p) > 0 {
		e.hostQueued = true
		e.writtenBytes += len(p)
		e.idleHeardSamp = e.samplesNow()
	}
	e.emit("BUFFER " + itoa(len(e.txData)))
	return len(p)
}

// Read copies received user bytes into p.
func (e *Engine) Read(p []byte) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := copy(p, e.rxData)
	e.rxData = e.rxData[n:]
	return n
}

// RxAvailable returns the number of unread received bytes.
func (e *Engine) RxAvailable() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.rxData)
}

// Buffer returns queued outbound bytes plus any unacked frame.
func (e *Engine) Buffer() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := len(e.txData)
	for _, cw := range e.burst {
		if !cw.ack {
			n += len(cw.user)
		}
	}
	return n
}

// Compressed reports whether the last transmitted data frame used COMP=1.
func (e *Engine) Compressed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.pendingComp
}

// SetCompress enables or disables per-frame zstd compression.
func (e *Engine) SetCompress(on bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg.Compress = on
	e.cfg.NoCompress = !on
}

// pttOff reports the end of a transmission once. PTT events follow the audio:
// ON when a burst is handed out, OFF when it has finished playing.
func (e *Engine) pttOff() {
	if e.ptt {
		e.ptt = false
		e.emit("PTT OFF")
	}
}

// NoteTXDone restarts the live-audio ReplyWait clock after the local burst
// has finished playing and the capture drain has completed.
func (e *Engine) NoteTXDone() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.waitSince = e.now()
	e.txDone = true
	e.finalOnAir = false
	if e.waitArmed {
		e.armWait(e.waitKind)
	}
	if e.state == StateCalling || e.state == StateDisconnecting {
		e.connWaitSamp = e.samplesNow()
		// The timed-reply window starts at the real end of our transmission.
		e.armTimedReply()
	}
	e.pttOff()
	if e.busy != nil {
		e.busy.SetTX(false)
	}
}

// Busy reports the spectral busy detector, including chirp lock and hang.
func (e *Engine) Busy() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rxLockHolding() {
		return true
	}
	if e.busy != nil && e.busy.Busy() {
		return true
	}
	return false
}

// Retries returns the current CONNECT/DATA retry counter.
func (e *Engine) Retries() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.retries
}

// ForceGear sets the speed-ladder gear to an active wire code.
// ForceGear(0) selects gear L. Used by the paced impairment harness
// without changing the default StartGear mapping.
func (e *Engine) ForceGear(g int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	g = proto.ClampGear(g, e.cfg.Bandwidth)
	e.gear = g
	e.txGear = g
	if e.state == StateDisc {
		e.cfg.StartGear = g
	}
}

// RoleISS reports whether this station currently holds the turn.
func (e *Engine) RoleISS() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.turn == turnHolder
}

func (e *Engine) setRXLock(on bool) {
	if on {
		if !e.rxLock {
			e.rxLockSince = e.now()
			e.lockStartSamp = e.samplesNow()
		}
	} else {
		e.rxLockSince = time.Time{}
		e.rxLockChirp = false
		e.rxLockGearL = false
		e.rxLockDouble = false
		e.rxLockBW = 0
		e.rxLockEnergy = 0
		e.rxPreambleOK = false
		e.rxCtrlRetry = false
		e.rxCtrlTried = false
		e.rxTriedGears = 0
		e.rxFailHave = false
		e.rxFailDec = phy.DecodeResult{}
		e.rxFailNeed = 0
		e.rxFailGear = -1
		e.snrEventSent = false
		e.rxLockInside = false
		if e.fskLock {
			// Data lock ended while a control frame is still held.
			e.rxLock = true
			return
		}
	}
	e.rxLock = on
}

func (e *Engine) rxLockHoldSamples() int64 {
	if e.fskLock {
		if e.fskLockLen == phy.FSKCtrlLengthLong {
			return longLockHoldSamples()
		}
		return shortLockHoldSamples()
	}
	need := e.longestInBandFrame()
	if e.rxLockGearL {
		need = phy.GearLSamples
	}
	return int64(need) + msSamples(proto.RXLockSlackMs)
}

func (e *Engine) rxLockHolding() bool {
	if e.fskLockHolding() {
		return true
	}
	if !e.rxLock || e.rxLockSince.IsZero() {
		return false
	}
	if e.live() {
		held := e.samplesNow() - e.lockStartSamp
		return held < e.rxLockHoldSamples()
	}
	hold := time.Duration(e.rxLockHoldSamples()) * time.Second / time.Duration(proto.SampleRate)
	return e.now().Sub(e.rxLockSince) < hold
}

// PullTX returns PCM samples ready to transmit and clears the TX queue.
func (e *Engine) PullTX() []float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.endedHoldOn && e.samplesNow()-e.endedHoldStart >= secSamples(proto.DiscHoldSec) {
		e.clearDiscHold()
	}
	if e.live() && e.state == StateConnected && e.heardSamples > 0 && e.samplesNow()-e.heardSamples > secSamples(proto.SilentSessionSec) {
		e.dropSilentSession()
	}
	if e.live() && e.state == StateConnected && !e.heardClock.IsZero() && e.now().Sub(e.heardClock) > silentSession {
		e.dropSilentSession()
	}
	if e.live() && e.state == StateDisconnecting && e.samplesNow()-e.discSinceSamp > secSamples(proto.TeardownLimitSec) {
		e.dropSilentSession()
	}
	if e.live() && e.state == StateDisconnecting && !e.discSince.IsZero() && e.now().Sub(e.discSince) > 2*teardownLimit {
		e.dropSilentSession()
	}
	if e.discWanted && e.state == StateConnected && e.turn == turnListener && (e.rxLockHolding() || e.rxOpen) {
		// While a lock is held, or a burst is open, only restart the hang-up
		// quiet timer. Never queue DISC here: queued audio would skip the
		// listen-before-talk return and transmit over the incoming frame.
		e.discQuietSamp = e.samplesNow()
		e.discJitterOn = false
	}
	// Forced listener ID is checked before listen-before-talk so a 9:45 ID
	// is not held behind a busy channel or a receive lock.
	e.maybeForcedListenerID()
	e.maybeQueueFinalID()
	if e.live() && e.rxLockHolding() && len(e.txPCM) == 0 {
		// Listen-before-talk: do not retry or start a new burst while an
		// incoming locked frame is still arriving.
		return nil
	}
	if e.live() && e.busy != nil && e.busy.Busy() && !e.replyTX && len(e.txPCM) == 0 {
		return nil
	}
	if len(e.txPCM) == 0 {
		if e.finalPending {
			e.maybeQueueFinalID()
		}
		if e.state == StateDisconnecting {
			if e.replyTimedOut(&e.callWait) {
				e.callWait = 0
				if e.discTries >= maxDISC {
					e.endSession()
					e.clearTXPCM()
					e.emit("DISCONNECTED")
				} else {
					e.discTries++
					e.queueDISC(false)
					e.connWaitSamp = e.samplesNow()
					e.armTimedReply()
				}
			}
		}
		if e.state == StateCalling {
			if e.replyTimedOut(&e.callWait) {
				e.callWait = 0
				e.retries++
				if e.retries > proto.CallMaxRetry {
					e.endSession()
					e.emit("DISCONNECTED")
				} else {
					e.queueControl(ctrlFrame{Type: proto.FrameCONNECT, Session: e.session, To: e.peer, From: e.cfg.MyCall, Long: true})
					e.connWaitSamp = e.samplesNow()
					e.armTimedReply()
				}
			}
		}
		if e.awaitAck && e.turn == turnHolder && !e.awaitStatus {
			timed := false
			if e.live() {
				timed = e.waitExpired()
			} else {
				timed = e.replyTimedOut(&e.ackWait)
			}
			if timed {
				e.awaitAck = false
				e.ackWait = 0
				e.rxExpectGear = -1
				e.retries++
				e.endWait()
				e.handleNoAnswer()
			}
		}
		e.maybeRepeatTurn()
		if e.discWanted && e.turn == turnHolder && !e.awaitAck && !e.awaitStatus && !e.rxLockHolding() && !e.rxOpen {
			e.sendDISC()
		} else {
			e.maybeHolderDueID()
			e.maybeSendData()
			e.maybeSendOver()
			e.maybeIdleStatus()
			e.maybeIdleHangup()
		}
		if e.discWanted && e.state == StateConnected && e.turn == turnListener && !e.rxOpen {
			e.maybeListenerDISC()
		}
	}
	if len(e.txPCM) == 0 {
		if !e.live() || e.txDone {
			e.pttOff()
		}
		return nil
	}
	e.upgradeQueuedTX()
	if e.replyTX && e.live() && e.replyReadySamp > 0 && e.samplesNow() < e.replyReadySamp {
		return nil
	}
	forceAny := e.state == StateConnected && e.turn == turnListener && e.lastOwnIDSet && e.samplesNow()-e.lastOwnID >= secSamples(proto.IDForceAnySec)
	if e.live() && e.busy != nil && e.busy.Busy() && !e.replyTX && !forceAny {
		return nil
	}
	idStart := e.samplesNow()
	out := e.txPCM
	e.txPCM = nil
	e.noteTXBytes()
	if e.replyTX {
		e.clearAfterReply()
	} else if e.awaitAck || e.awaitStatus || e.turn == turnHanding {
		// Half duplex: audio heard before this burst can only describe an
		// earlier one, so it must not be decoded as the answer to this one.
		e.clearRXPCM()
		e.setRXLock(false)
		e.rxScanLen = 0
		e.rxPendLen = 0
		e.rxTriedLen = 0
		e.rxWaitLen = 0
	}
	out = e.withLeadDrain(out)
	e.recordTXID(idStart)
	e.txKind = txNone
	e.txCtrl = ctrlFrame{}
	e.txSamples += int64(len(out))
	if e.awaitAck || e.awaitStatus || e.turn == turnHanding {
		if e.lastTXFirst && e.awaitAck && !e.awaitStatus && e.turn != turnHanding {
			e.armWait(waitShort)
		} else {
			e.armWait(waitLong)
		}
	}
	e.blankLeft = durationSamples(e.cfg.AGCBlank)
	e.waitSince = e.now()
	e.callWait = 0
	e.ackWait = 0
	e.replyTX = false
	e.lastTXSamples = len(out)
	e.txDone = false
	if !e.ptt {
		e.ptt = true
		e.emit("PTT ON")
	}
	if e.busy != nil {
		e.busy.SetTX(true)
	}
	if e.state == StateCalling || e.state == StateDisconnecting {
		e.connWaitSamp = e.samplesNow()
	}
	return out
}

// silentSession is the wall-clock fallback for the silent-session limit.
// It is twice SilentSessionSec so a paused sample clock cannot hang forever.
const silentSession = 2 * 270 * time.Second

// maxDISC and teardownLimit bound an orderly teardown whose echo never comes.
const (
	maxDISC       = 4
	teardownLimit = 90 * time.Second
)

// chirpPreRollSamples is 120 ms of audio kept before every data chirp so the
// SNR estimator has a full 90 ms gap after timing error.
const chirpPreRollSamples = proto.SampleRate * 120 / 1000

func (e *Engine) replyTimedOut(counter *int) bool {
	if e.live() {
		if e.rxLockHolding() {
			return false
		}
		need := msSamples(proto.ConackWaitMs)
		if e.cfg.ReplyWait > 0 && e.cfg.ReplyWait < 200*time.Millisecond {
			need = int64(e.cfg.ReplyWait * time.Duration(proto.SampleRate) / time.Second)
		}
		if e.connWaitSamp == 0 {
			e.connWaitSamp = e.samplesNow()
			return false
		}
		return e.samplesNow()-e.connWaitSamp >= need
	}
	*counter++
	return *counter >= 2
}

// PushRX feeds received PCM into the detector/decoder.
func (e *Engine) PushRX(samples []float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.blankLeft > 0 && len(samples) > 0 {
		// Keep the samples: a 50 ms AGC blank must not eat the 160 ms chirp.
		e.blankLeft -= len(samples)
		if e.blankLeft < 0 {
			e.blankLeft = 0
		}
	}
	busyPCM := samples
	if e.rxFilt != nil && len(samples) > 0 {
		busyPCM = e.rxFilt.Process(samples)
	}
	if e.busy != nil && len(busyPCM) > 0 {
		e.busy.SetChirpLock(e.rxLock)
		e.busy.Push(busyPCM)
		if busy := e.busy.Busy(); busy != e.lastBusy {
			e.lastBusy = busy
			if busy {
				e.emit("BUSY ON")
			} else {
				e.emit("BUSY OFF")
			}
		}
	}
	if len(samples) > 0 {
		// Loopback and WAV paths hand over a whole burst at once. Live
		// audio arrives in ~30 ms chunks and must wait for a full control
		// body, which is longer than most OFDM data frames.
		e.rxBulk = !e.live() && len(samples) >= proto.SampleRate/10
	}
	// Keep the capture buffer intact for OFDM/FSK decode. Detect applies the
	// same ~300–2800 Hz RX bandpass on its search window.
	e.feedFSK(samples)
	e.rxPCM = append(e.rxPCM, samples...)
	if e.lookingForData() {
		e.rxGearLHold = append(e.rxGearLHold, samples...)
		keep := phy.GearLSamples + proto.SampleRate
		if len(e.rxGearLHold) > keep {
			e.rxGearLHold = append([]float64(nil), e.rxGearLHold[len(e.rxGearLHold)-keep:]...)
		}
	}
	e.rxIdle += len(samples)
	e.rxSamples += int64(len(samples))
	e.advanceWait()
	e.consumeRX()
	e.maybeCloseRXBurst(len(samples))
}

func (e *Engine) withLeadDrain(pcm []float64) []float64 {
	lead := durationSamples(e.cfg.LeadIn)
	drain := durationSamples(e.cfg.AudioDrain)
	if lead == 0 && drain == 0 {
		return pcm
	}
	out := make([]float64, lead+len(pcm)+drain)
	copy(out[lead:], pcm)
	return out
}

func durationSamples(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int(d * time.Duration(proto.SampleRate) / time.Second)
}

func (e *Engine) queueControl(c ctrlFrame) {
	if c.Session == 0 {
		c.Session = e.session
	}
	if c.Type == proto.FrameACK || c.Type == proto.FrameNAK || c.Type == proto.FrameBREAK {
		c.APP = e.appSig
	}
	if e.state == StateConnected && e.idDue() && !e.discWanted && c.Type != proto.FrameACKOVER && c.Type != proto.FrameDISC && c.Type != ctrlID {
		switch c.Type {
		case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK, proto.FrameSTATUS, proto.FrameOVER:
			c.Long = true
			c.StationID = true
		}
	}
	if c.Type == proto.FrameDISC || c.Type == ctrlID {
		c.Long = true
		c.StationID = true
	}
	if e.onControl != nil {
		e.onControl(c)
	}
	pcm, err := e.packAndModulate(c)
	if err != nil {
		e.emit("ERR " + err.Error())
		return
	}
	e.txPCM = append(e.txPCM, pcm...)
	e.txKind = txCtrl
	e.txCtrl = c
	e.lastTXOver = c.Type == proto.FrameOVER
}

func (e *Engine) queueReply(c ctrlFrame) {
	e.queueControl(c)
	e.replyTX = true
	e.replyReadySamp = 0
}

func (e *Engine) queueTurnaroundReply(c ctrlFrame) {
	e.queueReply(c)
	if e.live() {
		e.replyReadySamp = e.samplesNow() + msSamples(proto.ReplyDelayMs)
	}
}

func (e *Engine) queueDISC(echo bool) {
	seq := e.rxSeq + 1
	if e.state == StateDisc {
		seq = e.discEchoSeq
	}
	e.queueControl(ctrlFrame{
		Type: proto.FrameDISC, Session: e.session, Seq: seq,
		Gear: e.txWireGear(e.gear), Echo: echo, Long: true,
		From: e.cfg.MyCall,
	})
}

func (e *Engine) queueCONACK() {
	e.maybeGear0()
	e.queueTurnaroundReply(ctrlFrame{
		Type: proto.FrameCONACK, Session: e.session, Long: true,
		To: e.peer, From: e.cfg.MyCall, Gear: e.txWireGear(e.gear), FirstGear: int(e.txWireGear(e.gear)),
	})
}

func (e *Engine) queueRefusal(reason int, session byte, to string) {
	e.queueTurnaroundReply(ctrlFrame{
		Type: ctrlRefuse, Session: session, Long: true,
		To: to, From: e.cfg.MyCall, Reason: reason,
	})
}

func (e *Engine) maybeSendData() {
	if e.state != StateConnected || e.awaitAck {
		return
	}
	if e.turn == turnListener || e.turn == turnHanding {
		return
	}
	if e.turn == turnNone && e.state == StateConnected {
		e.setTurn(turnHolder)
	}
	if e.awaitStatus {
		return
	}
	if e.discWanted {
		return
	}
	if e.pollGear >= 0 && len(e.txData) > 0 && !e.burstOpen() {
		g := e.pollGear
		if e.gear < g {
			g = e.gear
		}
		e.gear = g
		e.txGear = g
		e.pollGear = -1
	}
	if !e.burstOpen() && len(e.txData) == 0 {
		return
	}
	if !e.burstOpen() {
		e.fillBurst()
	} else {
		e.refillBurst()
	}
	if e.outstanding() == 0 {
		return
	}
	if !proto.GearActive(e.txGear) {
		e.txGear = e.gear
	}
	if e.idDue() {
		e.queueSTATUS(e.gear, false)
		return
	}
	pcm := e.encodeBurst()
	if len(pcm) == 0 {
		return
	}
	e.refillOK = false
	e.noRefillDrop = false
	e.txPCM = append(e.txPCM, pcm...)
	e.txKind = txData
	e.txCtrl = ctrlFrame{}
	e.awaitAck = true
	e.sentData = true
	e.sentThisTurn = true
	e.idleHeardSamp = e.samplesNow()
	e.emit("GEAR " + proto.GearLabel(e.gear))
}

func longestFrameSamples() int {
	need := phy.FSKCtrlLongSamples
	for _, g := range proto.ActiveGears(2300) {
		if n := phy.FrameSamples(g); n > need {
			need = n
		}
	}
	return need
}

// detectNextChirp searches from the front of e.rxPCM so a long buffer cannot
// drop an earlier frame's chirp, and walks back before any later peak so a
// louder trailing frame cannot skip an earlier real frame.
func (e *Engine) detectNextChirp() syncx.Result {
	win := e.rxPCM
	maxWin := proto.SampleRate * 2
	if len(win) > maxWin {
		win = win[:maxWin]
	}
	cands := syncx.DetectCandidates(win, 0.18, 4)
	var r syncx.Result
	for _, c := range cands {
		if c.Double {
			r = c
			break
		}
	}
	if !r.Found && len(cands) > 0 {
		r = cands[0]
	}
	if e.rxBulk {
		if d := syncx.Detect(win, 0.18); d.Found && e.acceptControlChirp(d) && (!r.Found || d.Offset <= r.Offset+proto.ChirpHalfSamp) {
			r = d
		}
	}
	if !r.Found || e.expectingControl() || !e.acceptControlChirp(r) {
		return r
	}
	// Walk backward to find any earlier valid chirp hidden by a slightly louder
	// frame later in the same buffer (Detect only looks back 24 samples).
	for step := 0; step < 6 && r.Offset > proto.ChirpSamples; step++ {
		end := r.Offset - proto.ChirpHalfSamp/2
		if end < proto.ChirpSamples {
			break
		}
		pre := syncx.Detect(win[:end], 0.18)
		if !pre.Found || !e.acceptControlChirp(pre) || pre.Offset+proto.ChirpSamples > r.Offset {
			break
		}
		// Reject short-window noise/ripple peaks so a weak precursor cannot
		// steal the lock from a real frame and loop with the weak-lock escape.
		if !spacingPrefersEarlier(pre, r) && r.Peak >= 40 && (pre.Peak < 40 || pre.Peak < 0.25*r.Peak) {
			break
		}
		r = pre
	}
	return r
}

// spacingPrefersEarlier reports whether pre and r look like two frames of one
// burst: single 2300 Hz chirps, within 20 Hz of each other, and 1 to 7 whole
// frame lengths of one of gears 3-8 apart, within 48 samples.
func spacingPrefersEarlier(pre, r syncx.Result) bool {
	if pre.Double || r.Double || pre.BW != 2300 || r.BW != 2300 {
		return false
	}
	if absf(pre.CFOHz-r.CFOHz) > 20 {
		return false
	}
	d := r.Offset - pre.Offset
	for _, g := range []int{5, 6, 7, 8, 9, 10} {
		n := phy.FrameSamples(g)
		for k := 1; k <= 7; k++ {
			if absInt(d-k*n) <= 48 {
				return true
			}
		}
	}
	return false
}

// dropReleasedWeakLock throws away the audio of a weak lock that was just
// released for a stronger chirp at rOff, so no later search can take that
// position again. If the stronger chirp is not later than the released lock,
// nothing is discarded.
func (e *Engine) dropReleasedWeakLock(lockOff, rOff int) {
	if rOff <= lockOff {
		return
	}
	drop := min(lockOff+proto.ChirpSamples, rOff-proto.ChirpHalfSamp/2)
	if drop > lockOff {
		e.discardRX(drop)
	}
}

func (e *Engine) rxBufStart() int64 {
	return e.rxSamples - int64(len(e.rxPCM))
}

func maxRXKeep() int {
	// Hold one longest frame plus a search margin and a second of slack.
	return longestFrameSamples() + proto.SampleRate
}

func (e *Engine) dropRXPrefix(used int) {
	// A successful control decode must keep any samples that already
	// arrived behind it. Clearing the buffer drops a following DISC.
	if used > 0 && used < len(e.rxPCM) {
		e.discardRX(used)
	} else {
		e.clearRXPCM()
	}
	e.rxTriedLen = 0
	e.rxScanLen = 0
	e.rxPendLen = 0
}

// discardRX drops n leading receive samples. Consuming audio clears the
// one-shot full-frame redetect so the next observation may redetect once.
// Alignment trims that keep the same chirp do not call this.
func (e *Engine) discardRX(n int) {
	if n < 0 {
		n = 0
	}
	if n > len(e.rxPCM) {
		n = len(e.rxPCM)
	}
	if n == 0 {
		return
	}
	e.rxPCM = e.rxPCM[n:]
	e.rxRedetected = false
	e.rxTriedGears = 0
	e.rxFailHave = false
	e.rxFailDec = phy.DecodeResult{}
	e.rxFailNeed = 0
	e.rxFailGear = -1
	// These lengths and the pending offset count from the start of the buffer.
	e.rxScanLen = max(0, e.rxScanLen-n)
	if e.rxPendLen > 0 {
		e.rxPendOff -= n
		e.rxPendLen -= n
		if e.rxPendOff < 0 || e.rxPendLen <= 0 {
			e.rxPendLen = 0
		}
	}
}

// clearRXPCM drops the receive buffer and its one-shot redetect.
func (e *Engine) clearRXPCM() {
	e.rxPCM = nil
	e.rxRedetected = false
	e.lastFSKEnd = 0
}

func (e *Engine) ctrlNeed() int {
	return phy.FSKCtrlShortSamples
}

func (e *Engine) decodeDataSearch(aligned []float64, peak int) (phy.DecodeResult, int, bool) {
	if peak < 0 {
		peak = 0
	}
	if peak > len(aligned) {
		return phy.DecodeResult{}, 0, false
	}
	waitGear := e.gear
	if e.rxBurstGear >= 0 && e.gearInBand(e.rxBurstGear) {
		waitGear = e.rxBurstGear
	} else if e.rxExpectGear >= 0 && e.gearInBand(e.rxExpectGear) {
		waitGear = e.rxExpectGear
	} else if !e.gearInBand(waitGear) {
		waitGear = e.firstInBandGear()
	}
	waitNeed := phy.FrameSamples(waitGear)
	var failed phy.DecodeResult
	failNeed := 0
	tried := false
	keepGear := waitGear
	for _, g := range e.rxCandidateGears() {
		n := phy.FrameSamples(g)
		if peak+n > len(aligned) {
			continue
		}
		if !e.rxBulk && e.rxTriedGears&(1<<uint(g)) != 0 {
			continue
		}
		for _, d := range timingDeltas() {
			off := peak + d
			if off < 0 || off+n > len(aligned) {
				continue
			}
			got := phy.DecodeDataFrame(aligned[off:off+n], g, nil)
			if d == 0 && (!tried || g == keepGear) {
				failed, failNeed, tried = got, off+n, true
			}
			if d == 0 && g == keepGear && len(got.LLR) > 0 {
				e.rxFailDec, e.rxFailNeed, e.rxFailGear, e.rxFailHave = got, off+n, g, true
			}
			if got.OK {
				e.incomingG = g
				e.rxExpectGear = -1
				return got, off + n, true
			}
		}
		if !e.rxBulk && peak+24+n <= len(aligned) {
			e.rxTriedGears |= 1 << uint(g)
		}
	}
	haveSaved := e.rxFailHave && e.rxFailGear == keepGear && len(e.rxFailDec.LLR) > 0
	if !tried && !e.rxBulk && peak+waitNeed <= len(aligned) {
		if haveSaved {
			return e.rxFailDec, peak + waitNeed, true
		}
		off := peak
		if off >= 0 && off+waitNeed <= len(aligned) {
			got := phy.DecodeDataFrame(aligned[off:off+waitNeed], waitGear, nil)
			if got.OK {
				e.incomingG = waitGear
				e.rxExpectGear = -1
				return got, off + waitNeed, true
			}
			if len(got.LLR) > 0 {
				e.rxFailDec, e.rxFailNeed, e.rxFailGear, e.rxFailHave = got, off+waitNeed, waitGear, true
				return got, off + waitNeed, true
			}
		}
		return phy.DecodeResult{}, 0, false
	}
	if peak+waitNeed > len(aligned) {
		return failed, failNeed, false
	}
	if !tried {
		dec, need, ready := e.decodeAnyGear(aligned, peak)
		if ready && !dec.OK {
			if haveSaved {
				return e.rxFailDec, need, true
			}
			if len(dec.LLR) == 0 {
				return phy.DecodeResult{}, 0, false
			}
		}
		return dec, need, ready
	}
	if haveSaved {
		failed = e.rxFailDec
		if peak+waitNeed > failNeed {
			failNeed = peak + waitNeed
		}
	}
	if !failed.OK && len(failed.LLR) == 0 {
		return phy.DecodeResult{}, 0, false
	}
	return failed, failNeed, true
}

func timingDeltas() []int {
	// ±24 samples = 2 ms, covering ITU Poor delay without a dense search.
	return []int{0, -2, 2, -4, 4, -8, 8, -12, 12, -16, 16, -24, 24}
}

func (e *Engine) gearInBand(g int) bool {
	if !proto.GearActive(g) {
		return false
	}
	bw := e.rxLockBW
	if bw != 500 && bw != 2300 {
		if e.cfg.Bandwidth == 500 {
			bw = 500
		} else {
			return true
		}
	}
	if bw == 500 {
		return g <= 3
	}
	// 2300 Hz sessions may fall back to gear L or 16-FSK.
	return true
}

func (e *Engine) firstInBandGear() int {
	for _, g := range proto.ActiveGears(e.bandBW()) {
		if e.gearInBand(g) {
			return g
		}
	}
	return 0
}

func (e *Engine) bandBW() int {
	if e.rxLockBW == 500 || e.cfg.Bandwidth == 500 {
		return 500
	}
	return 2300
}

func (e *Engine) longestInBandFrame() int {
	longest := 0
	for g := 0; g <= proto.MaxGear; g++ {
		if !e.gearInBand(g) {
			continue
		}
		if n := phy.FrameSamples(g); n > longest {
			longest = n
		}
	}
	if longest == 0 {
		return phy.FrameSamples(1)
	}
	return longest
}

func (e *Engine) rxCandidateGears() []int {
	order := make([]int, 0, proto.MaxGear+1)
	add := func(g int) {
		if !e.gearInBand(g) || proto.IsGearL(g) {
			return
		}
		for _, x := range order {
			if x == g {
				return
			}
		}
		order = append(order, g)
	}
	if e.rxBurstGear >= 0 {
		add(e.rxBurstGear)
	}
	if e.rxExpectGear >= 0 {
		add(e.rxExpectGear)
	}
	add(e.gear)
	for d := 1; d <= proto.MaxGear; d++ {
		add(e.gear + d)
		add(e.gear - d)
	}
	if len(order) == 0 {
		for _, g := range proto.ActiveGears(e.bandBW()) {
			add(g)
		}
	}
	return order
}

func (e *Engine) decodeAnyGear(aligned []float64, peak int) (phy.DecodeResult, int, bool) {
	// Prefer the expected upshift gear, then the current gear, then the
	// rest of the locked chirp band so a peer that stepped is still decoded.
	maxGear := proto.ClampGear(proto.MaxGear, e.cfg.Bandwidth)
	if e.gear > maxGear || !proto.GearActive(e.gear) {
		e.gear = proto.ClampGear(e.gear, e.cfg.Bandwidth)
	}
	waitGear := e.gear
	if e.rxExpectGear >= 0 && e.gearInBand(e.rxExpectGear) {
		waitGear = e.rxExpectGear
	} else if !e.gearInBand(waitGear) {
		waitGear = e.firstInBandGear()
	}
	tried := false
	var failed phy.DecodeResult
	failNeed := 0
	for _, g := range e.rxCandidateGears() {
		need := phy.FrameSamples(g)
		if peak < 0 || peak+need > len(aligned) {
			continue
		}
		tried = true
		dec := phy.DecodeDataFrame(aligned[peak:peak+need], g, nil)
		if dec.OK {
			if g > maxGear {
				g = maxGear
			}
			e.incomingG = g
			e.rxExpectGear = -1
			return dec, peak + need, true
		}
		if g == waitGear || failNeed == 0 {
			failed, failNeed = dec, peak+need
		}
	}
	if peak < 0 || peak+phy.FrameSamples(waitGear) > len(aligned) {
		return phy.DecodeResult{}, 0, false
	}
	if !tried {
		return phy.DecodeResult{}, 0, false
	}
	return failed, failNeed, true
}

func (e *Engine) decodeCombinedLLR(gear int, llr []float64) phy.DecodeResult {
	return phy.DecodeMother(gear, llr)
}

// clampNamedGear maps a received gear field onto an active code.
// Reserved or out-of-range codes are ignored and the current gear is kept.
func (e *Engine) clampNamedGear(named int) int {
	if !proto.GearActive(named) {
		return e.gear
	}
	return proto.ClampGear(named, e.cfg.Bandwidth)
}

func (e *Engine) txWireGear(g int) byte {
	return byte(proto.ClampGear(g, e.cfg.Bandwidth))
}

func (e *Engine) recommendGear() int {
	if !e.snrValid && !e.holdSNROn {
		return e.gear
	}
	return e.recommendGearFromSNR(e.snr)
}

func (e *Engine) recommendGearFromSNR(s float64) int {
	// Below -7 dB recommends gear L (wire 0). Codes 1 and 2 are reached
	// only by stepping down until the shift-point sweep resets the bottom
	// of the ladder.
	if s < -7 {
		return 0
	}
	// At and above -7 dB, keep today's waveform choice translated to the
	// permanent wire code. Never recommend reserved code 4.
	var g int
	switch {
	case s < -4:
		g = 3
	case s < 0:
		g = 5
	case s < 4:
		g = 6
	case s < 8:
		g = 7
	case s < 12:
		g = 8
	case s < 18:
		g = 9
	case s < 24:
		g = 9
	default:
		g = 10
	}
	return proto.ClampGear(g, e.cfg.Bandwidth)
}

// decodeLengthReady reports whether a streaming buffer has grown enough to
// retry a decode. A receiver on gear 0 must still notice a shorter OFDM
// frame from a peer that has not stepped down yet.
func (e *Engine) decodeLengthReady(ctrlNeed int) bool {
	if len(e.rxPCM) >= ctrlNeed && e.rxTriedLen < ctrlNeed && !e.rxCtrlTried {
		return true
	}
	for g := 0; g <= proto.MaxGear; g++ {
		if !e.gearInBand(g) || proto.IsGearL(g) {
			continue
		}
		if e.rxTriedGears&(1<<uint(g)) != 0 {
			continue
		}
		need := e.rxLockOff + phy.FrameSamples(g)
		if len(e.rxPCM) >= need {
			return true
		}
	}
	// Once all shorter gears have been tried, wake up once the end-of-burst
	// quiet/deadline window can fire.
	endNeed := e.longestInBandFrame()
	if e.rxBurstDecoded && e.rxBurstGear >= 0 {
		endNeed = phy.FrameSamples(e.rxBurstGear)
	}
	return len(e.rxPCM) >= e.rxLockOff+endNeed
}

func (e *Engine) minDecodeSamples() int {
	need := 0
	for g := 0; g <= proto.MaxGear; g++ {
		if !e.gearInBand(g) || proto.IsGearL(g) {
			continue
		}
		n := phy.FrameSamples(g)
		if need == 0 || n < need {
			need = n
		}
	}
	if need == 0 {
		return phy.FrameSamples(1)
	}
	return need
}

func chirpEnergy(samples []float64, off int) float64 {
	if off < 0 {
		off = 0
	}
	end := off + proto.ChirpSamples
	if end > len(samples) {
		end = len(samples)
	}
	if off >= end {
		return 0
	}
	var s float64
	for _, v := range samples[off:end] {
		s += v * v
	}
	return s / float64(end-off)
}

func (e *Engine) expectingControl() bool {
	// A caller, a listener, or a station waiting for ACK/NAK is looking
	// for a control frame. Idle/DISC is the listener state (StateIdle in
	// operator traces). A connected receiver that is not awaiting an
	// acknowledgement is in data-RX mode.
	if e.state != StateConnected {
		return true
	}
	if e.turn == turnHanding {
		return false
	}
	return e.awaitAck || e.awaitStatus
}

// acceptControlChirp reports whether a detect may take or refresh rxLock
// while the engine is looking for a control frame. Double-chirp locks always
// qualify. A single-chirp lock qualifies only after the 320 ms copy-#2 window
// plus 30 ms of slack, and only when the peak is strong enough to be a real
// surviving control copy rather than room noise or HF false S2.
func (e *Engine) acceptControlChirp(r syncx.Result) bool {
	if !r.Found {
		return false
	}
	if !e.expectingControl() || r.Double {
		return true
	}
	if r.Offset < 0 || len(e.rxPCM)-r.Offset < proto.CtrlChirpSamples+360 {
		return false
	}
	if r.Peak < 120 {
		return false
	}
	// A surviving control copy is followed by more in-band signal. A lone
	// chirp, even with rumble after it, is not. Measure both windows on
	// 300–2800 Hz audio with pad so the FFT edges stay outside the windows.
	chirpE, nextE := bandpassedChirpPairEnergy(e.rxPCM, r.Offset)
	return nextE >= 0.10*chirpE
}

// bandpassedChirpPairEnergy returns mean-square energy of the chirp window
// and the ChirpSamples window immediately after it, on RX-bandpassed audio.
func bandpassedChirpPairEnergy(pcm []float64, off int) (chirpE, nextE float64) {
	const pad = 512
	if off < 0 || off+2*proto.ChirpSamples > len(pcm) {
		return 0, 0
	}
	start := off - pad
	if start < 0 {
		start = 0
	}
	end := off + 2*proto.ChirpSamples + pad
	if end > len(pcm) {
		end = len(pcm)
	}
	bp := dsp.RXBandpass(pcm[start:end])
	local := off - start
	return chirpEnergy(bp, local), chirpEnergy(bp, local+proto.ChirpSamples)
}

// dataBurstEnded reports whether a failed data frame can be closed now.
// After the data body, 80 ms near the noise floor means the burst ended.
// A following chirp means the next frame has started. If the tail energy
// stays high, the capture may still be a longer control frame, so wait
// until that window arrives or 150 ms pass with no control decode.
func (e *Engine) dataBurstEnded(aligned []float64, peak, need int) bool {
	if need <= 0 {
		if e.gearInBand(e.gear) {
			need = phy.FrameSamples(e.gear)
		} else {
			need = e.longestInBandFrame()
		}
	}
	end := peak + need
	if end > len(aligned) {
		return false
	}
	tail := aligned[end:]
	quietNeed := proto.SampleRate * 80 / 1000
	deadline := proto.SampleRate * 150 / 1000
	if len(tail) < quietNeed {
		return false
	}
	window := tail
	if maxWin := proto.SampleRate / 10; len(window) > maxWin {
		window = window[:maxWin]
	}
	frame := aligned[peak:end]
	if tailQuiet(frame, window) {
		return true
	}
	// Until a frame of this burst has decoded, a chirp in the tail may not
	// end the observation before the longest frame in this band has arrived.
	// After one decode, the burst gear is known, so use that length.
	needLen := e.longestInBandFrame()
	if e.rxBurstDecoded && e.rxBurstGear >= 0 {
		needLen = phy.FrameSamples(e.rxBurstGear)
	}
	if len(aligned) < peak+needLen {
		return false
	}
	if e.rxBurstDecoded && len(tail) >= quietNeed && len(aligned) < peak+e.ctrlNeed() {
		if r := syncx.Detect(tail, 0.55); r.Found && r.Peak >= 15 {
			return true
		}
	}
	longest := e.longestInBandFrame()
	if n := e.ctrlNeed() + 2*360; !e.rxBurstDecoded && n > longest {
		longest = n
	}
	if len(tail) >= deadline && len(aligned) >= peak+longest {
		return true
	}
	// A loud tail can be the rest of a longer frame. Do not close until
	// the longest data frame has arrived or the tail goes quiet.
	return false
}

func tailQuiet(frame, tail []float64) bool {
	fp := meanSquare(frame)
	tp := meanSquare(tail)
	if fp <= 0 {
		return true
	}
	return tp < fp*0.20
}

func meanSquare(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	var s float64
	for _, v := range x {
		s += v * v
	}
	return s / float64(len(x))
}

func (e *Engine) smoothUp(target int) int {
	target = proto.ClampGear(target, e.cfg.Bandwidth)
	next := proto.NextGear(e.gear, e.cfg.Bandwidth)
	if target > next {
		return next
	}
	if target < e.gear {
		return e.gear
	}
	return target
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func absf(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [16]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func ftoa(v float64) string {
	// one decimal place, no strconv import needed beyond this helper's simplicity
	n := int(v * 10)
	if v < 0 && n == 0 {
		return "-0.0"
	}
	sign := ""
	if n < 0 {
		sign = "-"
		n = -n
	}
	return sign + itoa(n/10) + "." + itoa(n%10)
}

// Loopback exchanges PCM between two engines until idle or maxSteps.
// channelFn, if non-nil, impairs the PCM traveling from talker to listener.
func Loopback(a, b *Engine, channelFn func([]float64) []float64, maxSteps int) {
	for step := 0; step < maxSteps; step++ {
		aTX := a.PullTX()
		bTX := b.PullTX()
		moved := false
		if len(aTX) > 0 {
			if channelFn != nil {
				aTX = channelFn(aTX)
			}
			b.PushRX(aTX)
			moved = true
		}
		if len(bTX) > 0 {
			if channelFn != nil {
				bTX = channelFn(bTX)
			}
			a.PushRX(bTX)
			moved = true
		}
		if !moved {
			// Give each side a chance to emit the next data frame.
			a.PushRX(nil)
			b.PushRX(nil)
			if len(a.PullTX()) == 0 && len(b.PullTX()) == 0 && a.Buffer() == 0 && b.Buffer() == 0 {
				// PullTX may have queued new frames; one more cycle.
				if a.State() == StateConnected && b.State() == StateConnected && a.RxAvailable() == 0 {
					// continue a few idle steps
				}
			}
			if !moved && step > 4 && a.Buffer() == 0 && b.RxAvailable() == 0 && a.State() != StateCalling {
				// still allow ACK drain
			}
		}
	}
}
