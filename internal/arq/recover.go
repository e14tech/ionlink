package arq

import (
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func (e *Engine) progressSince(cf phy.ControlFrame, prevSeq byte, prevSACK byte) bool {
	if cf.Seq != prevSeq {
		return true
	}
	return cf.SACK&^prevSACK != 0
}

func (e *Engine) handleAnswer(cf phy.ControlFrame) {
	if e.state != StateConnected || cf.Session != e.session {
		return
	}
	if e.turn != turnHolder && e.turn != turnHanding {
		return
	}
	if e.staleCtrl && e.awaitStatus {
		return
	}
	if !e.awaitAck && !e.awaitStatus {
		// Idle ACK with nothing outstanding is accepted when the next
		// expected sequence matches.
		if e.outstanding() == 0 && cf.Seq == e.seq+1 {
			e.heardValid()
			e.endWait()
			if cf.Type == proto.FrameBREAK {
				e.afterConfirmedBREAK()
			}
		}
		return
	}
	e.heardValid()
	e.endWait()
	prevSeq := e.lastAnsSeq
	prevSACK := e.lastSACK
	if e.outstanding() == 0 && !e.awaitStatus {
		prevSeq = e.seq + 1
	} else if len(e.burst) > 0 {
		prevSeq = e.nextExpectedFromBurst()
	}
	if !e.applySACKAllowEmpty(cf) {
		return
	}
	progress := e.progressSince(cf, prevSeq, prevSACK)
	e.lastAnsSeq = cf.Seq
	e.lastSACK = cf.SACK
	e.lastAnswered = true
	e.unansTries = 0

	named := int(cf.Gear)
	if named > proto.MaxGear {
		named = e.gear
	}
	if e.cfg.Bandwidth == 500 && named > 2 {
		named = 2
	}

	if e.awaitStatus {
		e.handleStatusAnswer(cf, named, progress)
		return
	}

	e.awaitAck = false
	e.removeDelivered()
	if e.outstanding() == 0 {
		e.tries = 0
		e.gear0Tries = 0
		e.burst = nil
		e.syncPending()
		if named < e.gear {
			e.gear = named
			e.txGear = named
		} else if progress {
			// Gear goes up only after new data is confirmed.
			if named > e.gear {
				e.gear = e.smoothUp(named)
				e.txGear = e.gear
			}
		}
		if e.statusIdle {
			e.pollGear = named
			e.statusIdle = false
		}
		if cf.Type == proto.FrameBREAK {
			e.afterConfirmedBREAK()
		}
		e.emit("GEAR " + itoa(e.gear))
		return
	}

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
	if e.gear == 0 && !progress {
		e.gear0Tries++
		if e.gear0Tries >= 8 {
			e.dropSilentSession()
			return
		}
	} else if progress {
		e.gear0Tries = 0
	}
	e.syncPending()
	e.emit("GEAR " + itoa(e.gear))
}

func (e *Engine) handleStatusAnswer(cf phy.ControlFrame, named int, progress bool) {
	idle := e.statusIdle
	limit := e.statusLimit
	e.awaitStatus = false
	e.awaitAck = false
	e.statusIdle = false
	e.removeDelivered()
	if idle {
		e.pollGear = named
		e.tries = 0
		if e.outstanding() == 0 && cf.Type == proto.FrameBREAK {
			e.afterConfirmedBREAK()
		}
		return
	}
	if !progress && named >= e.gear {
		e.statusTries++
		if e.statusTries >= 8 {
			e.dropSilentSession()
			return
		}
	} else {
		e.statusTries = 0
	}
	use := named
	if use > proto.MaxGear {
		use = e.gear
	}
	// After STATUS the answer's gear is used as it is, with no extra stepDown.
	if e.outstanding() == 0 {
		e.gear = use
		e.txGear = use
		if cf.Type == proto.FrameBREAK {
			e.afterConfirmedBREAK()
		}
		return
	}
	fits := e.waitingFit(use)
	if !fits && cf.SACK == 0 && !e.staleCtrl {
		e.resegmentBurst(use)
	} else if !fits {
		e.keepBurst(use)
	} else {
		e.gear = use
		e.txGear = use
	}
	if limit >= e.txGear && !progress {
		// Limit was the current gear: two data tries already failed.
		if use > 0 {
			e.followLowerGear(use-1, cf)
		}
	}
	e.tries = 0
	e.maybeSendData()
}

func (e *Engine) followLowerGear(next int, cf phy.ControlFrame) {
	if next < 0 {
		next = 0
	}
	if e.cfg.Bandwidth == 500 && next > 2 {
		next = 2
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
	fresh := !e.staleCtrl
	if fresh && cf.SACK == 0 {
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

func (e *Engine) removeDelivered() {
	kept := e.burst[:0]
	for _, cw := range e.burst {
		if cw.ack {
			e.confirmedBytes += len(cw.user)
			continue
		}
		kept = append(kept, cw)
	}
	e.burst = kept
	e.syncPending()
}

func (e *Engine) nextExpectedFromBurst() byte {
	for _, cw := range e.burst {
		if !cw.ack {
			return cw.seq
		}
	}
	return e.seq + 1
}

func (e *Engine) applySACKAllowEmpty(cf phy.ControlFrame) bool {
	if cf.SACK&1 != 0 {
		return false
	}
	if len(e.burst) == 0 {
		want := e.seq + 1
		return cf.Seq == want || cf.Seq == want&15
	}
	return e.applySACK(cf)
}

func (e *Engine) afterConfirmedBREAK() {
	if e.turn != turnHolder {
		return
	}
	if e.outstanding() > 0 || len(e.txData) > 0 {
		return
	}
	e.queueOVER()
}

func (e *Engine) stepDownValue() int {
	g := e.gear
	if g > 2 {
		g -= 2
	} else if g > 0 {
		g--
	}
	if g < 0 {
		g = 0
	}
	return g
}

func (e *Engine) handleNoAnswer() {
	if e.awaitStatus {
		return
	}
	e.unansTries++
	e.tries++
	if e.gear <= 2 {
		if e.unansTries >= 2 && e.gear > 0 {
			e.gear--
			e.txGear = e.gear
			e.unansTries = 0
			e.tries = 0
		}
		if e.gear == 0 {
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
			hb.Reset()
			delete(e.rxHARQ, seq)
			delete(e.rxFail, seq)
		}
	}
}

func (e *Engine) replyGear() int {
	return e.recommendGear()
}

func (e *Engine) noteTXBytes() {
	if e.txBurstUsers > e.furthestSent {
		e.furthestSent = e.txBurstUsers
	}
}
