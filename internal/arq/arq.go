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

	rxHold    map[byte][]byte
	rxHARQ    map[byte]*fec.HARQBuffer
	rxGuessed map[byte]bool // HARQ bits placed by A1 before any frame decoded
	rxGood    int
	// gotData is set once this session has accepted a data frame.
	gotData bool
	// lastHeard is when a valid frame of this session last arrived.
	lastHeard time.Time
	// discSince is when teardown started and discTries counts DISC frames sent.
	discSince time.Time
	discTries int
	// endedID is the session this station last ended on the peer's DISC. Until
	// endedTill it answers a repeated DISC, whose first echo was lost.
	endedID   byte
	endedTill time.Time
	// staleCtrl marks a control frame that was combined with audio heard
	// before the latest burst, so it may describe an earlier burst.
	staleCtrl bool
	rxIdle    int
	rxOpen    bool
	// onControl, when set, sees each control frame as it is queued.
	// Production leaves it nil.
	onControl func(phy.ControlFrame)

	snr          float64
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
	ctrlChase     [4]ctrlChaseEntry
	ctrlChaseN    int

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
	discEchoSeq     byte
	pollGear        int
	rng             *rand.Rand
	writtenBytes    int
	confirmedBytes  int
	furthestSent    int
	txBurstUsers    int
	lockStartSamp   int64
}

type ctrlChaseEntry struct {
	llr       [216]float64
	count     int
	updated   time.Time
	expecting State
}

// New creates an engine.
func New(cfg Config) *Engine {
	if cfg.Bandwidth == 0 {
		cfg.Bandwidth = 2300
	}
	if cfg.MaxRetry == 0 {
		cfg.MaxRetry = 8
	}
	if cfg.StartGear == 0 && cfg.Bandwidth == 500 {
		cfg.StartGear = 1
	}
	if cfg.StartGear == 0 {
		cfg.StartGear = 3
	}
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
		busy:         dsp.NewBusyDetector(),
		rxFilt:       dsp.NewRXFilter(),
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
	if bw == 500 && e.gear > 2 {
		e.gear = 2
	}
}

// ErrNotIdle is returned by Connect while another session is open or closing.
var ErrNotIdle = errors.New("session in progress")

// Connect starts a session toward dst. It refuses unless the station is idle:
// replacing a live session would leave the other side connected and could send
// its unsent bytes to dst.
func (e *Engine) Connect(src, dst string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state != StateDisc {
		return ErrNotIdle
	}
	if src != "" {
		e.cfg.MyCall = src
	}
	e.peer = dst
	if e.cfg.Session != 0 {
		e.session = e.cfg.Session
	} else {
		e.session = e.pickSession()
	}
	e.resetSessionFields()
	e.state = StateCalling
	e.caller = true
	e.queueControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear), Extra: proto.ProtoVersion})
	e.callWait = 0
	e.waitSince = time.Time{}
	e.connWaitSamp = e.samplesNow()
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
	e.discQuietSamp = 0
	e.discJitter = 0
	e.discJitterOn = false
	e.gear = e.cfg.StartGear
	e.txGear = e.cfg.StartGear
	if e.cfg.Bandwidth == 500 {
		if e.gear > 2 {
			e.gear = 2
		}
		if e.txGear > 2 {
			e.txGear = 2
		}
	}
	e.heardClock = time.Time{}
	e.lastTXOver = false
	e.clearCtrlChase()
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
	e.rxCtrlTried = false
	e.rxTriedGears = 0
	e.rxFailHave = false
	e.rxFailDec = phy.DecodeResult{}
	e.rxFailNeed = 0
	e.rxFailGear = -1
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
	e.endSession()
	e.txPCM = nil
	e.replyTX = false
	e.setRXLock(false)
	e.emit("DISCONNECTED")
}

// Abort drops the session immediately.
func (e *Engine) Abort() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.endSession()
	e.txPCM = nil
	e.replyTX = false
	e.setRXLock(false)
	e.emit("DISCONNECTED")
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
	if e.waitArmed {
		e.armWait(e.waitKind)
	}
	if e.state == StateCalling || e.state == StateDisconnecting {
		e.connWaitSamp = e.samplesNow()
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

// ForceGear sets the speed-ladder gear. Used by the paced impairment harness
// to start a session on Gear 0 without changing the default StartGear mapping.
func (e *Engine) ForceGear(g int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if g < 0 {
		g = 0
	}
	if g > proto.MaxGear {
		g = proto.MaxGear
	}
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
	}
	e.rxLock = on
}

func (e *Engine) rxLockHoldSamples() int64 {
	need := e.ctrlNeed()
	if !e.rxLockDouble {
		if n := e.longestInBandFrame(); n > need {
			need = n
		}
	}
	return int64(need) + msSamples(proto.RXLockSlackMs)
}

func (e *Engine) rxLockHolding() bool {
	if !e.rxLock || e.rxLockSince.IsZero() {
		return false
	}
	if e.live() {
		held := e.samplesNow() - e.lockStartSamp
		return held < e.rxLockHoldSamples()
	}
	return e.now().Sub(e.rxLockSince) < 6*time.Second
}

// PullTX returns PCM samples ready to transmit and clears the TX queue.
func (e *Engine) PullTX() []float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.live() && e.state == StateConnected && e.heardSamples > 0 && e.samplesNow()-e.heardSamples > secSamples(proto.SilentSessionSec) {
		e.dropSilentSession()
	}
	if e.live() && e.state == StateConnected && !e.heardClock.IsZero() && e.now().Sub(e.heardClock) > 2*silentSession {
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
	if e.live() && e.rxLockHolding() && len(e.txPCM) == 0 {
		// Listen-before-talk: do not retry or start a new burst while an
		// incoming locked frame is still arriving (capped at 6 s).
		return nil
	}
	if e.live() && e.busy != nil && e.busy.Busy() && !e.replyTX && len(e.txPCM) == 0 {
		return nil
	}
	if len(e.txPCM) == 0 {
		if e.state == StateDisconnecting {
			if e.replyTimedOut(&e.callWait) {
				e.callWait = 0
				if e.discTries >= maxDISC {
					e.endSession()
					e.emit("DISCONNECTED")
				} else {
					e.discTries++
					e.queueControl(phy.ControlFrame{Type: proto.FrameDISC, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear), Extra: proto.ProtoVersion, BurstLen: (e.rxSeq + 1) & 15})
					e.connWaitSamp = e.samplesNow()
				}
			}
		}
		if e.state == StateCalling {
			if e.replyTimedOut(&e.callWait) {
				e.callWait = 0
				e.retries++
				if e.retries > e.cfg.MaxRetry {
					e.endSession()
					e.emit("DISCONNECTED")
				} else {
					e.queueControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear), Extra: proto.ProtoVersion})
					e.connWaitSamp = e.samplesNow()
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
	if e.replyTX && e.live() && e.replyReadySamp > 0 && e.samplesNow() < e.replyReadySamp {
		return nil
	}
	if e.live() && e.busy != nil && e.busy.Busy() && !e.replyTX {
		return nil
	}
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

// silentSession ends a session that has heard no valid frame. It is longer
// than a full set of gear 0 retries (about 60 s).
const silentSession = 150 * time.Second

// maxDISC and teardownLimit bound an orderly teardown whose echo never comes.
const (
	maxDISC       = 4
	teardownLimit = 60 * time.Second
)

func (e *Engine) replyTimedOut(counter *int) bool {
	if e.live() {
		if e.rxLockHolding() {
			return false
		}
		need := int64(e.replyWaitDur() * time.Duration(proto.SampleRate) / time.Second)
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
	e.rxPCM = append(e.rxPCM, samples...)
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

func (e *Engine) queueControl(c phy.ControlFrame) {
	if c.Extra == 0 {
		c.Extra = proto.ProtoVersion
	}
	if c.Type == proto.FrameDISC {
		c.BurstLen = (e.rxSeq + 1) & 15
		if e.state == StateDisc {
			c.BurstLen = e.discEchoSeq
		}
	}
	if e.onControl != nil {
		e.onControl(c)
	}
	pcm := phy.EncodeControlBW(c, e.cfg.Bandwidth)
	e.txPCM = append(e.txPCM, pcm...)
	e.lastTXOver = c.Type == proto.FrameOVER
}

func (e *Engine) queueReply(c phy.ControlFrame) {
	e.queueControl(c)
	e.replyTX = true
	e.replyReadySamp = 0
}

func (e *Engine) queueTurnaroundReply(c phy.ControlFrame) {
	e.queueReply(c)
	if e.live() {
		e.replyReadySamp = e.samplesNow() + msSamples(proto.ReplyDelayMs)
	}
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
	}
	if e.outstanding() == 0 {
		return
	}
	if e.txGear < 0 || e.txGear > proto.MaxGear {
		e.txGear = e.gear
	}
	pcm := e.encodeBurst()
	if len(pcm) == 0 {
		return
	}
	e.txPCM = append(e.txPCM, pcm...)
	e.awaitAck = true
	e.sentData = true
	e.sentThisTurn = true
	e.idleHeardSamp = e.samplesNow()
	e.emit("GEAR " + itoa(e.gear))
}

func longestFrameSamples() int {
	need := phy.ControlSamplesBW(2300)
	for g := 0; g <= proto.MaxGear; g++ {
		if n := phy.FrameSamples(g); n > need {
			need = n
		}
	}
	if n := phy.ControlSamplesBW(500); n > need {
		need = n
	}
	return need
}

func (e *Engine) controlValidForSession(cf phy.ControlFrame) bool {
	if cf.Session != e.session {
		return false
	}
	switch cf.Type {
	case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK, proto.FrameOVER, proto.FrameACKOVER, proto.FrameSTATUS, proto.FrameDISC:
		return true
	}
	return false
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
	for g := 3; g <= 8; g++ {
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

func (e *Engine) consumeRX() {
	for iter := 0; iter < 64; iter++ {
		if len(e.rxPCM) < proto.ChirpSamples+64 {
			return
		}
		if e.rxScanLen > len(e.rxPCM) {
			// Audio was consumed since the last scan, so its length is stale.
			e.rxScanLen = 0
		}
		before := len(e.rxPCM)

		var (
			aligned []float64
			peak    int
		)
		if e.expectingControl() && !e.rxLock && len(e.rxPCM) > e.ctrlNeed()*2 {
			e.discardRX(len(e.rxPCM) - e.ctrlNeed()*2)
		}
		if e.rxLock {
			// Stay on the locked chirp while the body streams in. Re-running
			// Detect on every 30 ms chunk is both slow and prone to peak wander.
			// A weak lock on leftover echo must still yield when the real
			// preamble arrives, or DISC never decodes.
			weakEnergy := e.rxLockEnergy > 0 && e.rxLockEnergy < 0.002
			if weakEnergy {
				// Recheck a weak lock only after more audio arrives. Detect on
				// every 30 ms chunk makes a paced transfer miss its window.
				if e.rxScanLen == 0 || len(e.rxPCM) >= e.rxScanLen+proto.ChirpHalfSamp {
					e.rxScanLen = len(e.rxPCM)
					r := syncx.Detect(e.rxPCM, 0.18)
					if r.Found && e.acceptControlChirp(r) && chirpEnergy(e.rxPCM, r.Offset) > e.rxLockEnergy*4 && r.Offset > e.rxLockOff+proto.ChirpHalfSamp {
						lockOff := e.rxLockOff
						e.setRXLock(false)
						e.dropReleasedWeakLock(lockOff, r.Offset)
						e.rxTriedLen = 0
						e.rxWaitLen = 0
						continue
					}
				}
			} else if e.rxLockPeak > 0 && e.rxLockPeak < 40 {
				if r := syncx.DetectCandidates(e.rxPCM, 0.18, 3); len(r) > 0 && r[0].Found && e.acceptControlChirp(r[0]) && r[0].Peak >= 20 && r[0].Peak > e.rxLockPeak+4 {
					lockOff := e.rxLockOff
					e.setRXLock(false)
					e.dropReleasedWeakLock(lockOff, r[0].Offset)
					e.rxTriedLen = 0
					e.rxWaitLen = 0
					continue
				}
			}
			if e.rxLockOff+e.minDecodeSamples() > len(e.rxPCM) &&
				len(e.rxPCM) <= maxRXKeep() {
				return
			}
			if !e.rxBulk {
				ctrlNeed := e.rxLockOff + e.ctrlNeed()
				// Double-chirp locks are control frames. Collect the full
				// body before the wide timing search so a 30 ms chunk does
				// not pay a ±30 ms OFDM sweep on every PushRX.
				if e.rxLockDouble || e.expectingControl() {
					if len(e.rxPCM) < ctrlNeed && len(e.rxPCM) <= maxRXKeep() {
						return
					}
				} else if len(e.rxPCM) < e.rxLockOff+e.minDecodeSamples() {
					return
				}
				if e.rxTriedLen == len(e.rxPCM) {
					return
				}
				if e.rxTriedLen > 0 && !e.expectingControl() && !e.decodeLengthReady(ctrlNeed) {
					return
				}
				e.rxTriedLen = len(e.rxPCM)
			}
			aligned = e.rxPCM
			if absf(e.rxLockCFO) > 0.5 {
				aligned = syncx.ApplyCFOCorrection(aligned, e.rxLockCFO)
			}
			peak = e.rxLockOff
		} else {
			// Live audio arrives in ~30 ms chunks. Re-running the wide
			// CFAR search on every chunk dominates CPU and stalls DISC.
			if !e.rxBulk && e.rxScanLen > 0 && len(e.rxPCM) < e.rxScanLen+proto.ChirpHalfSamp {
				return
			}
			e.rxScanLen = len(e.rxPCM)
			r := e.detectNextChirp()
			if !r.Found {
				e.rxPendLen = 0
				// Keep a tail so a chirp split across calls can still be found.
				if len(e.rxPCM) > proto.SampleRate {
					e.discardRX(len(e.rxPCM) - proto.CtrlChirpSamples*2)
				}
				return
			}
			// Control frames are a 320 ms double chirp. While copy #2 can
			// still arrive, a single-chirp lock must not take rxLock. After
			// that window, only weak single-chirp locks are rejected: room
			// noise and IC-7410 false S2 sit well below 60, while a surviving
			// clipped/truncated control copy scores 450–640.
			if e.expectingControl() && !r.Double && !e.acceptControlChirp(r) {
				e.rxPendLen = 0
				// Same idle retention as a miss: keep two control chirps so
				// copy #1 of a real double chirp is still present when copy #2
				// arrives, and drop older audio.
				if len(e.rxPCM) > proto.SampleRate {
					e.discardRX(len(e.rxPCM) - proto.CtrlChirpSamples*2)
				}
				return
			}
			// Confirm the candidate after more audio arrives. A partial chirp
			// can lock onto leftover echo; the real preamble wins once it is
			// fully present.
			if !e.rxBulk {
				if e.rxPendLen == 0 || absInt(r.Offset-e.rxPendOff) > 32 {
					e.rxPendOff = r.Offset
					e.rxPendLen = len(e.rxPCM)
					return
				}
				if len(e.rxPCM) < e.rxPendLen+proto.ChirpHalfSamp {
					return
				}
			}
			e.rxPendLen = 0
			if len(e.rxPCM) > maxRXKeep() {
				keep := maxRXKeep() - proto.SampleRate/2
				if keep < proto.ChirpSamples*2 {
					keep = proto.ChirpSamples * 2
				}
				if len(e.rxPCM) > keep {
					e.discardRX(len(e.rxPCM) - keep)
					continue
				}
			}
			if r.Offset < 0 || r.Offset >= len(e.rxPCM) {
				return
			}
			// Keep enough pre-roll for a multipath / room-echo timing search.
			start := r.Offset - proto.SampleRate/10 // 100 ms pre-roll keeps copy #1
			if start < 0 {
				start = 0
			}
			// Realign this observation. discardRX would clear rxRedetected and
			// let the same frame scan again on every later chunk.
			e.rxPCM = e.rxPCM[start:]
			if e.holdSNROn {
				e.snr = e.holdSNR
			} else {
				e.snr = r.SNRDb
			}
			e.emit("SNR " + ftoa(e.snr))

			aligned = e.rxPCM
			if absf(r.CFOHz) > 0.5 {
				aligned = syncx.ApplyCFOCorrection(aligned, r.CFOHz)
			}
			peak = r.Offset - start
			if peak < 0 {
				peak = 0
			}
			if peak > len(aligned) {
				return
			}
			e.setRXLock(true)
			e.rxLockOff = peak
			e.rxLockAbs = e.rxBufStart() + int64(peak)
			e.rxLockCFO = r.CFOHz
			e.rxLockPeak = r.Peak
			e.rxLockDouble = r.Double
			e.rxLockBW = r.BW
			e.rxLockEnergy = chirpEnergy(e.rxPCM, peak)
			e.rxWaitLen = 0
			e.rxTriedLen = 0
			e.rxScanLen = 0
			e.rxPreambleOK = false
		}

		if e.rxLock && !e.rxBulk && !e.rxPreambleOK && len(e.rxPCM) >= e.rxLockOff+proto.CtrlChirpSamples {
			// Refresh timing/CFO once more preamble has arrived, searching only
			// near the locked chirp so a later frame in the buffer cannot steal
			// the lock and discard the current frame.
			wStart := e.rxLockOff - proto.SampleRate/10
			if wStart < 0 {
				wStart = 0
			}
			wSpan := proto.CtrlChirpSamples + proto.ChirpHalfSamp/2
			if e.state == StateConnected && !e.expectingControl() && !e.rxLockDouble {
				wSpan = proto.ChirpSamples + proto.ChirpHalfSamp/2
			}
			wEnd := e.rxLockOff + wSpan
			if wEnd > len(e.rxPCM) {
				wEnd = len(e.rxPCM)
			}
			if wEnd-wStart >= proto.ChirpSamples {
				if r := syncx.Detect(e.rxPCM[wStart:wEnd], 0.18); r.Found {
					r.Offset += wStart
					if e.acceptControlChirp(r) {
						off := r.Offset
						if off > proto.SampleRate/10 {
							e.rxPCM = e.rxPCM[off-proto.SampleRate/10:]
							off = proto.SampleRate / 10
						}
						if absInt(off-e.rxLockOff) > 1 || absf(r.CFOHz-e.rxLockCFO) > 0.5 || r.Double != e.rxLockDouble || r.BW != e.rxLockBW {
							e.rxTriedLen = 0
							e.rxTriedGears = 0
							e.rxFailHave = false
							e.rxFailDec = phy.DecodeResult{}
						}
						e.rxLockOff = off
						e.rxLockAbs = e.rxBufStart() + int64(off)
						e.rxLockCFO = r.CFOHz
						e.rxLockPeak = r.Peak
						e.rxLockDouble = r.Double
						e.rxLockBW = r.BW
						e.rxLockEnergy = chirpEnergy(e.rxPCM, off)
					}
				}
			}
			e.rxPreambleOK = true
			continue
		}

		ctrlReady := controlWindowReady(aligned, peak, e.ctrlNeed())

		// Multipath and room echo can move the correlation peak by several
		// milliseconds. Search a wide window before declaring failure.
		ctrlSized := len(aligned) <= e.ctrlNeed()+proto.SampleRate/5
		connDataLock := e.state == StateConnected && !e.expectingControl() && !e.rxLockDouble
		if ctrlReady && !(connDataLock && e.rxCtrlTried) {
			// Data bursts that are much longer than one control frame should
			// not pay a ±20 ms control timing search on every failed header.
			// A wide search runs once per lock. Later chunks only retry the
			// locked offset so a bad-HF CONNECT does not resweep every 30 ms.
			wide := ctrlSized && !e.rxCtrlRetry
			if connDataLock {
				e.rxCtrlTried = true
				wide = false
			}
			if cf, used, ok := e.decodeControlSearch(aligned, peak, wide); ok && (!connDataLock || e.controlValidForSession(cf)) {
				e.handleControl(cf)
				e.setRXLock(false)
				e.rxCtrlFail = 0
				e.dropRXPrefix(used)
				continue
			}
			// A streaming lock can freeze CFO from a partial chirp. Redetect
			// once per lock after the full control body is present.
			if !e.rxCtrlRetry && (e.rxLockDouble || e.expectingControl()) {
				e.rxCtrlRetry = true
				if r := syncx.Detect(e.rxPCM, 0.18); r.Found && e.acceptControlChirp(r) {
					aligned2 := e.rxPCM
					if absf(r.CFOHz) > 0.5 {
						aligned2 = syncx.ApplyCFOCorrection(e.rxPCM, r.CFOHz)
					}
					if cf, used, ok := e.decodeControlSearch(aligned2, r.Offset, true); ok {
						e.handleControl(cf)
						e.setRXLock(false)
						e.rxCtrlFail = 0
						e.dropRXPrefix(used)
						continue
					}
					if absInt(r.Offset-peak) > proto.ChirpHalfSamp {
						// The frozen lock was leftover audio. Keep the buffer and
						// take the later preamble on the next pass.
						e.setRXLock(false)
						e.rxTriedLen = 0
						e.rxScanLen = 0
						continue
					}
				}
			}
			if wide {
				e.rxCtrlRetry = true
			}
			if e.state == StateConnected && ctrlSized && e.expectingControl() {
				// Failed control decode, and there is not yet a full data
				// frame. Drop the control attempt so leftover samples cannot
				// accumulate and stall ACK/NAK reception.
				drop := peak + e.ctrlNeed()
				if drop > len(e.rxPCM) {
					drop = len(e.rxPCM)
				}
				e.discardRX(drop)
				e.setRXLock(false)
				continue
			}
		}

		if e.state != StateConnected {
			// Control frames are longer than most OFDM data frames. While
			// disconnected, a failed control decode must not be reinterpreted
			// as DATA.
			if !ctrlReady {
				return
			}
			// First failures skip only the chirp so a real CONNECT behind a
			// false peak is still searchable. Repeated failures drop the
			// control body so leftover 8-FSK cannot spin Detect.
			e.rxCtrlFail++
			drop := peak + proto.ChirpSamples
			if e.rxCtrlFail >= 3 {
				drop = peak + e.ctrlNeed()
				e.rxCtrlFail = 0
			}
			if drop < proto.ChirpSamples/2 {
				drop = proto.ChirpSamples / 2
			}
			if drop > len(e.rxPCM) {
				drop = len(e.rxPCM)
			}
			e.discardRX(drop)
			e.setRXLock(false)
			continue
		}

		if e.expectingControl() {
			// A station waiting for ACK/NAK must not reinterpret that control
			// frame as data. A weak false lock can otherwise consume the reply
			// and leave the sender on a gear the receiver cannot decode.
			if !ctrlReady {
				return
			}
			if len(aligned) > e.ctrlNeed()+proto.SampleRate/5 {
				drop := peak + proto.ChirpSamples
				if drop > len(e.rxPCM) {
					drop = len(e.rxPCM)
				}
				e.discardRX(drop)
				e.setRXLock(false)
				e.rxTriedLen = 0
				continue
			}
			return
		}

		if e.rxLockDouble || (e.rxLockPeak > 0 && e.rxLockPeak < 12) {
			if !ctrlReady {
				return
			}
			// Control decode already failed above. Drop this double-chirp
			// window so a later DISC/ACK can still be found.
			drop := peak + e.ctrlNeed()
			if drop > len(e.rxPCM) {
				drop = len(e.rxPCM)
			}
			e.discardRX(drop)
			e.setRXLock(false)
			continue
		}

		dec, need, ready := e.decodeDataSearch(aligned, peak)
		if ready && !dec.OK && e.rxBulk {
			if r := syncx.Detect(e.rxPCM, 0.18); r.Found {
				aligned2 := e.rxPCM
				if absf(r.CFOHz) > 0.5 {
					aligned2 = syncx.ApplyCFOCorrection(e.rxPCM, r.CFOHz)
				}
				if r.Offset >= 0 && r.Offset < len(aligned2) {
					dec2, need2, ready2 := e.decodeDataSearch(aligned2, r.Offset)
					if ready2 && dec2.OK {
						dec, need, ready = dec2, need2, ready2
						peak = r.Offset
						e.rxLockAbs = e.rxBufStart() + int64(r.Offset)
					}
				}
			}
		}
		redetectLen := e.longestInBandFrame()
		if e.rxBurstDecoded && e.rxBurstGear >= 0 {
			redetectLen = phy.FrameSamples(e.rxBurstGear)
		}
		if ready && !dec.OK && !e.rxBulk && !e.rxRedetected && len(e.rxPCM) >= e.rxLockOff+redetectLen {
			// A streaming lock taken on a partial chirp can freeze a wrong CFO.
			// Only redetect once the longest possible in-band frame has arrived,
			// and keep going to close if the chirp/CFO did not move.
			e.rxRedetected = true
			wS := max(0, peak-proto.ChirpHalfSamp/2)
			wE := min(len(e.rxPCM), peak+proto.CtrlChirpSamples+proto.ChirpHalfSamp/2)
			if r := syncx.Detect(e.rxPCM[wS:wE], 0.18); r.Found {
				r.Offset += wS
				if absInt(r.Offset-peak) > 2 || absf(r.CFOHz-e.rxLockCFO) > 0.5 || r.BW != e.rxLockBW {
					e.rxLockOff = r.Offset
					e.rxLockAbs = e.rxBufStart() + int64(r.Offset)
					e.rxLockCFO = r.CFOHz
					e.rxLockPeak = r.Peak
					e.rxLockBW = r.BW
					e.rxTriedLen = 0
					e.rxTriedGears = 0
					e.rxFailHave = false
					e.rxFailDec = phy.DecodeResult{}
					continue
				}
			}
		}
		if ready && dec.OK && dec.Header.Type == proto.FrameDATA {
			if e.state != StateConnected || dec.Header.Session != e.session || (!e.canReceiveData() && !e.canConfirmHandoff()) {
				e.setRXLock(false)
				e.discardRX(need)
				continue
			}
			e.markFrameEnd(need)
			e.acceptData(dec)
			e.setRXLock(false)
			e.discardRX(need)
			continue
		}
		maxObsLen := e.longestInBandFrame()
		if n := e.ctrlNeed(); n > maxObsLen {
			maxObsLen = n
		}
		if !ctrlReady || !ready {
			if len(aligned) > peak+maxObsLen+proto.SampleRate/5 {
				drop := peak + proto.ChirpSamples
				if drop > len(e.rxPCM) {
					drop = len(e.rxPCM)
				}
				e.discardRX(drop)
				e.setRXLock(false)
				e.rxTriedLen = 0
				continue
			}
			if len(aligned) > maxRXKeep()-proto.SampleRate/2 {
				// False lock that never produced a frame: skip this chirp.
				drop := peak + proto.ChirpSamples/2
				if drop < 1 {
					drop = proto.ChirpSamples / 2
				}
				e.discardRX(drop)
				e.setRXLock(false)
				e.rxWaitLen = 0
				continue
			}
			// Connected data RX: once the OFDM/FSK data body is present and
			// decode failed, do not wait for the 1.58 s control window.
			// Room noise keeps a live capture growing, so the old
			// "buffer stopped growing" escape never fired and the NAK
			// missed the sender's reply window.
			if ready && !ctrlReady && !e.expectingControl() && e.dataBurstEnded(aligned, peak, need-peak) {
				// fall through to the failed-data path
			} else if ready && !ctrlReady && (e.rxBulk || len(e.rxPCM) <= e.rxWaitLen) {
				// fall through to the failed-data path
			} else {
				e.rxWaitLen = len(e.rxPCM)
				e.rxTriedLen = len(e.rxPCM)
				return
			}
		} else if e.state == StateConnected && !e.expectingControl() && !e.dataBurstEnded(aligned, peak, need-peak) && len(aligned) < peak+e.longestInBandFrame() {
			// Control window is present, but a longer data frame may still
			// be arriving. Do not discard it as a failed control attempt.
			e.rxWaitLen = len(e.rxPCM)
			e.rxTriedLen = len(e.rxPCM)
			return
		} else {
			e.rxWaitLen = 0
		}
		if dec.OK && dec.Header.Type == proto.FrameDATA {
			if e.state != StateConnected || dec.Header.Session != e.session || (!e.canReceiveData() && !e.canConfirmHandoff()) {
				e.setRXLock(false)
				e.discardRX(need)
				continue
			}
			e.markFrameEnd(need)
			e.acceptData(dec)
			e.setRXLock(false)
			e.discardRX(need)
			continue
		}
		e.setRXLock(false)
		e.noteRXBurst(dec)
		// noteRXBurst / closeRXBurst already emit ACK or NAK when the burst
		// window is complete. A second NAK here concatenated two control
		// frames and stalled later ARQ turns.
		// Drop this attempt's samples so we do not spin on the same frame.
		// A weak lock is treated as a false chirp: skip the preamble only so a
		// real frame immediately behind it is still searchable.
		drop := peak + proto.ChirpSamples
		if e.state != StateConnected || (e.rxLockPeak > 0 && e.rxLockPeak < 10) {
			drop = peak + proto.ChirpSamples/2
		}
		if drop < proto.ChirpSamples/2 {
			drop = proto.ChirpSamples / 2
		}
		if drop > len(e.rxPCM) {
			drop = len(e.rxPCM)
		}
		e.discardRX(drop)
		if e.rxBulk {
			// A whole-frame PushRX that failed must not leave a false lock
			// in front of the next burst.
			e.clearRXPCM()
			return
		}
		if len(e.rxPCM) >= before {
			return
		}
	}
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
}

func (e *Engine) ctrlNeed() int {
	return phy.ControlSamplesBW(e.cfg.Bandwidth)
}

func (e *Engine) decodeControlSearch(aligned []float64, peak int, wide bool) (phy.ControlFrame, int, bool) {
	need := e.ctrlNeed()
	tryOff := func(buf []float64, d int, allowChase bool) (phy.ControlFrame, int, bool) {
		off := peak + d
		if off < 0 || off+need > len(buf) {
			return phy.ControlFrame{}, 0, false
		}
		slice := buf[off : off+need]
		llr, demodOK := phy.DemodControlLLRBW(slice, e.cfg.Bandwidth)
		if demodOK {
			if cf, ok := phy.DecodeControlFromLLR(llr); ok {
				e.clearCtrlChase()
				return cf, off + need, true
			}
			if allowChase && d == 0 && e.rxLockDouble && e.rxLockPeak >= 18 {
				if cf, ok := e.chaseCtrl(llr); ok {
					e.clearCtrlChase()
					e.staleCtrl = true
					return cf, off + need, true
				}
				e.storeCtrlChase(llr)
			}
		}
		if d == 0 {
			if cf, ok := phy.DecodeControl(slice); ok {
				e.clearCtrlChase()
				return cf, off + need, true
			}
		} else if cf, ok := phy.DecodeControlFast(slice); ok {
			e.clearCtrlChase()
			return cf, off + need, true
		}
		return phy.ControlFrame{}, 0, false
	}
	if cf, used, ok := tryOff(aligned, 0, true); ok {
		return cf, used, true
	}
	if cf, used, ok := tryOff(e.rxPCM, 0, false); ok {
		return cf, used, true
	}
	// A single-chirp control lock can be copy #2 of a preamble whose first
	// copy was clipped by PTT or VOX delay. The body then starts one chirp
	// earlier than a copy-#1 lock implies.
	if !e.rxLockDouble {
		if cf, used, ok := e.decodeAsCopy2(aligned, peak); ok {
			return cf, used, true
		}
	}
	if !wide {
		return phy.ControlFrame{}, 0, false
	}
	for _, d := range []int{-8, 8, -16, 16, -32, 32, -48, 48, -64, 64, -96, 96, -128, 128, -192, 192, -256, 256, -360, 360} {
		if cf, used, ok := tryOff(aligned, d, false); ok {
			return cf, used, true
		}
		if cf, used, ok := tryOff(e.rxPCM, d, false); ok {
			return cf, used, true
		}
	}
	for d := 16; d <= 360; d += 16 {
		for _, delta := range []int{-d, d} {
			if cf, used, ok := tryOff(aligned, delta, false); ok {
				return cf, used, true
			}
		}
	}
	coarse := []int{0, -8, 8, -16, 16, -32, 32, -64, 64}
	for _, cfo := range []float64{-8, 8, -16, 16} {
		corr := syncx.ApplyCFOCorrection(aligned, cfo)
		for _, d := range coarse {
			if cf, used, ok := tryOff(corr, d, false); ok {
				return cf, used, true
			}
		}
	}
	return phy.ControlFrame{}, 0, false
}

// decodeAsCopy2 decodes a control frame whose surviving chirp at peak is
// copy #2. Missing copy-#1 audio before the buffer is filled with silence.
func (e *Engine) decodeAsCopy2(aligned []float64, peak int) (phy.ControlFrame, int, bool) {
	need := e.ctrlNeed()
	for _, d := range []int{0, -8, 8, -16, 16, -32, 32} {
		off := peak - proto.ChirpSamples + d
		end := off + need
		if end <= 0 || end > len(aligned) {
			continue
		}
		slice := make([]float64, need)
		if off < 0 {
			copy(slice[-off:], aligned[:end])
		} else {
			copy(slice, aligned[off:end])
		}
		if llr, ok := phy.DemodControlLLRBW(slice, e.cfg.Bandwidth); ok {
			if cf, ok := phy.DecodeControlFromLLR(llr); ok {
				return cf, end, true
			}
		}
		if cf, ok := phy.DecodeControlFast(slice); ok {
			return cf, end, true
		}
	}
	return phy.ControlFrame{}, 0, false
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

func controlWindowReady(aligned []float64, peak, need int) bool {
	// A negative timing delta can fit before the locked preamble's body is
	// complete. Wait until the frame at the lock itself is fully present.
	return peak >= 0 && peak+need <= len(aligned)
}

func controlTimingDeltas() []int {
	// ±30 ms (360 samples at 12 kHz) covers HF delay spread and room echo.
	out := make([]int, 0, 181)
	out = append(out, 0)
	for d := 16; d <= 360; d += 16 {
		out = append(out, -d, d)
	}
	return out
}

func (e *Engine) gearInBand(g int) bool {
	if g < 0 || g > proto.MaxGear {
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
		return g <= 2
	}
	return g >= 3
}

func (e *Engine) firstInBandGear() int {
	for g := 0; g <= proto.MaxGear; g++ {
		if e.gearInBand(g) {
			return g
		}
	}
	return 0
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
		return phy.FrameSamples(0)
	}
	return longest
}

func (e *Engine) rxCandidateGears() []int {
	order := make([]int, 0, proto.MaxGear+1)
	add := func(g int) {
		if !e.gearInBand(g) {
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
		for g := 0; g <= proto.MaxGear; g++ {
			add(g)
		}
	}
	return order
}

func (e *Engine) decodeAnyGear(aligned []float64, peak int) (phy.DecodeResult, int, bool) {
	// Prefer the expected upshift gear, then the current gear, then the
	// rest of the locked chirp band so a peer that stepped is still decoded.
	maxGear := proto.MaxGear
	if e.cfg.Bandwidth == 500 {
		maxGear = 2
	}
	if e.gear > maxGear {
		e.gear = maxGear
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

func (e *Engine) maybeGear0(cf phy.ControlFrame) {
	// Weak-signal HF: start Gear 0 when the CONNECT/CONACK SNR is below 0 dB.
	// Ignore the -30 floor that estimateSNR uses for a missing lock.
	localWeak := e.snr < -6 && e.snr > -25
	peerWeak := cf.SNR < -6 && cf.SNR > -16
	if localWeak || peerWeak {
		e.gear = 0
		e.txGear = 0
	}
}

func (e *Engine) clearCtrlChase() {
	e.ctrlChase = [4]ctrlChaseEntry{}
	e.ctrlChaseN = 0
}

func (e *Engine) storeCtrlChase(llr []float64) {
	if len(llr) < 216 {
		return
	}
	now := e.now()
	// Expire entries older than 10 s.
	for i := range e.ctrlChase {
		if e.ctrlChase[i].count > 0 && now.Sub(e.ctrlChase[i].updated) > 10*time.Second {
			e.ctrlChase[i] = ctrlChaseEntry{}
		}
	}
	slot := -1
	oldest := 0
	for i := range e.ctrlChase {
		if e.ctrlChase[i].count == 0 {
			slot = i
			break
		}
		if e.ctrlChase[i].updated.Before(e.ctrlChase[oldest].updated) {
			oldest = i
		}
	}
	if slot < 0 {
		slot = oldest
	}
	var ent ctrlChaseEntry
	copy(ent.llr[:], llr[:216])
	ent.count = 1
	ent.updated = now
	ent.expecting = e.state
	e.ctrlChase[slot] = ent
}

func (e *Engine) chaseCtrl(llr []float64) (phy.ControlFrame, bool) {
	if len(llr) < 216 {
		return phy.ControlFrame{}, false
	}
	now := e.now()
	for i := range e.ctrlChase {
		ent := e.ctrlChase[i]
		if ent.count <= 0 || ent.count > 4 {
			continue
		}
		if ent.expecting != e.state {
			continue
		}
		if now.Sub(ent.updated) > 10*time.Second {
			e.ctrlChase[i] = ctrlChaseEntry{}
			continue
		}
		sum := make([]float64, 216)
		for k := 0; k < 216; k++ {
			sum[k] = ent.llr[k] + llr[k]
		}
		cf, ok := phy.DecodeControlFromLLR(sum)
		if !ok {
			// Keep accumulating up to 4 observations.
			if ent.count < 4 {
				for k := 0; k < 216; k++ {
					e.ctrlChase[i].llr[k] += llr[k]
				}
				e.ctrlChase[i].count++
				e.ctrlChase[i].updated = now
			}
			continue
		}
		if cf.Type != proto.FrameACK && cf.Type != proto.FrameNAK && cf.Type != proto.FrameBREAK && cf.Type != proto.FrameDISC && cf.Extra != proto.ProtoVersion {
			continue
		}
		if (e.state == StateConnected || e.state == StateCalling) && cf.Session != e.session {
			continue
		}
		return cf, true
	}
	return phy.ControlFrame{}, false
}

func (e *Engine) handleControl(cf phy.ControlFrame) {
	e.clearCtrlChase()
	defer func() { e.staleCtrl = false }()
	switch cf.Type {
	case proto.FrameCONNECT:
		if !e.cfg.Listen {
			return
		}
		if e.state == StateConnected {
			// CONNECT never resets a live session. Repeat CONACK only on
			// turn 0 while listening and before any data.
			if cf.Session == e.session && e.turn == turnListener && e.turnN == 0 && !e.gotData && !e.sentData && e.seq == 0 {
				e.heardValid()
				e.queueTurnaroundReply(phy.ControlFrame{Type: proto.FrameCONACK, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear)})
			}
			return
		}
		if e.state != StateDisc {
			// CONNECT carries no callsign, so a station that is calling or
			// closing cannot tell who this is and may hold bytes for its peer.
			return
		}
		if len(e.txData) > 0 {
			// Bytes queued while idle were not meant for whoever calls in.
			e.txData = nil
			e.emit("BUFFER 0")
		}
		e.resetSessionFields()
		e.session = cf.Session
		e.state = StateConnected
		e.caller = false
		e.turnN = 0
		e.setTurn(turnListener)
		e.lastHeard = e.now()
		e.heardClock = e.now()
		e.heardSamples = e.samplesNow()
		e.idleHeardSamp = e.samplesNow()
		e.maybeGear0(cf)
		e.clearCtrlChase()
		e.queueTurnaroundReply(phy.ControlFrame{Type: proto.FrameCONACK, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear)})
		e.emit("CONNECTED " + e.cfg.MyCall)
	case proto.FrameCONACK:
		if e.state == StateCalling && cf.Session == e.session {
			e.state = StateConnected
			e.lastHeard = e.now()
			e.heardClock = e.now()
			e.heardSamples = e.samplesNow()
			e.idleHeardSamp = e.samplesNow()
			e.caller = true
			e.turnN = 0
			e.setTurn(turnHolder)
			e.overIdle = 0
			e.callWait = 0
			e.waitSince = time.Time{}
			e.issAtSamp = e.samplesNow()
			e.hostQueued = len(e.txData) > 0
			e.incomingG = -1
			e.resetRXSession()
			e.maybeGear0(cf)
			e.clearCtrlChase()
			e.emit("CONNECTED " + e.peer)
		}
	case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK:
		if e.state == StateConnected && cf.Session == e.session {
			if e.turn == turnHanding {
				return
			}
			if cf.Type == proto.FrameBREAK && e.turn == turnHolder && !e.awaitAck && !e.awaitStatus {
				return
			}
			e.handleAnswer(cf)
		}
	case proto.FramePING:
		// Type 0x14 is reserved. A received PING changes nothing.
		return
	case proto.FrameOVER:
		e.handleOVER(cf)
	case proto.FrameACKOVER:
		e.handleACKOVER(cf)
	case proto.FrameSTATUS:
		e.handleSTATUS(cf)
	case proto.FrameDISC:
		// Seq 1 marks an echo. An echo is never answered, so two stations
		// that end together cannot keep answering each other.
		echo := cf.Seq == 1
		if e.state == StateDisc {
			if !echo && cf.Session == e.endedID && e.now().Before(e.endedTill) {
				e.queueTurnaroundReply(phy.ControlFrame{Type: proto.FrameDISC, Session: cf.Session, Seq: 1, SNR: int(e.snr), Gear: byte(e.gear), BurstLen: e.discEchoSeq})
			}
			return
		}
		if cf.Session != e.session {
			return
		}
		e.heardValid()
		e.finishDeliveredFromPeer(cf.BurstLen)
		e.discEchoSeq = (e.rxSeq + 1) & 15
		e.txPCM = nil
		e.replyTX = false
		e.txBurstUsers = 0
		e.endSession()
		e.endedID = cf.Session
		e.endedTill = e.now().Add(teardownLimit)
		if !echo {
			e.queueTurnaroundReply(phy.ControlFrame{Type: proto.FrameDISC, Session: cf.Session, Seq: 1, SNR: int(e.snr), Gear: byte(e.gear), BurstLen: e.discEchoSeq})
		}
		e.emit("DISCONNECTED")
	}
}

func (e *Engine) recommendGear() int {
	// Map measured SNR onto the ladder with a small margin.
	s := e.snr
	switch {
	case s < -12:
		return 0
	case s < -7:
		return 1
	case s < -4:
		return 2
	case s < 0:
		return 3
	case s < 4:
		return 4
	case s < 8:
		return 5
	case s < 12:
		return 6
	case s < 18:
		if e.cfg.Bandwidth == 500 {
			return 2
		}
		return 7
	case s < 24:
		if e.cfg.Bandwidth == 500 {
			return 2
		}
		return 7
	default:
		if e.cfg.Bandwidth == 500 {
			return 2
		}
		return 8
	}
}

// decodeLengthReady reports whether a streaming buffer has grown enough to
// retry a decode. A receiver on gear 0 must still notice a shorter OFDM
// frame from a peer that has not stepped down yet.
func (e *Engine) decodeLengthReady(ctrlNeed int) bool {
	if len(e.rxPCM) >= ctrlNeed && e.rxTriedLen < ctrlNeed && !e.rxCtrlTried {
		return true
	}
	for g := 0; g <= proto.MaxGear; g++ {
		if !e.gearInBand(g) {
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
	need := e.ctrlNeed()
	for g := 0; g <= proto.MaxGear; g++ {
		if !e.gearInBand(g) {
			continue
		}
		if n := phy.FrameSamples(g); n < need {
			need = n
		}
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
	if e.cfg.Bandwidth == 500 && target > 2 {
		target = 2
	}
	if target > e.gear+1 {
		return e.gear + 1
	}
	if target > proto.MaxGear {
		return proto.MaxGear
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
