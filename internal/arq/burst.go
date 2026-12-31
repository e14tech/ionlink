package arq

import (
	"github.com/e14tech/ionlink/internal/compress"
	"github.com/e14tech/ionlink/internal/fec"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

// txCodeword is one outstanding ARQ payload inside a burst.
type txCodeword struct {
	seq  byte
	user []byte
	air  []byte
	comp bool
	rv   int
	ack  bool
	sent bool
}

func (e *Engine) burstLimit() int {
	n := proto.DefaultBurst(e.gear)
	if e.cfg.MaxBurst > 0 && e.cfg.MaxBurst < n {
		n = e.cfg.MaxBurst
	}
	if e.cfg.Bandwidth == 500 && n > 2 {
		n = 2
	}
	if n < 1 {
		n = 1
	}
	if n > proto.MaxBurst {
		n = proto.MaxBurst
	}
	return n
}

func (e *Engine) outstanding() int {
	n := 0
	for _, cw := range e.burst {
		if !cw.ack {
			n++
		}
	}
	return n
}

func (e *Engine) burstOpen() bool {
	return len(e.burst) > 0
}

func (e *Engine) syncPending() {
	e.pending = nil
	e.pendingAir = nil
	e.pendingComp = false
	for _, cw := range e.burst {
		if !cw.ack {
			e.pending = cw.user
			e.pendingAir = cw.air
			e.pendingComp = cw.comp
			e.rv = cw.rv
			return
		}
	}
}

func (e *Engine) windowSpan() int {
	if len(e.burst) == 0 {
		return 0
	}
	return seqDelta(e.burst[len(e.burst)-1].seq, e.burst[0].seq) + 1
}

func (e *Engine) windowRoom() int {
	span := e.windowSpan()
	if span >= proto.MaxBurst {
		return 0
	}
	room := proto.MaxBurst - span
	if len(e.burst) == 0 {
		return proto.MaxBurst
	}
	return room
}

func (e *Engine) canRefill() bool {
	return e.refillOK && !e.breakWanted && !e.noRefillDrop && !e.discWanted
}

// appendCodewords cuts up to maxNew new codewords from e.txData. Existing
// window entries stay unchanged. The window span never exceeds proto.MaxBurst.
func (e *Engine) appendCodewords(maxNew int) {
	added := 0
	for added < maxNew && len(e.txData) > 0 {
		if len(e.burst) >= proto.MaxBurst || e.windowRoom() <= 0 {
			break
		}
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
		if n <= 0 {
			break
		}
		e.seq++
		cw := txCodeword{
			seq:  e.seq,
			user: append([]byte(nil), e.txData[:n]...),
			air:  air,
			comp: comp,
		}
		e.burst = append(e.burst, cw)
		e.txData = e.txData[n:]
		added++
		if comp {
			e.emit("COMP 1")
		} else {
			e.emit("COMP 0")
		}
	}
}

func (e *Engine) fillBurst() {
	e.appendCodewords(e.burstLimit())
	e.txGear = e.gear
	e.retries = 0
	e.syncPending()
}

func (e *Engine) refillBurst() {
	if !e.canRefill() || !e.burstOpen() {
		return
	}
	limit := e.burstLimit()
	unacked := e.outstanding()
	if unacked >= limit {
		return
	}
	n := limit - unacked
	if room := e.windowRoom(); room < n {
		n = room
	}
	if n <= 0 {
		return
	}
	e.appendCodewords(n)
	e.syncPending()
}

func (e *Engine) encodeBurst() []float64 {
	if e.gear != e.txGear && e.outstanding() > 0 {
		e.keepBurst(e.gear)
	}
	var pcm []float64
	limit := e.burstLimitFor(e.txGear)
	n := 0
	for _, cw := range e.burst {
		if !cw.ack {
			n++
		}
	}
	if n > limit {
		n = limit
	}
	if n == 0 {
		return nil
	}
	idx := 0
	first := true
	for i, cw := range e.burst {
		if cw.ack {
			continue
		}
		if idx >= n {
			break
		}
		if cw.sent {
			first = false
		}
		e.burst[i].sent = true
		gear := e.txGear
		if !proto.GearActive(gear) {
			gear = e.gear
		}
		if len(cw.air) > proto.MaxPayload(gear) {
			// Every frame of a burst uses the same gear. A payload that
			// does not fit is a sender bug, not a reason to change gear.
			e.emit("ERR burst payload does not fit gear " + itoa(gear))
			return nil
		}
		h := phy.DataHeader{
			Type: proto.FrameDATA, Session: e.session, Seq: cw.seq,
			Comp: cw.comp, RV: 0, FramesLeft: byte(n - 1 - idx), BurstIdx: byte(idx),
		}
		frame := phy.EncodeDataFrame(gear, h, cw.air)
		if len(frame) == 0 {
			e.emit("ERR burst encode failed gear " + proto.GearLabel(gear))
			return nil
		}
		pcm = append(pcm, frame...)
		idx++
	}
	e.LastBurst = n
	e.lastTXFirst = first
	sum := e.confirmedBytes
	for _, cw := range e.burst {
		if !cw.sent {
			break
		}
		sum += len(cw.user)
	}
	e.txBurstUsers = sum
	if e.txBurstUsers < e.furthestSent {
		e.txBurstUsers = e.furthestSent
	}
	return pcm
}

func (e *Engine) applySACK(cf ctrlFrame) bool {
	if len(e.burst) == 0 {
		want := e.seq + 1
		return cf.Seq == want
	}
	// next_exp is 8-bit unsigned mod 256. SACK bit k means next_exp+1+k is held.
	first := e.burst[0].seq
	ahead := seqDelta(cf.Seq, first)
	if ahead > int(e.seq-first)+1 {
		return false
	}
	base := cf.Seq
	kept := e.burst[:0]
	changed := false
	for _, cw := range e.burst {
		if seqDelta(cw.seq, first) < ahead {
			e.confirmedBytes += len(cw.user)
			changed = true
			continue
		}
		d := seqDelta(cw.seq, base)
		got := d >= 1 && d <= 7 && cf.SACK&(1<<uint(d-1)) != 0
		changed = changed || (got && !cw.ack)
		cw.ack = got
		kept = append(kept, cw)
	}
	e.burst = kept
	if changed {
		e.retries = 0
	}
	e.syncPending()
	return true
}

func seqDelta(seq, base byte) int {
	d := int(seq - base)
	if d < 0 {
		d += 256
	}
	return d
}

func (e *Engine) deliverInOrder() {
	for {
		next := e.rxSeq + 1
		payload, ok := e.rxHold[next]
		if !ok {
			return
		}
		e.rxData = append(e.rxData, payload...)
		delete(e.rxHold, next)
		e.clearHARQSeq(next)
		e.rxSeq = next
	}
}

func alreadyDelivered(rxSeq, seq byte) bool {
	if seq == rxSeq {
		return true
	}
	back := int(rxSeq - seq)
	if back < 0 {
		back += 256
	}
	return back > 0 && back < 128
}

func (e *Engine) sackBitmap(nextExp byte) byte {
	var sack byte
	for k := 0; k < 7; k++ {
		if _, ok := e.rxHold[nextExp+1+byte(k)]; ok {
			sack |= 1 << uint(k)
		}
	}
	return sack
}

func (e *Engine) closeRXBurst() {
	if !e.rxOpen || e.state != StateConnected {
		e.rxOpen = false
		return
	}
	base := e.rxSeq + 1
	sack := e.sackBitmap(base)
	all := e.rxLastLeft == 0 && e.rxBurstDecoded && sack == 0
	e.rxGood = 0
	typ := proto.FrameACK
	rec := e.recommendGear()
	if !all {
		typ = proto.FrameNAK
		e.rxExpectGear = -1
		// NAK names only the SNR choice. The sender does the stepping.
	} else {
		if rec > e.gear {
			next := proto.NextGear(e.gear, e.cfg.Bandwidth)
			if rec < next {
				next = rec
			}
			next = proto.ClampGear(next, e.cfg.Bandwidth)
			e.rxExpectGear = next
		} else {
			e.rxExpectGear = -1
		}
	}
	n := len(e.rxBurstList)
	if n < 1 {
		n = 1
	}
	replyType := byte(typ)
	if e.turn == turnListener && len(e.txData) > 0 {
		replyType = proto.FrameBREAK
	}
	if e.discWanted && e.turn == turnListener {
		e.sendDISC()
		e.clearBurstRX()
		e.clearAfterReply()
		return
	}
	e.queueReply(ctrlFrame{
		Type: replyType, Session: e.session, Seq: base, SACK: sack,
		SNR: int(e.snr), Gear: e.txWireGear(rec),
	})
	e.keepNAKSoftBits()
	e.clearBurstRX()
	e.clearAfterReply()
}

func (e *Engine) canReceiveData() bool {
	if e.state != StateConnected {
		return false
	}
	if e.turn == turnHolder || e.turn == turnHanding {
		return false
	}
	if e.turn == turnListener {
		return true
	}
	return e.role == roleIRS
}

func (e *Engine) canConfirmHandoff() bool {
	return e.state == StateConnected && e.turn == turnHanding
}

func (e *Engine) inRXWindow(seq byte) bool {
	return seqDelta(seq, e.rxSeq+1) < proto.MaxBurst
}

func (e *Engine) acceptData(dec phy.DecodeResult) {
	seq := dec.Header.Seq
	if e.canConfirmHandoff() {
		if !e.confirmHandoffFromData(seq) {
			return
		}
	} else if !e.canReceiveData() {
		return
	}
	e.rxIdle = 0
	left := int(dec.Header.FramesLeft)
	g := int(dec.Header.Gear)
	if proto.IsGearL(dec.Gear) {
		g = 0
		left = 0
	} else if !proto.GearActive(g) {
		g = dec.Gear
	}
	at := e.rxDecodeAbs
	if at == 0 {
		at = e.lockChirpAbs()
	}
	e.maybeStartNewBurst(at, g, true)
	e.rxDecodeAbs = at
	e.startBurstRX()
	e.rxOpen = true
	e.gotData = true
	e.decodedPeer = true
	e.heardValid()
	if alreadyDelivered(e.rxSeq, seq) {
		e.dropGuessedHARQ()
	}
	fresh := !alreadyDelivered(e.rxSeq, seq)
	if _, held := e.rxHold[seq]; held {
		fresh = false
	}
	if fresh {
		e.noteHostRX()
	}
	e.rxBurstKnown = true
	e.rxBurstDecoded = true
	if proto.GearActive(g) {
		e.incomingG = g
		e.rxBurstGear = g
		e.lastDecodedG = g
		e.clearOtherGearHARQ(g)
		e.dropOtherGearSoft(g)
		if proto.IsGearL(g) {
			e.clearHARQSeq(seq)
		}
	}
	e.chooseBurstList(seq, left)
	latest := e.rxLastDecodeAbs == 0 || at >= e.rxLastDecodeAbs
	if latest {
		e.rxLastLeft = left
		e.rxLastDecodeAbs = at
		e.rxLastDecodeSeq = seq
		e.noteBurstTiming(left, g)
	}
	e.noteBurstSpan(at, g)
	e.rxGood++
	e.clearHARQSeq(seq)
	e.rxExpectGear = -1
	if !alreadyDelivered(e.rxSeq, seq) && e.inRXWindow(seq) {
		if _, held := e.rxHold[seq]; !held {
			e.rxHold[seq] = append([]byte(nil), dec.Payload...)
		}
	}
	e.deliverInOrder()
	if e.rxRecovering {
		return
	}
	recs := e.placePendingSoft()
	e.deliverRecovered(recs)
}

func (e *Engine) noteBurstTiming(left, gear int) {
	frame := phy.FrameSamples(gear)
	end := e.decodeFrameEnd
	if end == 0 {
		end = e.samplesNow()
	}
	end += int64(left * frame)
	e.rxBurstEnd = end
	e.rxReplyAt = end + msSamples(proto.ReplyDelayMs)
}

func (e *Engine) noteRXBurst(dec phy.DecodeResult) {
	if !e.canReceiveData() {
		return
	}
	at := e.lockChirpAbs()
	g := dec.Gear
	e.maybeStartNewBurst(at, g, false)
	e.startBurstRX()
	e.rxIdle = 0
	e.rxOpen = true
	if !dec.OK {
		e.stashFailedFrame(dec, at)
	}
}

func (e *Engine) maybeCloseRXBurst(pushed int) {
	if !e.rxOpen || e.state != StateConnected {
		return
	}
	_ = pushed
	if !e.rxBurstKnown {
		if len(e.rxPendSoft) > 0 {
			if e.rxLock || !e.burstPossibleEndPassed() {
				return
			}
			e.finishSilentBurst()
			return
		}
		if e.rxGood == 0 && !e.rxLock {
			e.clearBurstRX()
		}
		return
	}
	if e.rxReplyAt == 0 {
		return
	}
	// Live audio can deliver a 100 ms stall as one read. Do not treat that
	// as a complete recording and reply before the burst ends.
	if !e.live() && e.rxBulk && !e.rxLock {
		e.closeRXBurst()
		return
	}
	now := e.samplesNow()
	if now < e.rxReplyAt {
		return
	}
	// Reply is due. A lock on this burst's own last frame may finish, up to
	// 100 ms past the due time. Any other lock is dropped when the reply goes.
	if e.rxLock && e.lockIsBurstLast() && now < e.rxReplyAt+msSamples(100) {
		return
	}
	if e.rxLock && !e.lockIsBurstLast() {
		e.setRXLock(false)
	}
	e.closeRXBurst()
}

// keepBurst changes gear without re-cutting frames that have been on the air.
func (e *Engine) keepBurst(next int) {
	for _, cw := range e.burst {
		for !cw.ack && len(cw.air) > proto.MaxPayload(next) {
			n := proto.NextGear(next, e.cfg.Bandwidth)
			if n == next {
				break
			}
			next = n
		}
	}
	e.gear = next
	e.txGear = next
	for i := range e.burst {
		e.burst[i].rv = 0
	}
}

func (e *Engine) burstHasHeld() bool {
	for _, cw := range e.burst {
		if cw.ack {
			return true
		}
	}
	return false
}

func (e *Engine) resegmentBurst(next int) {
	if e.burstHasHeld() {
		return
	}
	var user []byte
	var first byte
	have := false
	for _, cw := range e.burst {
		if !have {
			first = cw.seq
			have = true
		}
		user = append(user, cw.user...)
	}
	e.gear = next
	e.txGear = next
	if !have {
		return
	}
	e.burst = nil
	e.seq = first - 1
	e.txData = append(user, e.txData...)
	e.fillBurst()
	e.refillOK = false
	e.noRefillDrop = true
}

func (e *Engine) clearHARQSeq(seq byte) {
	if hb := e.rxHARQ[seq]; hb != nil {
		hb.Reset()
		delete(e.rxHARQ, seq)
	}
	delete(e.rxGuessed, seq)
	delete(e.rxHARQLeft, seq)
}

func (e *Engine) resetRXSession() {
	e.rxHARQ = map[byte]*fec.HARQBuffer{}
	e.rxGuessed = map[byte]bool{}
	e.rxHARQLeft = map[byte]int{}
	e.rxHold = map[byte][]byte{}
	e.rxPrevList = nil
	e.rxSeen = nil
	e.rxListAmbiguous = false
	e.rxBurstKnown = false
	e.rxGood = 0
	e.gotData = false
	e.rxOpen = false
	e.clearBurstRX()
	e.rxExpectGear = -1
	e.rxRedetected = false
}

func (e *Engine) rxHARQFor(seq byte, gear int) *fec.HARQBuffer {
	h := e.rxHARQ[seq]
	if h == nil {
		h = &fec.HARQBuffer{}
		e.rxHARQ[seq] = h
	}
	if proto.IsGearL(gear) || !proto.GearActive(gear) {
		return h
	}
	code := fec.CodeForN(proto.Gears[gear].LDPCN)
	if h.Passes > 0 && (h.Gear != gear || len(h.Mother) != code.N) {
		h.Reset()
	}
	h.Gear = gear
	return h
}

const (
	slotTolSamples  = 120
	newBurstGapSamp = 24000
	lateReplySlack  = 9480
)

type softPend struct {
	at   int64
	gear int
	llr  []float64
	peak float64
}

type recoveredFrame struct {
	at  int64
	dec phy.DecodeResult
}

func (e *Engine) markFrameEnd(need int) {
	remain := len(e.rxPCM) - need
	if remain < 0 {
		remain = 0
	}
	e.decodeFrameEnd = e.samplesNow() - int64(remain)
	e.rxDecodeAbs = e.lockChirpAbs()
}

func (e *Engine) lockChirpAbs() int64 {
	if e.rxLockAbs != 0 {
		return e.rxLockAbs
	}
	return e.rxBufStart() + int64(e.rxLockOff)
}

func (e *Engine) noteHostRX() {
	e.idleHeardSamp = e.samplesNow()
}

func (e *Engine) startBurstRX() {
	if e.rxBurstActive {
		return
	}
	e.rxBurstActive = true
	e.rxFirstExpect = e.rxSeq + 1
	e.rxBurstHeld = map[byte]bool{}
	for seq := range e.rxHold {
		e.rxBurstHeld[seq] = true
	}
	e.rxBurstList = e.missingList()
	e.rxSeen = nil
	e.rxListAmbiguous = false
	e.rxWholeList = false
	e.rxFirstLock = e.lockChirpAbs()
	e.rxFirstLockOK = true
	e.rxBurstEarliest = e.rxFirstLock
	e.rxBurstDecoded = false
	e.rxLastLeft = -1
	e.rxBurstGear = -1
	e.rxLastDecodeAbs = 0
	e.rxGuessGear = -1
}

func (e *Engine) missingList() []byte {
	var list []byte
	seq := e.rxFirstExpect
	for i := 0; i < proto.MaxBurst; i++ {
		if !e.rxBurstHeld[seq] && !alreadyDelivered(e.rxSeq, seq) {
			list = append(list, seq)
		}
		seq++
	}
	return list
}

func (e *Engine) burstLimitFor(gear int) int {
	n := proto.DefaultBurst(gear)
	if e.cfg.MaxBurst > 0 && e.cfg.MaxBurst < n {
		n = e.cfg.MaxBurst
	}
	if e.cfg.Bandwidth == 500 && n > 2 {
		n = 2
	}
	if n < 1 {
		n = 1
	}
	if n > proto.MaxBurst {
		n = proto.MaxBurst
	}
	return n
}

type rxBurstSeen struct {
	seq  byte
	slot int
	left int
}

func listsEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (e *Engine) decodedBurstSlot() int {
	g := e.rxBurstGear
	if g < 0 {
		g = e.incomingG
	}
	frame := phy.FrameSamples(g)
	origin := e.rxFirstLock
	if !e.rxFirstLockOK {
		origin = e.rxBurstEarliest
	}
	if frame > 0 && (e.rxFirstLockOK || origin != 0) {
		if slot, ok := placeFailedSlot(e.rxDecodeAbs, origin, frame); ok && slot >= 0 {
			return slot
		}
	}
	return 0
}

func (e *Engine) listFitsSeen(list []byte) bool {
	if len(list) == 0 {
		return false
	}
	for _, s := range e.rxSeen {
		if s.slot < 0 || s.slot >= len(list) || list[s.slot] != s.seq {
			return false
		}
		if s.slot+1+s.left != len(list) {
			return false
		}
	}
	return true
}

func (e *Engine) addCandidate(dst [][]byte, list []byte, n int) [][]byte {
	if n < 1 || len(list) < n {
		return dst
	}
	list = append([]byte(nil), list[:n]...)
	for _, old := range dst {
		if listsEqual(old, list) {
			return dst
		}
	}
	return append(dst, list)
}

func (e *Engine) candidateBurstLists(n int) [][]byte {
	var out [][]byte
	out = e.addCandidate(out, e.missingList(), n)
	for _, s := range e.rxSeen {
		end := s.seq + byte(s.left)
		start := end - byte(n-1)
		list := make([]byte, n)
		for i := 0; i < n; i++ {
			list[i] = start + byte(i)
		}
		out = e.addCandidate(out, list, n)
	}
	out = e.addCandidate(out, e.rxPrevList, n)
	return out
}

func (e *Engine) reconcileBurstList() {
	n := 1
	for _, s := range e.rxSeen {
		m := s.slot + 1 + s.left
		if m > n {
			n = m
		}
	}
	if n > proto.MaxBurst {
		n = proto.MaxBurst
	}
	var matches [][]byte
	for _, cand := range e.candidateBurstLists(n) {
		if e.listFitsSeen(cand) {
			matches = append(matches, cand)
		}
	}
	prev := append([]byte(nil), e.rxBurstList...)
	switch {
	case len(matches) == 1:
		e.rxBurstList = matches[0]
		e.rxListAmbiguous = false
		e.rxWholeList = true
	case len(matches) > 1:
		agree := true
		for i := 1; i < len(matches); i++ {
			if !listsEqual(matches[0], matches[i]) {
				agree = false
				break
			}
		}
		if agree {
			e.rxBurstList = matches[0]
			e.rxListAmbiguous = false
			e.rxWholeList = true
		} else {
			e.rxBurstList = nil
			e.rxListAmbiguous = true
		}
	default:
		e.rxBurstList = nil
		e.rxListAmbiguous = true
	}
	if !listsEqual(prev, e.rxBurstList) {
		e.dropRemappedGuessedHARQ(prev)
	}
}

func (e *Engine) chooseBurstList(seq byte, left int) {
	slot := e.decodedBurstSlot()
	e.rxSeen = append(e.rxSeen, rxBurstSeen{seq: seq, slot: slot, left: left})
	e.reconcileBurstList()
}

func (e *Engine) inBurstList(seq byte) bool {
	for _, s := range e.rxBurstList {
		if s == seq {
			return true
		}
	}
	return false
}

// placeFailedSlot reports the nearest whole-frame slot of failedStart relative
// to refStart. ok is false when the distance is more than 120 samples from a
// whole number of frame lengths.
func placeFailedSlot(failedStart, refStart int64, frameLen int) (slot int, ok bool) {
	if frameLen < 1 {
		return 0, false
	}
	d := failedStart - refStart
	var n int64
	if d >= 0 {
		n = (d + int64(frameLen)/2) / int64(frameLen)
	} else {
		n = -((-d + int64(frameLen)/2) / int64(frameLen))
	}
	err := d - n*int64(frameLen)
	if err < 0 {
		err = -err
	}
	if err > slotTolSamples {
		return 0, false
	}
	return int(n), true
}

func (e *Engine) placeByTime(at int64) (byte, bool) {
	if len(e.rxBurstList) == 0 || e.rxLastDecodeAbs == 0 {
		return 0, false
	}
	g := e.rxBurstGear
	if g < 0 {
		return 0, false
	}
	frame := phy.FrameSamples(g)
	slot, ok := placeFailedSlot(at, e.rxLastDecodeAbs, frame)
	if !ok {
		return 0, false
	}
	idx := -1
	for i, s := range e.rxBurstList {
		if s == e.rxLastDecodeSeq {
			idx = i
			break
		}
	}
	if idx < 0 {
		return 0, false
	}
	pos := idx + slot
	if pos < 0 || pos >= len(e.rxBurstList) {
		return 0, false
	}
	return e.rxBurstList[pos], true
}

func (e *Engine) stashFailedFrame(dec phy.DecodeResult, at int64) {
	if proto.IsGearL(dec.Gear) || len(dec.LLR) == 0 {
		return
	}
	p := softPend{at: at, gear: dec.Gear, llr: append([]float64(nil), dec.LLR...), peak: e.rxLockPeak}
	if e.rxBurstDecoded {
		if e.rxBurstGear >= 0 && p.gear != e.rxBurstGear {
			return
		}
		if e.rxListAmbiguous || len(e.rxBurstList) == 0 {
			// Keep the bits until a later decode makes the mapping unique.
		} else if _, ok := e.placeByTime(at); !ok {
			// Off the slots but inside the burst: drop the bits.
			return
		}
	} else if !e.keepStrongerOverlap(p) {
		return
	} else if e.rxGuessGear < 0 {
		e.rxGuessGear = p.gear
	}
	e.noteBurstSpan(at, p.gear)
	e.rxPendSoft = append(e.rxPendSoft, p)
	if e.rxBurstDecoded {
		recs := e.placePendingSoft()
		e.deliverRecovered(recs)
	}
}

func (e *Engine) keepStrongerOverlap(p softPend) bool {
	frame := phy.FrameSamples(p.gear)
	var kept []softPend
	for _, old := range e.rxPendSoft {
		of := phy.FrameSamples(old.gear)
		span := frame
		if of > span {
			span = of
		}
		gap := p.at - old.at
		if gap < 0 {
			gap = -gap
		}
		if int(gap) >= span-slotTolSamples {
			kept = append(kept, old)
			continue
		}
		if old.peak >= p.peak {
			return false
		}
	}
	e.rxPendSoft = kept
	return true
}

func (e *Engine) placePendingSoft() []recoveredFrame {
	pend := e.rxPendSoft
	e.rxPendSoft = nil
	if len(pend) == 0 {
		return nil
	}
	// Audio order.
	for i := 0; i < len(pend); i++ {
		for j := i + 1; j < len(pend); j++ {
			if pend[j].at < pend[i].at {
				pend[i], pend[j] = pend[j], pend[i]
			}
		}
	}
	var recs []recoveredFrame
	guessed := !e.rxBurstDecoded
	if guessed {
		e.placeGuessed(pend, &recs)
		return recs
	}
	if e.rxListAmbiguous || len(e.rxBurstList) == 0 {
		e.rxPendSoft = pend
		return nil
	}
	for _, p := range pend {
		if p.gear < 0 || p.gear > proto.MaxGear {
			continue
		}
		if e.rxBurstGear >= 0 && p.gear != e.rxBurstGear {
			continue
		}
		seq, ok := e.placeByTime(p.at)
		if !ok {
			continue
		}
		if rec, ok := e.combineSoft(seq, p, false); ok {
			recs = append(recs, rec)
		}
	}
	return recs
}

func (e *Engine) placeGuessed(pend []softPend, recs *[]recoveredFrame) {
	best := 0
	for i := 1; i < len(pend); i++ {
		if pend[i].peak > pend[best].peak {
			best = i
		}
	}
	gear := pend[best].gear
	frame := phy.FrameSamples(gear)
	origin := pend[best].at
	for _, p := range pend {
		if p.gear != gear {
			continue
		}
		if _, ok := placeFailedSlot(p.at, pend[best].at, frame); ok && p.at < origin {
			origin = p.at
		}
	}
	if e.rxListAmbiguous {
		return
	}
	list := e.rxBurstList
	if len(list) == 0 {
		list = e.missingList()
	}
	for _, p := range pend {
		if p.gear != gear {
			continue
		}
		slot, ok := placeFailedSlot(p.at, origin, frame)
		if !ok || slot < 0 || slot >= len(list) {
			continue
		}
		if rec, ok := e.combineSoft(list[slot], p, true); ok {
			*recs = append(*recs, rec)
		}
	}
}

func (e *Engine) expectedFramesLeft(seq byte) int {
	if !e.rxWholeList {
		return -1
	}
	for i, s := range e.rxBurstList {
		if s == seq {
			return len(e.rxBurstList) - 1 - i
		}
	}
	return -1
}

func (e *Engine) combineSoft(seq byte, p softPend, guessed bool) (recoveredFrame, bool) {
	if alreadyDelivered(e.rxSeq, seq) {
		return recoveredFrame{}, false
	}
	if _, held := e.rxHold[seq]; held {
		return recoveredFrame{}, false
	}
	if !e.inRXWindow(seq) {
		return recoveredFrame{}, false
	}
	if e.rxListAmbiguous {
		return recoveredFrame{}, false
	}
	if len(e.rxBurstList) > 0 && !e.inBurstList(seq) {
		return recoveredFrame{}, false
	}
	if !proto.GearActive(p.gear) || proto.IsGearL(p.gear) || len(p.llr) == 0 {
		return recoveredFrame{}, false
	}
	if left := e.expectedFramesLeft(seq); left >= 0 {
		if prev, ok := e.rxHARQLeft[seq]; ok {
			if prev != left {
				e.clearHARQSeq(seq)
			}
			e.rxHARQLeft[seq] = left
		} else {
			e.rxHARQLeft[seq] = left
		}
	}
	code := fec.CodeForN(proto.Gears[p.gear].LDPCN)
	mother := code.MapRVLLR(p.llr, proto.Rate34(p.gear), 0)
	if e.rxGuessed[seq] {
		alone := phy.DecodeMother(p.gear, mother)
		if alone.OK && alone.Header.Type == proto.FrameDATA && alone.Header.Session == e.session && alone.Header.Seq == seq {
			e.HARQCombines++
			return recoveredFrame{at: p.at, dec: alone}, true
		}
	}
	hb := e.rxHARQFor(seq, p.gear)
	comb := hb.CombineMother(mother)
	if guessed {
		e.rxGuessed[seq] = true
	}
	if hb.Passes >= 2 {
		got := phy.DecodeMother(p.gear, comb)
		if got.OK && got.Header.Type == proto.FrameDATA && got.Header.Session == e.session && got.Header.Seq == seq {
			e.HARQCombines++
			return recoveredFrame{at: p.at, dec: got}, true
		}
	}
	return recoveredFrame{}, false
}

func (e *Engine) deliverRecovered(recs []recoveredFrame) {
	if len(recs) == 0 {
		return
	}
	for i := 0; i < len(recs); i++ {
		for j := i + 1; j < len(recs); j++ {
			if recs[j].at < recs[i].at {
				recs[i], recs[j] = recs[j], recs[i]
			}
		}
	}
	savedLeft, savedEnd, savedReply, savedDecode := e.rxLastLeft, e.rxBurstEnd, e.rxReplyAt, e.decodeFrameEnd
	savedAbs := e.rxLastDecodeAbs
	e.rxRecovering = true
	for _, rec := range recs {
		e.rxDecodeAbs = rec.at
		frame := phy.FrameSamples(rec.dec.Gear)
		e.decodeFrameEnd = e.txSamples + rec.at + int64(frame)
		e.acceptData(rec.dec)
	}
	e.rxRecovering = false
	// Timing stays with the frame that is latest in the audio.
	if savedAbs != 0 && (e.rxLastDecodeAbs == 0 || savedAbs >= e.rxLastDecodeAbs) {
		e.rxLastLeft, e.rxBurstEnd, e.rxReplyAt, e.decodeFrameEnd = savedLeft, savedEnd, savedReply, savedDecode
		e.rxLastDecodeAbs = savedAbs
	}
}

func (e *Engine) lockIsBurstLast() bool {
	if !e.rxLock || !e.rxBurstDecoded || e.rxLastLeft <= 0 || e.rxBurstGear < 0 {
		return false
	}
	frame := phy.FrameSamples(e.rxBurstGear)
	want := e.rxBurstEnd - int64(frame)
	got := e.txSamples + e.lockChirpAbs()
	d := got - want
	if d < 0 {
		d = -d
	}
	return d <= 24
}

func (e *Engine) keepNAKSoftBits() {
	if e.rxLastLeft == 0 && e.sackBitmap(e.rxSeq+1) == 0 {
		return
	}
	// Keep a missing frame's soft bits only if every later frame in this
	// burst is missing too. Later repeats carry a different frames-left.
	missingTail := true
	for i := len(e.rxBurstList) - 1; i >= 0; i-- {
		seq := e.rxBurstList[i]
		_, held := e.rxHold[seq]
		got := held || alreadyDelivered(e.rxSeq, seq)
		if got {
			missingTail = false
			e.clearHARQSeq(seq)
			continue
		}
		if !missingTail {
			e.clearHARQSeq(seq)
		}
	}
}

func (e *Engine) clearBurstRX() {
	if len(e.rxBurstList) > 0 {
		e.rxPrevList = append([]byte(nil), e.rxBurstList...)
	}
	e.rxOpen = false
	e.rxBurstKnown = false
	e.rxBurstDecoded = false
	e.rxBurstActive = false
	e.rxBurstList = nil
	e.rxBurstHeld = nil
	e.rxPendSoft = nil
	e.rxLastLeft = -1
	e.rxReplyAt = 0
	e.rxBurstEnd = 0
	e.rxGood = 0
	e.rxIdle = 0
	e.rxBurstGear = -1
	e.rxFirstLock = 0
	e.rxFirstLockOK = false
	e.rxFirstExpect = 0
	e.rxBurstEarliest = 0
	e.rxBurstLastEnd = 0
	e.rxLastDecodeAbs = 0
	e.rxLastDecodeSeq = 0
	e.rxDecodeAbs = 0
	e.rxGuessGear = -1
	e.rxWholeList = false
	e.rxListAmbiguous = false
	e.rxSeen = nil
	e.clearPreBurst()
}

func (e *Engine) noteBurstSpan(at int64, gear int) {
	if e.rxBurstEarliest == 0 || at < e.rxBurstEarliest {
		e.rxBurstEarliest = at
	}
	if !proto.GearActive(gear) {
		return
	}
	end := at + int64(phy.FrameSamples(gear))
	if end > e.rxBurstLastEnd {
		e.rxBurstLastEnd = end
	}
	if e.rxGuessGear < 0 {
		e.rxGuessGear = gear
	}
}

func (e *Engine) framesOverlap(a, b int64, gear int) bool {
	frame := int64(phy.FrameSamples(gear))
	if frame < 1 {
		return false
	}
	gap := a - b
	if gap < 0 {
		gap = -gap
	}
	return gap < frame-slotTolSamples
}

func (e *Engine) burstPossibleEnd() int64 {
	gear := e.rxGuessGear
	if e.rxBurstDecoded && e.rxBurstGear >= 0 {
		gear = e.rxBurstGear
	}
	if gear < 0 {
		gear = 0
	}
	start := e.rxBurstEarliest
	if start == 0 {
		start = e.rxFirstLock
	}
	return start + int64(e.burstLimitFor(gear)*phy.FrameSamples(gear))
}

func (e *Engine) burstPossibleEndPassed() bool {
	if e.rxBulk && !e.live() {
		return true
	}
	return e.rxSamples >= e.burstPossibleEnd()
}

func (e *Engine) maybeStartNewBurst(at int64, gear int, decoded bool) {
	if !e.rxBurstActive {
		return
	}
	if !e.startsNewBurst(at, gear, decoded) {
		return
	}
	e.closeBurstBeforeNew()
}

func (e *Engine) startsNewBurst(at int64, gear int, decoded bool) bool {
	if decoded && e.decodedInsideBurst(at) {
		return false
	}
	if e.cfg.Bandwidth == 500 {
		keptGear := gear
		if e.rxBurstDecoded && e.rxBurstGear >= 0 {
			keptGear = e.rxBurstGear
		} else if e.rxGuessGear >= 0 {
			keptGear = e.rxGuessGear
		}
		if e.rxBurstEarliest != 0 && e.framesOverlap(at, e.rxBurstEarliest, keptGear) {
			return false
		}
		if e.rxLastDecodeAbs != 0 && e.framesOverlap(at, e.rxLastDecodeAbs, keptGear) {
			return false
		}
		return e.rxBurstEarliest != 0 || e.rxLastDecodeAbs != 0
	}
	if e.rxBurstLastEnd > 0 && at > e.rxBurstLastEnd+newBurstGapSamp {
		return true
	}
	var end int64
	if e.rxBurstDecoded && e.rxBurstGear >= 0 {
		end = e.rxLastDecodeAbs + int64((1+e.rxLastLeft)*phy.FrameSamples(e.rxBurstGear))
	} else {
		end = e.burstPossibleEnd()
	}
	if end > 0 && at > end+slotTolSamples {
		return true
	}
	return false
}

func (e *Engine) decodedInsideBurst(at int64) bool {
	if !e.rxBurstActive {
		return false
	}
	var end int64
	if e.rxBurstDecoded && e.rxBurstGear >= 0 {
		end = e.rxLastDecodeAbs + int64((1+e.rxLastLeft)*phy.FrameSamples(e.rxBurstGear))
	} else {
		end = e.burstPossibleEnd()
	}
	start := e.rxBurstEarliest
	if e.rxFirstLockOK && (start == 0 || e.rxFirstLock < start) {
		start = e.rxFirstLock
	}
	if end <= 0 {
		return false
	}
	return at+slotTolSamples >= start && at <= end+slotTolSamples
}

func (e *Engine) closeBurstBeforeNew() {
	// A new burst closes the old one without a reply. The next reply covers
	// any bytes kept from the old burst.
	if len(e.rxPendSoft) > 0 {
		recs := e.placePendingSoft()
		e.deliverRecovered(recs)
	}
	e.clearBurstRX()
}

func (e *Engine) finishSilentBurst() {
	recs := e.placePendingSoft()
	e.deliverRecovered(recs)
	if e.rxBurstDecoded && e.rxOpen {
		now := e.samplesNow()
		due := e.rxReplyAt
		if due == 0 {
			due = e.txSamples + e.burstPossibleEnd() + msSamples(proto.ReplyDelayMs)
		}
		if !e.rxLock && now >= due && now <= due+lateReplySlack {
			e.closeRXBurst()
			return
		}
		// Keep the data; the next reply covers it.
		e.clearBurstRX()
		return
	}
	e.clearBurstRX()
}

func (e *Engine) dropGuessedHARQ() {
	for seq := range e.rxGuessed {
		e.clearHARQSeq(seq)
	}
}

func listIndex(list []byte, seq byte) int {
	for i, s := range list {
		if s == seq {
			return i
		}
	}
	return -1
}

func (e *Engine) dropRemappedGuessedHARQ(prev []byte) {
	if len(e.rxBurstList) == 0 {
		e.dropGuessedHARQ()
		return
	}
	for seq := range e.rxGuessed {
		if listIndex(prev, seq) != listIndex(e.rxBurstList, seq) {
			e.clearHARQSeq(seq)
		}
	}
}

func (e *Engine) dropOtherGearSoft(gear int) {
	kept := e.rxPendSoft[:0]
	for _, p := range e.rxPendSoft {
		if p.gear == gear {
			kept = append(kept, p)
		}
	}
	e.rxPendSoft = kept
}

func (e *Engine) finishDeliveredFromPeer(nextExp byte) {
	if len(e.burst) == 0 {
		return
	}
	first := e.burst[0].seq
	ahead := seqDelta(nextExp, first)
	if ahead > len(e.burst) {
		return
	}
	for _, cw := range e.burst {
		if seqDelta(cw.seq, first) < ahead {
			e.confirmedBytes += len(cw.user)
		}
	}
}
