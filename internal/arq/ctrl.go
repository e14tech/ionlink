package arq

import (
	"fmt"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

// Refusal reasons carried in a long purpose-2 frame. The caller understands
// all four. This release transmits only bandwidth (2) and version (3), and
// only from an idle station with LISTEN ON.
const (
	refuseBusy      = 0
	refuseListenOff = 1
	refuseBandwidth = 2
	refuseVersion   = 3
)

// ctrlRefuse is the engine-only type for a long purpose-2 refusal.
const ctrlRefuse byte = 0xFE

// ctrlID is the engine-only type for a standalone station ID (kind 0).
const ctrlID byte = 0xFD

const (
	bwCode500  = 0
	bwCode2300 = 1
)

// ctrlFrame is the engine's internal representation of one slow-FSK control
// frame. phy.ControlFrame (the v0.6.0 layout) is not used by the engine.
type ctrlFrame struct {
	Type      byte
	Session   byte
	Seq       byte // next_exp (ACK/NAK/BREAK/DISC) or turn (OVER/ACK_OVER/STATUS)
	SACK      byte // 7-bit SACK; bit k means next_exp+1+k is held
	APP       bool
	SNR       int
	Gear      byte
	Echo      bool
	Long      bool
	Version   int
	To        string
	From      string
	Bandwidth int
	FirstGear int
	Reason    int
	TestOnly  bool
	Reserved  bool
	StationID bool // received or queued ACK_ID or kind-0 station ID
	Final     bool // kind-0 final ID
}

type fskHeard struct {
	start  int
	length phy.FSKCtrlLength
	score  float64
	ratio  float64
	valid  bool
}

func bandwidthCode(bw int) int {
	if bw == 500 {
		return bwCode500
	}
	return bwCode2300
}

func bandwidthFromCode(code int) int {
	if code == bwCode500 {
		return 500
	}
	return 2300
}

func shortCtrlSamples() int { return phy.FSKCtrlShortSamples }
func longCtrlSamples() int  { return phy.FSKCtrlLongSamples }

func shortLockHoldSamples() int64 {
	return int64(phy.FSKCtrlShortSamples) + msSamples(proto.RXLockSlackMs)
}

func longLockHoldSamples() int64 {
	return int64(phy.FSKCtrlLongSamples) + msSamples(proto.RXLockSlackMs)
}

func (e *Engine) snrCode() int {
	s := int(e.snr)
	if !e.snrValid && !e.holdSNROn {
		s = 0
	}
	return phy.FSKCtrlSNRCodeFromDB(s)
}

func longCtrlType(t byte) bool {
	return t == proto.FrameCONNECT || t == proto.FrameCONACK || t == proto.FrameDISC || t == ctrlRefuse || t == ctrlID
}

func ackIDInnerType(t byte) bool {
	switch t {
	case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK, proto.FrameOVER, proto.FrameACKOVER, proto.FrameSTATUS, proto.FrameDISC:
		return true
	}
	return false
}

func (e *Engine) packAndModulate(c ctrlFrame) ([]float64, error) {
	c.Gear = e.txWireGear(int(c.Gear))
	if c.Type == proto.FrameCONACK {
		c.FirstGear = int(e.txWireGear(c.FirstGear))
		c.Gear = byte(c.FirstGear)
	}
	if c.Long || longCtrlType(c.Type) {
		return e.modulateLong(c)
	}
	return e.modulateShort(c)
}

func (e *Engine) modulateShort(c ctrlFrame) ([]float64, error) {
	sf := phy.FSKCtrlShortFrame{
		Type:    int(proto.TypeNibble(c.Type)),
		Session: int(c.Session),
		APP:     c.APP,
		SACK:    int(c.SACK & 0x7f),
		NextExp: int(c.Seq),
		Gear:    int(c.Gear & 15),
		Length:  0,
		Turn:    int(c.Seq),
		SNRCode: e.snrCode(),
	}
	bits, err := phy.PackFSKCtrlShort(sf)
	if err != nil {
		return nil, err
	}
	return phy.ModulateFSKCtrl(phy.FSKCtrlLengthShort, bits)
}

func (e *Engine) modulateLong(c ctrlFrame) ([]float64, error) {
	lf := phy.FSKCtrlLongFrame{
		Version: proto.ProtoVersion,
		Session: int(c.Session),
		To:      c.To,
		From:    c.From,
	}
	switch c.Type {
	case proto.FrameCONNECT:
		lf.Purpose = phy.FSKCtrlPurposeCall
		lf.Bandwidth = bandwidthCode(e.cfg.Bandwidth)
		lf.FeatureLevel = 0
		lf.TestOnly = false
	case proto.FrameCONACK:
		lf.Purpose = phy.FSKCtrlPurposeAnswer
		lf.AgreedLevel = 0
		lf.FirstGear = int(c.Gear & 15)
	case ctrlRefuse:
		lf.Purpose = phy.FSKCtrlPurposeRefusal
		lf.Reason = c.Reason
	case proto.FrameDISC:
		lf.Purpose = phy.FSKCtrlPurposeStationID
		lf.Kind = phy.FSKCtrlIDKindACKID
		lf.Inner = phy.FSKCtrlAckIDInner{
			Type:    phy.FSKCtrlShortDISC,
			Echo:    c.Echo,
			NextExp: int(c.Seq),
			Gear:    int(c.Gear & 15),
		}
	case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK:
		lf.Purpose = phy.FSKCtrlPurposeStationID
		lf.Kind = phy.FSKCtrlIDKindACKID
		lf.Inner = phy.FSKCtrlAckIDInner{
			Type:    int(proto.TypeNibble(c.Type)),
			APP:     c.APP,
			SACK:    int(c.SACK & 0x7f),
			NextExp: int(c.Seq),
			Gear:    int(c.Gear & 15),
		}
	case proto.FrameOVER, proto.FrameACKOVER, proto.FrameSTATUS:
		lf.Purpose = phy.FSKCtrlPurposeStationID
		lf.Kind = phy.FSKCtrlIDKindACKID
		lf.Inner = phy.FSKCtrlAckIDInner{
			Type:    int(proto.TypeNibble(c.Type)),
			Turn:    int(c.Seq),
			SNRCode: e.snrCode(),
			Gear:    int(c.Gear & 15),
		}
	case ctrlID:
		lf.Purpose = phy.FSKCtrlPurposeStationID
		lf.Kind = phy.FSKCtrlIDKindStandalone
		lf.Final = c.Final
	default:
		return nil, fmt.Errorf("unsupported long control type 0x%02x", c.Type)
	}
	if lf.From == "" {
		lf.From = e.cfg.MyCall
	}
	if _, err := phy.PackFSKCtrlCallsign(lf.From); err != nil {
		return nil, fmt.Errorf("from: %w", err)
	}
	needTo := lf.Purpose != phy.FSKCtrlPurposeStationID || lf.Kind == phy.FSKCtrlIDKindStandalone
	if needTo {
		if lf.To == "" {
			lf.To = e.peer
			if lf.To == "" {
				lf.To = e.finalPeer
			}
			if lf.To == "" {
				lf.To = e.endedPeer
			}
		}
		if _, err := phy.PackFSKCtrlCallsignTo(lf.To); err != nil {
			return nil, fmt.Errorf("to: %w", err)
		}
	}
	bits, err := phy.PackFSKCtrlLong(lf)
	if err != nil {
		return nil, err
	}
	return phy.ModulateFSKCtrl(phy.FSKCtrlLengthLong, bits)
}

func decodeFSKEvent(ev phy.FSKCtrlEvent) (ctrlFrame, bool) {
	if ev.Kind != phy.FSKCtrlEventFrame {
		return ctrlFrame{}, false
	}
	res := ev.Result
	if res.Reserved {
		return ctrlFrame{Reserved: true}, false
	}
	if ev.Length == phy.FSKCtrlLengthShort {
		if res.Short == nil {
			return ctrlFrame{}, false
		}
		sf := *res.Short
		if sf.Reserved {
			return ctrlFrame{Reserved: true, Session: byte(sf.Session)}, false
		}
		cf := ctrlFrame{
			Type:    proto.TypeFromNibble(byte(sf.Type)),
			Session: byte(sf.Session),
			APP:     sf.APP,
			SACK:    byte(sf.SACK & 0x7f),
			Seq:     byte(sf.NextExp),
			Gear:    byte(sf.Gear),
			SNR:     sf.SNRDB,
		}
		if sf.Type == phy.FSKCtrlShortOVER || sf.Type == phy.FSKCtrlShortACKOVER || sf.Type == phy.FSKCtrlShortSTATUS {
			cf.Seq = byte(sf.Turn)
			cf.SNR = sf.SNRDB
		}
		return cf, true
	}
	if res.Long == nil {
		return ctrlFrame{}, false
	}
	lf := *res.Long
	if lf.Reserved {
		return ctrlFrame{Reserved: true, Session: byte(lf.Session), Version: lf.Version}, false
	}
	cf := ctrlFrame{
		Long:      true,
		Session:   byte(lf.Session),
		Version:   lf.Version,
		To:        lf.To,
		From:      lf.From,
		Bandwidth: lf.Bandwidth,
		FirstGear: lf.FirstGear,
		Reason:    lf.Reason,
		TestOnly:  lf.TestOnly,
		Gear:      byte(lf.FirstGear),
	}
	switch lf.Purpose {
	case phy.FSKCtrlPurposeCall:
		cf.Type = proto.FrameCONNECT
	case phy.FSKCtrlPurposeAnswer:
		cf.Type = proto.FrameCONACK
		cf.Gear = byte(lf.FirstGear)
	case phy.FSKCtrlPurposeRefusal:
		cf.Type = ctrlRefuse
	case phy.FSKCtrlPurposeStationID:
		cf.StationID = true
		if lf.Kind != phy.FSKCtrlIDKindACKID && lf.Kind != phy.FSKCtrlIDKindStandalone {
			return ctrlFrame{Reserved: true, Session: byte(lf.Session), Version: lf.Version}, false
		}
		if lf.Kind == phy.FSKCtrlIDKindStandalone {
			cf.Type = ctrlID
			cf.Final = lf.Final
			break
		}
		if lf.Inner.Reserved {
			return ctrlFrame{Reserved: true, Session: byte(lf.Session), Version: lf.Version, StationID: true}, false
		}
		cf.Type = proto.TypeFromNibble(byte(lf.Inner.Type))
		cf.APP = lf.Inner.APP
		cf.SACK = byte(lf.Inner.SACK & 0x7f)
		cf.Seq = byte(lf.Inner.NextExp)
		cf.Gear = byte(lf.Inner.Gear)
		cf.Echo = lf.Inner.Echo
		cf.SNR = lf.Inner.SNRDB
		if lf.Inner.Type == phy.FSKCtrlShortOVER || lf.Inner.Type == phy.FSKCtrlShortACKOVER || lf.Inner.Type == phy.FSKCtrlShortSTATUS {
			cf.Seq = byte(lf.Inner.Turn)
			cf.SNR = lf.Inner.SNRDB
		}
	default:
		return ctrlFrame{Reserved: true}, false
	}
	return cf, true
}

func refusalName(reason int) string {
	switch reason {
	case refuseBusy:
		return "busy"
	case refuseListenOff:
		return "listen off"
	case refuseBandwidth:
		return "bandwidth"
	case refuseVersion:
		return "version"
	default:
		return "refused"
	}
}

func callsignsEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ra, err1 := phy.PackFSKCtrlCallsign(a)
	rb, err2 := phy.PackFSKCtrlCallsign(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return ra == rb
}

func (e *Engine) myCallPacked() (uint64, bool) {
	raw, err := phy.PackFSKCtrlCallsign(e.cfg.MyCall)
	return raw, err == nil
}

func (e *Engine) addressedToUs(to string) bool {
	if to == "" || to == "CQ" {
		return false
	}
	return callsignsEqual(to, e.cfg.MyCall)
}

// framePassesEngineChecks reports whether a decoded control frame is valid
// for this station. Only valid frames refresh the silence timer.
func (e *Engine) framePassesEngineChecks(cf ctrlFrame) bool {
	if cf.Reserved {
		return false
	}
	switch cf.Type {
	case proto.FrameCONNECT:
		return e.addressedToUs(cf.To)
	case proto.FrameCONACK, ctrlRefuse:
		if !e.addressedToUs(cf.To) {
			return false
		}
		if e.peer != "" && !callsignsEqual(cf.From, e.peer) {
			return false
		}
		if cf.Session != e.session {
			return false
		}
		// A refusal is accepted from any version.
		if cf.Type == proto.FrameCONACK && cf.Version != proto.ProtoVersion {
			return false
		}
		return e.state == StateCalling
	case proto.FrameDISC:
		return e.stationIDPasses(cf)
	case ctrlID:
		return e.stationIDPasses(cf)
	default:
		if cf.StationID {
			return e.stationIDPasses(cf)
		}
		if e.state == StateCalling || e.state == StateConnected || e.state == StateDisconnecting {
			return cf.Session == e.session
		}
		return false
	}
}

func (e *Engine) stationIDFrame(cf ctrlFrame) bool {
	return cf.StationID || cf.Type == ctrlID || cf.Type == proto.FrameDISC
}

// stationIDPasses applies the station-ID receive checks: version 9, current
// session, sender is our peer, and for kind 0 the destination is us.
func (e *Engine) stationIDPasses(cf ctrlFrame) bool {
	if cf.Version != proto.ProtoVersion {
		return false
	}
	if cf.Type == ctrlID && cf.Final {
		if e.finalPending {
			if cf.Session != e.finalSess {
				return false
			}
			if e.finalPeer != "" && !callsignsEqual(cf.From, e.finalPeer) {
				return false
			}
			return e.addressedToUs(cf.To)
		}
		if e.state != StateConnected && e.state != StateDisconnecting {
			return false
		}
	}
	if cf.Type == proto.FrameDISC && e.state == StateDisc && e.discHoldActive() {
		if cf.Echo || cf.Session != e.endedID {
			return false
		}
		if e.endedPeer != "" && cf.From != "" && !callsignsEqual(cf.From, e.endedPeer) {
			return false
		}
		return true
	}
	if e.state != StateConnected && e.state != StateDisconnecting && e.state != StateCalling {
		return false
	}
	if cf.Session != e.session {
		return false
	}
	if e.peer == "" || !callsignsEqual(cf.From, e.peer) {
		return false
	}
	if cf.Type == ctrlID && !e.addressedToUs(cf.To) {
		return false
	}
	return true
}

func (e *Engine) noteFSKHeard(start int, length phy.FSKCtrlLength, score float64, valid bool) {
	ratio := 0.0
	if th := fskIdleThreshold(length); th > 0 {
		ratio = score / th
	}
	e.fskHeard = append(e.fskHeard, fskHeard{start: start, length: length, score: score, ratio: ratio, valid: valid})
	if len(e.fskHeard) > 16 {
		e.fskHeard = e.fskHeard[len(e.fskHeard)-16:]
	}
}

func fskIdleThreshold(length phy.FSKCtrlLength) float64 {
	if length == phy.FSKCtrlLengthLong {
		return 0.1138
	}
	return 0.1202
}

func (e *Engine) earlierValidFSK(start int, length phy.FSKCtrlLength) (fskHeard, bool) {
	for i := len(e.fskHeard) - 1; i >= 0; i-- {
		h := e.fskHeard[i]
		d := h.start - start
		if d < 0 {
			d = -d
		}
		if d <= 192 && h.length != length {
			return h, true
		}
	}
	return fskHeard{}, false
}

func (e *Engine) handleFSKEvents() {
	if len(e.fskEvents) == 0 {
		return
	}
	evs := e.fskEvents
	e.fskEvents = nil
	for _, ev := range evs {
		switch ev.Kind {
		case phy.FSKCtrlEventArriving:
			// Record the FSK lock even during a data chirp lock. holdFSKLock
			// leaves that data lock in place.
			e.holdFSKLock(ev)
		case phy.FSKCtrlEventCancelled:
			e.releaseFSKLock(ev.Start)
		case phy.FSKCtrlEventFrame:
			e.handleFSKFrame(ev)
		}
	}
}

func (e *Engine) holdFSKLock(ev phy.FSKCtrlEvent) {
	e.fskLock = true
	e.fskLockStart = ev.Start
	e.fskLockLen = ev.Length
	startRX := e.fskToRX(int64(ev.Start))
	// Arriving length is tentative. A short frame can look long at the start
	// group, and ExpectedEnd may then cover the data that follows. Guard only
	// the short duration until a long frame is confirmed or decoded.
	endRX := startRX + int64(phy.FSKCtrlShortSamples)
	until := e.fskToRX(int64(ev.ExpectedEnd)) + msSamples(proto.RXLockSlackMs)
	if ev.Length == phy.FSKCtrlLengthLong {
		until = startRX + int64(phy.FSKCtrlLongSamples) + msSamples(proto.RXLockSlackMs)
	}
	e.fskLockStart = ev.Start
	e.fskLockUntil = until
	e.fskFrameEnd = endRX
	e.fskCandLong = ev.Length == phy.FSKCtrlLengthLong
	// A data chirp already locked must keep its decode state. Gear 0 payload
	// is 16-FSK and can raise a false control arriving notice.
	if !e.rxLockChirp {
		e.setRXLock(true)
		e.rxLockChirp = false
		e.rxLockDouble = false
	}
}

// releaseFSKLockInFrame releases a lock whose start lies inside the decoded
// frame, including a later arriving notice that overwrote fskLockStart.
func (e *Engine) releaseFSKLockInFrame(start, samples int) {
	if !e.fskLock {
		return
	}
	lockAt := e.fskLockStart
	frameEnd := start + samples
	if lockAt+192 >= start && lockAt-192 <= frameEnd {
		e.releaseFSKLock(0)
		return
	}
	e.releaseFSKLock(start)
}

// clearFSKInsideData drops a false control lock or guard that started inside
// a data frame that has now decoded.
func (e *Engine) clearFSKInsideData(frameStart, frameEnd int64) {
	if e.fskLock {
		lockRX := e.fskToRX(int64(e.fskLockStart))
		if lockRX+192 >= frameStart && lockRX-192 <= frameEnd {
			e.releaseFSKLock(0)
		}
	}
	if e.lastFSKEnd > frameStart && e.lastFSKEnd <= frameEnd+192 {
		e.lastFSKEnd = 0
	}
	if e.fskFrameEnd > frameStart && e.fskFrameEnd <= frameEnd+192 {
		e.fskFrameEnd = 0
	}
}

func (e *Engine) releaseFSKLock(start int) {
	if !e.fskLock {
		return
	}
	d := e.fskLockStart - start
	if d < 0 {
		d = -d
	}
	if d > 192 && start != 0 {
		return
	}
	e.fskLock = false
	e.fskLockUntil = 0
	e.fskFrameEnd = 0
	e.fskCandLong = false
	if !e.rxLockChirp {
		e.setRXLock(false)
	}
}

func (e *Engine) fskToRX(fskCount int64) int64 {
	return fskCount + e.fskOffset
}

func (e *Engine) rxToFSK(rxCount int64) int64 {
	return rxCount - e.fskOffset
}

func (e *Engine) handleFSKFrame(ev phy.FSKCtrlEvent) {
	cf, ok := decodeFSKEvent(ev)
	if ev.Duplicate {
		if prev, found := e.earlierValidFSK(ev.Start, ev.Length); found && prev.valid {
			// An earlier valid frame at this start was already handled.
			// Ignore the later duplicate whatever its score. An invalid
			// earlier frame does not suppress a valid later one.
			e.releaseFSKLockInFrame(ev.Start, ev.Length.Samples())
			return
		}
	}
	endRX := e.fskToRX(int64(ev.Start + ev.Length.Samples()))
	e.releaseFSKLockInFrame(ev.Start, ev.Length.Samples())
	e.fskFrameEnd = 0
	if !e.rxLockChirp {
		if endRX > e.lastFSKEnd {
			e.lastFSKEnd = endRX
		}
		e.dropThroughFSK(endRX)
	}
	if !ok {
		e.noteFSKHeard(ev.Start, ev.Length, ev.Score, false)
		return
	}
	passes := e.framePassesEngineChecks(cf)
	if !passes && cf.Type != proto.FrameCONNECT && cf.Type != ctrlRefuse {
		e.noteFSKHeard(ev.Start, ev.Length, ev.Score, false)
		return
	}
	// CONNECT and refusal still run the handler so the check order stays,
	// but an ignored CONNECT or a wrong-session refusal is not accepted.
	accepted := e.handleControl(cf)
	// handleControl may reset the session and wipe FSK history. Record this
	// frame afterwards so a same-start duplicate cannot get through, and so a
	// frame the handler rejected cannot suppress a valid later one.
	e.noteFSKHeard(ev.Start, ev.Length, ev.Score, accepted)
	if accepted && cf.Type == proto.FrameCONNECT && endRX > e.lastFSKEnd {
		e.lastFSKEnd = endRX
	}
	if !accepted {
		return
	}
	if ev.SNRValid {
		e.ctrlSNR = ev.SNRDB
		e.ctrlSNRValid = true
	} else {
		e.ctrlSNRValid = false
	}
	e.disarmTimedReply()
}

func (e *Engine) feedFSK(samples []float64) {
	if e.fskRx == nil {
		e.fskRx = phy.NewFSKCtrlReceiver()
		e.fskOffset = e.rxSamples - int64(len(samples))
	}
	if len(samples) == 0 {
		return
	}
	ev := e.fskRx.Feed(samples)
	if len(ev) > 0 {
		e.fskEvents = append(e.fskEvents, ev...)
	}
	// Whole-frame buffers end on the last sample of the frame, inside the
	// idle-search lookahead. Live 30 ms chunks get that lookahead from the
	// audio that follows.
	if e.rxBulk {
		if more := e.fskRx.DecideBuffered(); len(more) > 0 {
			e.fskEvents = append(e.fskEvents, more...)
		}
	}
	e.fskFed += int64(len(samples))
}

func (e *Engine) armTimedReply() {
	if e.fskRx == nil {
		e.fskRx = phy.NewFSKCtrlReceiver()
		e.fskOffset = e.rxSamples
	}
	// Expected start is the end of our transmission plus ReplyDelayMs, in
	// receiver sample counts. Late arming still works: the receiver keeps
	// a 12 s ring.
	exp := int(e.rxToFSK(e.rxSamples + msSamples(proto.ReplyDelayMs)))
	if exp < 0 {
		exp = 0
	}
	e.fskRx.ArmTimedReply(exp)
	e.timedArmed = true
}

func (e *Engine) disarmTimedReply() {
	if e.fskRx != nil && e.timedArmed {
		e.fskRx.DisarmTimedReply()
	}
	e.timedArmed = false
}

func (e *Engine) fskLockHolding() bool {
	if !e.fskLock {
		return false
	}
	if e.fskLockUntil > 0 && e.rxSamples >= e.fskLockUntil {
		e.releaseFSKLock(0)
		return false
	}
	return true
}

func (e *Engine) fskFrameBusy() bool {
	e.extendFSKGuard()
	if e.fskLock && e.fskFrameEnd > 0 && e.rxSamples < e.fskFrameEnd {
		return true
	}
	return false
}

func (e *Engine) extendFSKGuard() {
	if !e.fskLock || !e.fskCandLong || e.fskFrameEnd == 0 {
		return
	}
	// Short duration has passed and no short frame closed the candidate, so
	// this is a long frame. Keep guarding through the long length.
	if e.rxSamples >= e.fskFrameEnd {
		startRX := e.fskToRX(int64(e.fskLockStart))
		e.fskFrameEnd = startRX + int64(phy.FSKCtrlLongSamples)
	}
}

// dropThroughFSK removes control-frame audio from the chirp search buffer.
// The FSK receiver keeps its own ring. A 120 ms pre-roll is left so a data
// chirp that follows immediately can still be measured.
func (e *Engine) dropThroughFSK(endRX int64) {
	keepFrom := endRX - int64(chirpPreRollSamples)
	drop := keepFrom - e.rxBufStart()
	if drop > 0 {
		e.discardRX(int(drop))
		e.rxScanLen = 0
		e.rxPendLen = 0
	}
	if e.rxLockChirp && e.rxLockAbs+48 < endRX {
		e.setRXLock(false)
	}
}

func (e *Engine) clearFSKSession() {
	e.fskLock = false
	e.fskLockUntil = 0
	e.fskFrameEnd = 0
	e.fskCandLong = false
	e.lastFSKEnd = 0
	e.fskHeard = nil
	e.disarmTimedReply()
}

func (e *Engine) chirpInFSKGuard(offset int) bool {
	e.extendFSKGuard()
	at := e.rxBufStart() + int64(offset)
	guard := e.lastFSKEnd
	if e.fskLock && e.fskFrameEnd > guard {
		guard = e.fskFrameEnd
	}
	if guard == 0 {
		return false
	}
	return at+48 < guard
}
