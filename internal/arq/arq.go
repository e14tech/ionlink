// Package arq implements the IonLink stop-and-wait ARQ engine with adaptive
// gear selection, Chase-combining HARQ, and an in-memory PCM loopback path.
package arq

import (
	"sync"
	"time"

	"github.com/e14tech/ionlink/internal/compress"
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
	pending     []byte // unacked user payload
	pendingAir  []byte // on-air bytes of the pending frame
	pendingComp bool
	txGear      int // gear used for the in-flight frame
	rv          int
	harq        fec.HARQBuffer

	snr          float64
	retries      int
	ptt          bool
	ackRun       int
	ackWait      int
	HARQCombines int
	GearLog      []int

	// half-duplex turn: true when we owe the peer a response window
	awaitAck  bool
	blankLeft int // RX samples to discard for AGC recovery
	harqFails int // consecutive failed observations of the current frame
	callWait  int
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
	return &Engine{cfg: cfg, gear: cfg.StartGear, state: StateDisc, snr: 0}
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
	e.retries = 0
	e.queueControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear)})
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
	e.queueControl(phy.ControlFrame{Type: proto.FrameDISC, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear)})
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
	e.rv = 0
	e.awaitAck = false
	e.ptt = false
	e.emit("PTT OFF")
	e.emit("DISCONNECTED")
}

// Ping sends a PING control frame.
func (e *Engine) Ping() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.queueControl(phy.ControlFrame{Type: proto.FramePING, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear)})
}

// Write queues outbound user bytes. Data is segmented to the current gear.
func (e *Engine) Write(p []byte) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.txData = append(e.txData, p...)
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
	return len(e.txData) + len(e.pending)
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

// PullTX returns PCM samples ready to transmit and clears the TX queue.
func (e *Engine) PullTX() []float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.txPCM) == 0 {
		if e.state == StateCalling {
			e.callWait++
			if e.callWait >= 2 {
				e.callWait = 0
				e.retries++
				if e.retries > e.cfg.MaxRetry {
					e.state = StateDisc
					e.emit("DISCONNECTED")
				} else {
					e.queueControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear)})
				}
			}
		}
		if e.awaitAck {
			e.ackWait++
			if e.ackWait >= 2 {
				// ACK/NAK was lost: retransmit the pending frame.
				e.awaitAck = false
				e.ackWait = 0
			}
		}
		e.maybeSendData()
	}
	if len(e.txPCM) == 0 {
		if e.ptt {
			e.ptt = false
			e.emit("PTT OFF")
		}
		return nil
	}
	out := e.txPCM
	e.txPCM = nil
	out = e.withLeadDrain(out)
	e.blankLeft = durationSamples(e.cfg.AGCBlank)
	return out
}

// PushRX feeds received PCM into the detector/decoder.
func (e *Engine) PushRX(samples []float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.blankLeft > 0 && len(samples) > 0 {
		if len(samples) <= e.blankLeft {
			e.blankLeft -= len(samples)
			return
		}
		samples = samples[e.blankLeft:]
		e.blankLeft = 0
	}
	e.rxPCM = append(e.rxPCM, samples...)
	e.consumeRX()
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
	pcm := phy.EncodeControl(c)
	e.txPCM = append(e.txPCM, pcm...)
	e.ptt = true
}

func (e *Engine) maybeSendData() {
	if e.state != StateConnected || e.awaitAck {
		return
	}
	if len(e.pending) == 0 && len(e.txData) == 0 {
		return
	}
	if len(e.pending) == 0 {
		max := proto.MaxPayload(e.gear)
		var air []byte
		var n int
		var comp bool
		if e.cfg.Compress {
			air, n, comp = compress.FramePayload(e.txData, max)
		} else {
			n = len(e.txData)
			if n > max {
				n = max
			}
			air = append([]byte(nil), e.txData[:n]...)
		}
		e.pending = append([]byte(nil), e.txData[:n]...)
		e.pendingAir = air
		e.pendingComp = comp
		e.txGear = e.gear
		e.txData = e.txData[n:]
		e.seq++
		e.retries = 0
		e.rv = 0
		e.harq.Reset()
		e.harqFails = 0
		if comp {
			e.emit("COMP 1")
		} else {
			e.emit("COMP 0")
		}
	}
	if e.txGear < 0 || e.txGear > proto.MaxGear {
		e.txGear = e.gear
	}
	// Never re-encode an in-flight payload onto a gear whose frame cannot
	// hold it. PackInfo would otherwise truncate and the missing tail would
	// be acknowledged away.
	if len(e.pendingAir) > proto.MaxPayload(e.txGear) {
		e.txGear = e.gear
	}
	h := phy.DataHeader{Type: proto.FrameDATA, Session: e.session, Seq: e.seq, Comp: e.pendingComp, RV: byte(e.rv)}
	pcm := phy.EncodeDataFrame(e.txGear, h, e.pendingAir)
	e.txPCM = append(e.txPCM, pcm...)
	e.ptt = true
	e.awaitAck = true
	e.emit("PTT ON")
	e.emit("GEAR " + itoa(e.gear))
}

func (e *Engine) consumeRX() {
	for {
		if len(e.rxPCM) < proto.ChirpSamples+64 {
			return
		}
		r := syncx.Detect(e.rxPCM, 0.18)
		if !r.Found {
			// Keep a tail so a chirp split across calls can still be found.
			if len(e.rxPCM) > proto.SampleRate {
				e.rxPCM = e.rxPCM[len(e.rxPCM)-proto.ChirpSamples*2:]
			}
			return
		}
		if len(e.rxPCM) > 2*proto.SampleRate {
			e.rxPCM = e.rxPCM[len(e.rxPCM)-proto.SampleRate:]
			continue
		}
		if r.Offset >= len(e.rxPCM) {
			return
		}
		// Keep up to 8 samples of pre-roll so multipath timing search can
		// step backward from the correlation peak.
		start := r.Offset - 8
		if start < 0 {
			start = 0
		}
		e.rxPCM = e.rxPCM[start:]
		e.snr = r.SNRDb
		e.emit("SNR " + ftoa(e.snr))

		aligned := e.rxPCM
		if absf(r.CFOHz) > 0.5 {
			aligned = syncx.ApplyCFOCorrection(aligned, r.CFOHz)
		}
		// timingDeltas are relative to the detector peak, which now sits
		// near sample 8 (or r.Offset if the peak was close to the buffer start).
		peak := r.Offset - start

		// Multipath can move the correlation peak by a few samples. Search a
		// short window around the detector output before declaring failure.
		if cf, used, ok := e.decodeControlSearch(aligned, peak); ok {
			e.handleControl(cf)
			e.rxPCM = e.rxPCM[min(len(e.rxPCM), used):]
			continue
		}

		dec, need, ready := e.decodeDataSearch(aligned, peak)
		if !ready {
			return
		}
		if !dec.OK && len(dec.LLR) > 0 {
			code := fec.CodeForN(proto.Gears[dec.Gear].LDPCN)
			if e.harq.Passes > 0 && (e.harq.Gear != dec.Gear || len(e.harq.Mother) != code.N) {
				e.harq.Reset()
			}
			rv := e.expectedRV(dec.Gear)
			mother := code.MapRVLLR(dec.LLR, proto.Rate34(dec.Gear), rv)
			comb := e.harq.CombineMother(mother)
			e.harq.Gear = dec.Gear
			e.harqFails++
			if e.harq.Passes > 1 {
				if decOK := phy.DecodeMother(dec.Gear, comb); decOK.OK {
					e.HARQCombines++
					dec = decOK
				}
			}
		}
		if dec.OK && dec.Header.Type == proto.FrameDATA {
			e.harq.Reset()
			e.harqFails = 0
			if dec.Header.Seq != e.rxSeq {
				e.rxData = append(e.rxData, dec.Payload...)
				e.rxSeq = dec.Header.Seq
			}
			// Duplicate frames are re-ACKed so a lost ACK cannot stall the link.
			e.queueControl(phy.ControlFrame{
				Type: proto.FrameACK, Session: e.session, Seq: dec.Header.Seq,
				SNR: int(e.snr), Gear: byte(e.recommendGear()),
			})
			e.rxPCM = e.rxPCM[min(len(e.rxPCM), need):]
			continue
		}

		// Failed data decode: NAK. The first failure asks for a same-gear
		// retransmission so Chase combining can recover the frame. A later
		// failure, or an SNR collapse, steps the gear down.
		if e.state == StateConnected {
			rec := e.gear
			// Keep the first retransmission on the same gear so Chase
			// combining can run, even if the measured SNR has collapsed.
			// A second failed observation steps the gear down.
			if e.harqFails >= 2 {
				rec = e.stepDown()
				e.harq.Reset()
				e.harqFails = 0
			}
			e.queueControl(phy.ControlFrame{
				Type: proto.FrameNAK, Session: e.session, Seq: e.rxSeq + 1,
				SNR: int(e.snr), Gear: byte(rec),
			})
		}
		// Drop this attempt's samples so we do not spin on the same frame.
		drop := need
		if drop > len(e.rxPCM) {
			drop = len(e.rxPCM)
		}
		e.rxPCM = e.rxPCM[drop:]
	}
}

func (e *Engine) decodeControlSearch(aligned []float64, peak int) (phy.ControlFrame, int, bool) {
	need := phy.ControlSamples()
	for _, d := range timingDeltas() {
		off := peak + d
		if off < 0 || off+need > len(aligned) {
			continue
		}
		if cf, ok := phy.DecodeControl(aligned[off : off+need]); ok {
			return cf, off + need, true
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
		return e.decodeAnyGear(aligned[peak:])
	}
	return dec, need, true
}

func timingDeltas() []int {
	return []int{0, -2, 2, -4, 4, -6, 6}
}

func (e *Engine) decodeAnyGear(aligned []float64) (phy.DecodeResult, int, bool) {
	// Prefer the current gear, then scan the ladder so a peer that has
	// already stepped down is still decoded.
	order := []int{e.gear}
	for g := proto.MaxGear; g >= 0; g-- {
		if g != e.gear {
			order = append(order, g)
		}
	}
	maxNeed := 0
	for _, g := range order {
		need := phy.FrameSamples(g)
		if need > maxNeed {
			maxNeed = need
		}
		if len(aligned) < need {
			continue
		}
		dec := phy.DecodeDataFrame(aligned[:need], g, nil)
		if dec.OK {
			e.gear = g
			return dec, need, true
		}
		// Keep the current-gear failure for HARQ, but only after every
		// candidate length is present so a short control-sized buffer
		// is not mistaken for a failed data frame.
		if g == e.gear {
			// continue scanning other gears first
			_ = dec
		}
	}
	if len(aligned) < phy.FrameSamples(e.gear) {
		return phy.DecodeResult{}, 0, false
	}
	need := phy.FrameSamples(e.gear)
	dec := phy.DecodeDataFrame(aligned[:need], e.gear, nil)
	return dec, need, true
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

func (e *Engine) handleControl(cf phy.ControlFrame) {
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
		e.rxSeq = 0
		e.queueControl(phy.ControlFrame{Type: proto.FrameCONACK, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear)})
		e.emit("CONNECTED " + e.cfg.MyCall)
	case proto.FrameCONACK:
		if e.state == StateCalling && cf.Session == e.session {
			e.state = StateConnected
			e.emit("CONNECTED " + e.peer)
		}
	case proto.FrameACK:
		if e.state == StateConnected && e.awaitAck && cf.Seq == e.seq {
			e.pending = nil
			e.pendingAir = nil
			e.pendingComp = false
			e.rv = 0
			e.awaitAck = false
			e.ackWait = 0
			e.retries = 0
			e.harq.Reset()
			e.ackRun++
			if int(cf.Gear) > e.gear {
				e.gear = e.smoothUp(int(cf.Gear))
			} else if int(cf.Gear) < e.gear && cf.Gear <= proto.MaxGear {
				e.gear = int(cf.Gear)
			} else if e.ackRun >= 2 {
				// Smooth step-up after consecutive successful frames.
				e.gear = e.smoothUp(e.gear + 1)
				e.ackRun = 0
			}
			e.GearLog = append(e.GearLog, e.gear)
			e.emit("GEAR " + itoa(e.gear))
		}
	case proto.FrameNAK:
		if e.state == StateConnected && e.awaitAck {
			e.retries++
			e.ackRun = 0
			// Honour the peer recommendation. Same gear means retransmit:
			// R=3/4 uses the next IR-HARQ redundancy version; R=1/2 Chase-repeats RV0.
			if int(cf.Gear) < e.gear && cf.Gear <= proto.MaxGear {
				next := int(cf.Gear)
				if e.cfg.Bandwidth == 500 && next > 2 {
					next = 2
				}
				// Keep the in-flight frame on its original gear when the
				// recommended gear cannot carry the pending on-air payload.
				if len(e.pendingAir) <= proto.MaxPayload(next) {
					e.gear = next
					e.txGear = next
					e.rv = 0
				}
			} else if proto.Rate34(e.txGear) {
				e.rv++
				if e.rv > proto.MaxRV {
					e.rv = proto.MaxRV
				}
			}
			e.GearLog = append(e.GearLog, e.gear)
			e.awaitAck = false // maybeSendData will retransmit pending
			e.emit("GEAR " + itoa(e.gear))
			if e.retries > e.cfg.MaxRetry {
				e.state = StateDisc
				e.emit("DISCONNECTED")
			}
		}
	case proto.FramePING:
		e.queueControl(phy.ControlFrame{Type: proto.FrameACK, Session: e.session, Seq: cf.Seq, SNR: int(e.snr), Gear: byte(e.gear)})
	case proto.FrameDISC:
		e.state = StateDisc
		e.pending = nil
		e.pendingAir = nil
		e.rv = 0
		e.awaitAck = false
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
	default:
		if e.cfg.Bandwidth == 500 {
			return 2
		}
		return 8
	}
}

func (e *Engine) stepDown() int {
	if e.gear > 0 {
		e.gear--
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
