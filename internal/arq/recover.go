package arq

import (
	"github.com/e14tech/ionlink/internal/proto"
)

func (e *Engine) progressSince(cf ctrlFrame, prevSeq byte, prevSACK byte) bool {
	if cf.Seq != prevSeq {
		return true
	}
	return cf.SACK&^prevSACK != 0
}

func (e *Engine) handleAnswer(cf ctrlFrame) bool {
	if e.state != StateConnected || cf.Session != e.session {
		return false
	}
	if e.turn != turnHolder && !(e.turn == turnNone && e.role == roleISS) {
		return false
	}
	if e.staleCtrl && e.awaitStatus {
		return false
	}
	if !e.awaitAck && !e.awaitStatus {
		return false
	}
	prevSeq := e.lastAnsSeq
	prevSACK := e.lastSACK
	if e.outstanding() == 0 && !e.awaitStatus {
		prevSeq = e.seq + 1
	} else if len(e.burst) > 0 {
		prevSeq = e.nextExpectedFromBurst()
	}
	if !e.applySACKAllowEmpty(cf) {
		return false
	}
	e.heardValid()
	e.endWait()
	progress := e.progressSince(cf, prevSeq, prevSACK)
	e.lastAnsSeq = cf.Seq
	e.lastSACK = cf.SACK
	e.lastAnswered = true
	e.unansTries = 0
	if cf.Type == proto.FrameBREAK {
		e.breakWanted = true
	}

	named := e.clampNamedGear(int(cf.Gear))

	if e.awaitStatus {
		e.handleStatusAnswer(cf, named, progress)
		return true
	}

	e.awaitAck = false
	gearBefore := e.gear
	if e.unacked() == 0 {
		e.tries = 0
		e.gear0Tries = 0
		if named < e.gear {
			e.gear = named
			e.txGear = named
		} else if progress {
			if named > e.gear {
				e.gear = e.smoothUp(named)
				e.txGear = e.gear
			}
		}
		if e.statusIdle {
			e.pollGear = named
			e.statusIdle = false
		}
		if cf.Type == proto.FrameBREAK || e.breakWanted {
			e.afterConfirmedBREAK()
		}
		e.refillOK = false
		e.emit("GEAR " + proto.GearLabel(e.gear))
		return true
	}

	wasZero := e.gear == 0
	if named < e.gear {
		e.followLowerGear(named, cf)
	} else if progress {
		e.tries = 0
	} else {
		e.tries++
		if e.tries >= 2 {
			next := named
			down := e.stepDownValue()
			if down < next {
				next = down
			}
			e.followLowerGear(next, cf)
			e.tries = 0
		}
	}
	e.noteGearDrop(gearBefore)
	e.markRefill(progress, false)
	if e.gear == 0 && wasZero && !progress {
		e.gear0Tries++
		if e.gear0Tries >= 8 {
			e.dropSilentSession()
			return true
		}
	} else if progress || e.gear != 0 {
		e.gear0Tries = 0
	}
	e.syncPending()
	e.emit("GEAR " + proto.GearLabel(e.gear))
	return true
}

func (e *Engine) handleStatusAnswer(cf ctrlFrame, named int, progress bool) {
	idle := e.statusIdle
	limit := e.statusLimit
	gearBefore := e.gear
	e.awaitStatus = false
	e.awaitAck = false
	e.statusIdle = false
	if idle || e.statusHost {
		e.pollGear = named
		e.statusHost = false
		e.tries = 0
		if e.unacked() == 0 && (cf.Type == proto.FrameBREAK || e.breakWanted) {
			e.afterConfirmedBREAK()
		}
		return
	}
	if !progress && named >= gearBefore {
		e.statusTries++
		if e.statusTries >= 8 {
			e.dropSilentSession()
			return
		}
	} else {
		e.statusTries = 0
	}
	use := named
	if !proto.GearActive(use) {
		use = gearBefore
	}
	use = proto.ClampGear(use, e.cfg.Bandwidth)
	if e.unacked() == 0 {
		e.gear = use
		e.txGear = use
		if cf.Type == proto.FrameBREAK || e.breakWanted {
			e.afterConfirmedBREAK()
		}
		e.refillOK = false
		return
	}
	if use > gearBefore {
		use = gearBefore
	}
	fits := e.waitingFit(use)
	if !fits && cf.SACK == 0 && !e.staleCtrl && !e.burstHasHeld() {
		e.resegmentBurst(use)
	} else if !fits {
		e.keepBurst(use)
	} else {
		e.gear = use
		e.txGear = use
	}
	if limit == gearBefore && !progress && named >= gearBefore {
		if use > 0 {
			e.followLowerGear(proto.PrevGear(use, e.cfg.Bandwidth), cf)
		}
	}
	e.noteGearDrop(gearBefore)
	e.markRefill(progress, true)
	e.tries = 0
	e.maybeSendData()
}

func (e *Engine) followLowerGear(next int, cf ctrlFrame) {
	if !proto.GearActive(next) {
		next = proto.ClampGear(next, e.cfg.Bandwidth)
	} else {
		next = proto.ClampGear(next, e.cfg.Bandwidth)
	}
	if next >= e.gear && e.waitingFit(e.gear) {
		return
	}
	if e.waitingFit(next) {
		e.gear = next
		e.txGear = next
		for i := range e.burst {
			e.burst[i].rv = 0
		}
		e.tries = 0
		return
	}
	if !e.staleCtrl && cf.SACK == 0 && !e.burstHasHeld() {
		e.resegmentBurst(next)
		e.tries = 0
		return
	}
	e.queueSTATUS(next, false)
}

func (e *Engine) waitingFit(gear int) bool {
	max := proto.MaxPayload(gear)
	for _, cw := range e.burst {
		if !cw.ack && len(cw.air) > max {
			return false
		}
	}
	return true
}

func (e *Engine) unacked() int {
	n := 0
	for _, cw := range e.burst {
		if !cw.ack {
			n++
		}
	}
	return n
}

func (e *Engine) nextExpectedFromBurst() byte {
	for _, cw := range e.burst {
		if !cw.ack {
			return cw.seq
		}
	}
	if len(e.burst) > 0 {
		return e.burst[len(e.burst)-1].seq + 1
	}
	return e.seq + 1
}

func (e *Engine) applySACKAllowEmpty(cf ctrlFrame) bool {
	if len(e.burst) == 0 {
		want := e.seq + 1
		return cf.Seq == want
	}
	return e.applySACK(cf)
}

func (e *Engine) afterConfirmedBREAK() {
	if e.discWanted {
		return
	}
	if e.turn != turnHolder {
		return
	}
	if e.unacked() > 0 {
		return
	}
	e.queueOVER()
	e.breakWanted = false
	e.refillOK = false
}

func (e *Engine) markRefill(progress bool, fromStatus bool) {
	if e.breakWanted || e.noRefillDrop {
		e.refillOK = false
		return
	}
	if progress {
		e.refillOK = true
		return
	}
	if fromStatus && e.refillOK {
		return
	}
	e.refillOK = false
}

func (e *Engine) noteGearDrop(before int) {
	if e.gear < before {
		e.noRefillDrop = true
		e.refillOK = false
	}
}

func (e *Engine) stepDownValue() int {
	return proto.PrevGear(e.gear, e.cfg.Bandwidth)
}

func (e *Engine) handleNoAnswer() {
	if e.awaitStatus {
		return
	}
	e.refillOK = false
	e.unansTries++
	e.tries++
	wasZero := e.gear == 0
	if proto.DefaultBurst(e.gear) == 1 {
		if e.unansTries >= 2 && e.gear > 0 {
			e.gear = proto.PrevGear(e.gear, e.cfg.Bandwidth)
			e.txGear = e.gear
			e.unansTries = 0
			e.tries = 0
		}
		if e.gear == 0 && wasZero {
			e.gear0Tries++
			if e.gear0Tries >= 8 {
				e.dropSilentSession()
			}
		}
		return
	}
	if e.unansTries >= 2 {
		e.queueSTATUS(e.gear, false)
		e.unansTries = 0
	}
}

func (e *Engine) clearOtherGearHARQ(gear int) {
	for seq, hb := range e.rxHARQ {
		if hb != nil && hb.Gear != gear {
			e.clearHARQSeq(seq)
		}
	}
}

func (e *Engine) noteTXBytes() {
	if e.txBurstUsers > e.furthestSent {
		e.furthestSent = e.txBurstUsers
	}
}
