package arq

import (
	"time"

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
}

func (e *Engine) burstLimit() int {
	n := proto.DefaultBurst(e.gear)
	if e.burstCap > 0 && e.burstCap < n {
		n = e.burstCap
	}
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
	for e.outstanding() < limit && len(e.txData) > 0 {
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
		e.resegmentBurst(e.gear)
	}
	var pcm []float64
	n := 0
	for _, cw := range e.burst {
		if !cw.ack {
			n++
		}
	}
	if n == 0 {
		return nil
	}
	idx := 0
	for _, cw := range e.burst {
		if cw.ack {
			continue
		}
		gear := e.txGear
		if gear < 0 || gear > proto.MaxGear {
			gear = e.gear
		}
		if len(cw.air) > proto.MaxPayload(gear) {
			gear = e.gear
		}
		h := phy.DataHeader{
			Type: proto.FrameDATA, Session: e.session, Seq: cw.seq,
			Comp: cw.comp, RV: byte(cw.rv), BurstLen: byte(n), BurstIdx: byte(idx),
		}
		pcm = append(pcm, phy.EncodeDataFrame(gear, h, cw.air)...)
		idx++
	}
	e.LastBurst = n
	return pcm
}

func (e *Engine) applySACK(cf phy.ControlFrame) {
	base := cf.Seq
	if cf.Type == proto.FrameACK || cf.Type == proto.FrameNAK || cf.Type == proto.FrameBREAK {
		// v0.6.0 ACK/NAK/BREAK carry SACK in Arg; the ISS already knows the
		// outstanding burst base sequence.
		for _, cw := range e.burst {
			if !cw.ack {
				base = cw.seq
				break
			}
		}
	}
	sack := cf.SACK
	if sack == 0 && cf.Type == proto.FrameACK {
		sack = 0x01
	}
	changed := false
	for i := range e.burst {
		cw := &e.burst[i]
		if cw.ack {
			continue
		}
		delta := int(cw.seq - base)
		if delta < 0 {
			delta += 256
		}
		if delta < 8 && sack&(1<<uint(delta)) != 0 {
			cw.ack = true
			changed = true
			continue
		}
		// A NAK/ACK base past this sequence means the peer already delivered it.
		back := int(base - cw.seq)
		if back < 0 {
			back += 256
		}
		if back > 0 && back < 128 {
			cw.ack = true
			changed = true
		}
	}
	if !changed && cf.Type == proto.FrameACK && len(e.burst) == 1 && e.burst[0].seq == cf.Seq {
		e.burst[0].ack = true
		changed = true
	}
	if changed {
		e.retries = 0
	}
	// Drop fully acknowledged prefix so the next burst starts clean.
	kept := e.burst[:0]
	for _, cw := range e.burst {
		if !cw.ack {
			kept = append(kept, cw)
		}
	}
	e.burst = kept
	e.syncPending()
}

func (e *Engine) noteBurstResult(ok bool) {
	if ok {
		if e.burstCap < proto.MaxBurst {
			e.burstCap++
		}
		return
	}
	e.burstCap = 1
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

func (e *Engine) sackBitmap(base byte) (byte, bool) {
	var sack byte
	all := true
	n := e.rxBurstN
	if n < 1 {
		n = 1
	}
	for i := 0; i < n && i < 8; i++ {
		seq := base + byte(i)
		if alreadyDelivered(e.rxSeq, seq) {
			sack |= 1 << uint(i)
			continue
		}
		if _, ok := e.rxHold[seq]; ok {
			sack |= 1 << uint(i)
			continue
		}
		all = false
	}
	return sack, all
}

func (e *Engine) closeRXBurst() {
	if !e.rxOpen || e.state != StateConnected {
		e.rxOpen = false
		return
	}
	base := e.rxBase
	if base == 0 {
		base = e.rxSeq + 1
	}
	sack, all := e.sackBitmap(base)
	typ := proto.FrameACK
	rec := e.recommendGear()
	if !all {
		typ = proto.FrameNAK
		e.nakRun++
		// SNR can still look healthy while the current OFDM gear fails.
		// Pull the recommendation down on the first failed burst so the
		// sender does not keep retrying a gear the receiver cannot decode.
		rec = e.stepDown()
		e.harqFails = 0
	} else {
		e.nakRun = 0
	}
	n := e.rxBurstN
	if n < 1 {
		n = 1
	}
	replyType := byte(typ)
	if all && e.role == roleIRS && len(e.txData) > 0 {
		// IRS may BREAK only in the reply slot after decoding an ISS frame.
		replyType = proto.FrameBREAK
	}
	e.queueReply(phy.ControlFrame{
		Type: replyType, Session: e.session, Seq: base, SACK: sack,
		SNR: int(e.snr), Gear: byte(rec), BurstLen: byte(n),
	})
	e.rxOpen = false
	e.rxBurstG = 0
	e.rxIdle = 0
	e.rxBase = 0
}

func (e *Engine) acceptData(dec phy.DecodeResult) {
	seq := dec.Header.Seq
	e.rxIdle = 0
	n := int(dec.Header.BurstLen)
	if n < 1 {
		n = 1
	}
	e.rxOpen = true
	if e.rxBase == 0 {
		e.rxBase = e.rxSeq + 1
	}
	e.rxBurstN = n
	e.rxBurstG++
	if g := int(dec.Header.Gear); g >= 0 && g <= proto.MaxGear {
		e.incomingG = g
	} else if dec.Gear >= 0 {
		e.incomingG = dec.Gear
	}
	if h := e.rxHARQ[seq]; h != nil {
		h.Reset()
	}
	delete(e.rxFail, seq)
	e.harqFails = 0
	if !alreadyDelivered(e.rxSeq, seq) {
		if _, held := e.rxHold[seq]; !held {
			e.rxHold[seq] = append([]byte(nil), dec.Payload...)
		}
	}
	e.deliverInOrder()
}

func (e *Engine) noteRXBurst(dec phy.DecodeResult) {
	e.rxIdle = 0
	e.rxOpen = true
	if e.rxBase == 0 {
		e.rxBase = e.rxSeq + 1
	}
	if dec.OK {
		n := int(dec.Header.BurstLen)
		if n < 1 {
			n = 1
		}
		if n > e.rxBurstN {
			e.rxBurstN = n
		}
	} else if e.rxBurstN < 1 {
		e.rxBurstN = 1
	}
	e.rxBurstG++
	if e.rxBurstG >= e.rxBurstN && e.rxBurstN > 0 {
		// closeRXBurst already steps down on a failed burst. A second
		// step here skipped an extra gear and stranded the retry.
		e.closeRXBurst()
	}
}

func (e *Engine) maybeCloseRXBurst(pushed int) {
	if !e.rxOpen || e.state != StateConnected {
		return
	}
	// A 150 ms ReplyWait cannot sit through the 300 ms busy hang. Once the
	// burst is decoded and a short tail has arrived, close it. Longer reply
	// windows keep the hang so the ACK does not overlap the next burst.
	if e.cfg.ReplyWait > 0 && e.cfg.ReplyWait <= 300*time.Millisecond &&
		e.rxBurstN > 0 && e.rxBurstG >= e.rxBurstN && !e.rxLock &&
		e.rxIdle >= proto.SampleRate*80/1000 {
		e.closeRXBurst()
		return
	}
	if e.rxLockHolding() || (e.busy != nil && e.busy.Busy() && e.live()) {
		return
	}
	if e.rxBurstN > 0 && e.rxBurstG >= e.rxBurstN {
		e.closeRXBurst()
		return
	}
	// Whole-burst loopback deliveries have no trailing idle samples. Once
	// the decoder has released rxLock, close the observation window.
	if e.rxBulk && !e.rxLock {
		e.closeRXBurst()
		return
	}
	inGear := e.incomingG
	if inGear < 0 {
		inGear = 0 // unknown incoming gear defaults to Gear 0 length
	}
	frame := phy.FrameSamples(inGear)
	scaled := frame + frame/4 // *1.25
	local := phy.FrameSamples(e.gear)
	timeout := scaled
	if local > timeout {
		timeout = local
	}
	timeout += proto.SampleRate * proto.BusyHangMs / 1000
	if timeout < proto.SampleRate/20 {
		timeout = proto.SampleRate / 20
	}
	_ = pushed
	if e.rxIdle > timeout {
		e.closeRXBurst()
	}
}

func (e *Engine) handleBurstNAK(cf phy.ControlFrame) {
	e.ackRun = 0
	e.noteBurstResult(false)
	if int(cf.Gear) < e.gear && cf.Gear <= proto.MaxGear {
		next := int(cf.Gear)
		if e.cfg.Bandwidth == 500 && next > 2 {
			next = 2
		}
		fits := true
		for _, cw := range e.burst {
			if !cw.ack && len(cw.air) > proto.MaxPayload(next) {
				fits = false
			}
		}
		if fits {
			e.gear = next
			e.txGear = next
			e.gearHold = 4
			for i := range e.burst {
				e.burst[i].rv = 0
			}
		} else {
			// The recommended gear cannot carry the in-flight payloads.
			// Rebuild the unacked user bytes at that gear so both stations
			// can step down together instead of stranding the receiver.
			e.resegmentBurst(next)
			e.gearHold = 4
		}
	} else if proto.Rate34(e.txGear) {
		for i := range e.burst {
			if e.burst[i].ack {
				continue
			}
			e.burst[i].rv++
			if e.burst[i].rv > proto.MaxRV {
				e.burst[i].rv = proto.MaxRV
			}
		}
	}
	e.syncPending()
	e.GearLog = append(e.GearLog, e.gear)
	e.awaitAck = false
	e.emit("GEAR " + itoa(e.gear))
	if e.retries > e.cfg.MaxRetry {
		e.state = StateDisc
		e.emit("DISCONNECTED")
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
	e.rxBurstG = 0
	e.rxOpen = false
	e.rxBase = 0
	e.harqFails = 0
}

// harqSeq picks the sequence number used to key a HARQ buffer. A CRC-failed
// header is trusted only when its sequence sits in the current burst window;
// otherwise the expected next sequence is used so a missed chirp cannot
// poison another frame's combining buffer. Sequence 0 is valid on wrap.
func (e *Engine) harqSeq(dec phy.DecodeResult) byte {
	expected := e.rxSeq + 1 + byte(e.rxBurstG)
	seq := dec.Header.Seq
	window := e.rxBurstN
	if window < 1 {
		window = proto.MaxBurst
	}
	if seqDelta(seq, e.rxSeq+1) < window {
		return seq
	}
	return expected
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
	return h
}
