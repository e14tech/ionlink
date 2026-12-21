// Package arq implements the IonLink stop-and-wait ARQ engine with adaptive
// gear selection, Chase-combining HARQ, and an in-memory PCM loopback path.
package arq

import (
	"math"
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
	burstCap    int
	LastBurst   int

	rxHold   map[byte][]byte
	rxHARQ   map[byte]*fec.HARQBuffer
	rxFail   map[byte]int
	rxBurstN int
	rxBurstG int
	rxIdle   int
	rxOpen   bool
	nakRun   int
	rxBase   byte

	snr          float64
	retries      int
	ptt          bool
	ackRun       int
	gearHold     int
	ackWait      int
	HARQCombines int
	GearLog      []int

	// half-duplex turn: true when we owe the peer a response window
	awaitAck     bool
	blankLeft    int // RX samples to discard for AGC recovery
	harqFails    int // consecutive failed observations of the current frame
	callWait     int
	waitSince    time.Time
	rxLock       bool
	rxLockSince  time.Time
	rxLockOff    int
	rxLockCFO    float64
	rxLockPeak   float64
	rxLockDouble bool
	rxLockEnergy float64
	rxWaitLen    int
	rxBulk       bool // true when the last PushRX carried a whole-frame buffer
	rxCtrlFail   int
	rxTriedLen   int
	rxScanLen    int
	rxPreambleOK bool
	rxPendOff    int
	rxPendLen    int
	rxCtrlRetry  bool
	rxDecodeFail int
	rxSlowWait   bool

	role          role
	busy          *dsp.BusyDetector
	replyTX       bool
	replyReady    time.Time
	lastTXOver    bool
	incomingG     int // last decoded data gear; -1 until known
	awaitOver     bool
	overSent      bool
	overIdle      int
	lastTXSamples int
	txDone        bool
	issAt         time.Time
	hostQueued    bool
	ctrlChase     [4]ctrlChaseEntry
	ctrlChaseN    int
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
	return &Engine{
		cfg: cfg, gear: cfg.StartGear, state: StateDisc, snr: 0,
		burstCap:  proto.DefaultBurst(cfg.StartGear),
		rxHold:    map[byte][]byte{},
		rxHARQ:    map[byte]*fec.HARQBuffer{},
		rxFail:    map[byte]int{},
		busy:      dsp.NewBusyDetector(),
		incomingG: -1,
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

// Connect starts a session toward dst.
func (e *Engine) Connect(src, dst string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if src != "" {
		e.cfg.MyCall = src
	}
	e.peer = dst
	if e.cfg.Session != 0 {
		e.session = e.cfg.Session
	} else {
		e.session = byte(time.Now().UnixNano() & 0xff)
		if e.session == 0 {
			e.session = 1
		}
	}
	e.state = StateCalling
	e.seq = 0
	e.rxSeq = 0
	e.retries = 0
	e.role = roleNone
	e.incomingG = -1
	e.resetRXSession()
	e.queueControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear), Extra: proto.ProtoVersion})
	e.callWait = 0
	e.waitSince = time.Time{}
	e.emit("PTT ON")
}

// Disconnect starts an orderly teardown.
func (e *Engine) Disconnect() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state == StateDisc {
		return
	}
	e.state = StateDisconnecting
	e.rxPCM = nil
	e.setRXLock(false)
	e.queueControl(phy.ControlFrame{Type: proto.FrameDISC, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear), Extra: proto.ProtoVersion})
}

// dropSilentSession ends a transfer whose peer stopped answering.
func (e *Engine) dropSilentSession() {
	e.state = StateDisc
	e.role = roleNone
	e.pending = nil
	e.pendingAir = nil
	e.pendingComp = false
	e.burst = nil
	e.txPCM = nil
	e.awaitAck = false
	e.ackWait = 0
	e.ptt = false
	e.replyTX = false
	e.awaitOver = false
	e.overSent = false
	e.waitSince = time.Time{}
	e.setRXLock(false)
	e.emit("DISCONNECTED")
}

// Abort drops the session immediately.
func (e *Engine) Abort() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.state = StateDisc
	e.txPCM = nil
	e.pending = nil
	e.pendingAir = nil
	e.pendingComp = false
	e.burst = nil
	e.rv = 0
	e.awaitAck = false
	e.rxOpen = false
	e.ptt = false
	e.role = roleNone
	e.replyTX = false
	e.awaitOver = false
	e.overSent = false
	e.setRXLock(false)
	e.waitSince = time.Time{}
	e.emit("PTT OFF")
	e.emit("DISCONNECTED")
}

// Ping sends a PING control frame.
func (e *Engine) Ping() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.queueControl(phy.ControlFrame{Type: proto.FramePING, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear), Extra: proto.ProtoVersion})
}

// Write queues outbound user bytes. Data is segmented to the current gear.
func (e *Engine) Write(p []byte) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.txData = append(e.txData, p...)
	if len(p) > 0 {
		e.hostQueued = true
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

// NoteTXDone restarts the live-audio ReplyWait clock after the local burst
// has finished playing and the capture drain has completed.
func (e *Engine) NoteTXDone() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.waitSince = e.now()
	e.txDone = true
	if e.busy != nil {
		e.busy.SetTX(false)
	}
	if e.awaitOver && e.role == roleISS {
		// Spec: swap ISS/IRS after OVER plus a 100 ms clear guard.
		e.role = roleIRS
		e.awaitOver = false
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
}

// RoleISS reports whether this station currently holds the ISS token.
func (e *Engine) RoleISS() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.role == roleISS
}

func (e *Engine) setRXLock(on bool) {
	if on {
		if !e.rxLock {
			e.rxLockSince = e.now()
		}
	} else {
		e.rxLockSince = time.Time{}
		e.rxLockDouble = false
		e.rxLockEnergy = 0
		e.rxPreambleOK = false
		e.rxCtrlRetry = false
	}
	e.rxLock = on
}

func (e *Engine) rxLockHolding() bool {
	if e.rxPendLen > 0 {
		return true
	}
	// A noise peak just above the lock floor is not an incoming frame.
	// Holding TX on it keeps the next data burst from leaving after an ACK.
	if e.rxLock && !e.rxLockDouble && e.rxLockPeak > 0 && e.rxLockPeak < 80 {
		return false
	}
	return e.rxLock && !e.rxLockSince.IsZero() && e.now().Sub(e.rxLockSince) < 6*time.Second
}

// PullTX returns PCM samples ready to transmit and clears the TX queue.
func (e *Engine) PullTX() []float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.live() && e.rxLockHolding() && len(e.txPCM) == 0 {
		// Listen-before-talk: do not retry or start a new burst while an
		// incoming locked frame is still arriving (capped at 6 s).
		return nil
	}
	if e.live() && e.state != StateDisconnecting && e.busy != nil && e.busy.Busy() && !e.replyTX && len(e.txPCM) == 0 {
		return nil
	}
	if len(e.txPCM) == 0 {
		if e.state == StateDisconnecting {
			if e.role != roleIRS && e.replyTimedOut(&e.callWait) {
				e.callWait = 0
				e.retries++
				if e.retries > e.cfg.MaxRetry {
					e.state = StateDisc
					e.role = roleNone
					e.emit("DISCONNECTED")
				} else {
					e.queueControl(phy.ControlFrame{Type: proto.FrameDISC, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear), Extra: proto.ProtoVersion})
				}
			}
		}
		if e.state == StateCalling {
			if e.replyTimedOut(&e.callWait) {
				e.callWait = 0
				e.retries++
				if e.retries > e.cfg.MaxRetry {
					e.state = StateDisc
					e.emit("DISCONNECTED")
				} else {
					e.queueControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear), Extra: proto.ProtoVersion})
				}
			}
		}
		if e.awaitAck && e.role != roleIRS {
			if e.replyTimedOut(&e.ackWait) {
				// ACK/NAK was lost: retransmit the pending frame.
				e.awaitAck = false
				e.ackWait = 0
				e.retries++
				if e.retries > e.cfg.MaxRetry {
					e.dropSilentSession()
				}
			}
		}
		if e.awaitOver && e.role == roleISS {
			if e.replyTimedOut(&e.ackWait) {
				e.awaitOver = false
				e.overSent = false
			}
		}
		e.maybeSendData()
		e.maybeSendOver()
	}
	if len(e.txPCM) == 0 {
		if e.ptt {
			e.ptt = false
			e.emit("PTT OFF")
		}
		return nil
	}
	if e.replyTX && e.cfg.LiveTiming && !e.replyReady.IsZero() && e.now().Before(e.replyReady) {
		return nil
	}
	if e.live() && e.state != StateDisconnecting && e.busy != nil && e.busy.Busy() && !e.replyTX {
		return nil
	}
	out := e.txPCM
	e.txPCM = nil
	out = e.withLeadDrain(out)
	e.blankLeft = durationSamples(e.cfg.AGCBlank)
	e.waitSince = e.now()
	e.callWait = 0
	e.ackWait = 0
	e.replyTX = false
	e.lastTXSamples = len(out)
	e.txDone = false
	if e.busy != nil {
		e.busy.SetTX(true)
	}
	if !e.live() && e.awaitOver && e.role == roleISS {
		// Loopback has no NoteTXDone; swap after the OVER burst is handed off.
		e.role = roleIRS
		e.awaitOver = false
	}
	return out
}

func (e *Engine) replyTimedOut(counter *int) bool {
	if e.live() {
		if e.rxLockHolding() {
			// Pause the retry timer while a locked inbound frame is in progress.
			return false
		}
		if e.busy != nil && e.busy.Busy() {
			return false
		}
		if e.waitSince.IsZero() {
			e.waitSince = e.now()
			return false
		}
		return e.now().Sub(e.waitSince) >= e.replyWaitDur()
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
	if e.busy != nil && len(samples) > 0 {
		e.busy.SetChirpLock(e.rxLockHolding())
		e.busy.Push(samples)
	}
	if len(samples) > 0 {
		// Loopback and WAV paths hand over a whole burst at once. Live
		// audio arrives in ~30 ms chunks and must wait for a full control
		// body, which is longer than most OFDM data frames.
		e.rxBulk = len(samples) >= proto.SampleRate/10
	}
	e.rxPCM = append(e.rxPCM, samples...)
	e.rxIdle += len(samples)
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
	pcm := phy.EncodeControlBW(c, e.cfg.Bandwidth)
	e.txPCM = append(e.txPCM, pcm...)
	e.ptt = true
	e.lastTXOver = c.Type == proto.FrameOVER
}

func (e *Engine) queueReply(c phy.ControlFrame) {
	e.queueControl(c)
	e.replyTX = true
	if e.cfg.LiveTiming {
		e.replyReady = e.now().Add(time.Duration(proto.IRSClearGuardMs) * time.Millisecond)
	} else {
		e.replyReady = time.Time{}
	}
}

func (e *Engine) maybeSendData() {
	if e.state != StateConnected || e.awaitAck {
		return
	}
	if e.role == roleIRS {
		return
	}
	if e.role == roleNone && e.state == StateConnected {
		// Session came up before roles were assigned; treat the caller path as ISS.
		e.role = roleISS
	}
	if e.outstanding() == 0 && len(e.txData) == 0 {
		return
	}
	if e.outstanding() == 0 {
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
	e.ptt = true
	e.awaitAck = true
	e.emit("PTT ON")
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

func maxRXKeep() int {
	// Hold one longest frame plus a search margin and a second of slack.
	return longestFrameSamples() + proto.SampleRate
}

func (e *Engine) consumeRX() {
	for iter := 0; iter < 64; iter++ {
		if len(e.rxPCM) < proto.ChirpSamples+64 {
			return
		}
		before := len(e.rxPCM)

		var (
			aligned []float64
			peak    int
		)
		if e.expectingControl() && !e.rxLock && len(e.rxPCM) > e.ctrlNeed()*2 {
			e.rxPCM = e.rxPCM[len(e.rxPCM)-e.ctrlNeed()*2:]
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
					if r.Found && chirpEnergy(e.rxPCM, r.Offset) > e.rxLockEnergy*4 && r.Offset > e.rxLockOff+proto.ChirpHalfSamp {
						e.setRXLock(false)
						e.rxTriedLen = 0
						e.rxWaitLen = 0
						continue
					}
				}
			} else if e.rxLockPeak > 0 && (e.rxLockPeak < 200 || absf(e.rxLockCFO) > 25) {
				// A noise peak just over the lock floor, or a lock with a
				// large CFO, can freeze timing before the real preamble
				// arrives. Recheck only after more audio, and yield only to
				// a later, clearly stronger chirp.
				if e.rxScanLen == 0 || len(e.rxPCM) >= e.rxScanLen+proto.ChirpHalfSamp {
					e.rxScanLen = len(e.rxPCM)
					r := syncx.Detect(e.rxPCM, 0.18)
					if r.Found && absInt(r.Offset-e.rxLockOff) > proto.ChirpHalfSamp && r.Peak >= 80 && r.Peak > e.rxLockPeak*1.5 {
						e.setRXLock(false)
						e.rxTriedLen = 0
						e.rxWaitLen = 0
						e.rxDecodeFail = 0
						continue
					}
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
			if !e.rxBulk && e.rxScanLen > 0 && len(e.rxPCM) < e.rxScanLen+proto.SampleRate/40 {
				return
			}
			e.rxScanLen = len(e.rxPCM)
			cands := syncx.DetectCandidates(e.rxPCM, 0.18, 4)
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
				// Prefer the earliest lock so a later, louder codeword does
				// not hide the first frame of a multi-second burst.
				if d := syncx.Detect(e.rxPCM, 0.18); d.Found && (!r.Found || d.Offset <= r.Offset+proto.ChirpHalfSamp) {
					r = d
				}
			}
			if !r.Found {
				e.rxPendLen = 0
				// Keep a tail so a chirp split across calls can still be found.
				if len(e.rxPCM) > proto.SampleRate {
					e.rxPCM = e.rxPCM[len(e.rxPCM)-proto.CtrlChirpSamples*2:]
				}
				return
			}
			// Confirm the candidate after more audio arrives. A partial chirp
			// can lock onto leftover echo; the real preamble wins once it is
			// fully present.
			if !e.rxBulk {
				// Short-buffer noise tops out near 50. A clear chirp may lock
				// immediately; a weaker peak waits one chirp half so a partial
				// or noise maximum cannot freeze CFO. TX stays held while
				// rxPendLen > 0.
				strong := r.Double || r.Peak >= 80
				if !strong {
					if e.rxPendLen == 0 || absInt(r.Offset-e.rxPendOff) > 32 {
						e.rxPendOff = r.Offset
						e.rxPendLen = len(e.rxPCM)
						return
					}
					if len(e.rxPCM) < e.rxPendLen+proto.ChirpHalfSamp {
						return
					}
				}
			}
			e.rxPendLen = 0
			if len(e.rxPCM) > maxRXKeep() {
				keep := maxRXKeep() - proto.SampleRate/2
				if keep < proto.ChirpSamples*2 {
					keep = proto.ChirpSamples * 2
				}
				if len(e.rxPCM) > keep {
					e.rxPCM = e.rxPCM[len(e.rxPCM)-keep:]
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
			e.rxPCM = e.rxPCM[start:]
			e.snr = r.SNRDb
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
			e.rxLockCFO = r.CFOHz
			e.rxLockPeak = r.Peak
			e.rxLockDouble = r.Double
			e.rxLockEnergy = chirpEnergy(e.rxPCM, peak)
			e.rxWaitLen = 0
			e.rxTriedLen = 0
			e.rxScanLen = 0
			e.rxPreambleOK = false
		}

		if e.rxLock && !e.rxBulk && !e.rxPreambleOK && len(e.rxPCM) >= e.rxLockOff+proto.CtrlChirpSamples {
			// Refresh timing/CFO once more preamble has arrived. A lock taken
			// on a partial chirp can sit on leftover audio ahead of the frame.
			if r := syncx.Detect(e.rxPCM, 0.18); r.Found {
				e.rxLockOff = r.Offset
				e.rxLockCFO = r.CFOHz
				e.rxLockPeak = r.Peak
				e.rxLockDouble = r.Double
				e.rxLockEnergy = chirpEnergy(e.rxPCM, r.Offset)
				e.rxTriedLen = 0
			}
			// A weak lock with a large CFO may still be leftover audio ahead
			// of the real preamble. Keep refreshing until the peak is clear
			// or another chirp of audio has arrived.
			if e.rxLockPeak < 200 && absf(e.rxLockCFO) > 15 && len(e.rxPCM) < e.rxLockOff+proto.CtrlChirpSamples+proto.ChirpSamples {
				e.rxTriedLen = 0
				return
			}
			// One refresh is enough once the 320 ms control preamble span is
			// present. Re-running Detect on every later 30 ms chunk stalls
			// data transfer.
			e.rxPreambleOK = true
			continue
		}

		ctrlReady := controlWindowReady(aligned, peak, e.ctrlNeed())

		// Multipath and room echo can move the correlation peak by several
		// milliseconds. Search a wide window before declaring failure.
		ctrlSized := len(aligned) <= e.ctrlNeed()+proto.SampleRate/5
		if ctrlReady {
			// Data bursts that are much longer than one control frame should
			// not pay a ±20 ms control timing search on every failed header.
			// A wide search runs once per lock. Later chunks only retry the
			// locked offset so a bad-HF CONNECT does not resweep every 30 ms.
			wide := ctrlSized && !e.rxCtrlRetry
			if cf, used, ok := e.decodeControlSearch(aligned, peak, wide); ok {
				e.handleControl(cf)
				e.setRXLock(false)
				e.rxCtrlFail = 0
				e.dropRXPrefix(used)
				continue
			}
			// Redetect before rxCtrlRetry is set, otherwise this refresh never runs.
			if !e.rxCtrlRetry && (e.rxLockDouble || e.expectingControl()) {
				e.rxCtrlRetry = true
				if r := syncx.Detect(e.rxPCM, 0.18); r.Found {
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
				e.rxPCM = e.rxPCM[drop:]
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
			e.rxPCM = e.rxPCM[drop:]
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
				e.rxPCM = e.rxPCM[drop:]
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
			e.rxPCM = e.rxPCM[drop:]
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
					}
				}
			}
		}
		if ready && !dec.OK && !e.rxBulk && len(e.rxPCM) >= e.rxLockOff+phy.FrameSamples(e.gear) {
			// A lock can sit a few samples off the OFDM start even when the
			// chirp peak looks strong. Redetect the same buffer a couple of
			// times before a slower-gear wait or a NAK. The shorter-gear
			// scan already ran, so this does not wait out a Gear 0 length.
			if e.rxDecodeFail < 2 {
				e.rxDecodeFail++
				e.setRXLock(false)
				e.rxTriedLen = 0
				continue
			}
			frameNeed := need - peak
			if frameNeed < 0 {
				frameNeed = 0
			}
			if e.slowGearStillArriving(aligned, peak, frameNeed) {
				// A slower gear is still on the air. Keep the lock and do
				// not re-decode every 20 ms until that longer frame, or a
				// quiet tail, is present.
				e.rxSlowWait = true
				e.rxWaitLen = len(e.rxPCM)
				e.rxTriedLen = len(e.rxPCM)
				return
			}
			e.rxSlowWait = false
			e.rxDecodeFail = 0
		}
		if ready && dec.OK && dec.Header.Type == proto.FrameDATA {
			if e.state != StateConnected || dec.Header.Session != e.session {
				e.setRXLock(false)
				e.rxPCM = e.rxPCM[min(len(e.rxPCM), need):]
				continue
			}
			e.acceptData(dec)
			e.rxDecodeFail = 0
			e.rxSlowWait = false
			e.setRXLock(false)
			e.rxPCM = e.rxPCM[min(len(e.rxPCM), need):]
			continue
		}
		if !ctrlReady || !ready {
			if len(aligned) > e.ctrlNeed()+phy.FrameSamples(e.gear)+proto.SampleRate/5 {
				drop := peak + proto.ChirpSamples
				if drop > len(e.rxPCM) {
					drop = len(e.rxPCM)
				}
				e.rxPCM = e.rxPCM[drop:]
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
				e.rxPCM = e.rxPCM[min(len(e.rxPCM), drop):]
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
		} else if e.state == StateConnected && !e.expectingControl() && !e.dataBurstEnded(aligned, peak, need-peak) && !e.shorterBurstEnded(aligned, peak) && e.longerGearStillArriving(aligned, peak) {
			// Shorter gears failed, but a longer frame may still be on the
			// air. Wait for that frame instead of NAKing a partial capture.
			// A finished shorter frame leaves a tail well below the frame
			// level; that is not the continuation of a slower gear.
			e.rxWaitLen = len(e.rxPCM)
			e.rxTriedLen = len(e.rxPCM)
			return
		} else {
			e.rxWaitLen = 0
		}
		if !dec.OK && len(dec.LLR) > 0 {
			seq := e.harqSeq(dec)
			code := fec.CodeForN(proto.Gears[dec.Gear].LDPCN)
			hb := e.rxHARQFor(seq, dec.Gear)
			rv := e.rxFail[seq]
			if rv > proto.MaxRV {
				rv = proto.MaxRV
			}
			if !proto.Rate34(dec.Gear) {
				rv = 0
			}
			mother := code.MapRVLLR(dec.LLR, proto.Rate34(dec.Gear), rv)
			comb := hb.CombineMother(mother)
			hb.Gear = dec.Gear
			e.rxFail[seq]++
			e.harqFails++
			if hb.Passes > 1 {
				if decOK := phy.DecodeMother(dec.Gear, comb); decOK.OK {
					e.HARQCombines++
					dec = decOK
				}
			}
		}
		if dec.OK && dec.Header.Type == proto.FrameDATA {
			if e.state != StateConnected || dec.Header.Session != e.session {
				e.setRXLock(false)
				e.rxPCM = e.rxPCM[min(len(e.rxPCM), need):]
				continue
			}
			e.acceptData(dec)
			e.rxDecodeFail = 0
			e.rxSlowWait = false
			e.setRXLock(false)
			e.rxPCM = e.rxPCM[min(len(e.rxPCM), need):]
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
		drop := need
		if e.state != StateConnected || (e.rxLockPeak > 0 && e.rxLockPeak < 10) {
			drop = peak + proto.ChirpSamples/2
		}
		if drop < proto.ChirpSamples/2 {
			drop = proto.ChirpSamples / 2
		}
		if drop > len(e.rxPCM) {
			drop = len(e.rxPCM)
		}
		e.rxPCM = e.rxPCM[drop:]
		if e.rxBulk {
			// A whole-frame PushRX that failed must not leave a false lock
			// in front of the next burst.
			e.rxPCM = nil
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
		e.rxPCM = e.rxPCM[used:]
	} else {
		e.rxPCM = nil
	}
	e.rxTriedLen = 0
	e.rxScanLen = 0
	e.rxPendLen = 0
}

func (e *Engine) ctrlNeed() int {
	return phy.ControlSamplesBW(e.cfg.Bandwidth)
}

func (e *Engine) decodeControlSearch(aligned []float64, peak int, wide bool) (phy.ControlFrame, int, bool) {
	need := e.ctrlNeed()
	tryOff := func(buf []float64, d int) (phy.ControlFrame, int, bool) {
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
			if d == 0 && e.rxLockDouble && e.rxLockPeak >= 18 {
				if cf, ok := e.chaseCtrl(llr); ok {
					e.clearCtrlChase()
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
	if cf, used, ok := tryOff(aligned, 0); ok {
		return cf, used, true
	}
	if cf, used, ok := tryOff(e.rxPCM, 0); ok {
		return cf, used, true
	}
	if !wide {
		return phy.ControlFrame{}, 0, false
	}
	for _, d := range []int{-8, 8, -16, 16, -32, 32, -48, 48, -64, 64, -96, 96, -128, 128, -192, 192, -256, 256, -360, 360} {
		if cf, used, ok := tryOff(aligned, d); ok {
			return cf, used, true
		}
		if cf, used, ok := tryOff(e.rxPCM, d); ok {
			return cf, used, true
		}
	}
	for d := 16; d <= 360; d += 16 {
		for _, delta := range []int{-d, d} {
			if cf, used, ok := tryOff(aligned, delta); ok {
				return cf, used, true
			}
		}
	}
	coarse := []int{0, -8, 8, -16, 16, -32, 32, -64, 64}
	for _, cfo := range []float64{-8, 8, -16, 16} {
		corr := syncx.ApplyCFOCorrection(aligned, cfo)
		for _, d := range coarse {
			if cf, used, ok := tryOff(corr, d); ok {
				return cf, used, true
			}
		}
	}
	return phy.ControlFrame{}, 0, false
}

func (e *Engine) decodeDataSearch(aligned []float64, peak int) (phy.DecodeResult, int, bool) {
	var dec phy.DecodeResult
	need := 0
	ready := false
	for _, d := range timingDeltas() {
		off := peak + d
		if off < 0 || off >= len(aligned) {
			continue
		}
		var got phy.DecodeResult
		var n int
		var ok bool
		if d == 0 {
			got, n, ok = e.decodeAnyGear(aligned[off:])
		} else {
			n = phy.FrameSamples(e.gear)
			if off+n > len(aligned) {
				continue
			}
			got = phy.DecodeDataFrame(aligned[off:off+n], e.gear, nil)
			ok = true
		}
		if !ok {
			if d == 0 {
				return got, n, false
			}
			continue
		}
		if d == 0 {
			dec, need, ready = got, off+n, true
		}
		if got.OK {
			return got, off + n, true
		}
	}
	if !ready {
		if peak < 0 {
			peak = 0
		}
		if peak > len(aligned) {
			return phy.DecodeResult{}, 0, false
		}
		return e.decodeAnyGear(aligned[peak:])
	}
	// Coarse steps of 2 to 24 samples can land beside the OFDM start.
	// A failed frame gets one sample-by-sample pass before the lock is abandoned.
	// Only after the current-gear frame is present: shorter-gear probes run
	// on every new length and must not pay this search.
	if !dec.OK && peak >= 0 && len(aligned) >= peak+phy.FrameSamples(e.gear) {
		n := phy.FrameSamples(e.gear)
		for d := -32; d <= 32; d++ {
			if d == 0 {
				continue
			}
			off := peak + d
			if off < 0 || off+n > len(aligned) {
				continue
			}
			got := phy.DecodeDataFrame(aligned[off:off+n], e.gear, nil)
			if got.OK {
				return got, off + n, true
			}
		}
	}
	return dec, need, true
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

func (e *Engine) decodeAnyGear(aligned []float64) (phy.DecodeResult, int, bool) {
	// Prefer the current gear, then scan the ladder so a peer that has
	// already stepped down is still decoded.
	maxGear := proto.MaxGear
	if e.cfg.Bandwidth == 500 {
		maxGear = 2
	}
	if e.gear > maxGear {
		e.gear = maxGear
	}
	order := make([]int, 0, maxGear+1)
	curNeed := phy.FrameSamples(e.gear)
	// Current gear first, once its own frame is present.
	if len(aligned) >= curNeed {
		order = append(order, e.gear)
	}
	// A peer that upshifted sends a shorter frame. Try those gears as soon
	// as that shorter length is buffered. Waiting for the current long
	// frame leaves a Gear 0 receiver idle until the transfer stalls.
	for g := e.gear + 1; g <= maxGear; g++ {
		if len(aligned) >= phy.FrameSamples(g) {
			order = append(order, g)
		}
	}
	// Longer gears only after the current-gear frame is present, and only
	// once that longer frame itself has arrived.
	if len(aligned) >= curNeed {
		for g := e.gear - 1; g >= 0; g-- {
			if len(aligned) >= phy.FrameSamples(g) {
				order = append(order, g)
			}
		}
	}
	tried := false
	var failed phy.DecodeResult
	failNeed := 0
	for _, g := range order {
		need := phy.FrameSamples(g)
		if len(aligned) < need {
			continue
		}
		tried = true
		dec := phy.DecodeDataFrame(aligned[:need], g, nil)
		if dec.OK {
			if g > maxGear {
				g = maxGear
			}
			e.gear = g
			return dec, need, true
		}
		if g == e.gear || failNeed == 0 {
			failed, failNeed = dec, need
		}
	}
	if !tried {
		return phy.DecodeResult{}, 0, false
	}
	return failed, failNeed, true
}

func (e *Engine) expectedRV(gear int) int {
	if !proto.Rate34(gear) {
		return 0
	}
	if e.harqFails <= 0 {
		return 0
	}
	rv := e.harqFails
	if rv > proto.MaxRV {
		rv = proto.MaxRV
	}
	return rv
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
		if cf.Extra != proto.ProtoVersion {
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
	if cf.SNR != 0 {
		e.snr = float64(cf.SNR)
	}
	switch cf.Type {
	case proto.FrameCONNECT:
		if !e.cfg.Listen && e.state != StateCalling {
			return
		}
		e.session = cf.Session
		e.state = StateConnected
		e.role = roleIRS
		e.rxSeq = 0
		e.incomingG = -1
		e.resetRXSession()
		e.maybeGear0(cf)
		e.clearCtrlChase()
		e.queueReply(phy.ControlFrame{Type: proto.FrameCONACK, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear)})
		e.emit("CONNECTED " + e.cfg.MyCall)
	case proto.FrameCONACK:
		if e.state == StateCalling && cf.Session == e.session {
			e.state = StateConnected
			e.role = roleISS
			e.overIdle = 0
			e.callWait = 0
			e.waitSince = time.Time{}
			e.issAt = e.now()
			e.hostQueued = len(e.txData) > 0
			e.incomingG = -1
			e.resetRXSession()
			e.maybeGear0(cf)
			e.clearCtrlChase()
			e.emit("CONNECTED " + e.peer)
		}
	case proto.FrameACK:
		if e.state == StateConnected && e.awaitAck && cf.Session == e.session {
			e.applySACK(cf)
			if e.outstanding() == 0 {
				e.awaitAck = false
				e.ackWait = 0
				e.waitSince = time.Time{}
				e.retries = 0
				e.harq.Reset()
				e.ackRun++
				e.noteBurstResult(true)
				if e.gearHold > 0 {
					e.gearHold--
				} else if int(cf.Gear) > e.gear {
					e.gear = e.smoothUp(int(cf.Gear))
				} else if int(cf.Gear) < e.gear && cf.Gear <= proto.MaxGear {
					e.gear = int(cf.Gear)
					if e.cfg.Bandwidth == 500 && e.gear > 2 {
						e.gear = 2
					}
				} else if e.ackRun >= 2 {
					e.gear = e.smoothUp(e.gear + 1)
					e.ackRun = 0
				}
				e.txGear = e.gear
				e.GearLog = append(e.GearLog, e.gear)
				e.emit("GEAR " + itoa(e.gear))
			} else {
				e.handleBurstNAK(cf)
			}
		}
	case proto.FrameNAK:
		if e.state == StateConnected && e.awaitAck && cf.Session == e.session {
			e.applySACK(cf)
			e.handleBurstNAK(cf)
		}
	case proto.FramePING:
		if e.state == StateConnected && cf.Session != e.session {
			return
		}
		e.queueReply(phy.ControlFrame{Type: proto.FrameACK, Session: e.session, Seq: cf.Seq, SNR: int(e.snr), Gear: byte(e.gear)})
	case proto.FrameOVER:
		if e.state != StateConnected || cf.Session != e.session {
			return
		}
		if e.role == roleIRS {
			e.role = roleISS
			e.awaitOver = false
			e.overSent = false
			e.overIdle = 0
			e.waitSince = time.Time{}
			e.issAt = e.now()
			e.hostQueued = len(e.txData) > 0
		}
	case proto.FrameBREAK:
		if e.state != StateConnected || cf.Session != e.session {
			return
		}
		if e.role == roleISS {
			if e.awaitAck {
				e.applySACK(cf)
				if e.outstanding() == 0 {
					e.awaitAck = false
					e.ackWait = 0
					e.retries = 0
					e.harq.Reset()
					e.noteBurstResult(true)
				} else {
					// BREAK carried an incomplete SACK. Retransmit and keep
					// the token until the burst is acknowledged.
					e.handleBurstNAK(cf)
					return
				}
			}
			// Answer BREAK with OVER. Role swaps after that OVER leaves
			// the transmitter, matching a normal token pass.
			e.queueControl(phy.ControlFrame{Type: proto.FrameOVER, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear)})
			e.overSent = true
			e.awaitOver = true
		}
	case proto.FrameDISC:
		if (e.state == StateConnected || e.state == StateDisconnecting) && cf.Session != e.session {
			return
		}
		reply := e.state == StateConnected
		e.state = StateDisc
		e.role = roleNone
		e.resetRXSession()
		e.pending = nil
		e.pendingAir = nil
		e.burst = nil
		e.rv = 0
		e.awaitAck = false
		e.rxOpen = false
		if reply {
			// Echo DISC so the station that started teardown can leave DISCONNECTING.
			e.queueReply(phy.ControlFrame{Type: proto.FrameDISC, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear)})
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
	if e.rxSlowWait {
		// Hold the failed short-gear attempt until the next longer frame
		// arrives or the tail goes quiet. Re-decoding every 20 ms stalls RX.
		if e.dataBurstEnded(e.rxPCM, e.rxLockOff, phy.FrameSamples(e.gear)) {
			e.rxSlowWait = false
			return true
		}
		have := len(e.rxPCM) - e.rxLockOff
		maxGear := proto.MaxGear
		if e.cfg.Bandwidth == 500 {
			maxGear = 2
		}
		cur := phy.FrameSamples(e.gear)
		next := 0
		for g := 0; g <= maxGear; g++ {
			n := phy.FrameSamples(g)
			if n > cur && (next == 0 || n < next) {
				next = n
			}
		}
		if next > 0 && have >= next {
			e.rxSlowWait = false
			return true
		}
		return false
	}
	// Retry as soon as the current-gear frame is present. Waiting for a
	// Gear 0 length after the control window stalled live data RX.
	cur := e.rxLockOff + phy.FrameSamples(e.gear)
	if len(e.rxPCM) >= cur && len(e.rxPCM)-e.rxTriedLen >= proto.SampleRate/50 {
		return true
	}
	if len(e.rxPCM) >= ctrlNeed && e.rxTriedLen < ctrlNeed {
		return true
	}
	maxGear := proto.MaxGear
	if e.cfg.Bandwidth == 500 {
		maxGear = 2
	}
	for g := 0; g <= maxGear; g++ {
		need := e.rxLockOff + phy.FrameSamples(g)
		if e.rxTriedLen < need && len(e.rxPCM) >= need {
			return true
		}
	}
	// A shorter frame may already have ended while the current long gear is
	// still incomplete. Keep watching the tail until 80 ms are present so a
	// finished burst can NAK without waiting for the Gear 0 length.
	if len(e.rxPCM) < cur {
		end := 0
		for g := e.gear + 1; g <= maxGear; g++ {
			n := e.rxLockOff + phy.FrameSamples(g)
			if len(e.rxPCM) >= n && n > end {
				end = n
			}
		}
		quietNeed := proto.SampleRate * 80 / 1000
		if end > 0 && e.rxTriedLen < end+quietNeed && len(e.rxPCM) >= end+quietNeed {
			return true
		}
	}
	return false
}

func (e *Engine) minDecodeSamples() int {
	need := e.ctrlNeed()
	maxGear := proto.MaxGear
	if e.cfg.Bandwidth == 500 {
		maxGear = 2
	}
	for g := 0; g <= maxGear; g++ {
		if n := phy.FrameSamples(g); n < need {
			need = n
		}
	}
	return need
}

func maxChirpEnergy(samples []float64) float64 {
	win := proto.ChirpSamples
	if len(samples) < win {
		return chirpEnergy(samples, 0)
	}
	best := 0.0
	for off := 0; off+win <= len(samples); off += win / 4 {
		if e := chirpEnergy(samples, off); e > best {
			best = e
		}
	}
	return best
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
	// for a control frame. A connected receiver that is not awaiting an
	// acknowledgement is in data-RX mode.
	return e.state != StateConnected || e.awaitAck
}

// shorterBurstEnded reports whether every shorter candidate already failed
// and the audio after that shorter frame is too weak to be the rest of a
// longer gear. Gear 0 continuing past a Gear 1 length stays near the frame
// level; room noise after a finished Gear 1 frame does not.
func (e *Engine) shorterBurstEnded(aligned []float64, peak int) bool {
	if peak < 0 || peak >= len(aligned) {
		return false
	}
	maxGear := proto.MaxGear
	if e.cfg.Bandwidth == 500 {
		maxGear = 2
	}
	// The sender climbs at most one gear per ACK. A still-shorter probe
	// failing does not mean that next frame has finished.
	next := e.gear + 1
	if next > maxGear {
		return false
	}
	end := peak + phy.FrameSamples(next)
	if end > len(aligned) {
		return false
	}
	quietNeed := proto.SampleRate * 80 / 1000
	if len(aligned) < end+quietNeed {
		return false
	}
	tail := aligned[end : end+quietNeed]
	// Gear 0 is 16-FSK. HF fading can drop a continuing Gear 0 body to the
	// same energy as room noise after a finished short frame, so energy
	// alone cannot tell those apart. A dominant FSK tone means the slower
	// frame is still on the air.
	if e.gear == 0 && phy.FrameSamples(0) > len(aligned)-peak {
		return !gear0TonePresent(tail)
	}
	frame := aligned[peak:end]
	fp := meanSquare(frame)
	tp := meanSquare(tail)
	if fp <= 0 {
		return true
	}
	return tp < fp*0.45
}

// gear0TonePresent reports whether an 80 ms slice is still 16-FSK rather
// than noise. Symbol boundaries are unknown, so the window slides.
func gear0TonePresent(tail []float64) bool {
	win := proto.Gear0SymSamp
	if len(tail) < win {
		return false
	}
	best := 0.0
	for off := 0; off+win <= len(tail); off += win / 4 {
		score := fskToneScore(tail[off : off+win])
		if score > best {
			best = score
		}
	}
	// Continuing Gear 0 scored above 0.8. A finished OFDM tail scored near 0.3.
	return best >= 0.50
}

func fskToneScore(x []float64) float64 {
	var sum, peak float64
	for tone := 0; tone < proto.Gear0FSKTones; tone++ {
		freq := proto.ChirpHzLo500 + (float64(tone)+0.5)*500.0/float64(proto.Gear0FSKTones)
		p := tonePower(x, freq)
		sum += p
		if p > peak {
			peak = p
		}
	}
	if sum <= 0 {
		return 0
	}
	return peak / sum
}

func tonePower(x []float64, freq float64) float64 {
	w := 2 * math.Pi * freq / float64(proto.SampleRate)
	coeff := 2 * math.Cos(w)
	var s1, s2 float64
	for _, v := range x {
		s0 := v + coeff*s1 - s2
		s2 = s1
		s1 = s0
	}
	return s1*s1 + s2*s2 - coeff*s1*s2
}

// dataBurstEnded reports whether a failed data frame can be closed now.
// After the data body, 80 ms near the noise floor means the burst ended.
// A following chirp means the next frame has started. If the tail energy
// stays high, the capture may still be a longer control frame, so wait
// until that window arrives or 150 ms pass with no control decode.
// longerGearStillArriving reports whether the capture is still shorter than
// some slower gear, so a failed short-gear decode may be only the front of
// a frame that has not finished arriving.
func (e *Engine) longerGearStillArriving(aligned []float64, peak int) bool {
	if peak < 0 || peak >= len(aligned) {
		return false
	}
	have := len(aligned) - peak
	maxGear := proto.MaxGear
	if e.cfg.Bandwidth == 500 {
		maxGear = 2
	}
	for g := 0; g <= maxGear; g++ {
		if phy.FrameSamples(g) > have {
			return true
		}
	}
	return false
}

// slowGearStillArriving reports whether a failed decode may still be the
// front of a longer, slower-gear frame that has not fully arrived.
func (e *Engine) slowGearStillArriving(aligned []float64, peak, need int) bool {
	if peak < 0 || peak >= len(aligned) {
		return false
	}
	have := len(aligned) - peak
	if need <= 0 {
		need = phy.FrameSamples(e.gear)
	}
	if e.dataBurstEnded(aligned, peak, need) {
		return false
	}
	// Only a gear whose frame is longer than the samples already collected
	// can still be arriving. Once that longer frame is present, or the tail
	// goes quiet, the failed decode proceeds to HARQ/NAK.
	maxGear := proto.MaxGear
	if e.cfg.Bandwidth == 500 {
		maxGear = 2
	}
	cur := phy.FrameSamples(e.gear)
	if need > cur {
		cur = need
	}
	// Wait only for the next longer frame, not all the way out to Gear 0.
	next := 0
	for g := 0; g <= maxGear; g++ {
		n := phy.FrameSamples(g)
		if n > cur && n > have && (next == 0 || n < next) {
			next = n
		}
	}
	return next > 0
}

func (e *Engine) dataBurstEnded(aligned []float64, peak, need int) bool {
	if need <= 0 {
		need = phy.FrameSamples(e.gear)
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
	// A following frame starts with another chirp. A loud tail that is
	// only the rest of a longer frame must not close this observation.
	if len(tail) >= quietNeed && len(aligned) < peak+e.ctrlNeed() {
		if r := syncx.Detect(tail, 0.55); r.Found && r.Peak >= 15 {
			return true
		}
	}
	longest := phy.FrameSamples(0)
	if e.cfg.Bandwidth == 500 && phy.FrameSamples(2) > longest {
		longest = phy.FrameSamples(2)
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

func (e *Engine) stepDown() int {
	// Two failed bursts should move decisively toward Gear 0. One-gear
	// steps leave an indoor OFDM link retrying above the cyclic prefix.
	if e.gear > 2 {
		e.gear -= 2
	} else if e.gear > 0 {
		e.gear--
	}
	if e.gear < 0 {
		e.gear = 0
	}
	if e.cfg.Bandwidth == 500 && e.gear > 2 {
		e.gear = 2
	}
	return e.gear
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
