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

func (e *Engine) fillBurst() {
	limit := e.burstLimit()
	for len(e.burst) < limit && len(e.txData) > 0 {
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
		e.burstUsers = append(e.burstUsers, n)
		if comp {
			e.emit("COMP 1")
		} else {
			e.emit("COMP 0")
		}
	}
	e.txGear = e.gear
	e.retries = 0
	e.syncPending()
}

func (e *Engine) encodeBurst() []float64 {
	if e.gear != e.txGear && e.outstanding() > 0 {
		e.keepBurst(e.gear)
	}
	var pcm []float64
	limit := proto.DefaultBurst(e.txGear)
	if e.cfg.MaxBurst > 0 && e.cfg.MaxBurst < limit {
		limit = e.cfg.MaxBurst
	}
	if e.cfg.Bandwidth == 500 && limit > 2 {
		limit = 2
	}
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
	users := 0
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
		users += len(cw.user)
		gear := e.txGear
		if gear < 0 || gear > proto.MaxGear {
			gear = e.gear
		}
		if len(cw.air) > proto.MaxPayload(gear) {
			// Every frame of a burst uses the same gear. A payload that
			// does not fit is a sender bug, not a reason to change gear.
			return nil
		}
		h := phy.DataHeader{
			Type: proto.FrameDATA, Session: e.session, Seq: cw.seq,
			Comp: cw.comp, RV: 0, FramesLeft: byte(n - 1 - idx), BurstIdx: byte(idx),
		}
		pcm = append(pcm, phy.EncodeDataFrame(gear, h, cw.air)...)
		idx++
	}
	e.LastBurst = n
	e.lastTXFirst = first
	e.txBurstUsers = e.confirmedBytes + users
	if e.txBurstUsers < e.furthestSent {
		e.txBurstUsers = e.furthestSent
	}
	return pcm
}

func (e *Engine) applySACK(cf phy.ControlFrame) bool {
	// The next expected frame is missing by definition. PING answers set
	// bit 0 so they can never be taken for a data reply.
	if cf.SACK&1 != 0 {
		return false
	}
	if len(e.burst) == 0 {
		want := e.seq + 1
		return cf.Seq == want || cf.Seq == want&15
	}
	// The reply names the receiver's next expected sequence, mod 16. The
	// window is at most 8 frames, so that is unambiguous.
	first := e.burst[0].seq
	ahead := (cf.Seq - first) & 15
	if int(ahead) > int(e.seq-first)+1 {
		return false
	}
	base := first + ahead
	kept := e.burst[:0]
	changed := false
	for _, cw := range e.burst {
		if seqDelta(cw.seq, first) < int(ahead) {
			// Only frames below the next expected one were delivered in order.
			e.confirmedBytes += len(cw.user)
			changed = true
			continue
		}
		d := seqDelta(cw.seq, base)
		got := d < 8 && cf.SACK&(1<<uint(d)) != 0
		changed = changed || (got && !cw.ack)
		// Held frames stay here until they are delivered in order.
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

func (e *Engine) sackBitmap(base byte) byte {
	var sack byte
	for i := 0; i < 8; i++ {
		if _, ok := e.rxHold[base+byte(i)]; ok {
			sack |= 1 << uint(i)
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
		e.nakRun++
		e.rxExpectGear = -1
		// NAK names only the SNR choice. The sender does the stepping.
	} else {
		e.nakRun = 0
		if rec > e.gear {
			next := e.gear + 1
			if rec < next {
				next = rec
			}
			if e.cfg.Bandwidth == 500 && next > 2 {
				next = 2
			}
			e.rxExpectGear = next
		} else {
			e.rxExpectGear = -1
		}
	}
	n := e.rxBurstN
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
	e.queueReply(phy.ControlFrame{
		Type: replyType, Session: e.session, Seq: base, SACK: sack, Extra: base & 15,
		SNR: int(e.snr), Gear: byte(rec), BurstLen: byte(n),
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
	if g < 0 || g > proto.MaxGear {
		g = dec.Gear
	}
	e.startBurstRX()
	e.rxOpen = true
	e.gotData = true
	e.decodedPeer = true
	e.heardValid()
	fresh := !alreadyDelivered(e.rxSeq, seq)
	if _, held := e.rxHold[seq]; held {
		fresh = false
	}
	if fresh {
		e.noteHostRX()
	}
	e.rxBurstKnown = true
	e.rxBurstDecoded = true
	e.rxLastLeft = left
	e.chooseBurstList(seq, left)
	e.placePendingSoft()
	e.noteBurstTiming(left, g)
	e.rxGood++
	if g >= 0 && g <= proto.MaxGear {
		e.incomingG = g
		e.rxBurstGear = g
		e.lastDecodedG = g
		e.clearOtherGearHARQ(g)
	}
	if h := e.rxHARQ[seq]; h != nil {
		h.Reset()
	}
	delete(e.rxFail, seq)
	e.harqFails = 0
	e.rxExpectGear = -1
	if !alreadyDelivered(e.rxSeq, seq) && e.inRXWindow(seq) {
		if _, held := e.rxHold[seq]; !held {
			e.rxHold[seq] = append([]byte(nil), dec.Payload...)
		}
	}
	e.deliverInOrder()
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
	e.startBurstRX()
	e.rxIdle = 0
	e.rxOpen = true
	if !dec.OK {
		e.stashFailedFrame(dec)
	}
}

func (e *Engine) maybeCloseRXBurst(pushed int) {
	if !e.rxOpen || e.state != StateConnected {
		return
	}
	_ = pushed
	if !e.rxBurstKnown {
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
		for !cw.ack && next < proto.MaxGear && len(cw.air) > proto.MaxPayload(next) {
			next++
		}
	}
	e.gear = next
	e.txGear = next
	for i := range e.burst {
		e.burst[i].rv = 0
	}
}

func (e *Engine) resegmentBurst(next int) {
	var user []byte
	var first byte
	have := false
	for _, cw := range e.burst {
		if cw.ack {
			continue
		}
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
}

func (e *Engine) resetRXSession() {
	e.rxHARQ = map[byte]*fec.HARQBuffer{}
	e.rxFail = map[byte]int{}
	e.rxHold = map[byte][]byte{}
	e.rxBurstN = 0
	e.rxBurstKnown = false
	e.rxGood = 0
	e.gotData = false
	e.rxBurstG = 0
	e.rxOpen = false
	e.clearBurstRX()
	e.harqFails = 0
	e.rxExpectGear = -1
	e.rxRedetected = false
}

// harqSeq picks the sequence number used to key a HARQ buffer. A CRC-failed
// header is trusted only when its sequence sits in the current burst window;
// otherwise the expected next sequence is used so a missed chirp cannot
// poison another frame's combining buffer. Sequence 0 is valid on wrap.
func (e *Engine) harqSeq(dec phy.DecodeResult) byte {
	seq := dec.Header.Seq
	if e.inBurstList(seq) {
		return seq
	}
	if placed, ok := e.placeByTime(e.samplesNow()); ok {
		return placed
	}
	if len(e.rxBurstList) > 0 {
		return e.rxBurstList[0]
	}
	return e.rxSeq + 1
}

func (e *Engine) rxHARQFor(seq byte, gear int) *fec.HARQBuffer {
	h := e.rxHARQ[seq]
	if h == nil {
		h = &fec.HARQBuffer{}
		e.rxHARQ[seq] = h
	}
	code := fec.CodeForN(proto.Gears[gear].LDPCN)
	if h.Passes > 0 && (h.Gear != gear || len(h.Mother) != code.N) {
		h.Reset()
	}
	h.Gear = gear
	return h
}

type softPend struct {
	at   int64
	gear int
	llr  []float64
	seq  byte
	have bool
}

func (e *Engine) markFrameEnd(need int) {
	remain := len(e.rxPCM) - need
	if remain < 0 {
		remain = 0
	}
	e.decodeFrameEnd = e.samplesNow() - int64(remain)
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
	e.rxFirstLock = e.samplesNow()
	e.rxBurstDecoded = false
	e.rxLastLeft = -1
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

func (e *Engine) chooseBurstList(seq byte, left int) {
	if alreadyDelivered(e.rxSeq, seq) || seqDelta(seq, e.rxFirstExpect) >= proto.MaxBurst {
		// Whole repeated burst: consecutive numbers ending at seq+left.
		n := left + 1
		start := seq
		// This decoded frame is not necessarily the first. Walk back by
		// time from the first lock when we can.
		if e.rxBurstGear > 0 || e.incomingG >= 0 {
			g := e.incomingG
			if e.rxBurstGear >= 0 {
				g = e.rxBurstGear
			}
			frame := phy.FrameSamples(g)
			if frame > 0 && e.decodeFrameEnd > e.rxFirstLock {
				passed := int((e.decodeFrameEnd - e.rxFirstLock) / int64(frame))
				if passed > 0 {
					start = seq - byte(passed-1)
				}
			}
		}
		var list []byte
		for i := 0; i < n+int(seq-start); i++ {
			list = append(list, start+byte(i))
		}
		if len(list) == 0 {
			list = []byte{seq}
		}
		e.rxBurstList = list
		return
	}
	e.rxBurstList = e.missingList()
}

func (e *Engine) inBurstList(seq byte) bool {
	for _, s := range e.rxBurstList {
		if s == seq {
			return true
		}
	}
	return false
}

func (e *Engine) placeByTime(at int64) (byte, bool) {
	if len(e.rxBurstList) == 0 {
		return 0, false
	}
	g := e.rxBurstGear
	if g < 0 {
		g = e.incomingG
	}
	if g < 0 {
		g = 0
	}
	frame := phy.FrameSamples(g)
	if frame < 1 {
		frame = 1
	}
	origin := e.rxFirstLock
	slot := int((at - origin) / int64(frame))
	if slot < 0 {
		slot = 0
	}
	if slot >= len(e.rxBurstList) {
		slot = len(e.rxBurstList) - 1
	}
	return e.rxBurstList[slot], true
}

func (e *Engine) stashFailedFrame(dec phy.DecodeResult) {
	if len(dec.LLR) == 0 {
		return
	}
	p := softPend{at: e.samplesNow(), gear: dec.Gear, llr: append([]float64(nil), dec.LLR...)}
	if e.inBurstList(dec.Header.Seq) {
		p.seq = dec.Header.Seq
		p.have = true
	}
	e.rxPendSoft = append(e.rxPendSoft, p)
	if e.rxBurstDecoded {
		e.placePendingSoft()
	}
}

func (e *Engine) placePendingSoft() {
	for _, p := range e.rxPendSoft {
		seq := p.seq
		if !p.have {
			placed, ok := e.placeByTime(p.at)
			if !ok {
				continue
			}
			seq = placed
		}
		if p.gear < 0 || p.gear > proto.MaxGear {
			continue
		}
		code := fec.CodeForN(proto.Gears[p.gear].LDPCN)
		hb := e.rxHARQFor(seq, p.gear)
		mother := code.MapRVLLR(p.llr, proto.Rate34(p.gear), 0)
		hb.CombineMother(mother)
	}
	e.rxPendSoft = nil
}

func (e *Engine) lockIsBurstLast() bool {
	return e.rxBurstDecoded && e.rxLastLeft == 0 && e.rxLock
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
			if hb := e.rxHARQ[seq]; hb != nil {
				hb.Reset()
				delete(e.rxHARQ, seq)
			}
			continue
		}
		if !missingTail {
			if hb := e.rxHARQ[seq]; hb != nil {
				hb.Reset()
				delete(e.rxHARQ, seq)
			}
		}
	}
}

func (e *Engine) clearBurstRX() {
	e.rxOpen = false
	e.rxBurstN = 0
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
	e.rxBurstG = 0
	e.rxIdle = 0
}

func (e *Engine) finishDeliveredFromPeer(nextMod byte) {
	if len(e.burst) == 0 {
		return
	}
	first := e.burst[0].seq
	ahead := int((nextMod - first) & 15)
	if ahead > len(e.burst) {
		return
	}
	for _, cw := range e.burst {
		if seqDelta(cw.seq, first) < ahead {
			e.confirmedBytes += len(cw.user)
		}
	}
}
