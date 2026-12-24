package arq

import (
	"time"

	"github.com/e14tech/ionlink/internal/fec"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

type turnState int

const (
	turnNone turnState = iota
	turnHolder
	turnHanding
	turnListener
)

type waitKind int

const (
	waitNone waitKind = iota
	waitShort
	waitLong
)

func msSamples(ms int) int64 {
	return int64(ms) * int64(proto.SampleRate) / 1000
}

func secSamples(sec int) int64 {
	return int64(sec) * int64(proto.SampleRate)
}

func (e *Engine) samplesNow() int64 {
	return e.rxSamples + e.txSamples
}

func (e *Engine) setTurn(t turnState) {
	e.turn = t
	switch t {
	case turnHolder:
		e.role = roleISS
	case turnListener, turnHanding:
		e.role = roleIRS
	default:
		e.role = roleNone
	}
}

func (e *Engine) holdsTurn() bool {
	return e.turn == turnHolder || e.turn == turnHanding
}

func (e *Engine) overGearChoice() byte {
	snrG := e.recommendGear()
	if e.cfg.Bandwidth == 500 && snrG > 2 {
		snrG = 2
	}
	capG := e.gear
	if e.decodedPeer && e.lastDecodedG >= 0 {
		capG = e.lastDecodedG + 1
		if capG > proto.MaxGear {
			capG = proto.MaxGear
		}
	}
	if e.cfg.Bandwidth == 500 && capG > 2 {
		capG = 2
	}
	if snrG < capG {
		return byte(snrG)
	}
	return byte(capG)
}

func (e *Engine) queueOVER() {
	e.overTurn = e.turnN + 1
	e.overGear = e.overGearChoice()
	e.clearRXPCM()
	e.setRXLock(false)
	e.rxOpen = false
	e.rxBurstN = 0
	e.rxBurstKnown = false
	e.queueControl(phy.ControlFrame{
		Type: proto.FrameOVER, Session: e.session, Seq: e.overTurn,
		SNR: int(e.snr), Gear: e.overGear, Extra: proto.ProtoVersion,
	})
	e.overSent = true
	e.awaitOver = true
	e.setTurn(turnHanding)
	e.startWait(waitLong)
}

func (e *Engine) queueACKOVER(turn byte) {
	e.queueReply(phy.ControlFrame{
		Type: proto.FrameACKOVER, Session: e.session, Seq: turn,
		SNR: int(e.snr), Gear: byte(e.recommendGear()), Extra: proto.ProtoVersion,
	})
	e.clearAfterReply()
}

func (e *Engine) queueSTATUS(limit int, idle bool) {
	if limit < 0 {
		limit = 0
	}
	if limit > proto.MaxGear {
		limit = proto.MaxGear
	}
	e.queueControl(phy.ControlFrame{
		Type: proto.FrameSTATUS, Session: e.session, Seq: e.turnN,
		SNR: int(e.snr), Gear: byte(limit), Extra: proto.ProtoVersion,
	})
	e.awaitStatus = true
	e.statusLimit = limit
	e.statusIdle = idle
	e.awaitAck = true
	e.startWait(waitLong)
}

func (e *Engine) startWait(k waitKind) {
	e.waitKind = k
	e.waitStartSamp = e.samplesNow()
	e.jitterLeft = 0
	if k == waitShort {
		ctrl := phy.ControlSamplesBW(e.cfg.Bandwidth)
		e.waitNeed = int64(ctrl) + msSamples(proto.ShortWaitExtraMs)
		return
	}
	e.waitNeed = msSamples(proto.LongWaitMs)
}

func (e *Engine) waitExpired() bool {
	if e.waitKind == waitNone {
		return false
	}
	if e.rxLockHolding() || e.rxOpen {
		return false
	}
	elapsed := e.samplesNow() - e.waitStartSamp
	if elapsed < e.waitNeed {
		return false
	}
	if e.jitterLeft == 0 {
		e.jitterLeft = e.retryJitterSamples()
		e.waitStartSamp = e.samplesNow()
		e.waitNeed = e.jitterLeft
		e.jitterLeft = -1
		return e.waitNeed == 0
	}
	return true
}

func (e *Engine) retryJitterSamples() int64 {
	if e.rng == nil {
		return 0
	}
	if e.caller {
		return msSamples(e.rng.Intn(proto.RetryJitterCallerMaxMs + 1))
	}
	span := proto.RetryJitterPeerMaxMs - proto.RetryJitterPeerMinMs + 1
	return msSamples(proto.RetryJitterPeerMinMs + e.rng.Intn(span))
}

func (e *Engine) endWait() {
	e.waitKind = waitNone
	e.waitNeed = 0
	e.jitterLeft = 0
}

func (e *Engine) cancelQueuedReply() {
	if e.replyTX || e.pendingReply {
		e.txPCM = nil
		e.replyTX = false
		e.pendingReply = false
		e.replyReady = time.Time{}
	}
	e.rxOpen = false
	e.rxBurstN = 0
	e.rxBurstKnown = false
	e.rxGood = 0
}

func (e *Engine) clearAfterReply() {
	e.clearRXPCM()
	e.setRXLock(false)
	e.rxScanLen = 0
	e.rxPendLen = 0
	e.rxTriedLen = 0
	e.rxWaitLen = 0
	e.rxBurstN = 0
	e.rxBurstKnown = false
}

func (e *Engine) becomeListener() {
	e.setTurn(turnListener)
	e.awaitOver = false
	e.overSent = false
	e.awaitAck = false
	e.awaitStatus = false
	e.endWait()
	e.idleHeardSamp = e.samplesNow()
}

func (e *Engine) becomeHolder(turn byte) {
	e.turnN = turn
	e.setTurn(turnHolder)
	e.awaitOver = false
	e.overSent = false
	e.overIdle = 0
	e.issAt = e.now()
	e.hostQueued = len(e.txData) > 0
	e.idleStatusN = 0
	e.idleSinceSamp = e.samplesNow()
	e.endWait()
	if e.pollGear >= 0 {
		g := e.pollGear
		if e.gear < g {
			g = e.gear
		}
		e.gear = g
		e.txGear = g
	}
}

func (e *Engine) handleOVER(cf phy.ControlFrame) {
	if e.state != StateConnected || cf.Session != e.session {
		return
	}
	switch e.turn {
	case turnListener:
		if cf.Seq != e.turnN+1 {
			return
		}
		e.heardValid()
		e.cancelQueuedReply()
		e.becomeHolder(cf.Seq)
		if cf.Gear <= proto.MaxGear {
			g := int(cf.Gear)
			if e.cfg.Bandwidth == 500 && g > 2 {
				g = 2
			}
			e.gear = g
			e.txGear = g
		}
		e.rxExpectGear = -1
		if len(e.txData) > 0 || e.outstanding() > 0 {
			e.maybeSendData()
			if e.LastBurst > 0 && int64(len(e.txPCM)) > msSamples(proto.FirstTXMaxMs) {
				e.txPCM = nil
				e.awaitAck = false
				e.burst = nil
				e.queueACKOVER(e.turnN)
			}
			return
		}
		e.queueACKOVER(e.turnN)
	case turnHolder:
		if cf.Seq != e.turnN {
			return
		}
		e.heardValid()
		// Same OVER again: the other station missed our answer. Resend it
		// and treat this plus the timeout as one try.
		e.startWait(waitLong)
		if e.awaitStatus {
			e.txPCM = nil
			e.queueSTATUS(e.statusLimit, e.statusIdle)
			return
		}
		if e.outstanding() > 0 {
			e.txPCM = nil
			e.awaitAck = false
			e.maybeSendData()
			return
		}
		e.queueACKOVER(e.turnN)
	case turnHanding:
		if cf.Seq == e.overTurn+1 {
			e.heardValid()
			e.becomeHolder(cf.Seq)
			if len(e.txData) > 0 {
				e.maybeSendData()
			} else {
				e.queueACKOVER(e.turnN)
			}
		}
	}
}

func (e *Engine) handleACKOVER(cf phy.ControlFrame) {
	if e.state != StateConnected || cf.Session != e.session {
		return
	}
	if e.turn != turnHanding || cf.Seq != e.overTurn {
		return
	}
	e.heardValid()
	e.becomeListener()
}

func (e *Engine) handleSTATUS(cf phy.ControlFrame) {
	if e.state != StateConnected || cf.Session != e.session {
		return
	}
	if e.turn == turnHanding && cf.Seq == e.overTurn {
		e.heardValid()
		e.becomeListener()
		e.answerSTATUS(cf)
		return
	}
	if e.turn != turnListener || cf.Seq != e.turnN {
		return
	}
	e.heardValid()
	e.cancelQueuedReply()
	e.answerSTATUS(cf)
}

func (e *Engine) answerSTATUS(cf phy.ControlFrame) {
	limit := int(cf.Gear)
	if limit > proto.MaxGear {
		limit = proto.MaxGear
	}
	rec := e.recommendGear()
	if rec > limit {
		rec = limit
	}
	if e.cfg.Bandwidth == 500 && rec > 2 {
		rec = 2
	}
	base := e.rxSeq + 1
	sack := e.sackBitmap(base)
	if rec <= 2 {
		// Gears 0-2 count as one frame, so a miss of the whole burst
		// cannot be told from a partial one.
		e.rxHold = map[byte][]byte{}
		e.rxHARQ = map[byte]*fec.HARQBuffer{}
		e.rxFail = map[byte]int{}
		sack = 0
	}
	typ := proto.FrameACK
	if len(e.txData) > 0 {
		typ = proto.FrameBREAK
	}
	e.queueReply(phy.ControlFrame{
		Type: byte(typ), Session: e.session, Seq: base, SACK: sack, Extra: base & 15,
		SNR: int(e.snr), Gear: byte(rec),
	})
	e.clearAfterReply()
}

func (e *Engine) heardValid() {
	e.lastHeard = e.now()
	e.heardSamples = e.samplesNow()
	e.idleHeardSamp = e.samplesNow()
}

func (e *Engine) maybeSendOver() {
	if e.state != StateConnected || e.turn != turnHolder {
		return
	}
	if e.awaitAck || e.awaitStatus || e.outstanding() > 0 || len(e.txData) > 0 {
		return
	}
	if e.rxOpen || e.rxLockHolding() {
		return
	}
	if len(e.txPCM) > 0 {
		return
	}
	if e.discWanted {
		e.sendDISC()
		return
	}
	if e.sentData || e.hostQueued {
		e.queueOVER()
		return
	}
	// Caller with no data hands over once after 800 ms.
	if e.caller && !e.overSent {
		if e.issAt.IsZero() {
			e.issAt = e.now()
			return
		}
		hold := msSamples(proto.OverHoldMs)
		if e.live() && e.samplesNow()-e.heardSamples < hold && e.samplesNow() < hold {
			return
		}
		if !e.live() {
			e.overIdle++
			if e.overIdle < 4 {
				return
			}
		} else if e.now().Sub(e.issAt) < 800*time.Millisecond && e.rxSamples == 0 {
			return
		}
		e.queueOVER()
	}
}

func (e *Engine) maybeIdleStatus() {
	if e.state != StateConnected || e.turn != turnHolder {
		return
	}
	if e.awaitAck || e.awaitStatus || e.outstanding() > 0 || len(e.txData) > 0 {
		return
	}
	if e.rxOpen || e.rxLockHolding() || len(e.txPCM) > 0 {
		return
	}
	if e.caller && !e.sentData && !e.hostQueued && !e.overSent {
		return
	}
	if e.caller && !e.decodedPeer && e.turnN == 0 && !e.overSent {
		return
	}
	// A holder that got the turn and has nothing to send keeps it.
	if e.turnN == 0 && e.caller && !e.sentData {
		return
	}
	idleFor := e.samplesNow() - e.idleSinceSamp
	need := msSamples(proto.IdleStatusFirstMs)
	switch e.idleStatusN {
	case 0:
		need = msSamples(proto.IdleStatusFirstMs)
	case 1:
		need = msSamples(proto.IdleStatusSecondMs)
	default:
		need = msSamples(proto.IdleStatusPeriodMs)
	}
	if !e.live() {
		e.overIdle++
		if e.overIdle < 8 {
			return
		}
	} else if idleFor < need {
		return
	}
	e.idleStatusN++
	e.overIdle = 0
	e.idleSinceSamp = e.samplesNow()
	limit := e.gear
	e.queueSTATUS(limit, true)
}

func (e *Engine) maybeIdleHangup() {
	if e.state != StateConnected {
		return
	}
	lim := e.cfg.IdleLimit
	if lim < 0 {
		return
	}
	idle := time.Duration(e.samplesNow()-e.idleHeardSamp) * time.Second / time.Duration(proto.SampleRate)
	if e.turn == turnHolder && idle >= lim {
		e.discWanted = true
		if !e.awaitAck && !e.rxLockHolding() && !e.rxOpen {
			e.sendDISC()
		}
		return
	}
	extra := time.Duration(proto.IdleListenExtraSec) * time.Second
	if e.turn == turnListener && idle >= lim+extra {
		e.dropSilentSession()
	}
}

func (e *Engine) maybeRepeatTurn() {
	if e.state != StateConnected {
		return
	}
	if e.turn == turnHanding && e.waitExpired() {
		e.endWait()
		if e.discWanted {
			e.sendDISC()
			return
		}
		e.clearRXPCM()
		e.queueControl(phy.ControlFrame{
			Type: proto.FrameOVER, Session: e.session, Seq: e.overTurn,
			SNR: int(e.snr), Gear: e.overGear, Extra: proto.ProtoVersion,
		})
		e.startWait(waitLong)
		return
	}
	if e.awaitStatus && e.waitExpired() {
		e.endWait()
		e.queueSTATUS(e.statusLimit, e.statusIdle)
		return
	}
	if e.turn == turnListener && e.discWanted && !e.rxLockHolding() {
		if e.samplesNow()-e.heardSamples >= msSamples(proto.LongWaitMs) {
			e.sendDISC()
		}
	}
}

func (e *Engine) maybePing() {
	if !e.pingWanted || e.state != StateConnected {
		return
	}
	if e.turn != turnHolder || e.awaitAck || e.awaitStatus || len(e.txPCM) > 0 {
		return
	}
	e.pingWanted = false
	e.queueControl(phy.ControlFrame{Type: proto.FramePING, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear), Extra: proto.ProtoVersion})
}

func (e *Engine) sendDISC() {
	e.discWanted = false
	e.state = StateDisconnecting
	e.discSince = e.now()
	e.discTries = 1
	e.txPCM = nil
	e.replyTX = false
	e.awaitAck = false
	e.awaitOver = false
	e.awaitStatus = false
	e.queueControl(phy.ControlFrame{
		Type: proto.FrameDISC, Session: e.session, Seq: 0,
		SNR: int(e.snr), Gear: byte(e.gear), BurstLen: (e.rxSeq + 1) & 15,
	})
}

func (e *Engine) confirmHandoffFromData(seq byte) bool {
	if e.turn != turnHanding {
		return false
	}
	if alreadyDelivered(e.rxSeq, seq) {
		return false
	}
	if seqDelta(seq, e.rxSeq+1) >= proto.MaxBurst {
		return false
	}
	e.becomeListener()
	return true
}
