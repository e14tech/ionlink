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

// maxPauseSamples is long enough for a long control lock hold (9.204 s) and
// the longest in-band data frame plus RXLockSlackMs.
const maxPauseSamples = 20 * proto.SampleRate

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
	return e.turn == turnHolder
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
	e.rxBurstKnown = false
	e.queueControl(ctrlFrame{
		Type: proto.FrameOVER, Session: e.session, Seq: e.overTurn,
		SNR: int(e.snr), Gear: e.overGear,
	})
	e.overSent = true
	e.awaitOver = true
	e.setTurn(turnHanding)
	e.clearBurstRX()
	e.clearPreBurst()
}

func (e *Engine) queueACKOVER(turn byte) {
	e.queueTurnaroundReply(ctrlFrame{
		Type: proto.FrameACKOVER, Session: e.session, Seq: turn,
		SNR: int(e.snr), Gear: byte(e.recommendGear()),
	})
	e.clearAfterReply()
}

func (e *Engine) queueSTATUS(limit int, idle bool) {
	if e.discWanted {
		return
	}
	if limit < 0 {
		limit = 0
	}
	if limit > proto.MaxGear {
		limit = proto.MaxGear
	}
	e.queueControl(ctrlFrame{
		Type: proto.FrameSTATUS, Session: e.session, Seq: e.turnN,
		SNR: int(e.snr), Gear: byte(limit),
	})
	e.awaitStatus = true
	e.statusLimit = limit
	e.statusIdle = idle
	e.awaitAck = true
}

func (e *Engine) armWait(k waitKind) {
	e.waitKind = k
	e.waitArmed = true
	e.waitElapsed = 0
	e.waitPaused = 0
	e.waitLastSamp = e.samplesNow()
	e.jitterLeft = 0
	if k == waitShort {
		e.waitNeed = int64(shortCtrlSamples()) + msSamples(proto.ShortWaitExtraMs)
	} else {
		e.waitNeed = msSamples(proto.LongWaitMs)
	}
	if e.state == StateConnected && e.lastPeerIDSet && e.samplesNow()-e.lastPeerID >= secSamples(proto.IDRoomSec) {
		room := msSamples(proto.IDRoomWaitMs)
		if room > e.waitNeed {
			e.waitNeed = room
		}
	}
	e.armTimedReply()
}

func (e *Engine) advanceWait() {
	if e.waitKind == waitNone || !e.waitArmed {
		return
	}
	now := e.samplesNow()
	delta := now - e.waitLastSamp
	if delta < 0 {
		delta = 0
	}
	e.waitLastSamp = now
	paused := e.rxLockHolding() || e.rxOpen
	if paused {
		room := int64(maxPauseSamples) - e.waitPaused
		if room < 0 {
			room = 0
		}
		if delta <= room {
			e.waitPaused += delta
			return
		}
		e.waitPaused += room
		delta -= room
	}
	e.waitElapsed += delta
}

func (e *Engine) waitExpired() bool {
	if e.waitKind == waitNone || !e.waitArmed {
		return false
	}
	e.advanceWait()
	if e.rxLockHolding() || e.rxOpen {
		return false
	}
	if e.waitElapsed < e.waitNeed {
		return false
	}
	if e.jitterLeft == 0 {
		e.jitterLeft = e.retryJitterSamples()
		e.waitElapsed = 0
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
	e.waitElapsed = 0
	e.waitPaused = 0
	e.jitterLeft = 0
	e.waitArmed = false
	e.disarmTimedReply()
}

func (e *Engine) cancelQueuedReply() {
	if e.replyTX {
		e.clearTXPCM()
		e.replyTX = false
		e.replyReadySamp = 0
	}
	e.clearBurstRX()
}

func (e *Engine) clearAfterReply() {
	e.clearRXPCM()
	e.setRXLock(false)
	e.rxScanLen = 0
	e.rxPendLen = 0
	e.rxTriedLen = 0
	e.rxWaitLen = 0
	e.rxBurstKnown = false
}

func (e *Engine) becomeListener() {
	e.turnN = e.overTurn
	e.setTurn(turnListener)
	e.clearBurstRX()
	e.clearPreBurst()
	e.clearPeerSig()
	e.awaitOver = false
	e.overSent = false
	e.awaitAck = false
	e.awaitStatus = false
	e.statusHost = false
	e.endWait()
}

func (e *Engine) becomeHolder(turn byte) {
	e.turnN = turn
	e.setTurn(turnHolder)
	e.awaitOver = false
	e.overSent = false
	e.overIdle = 0
	e.sentThisTurn = false
	e.issAtSamp = e.samplesNow()
	e.hostQueued = len(e.txData) > 0
	e.idleStatusN = 0
	e.idleSinceSamp = e.samplesNow()
	e.endWait()
	e.pollGear = -1
	e.clearBurstRX()
	e.clearPreBurst()
}

func (e *Engine) firstBurstSamples(gear int) int {
	n := e.burstLimit()
	if e.cfg.Bandwidth == 500 && n > 2 {
		n = 2
	}
	return n * phy.FrameSamples(gear)
}

func (e *Engine) takeOVERAsHolder(cf ctrlFrame) {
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
	if e.idDue() {
		e.queueACKOVER(e.turnN)
		return
	}
	if len(e.txData) > 0 || e.burstOpen() {
		if e.firstBurstSamples(e.gear) > int(msSamples(proto.FirstTXMaxMs)) {
			e.queueACKOVER(e.turnN)
			return
		}
		e.maybeSendData()
		return
	}
	e.queueACKOVER(e.turnN)
}

func (e *Engine) handleOVER(cf ctrlFrame) {
	if e.state != StateConnected || cf.Session != e.session {
		return
	}
	switch e.turn {
	case turnListener:
		if cf.Seq != e.turnN+1 {
			return
		}
		e.heardValid()
		e.takeOVERAsHolder(cf)
	case turnHolder:
		if cf.Seq != e.turnN {
			return
		}
		e.heardValid()
		if e.awaitStatus {
			e.clearTXPCM()
			e.txBurstUsers = 0
			e.queueSTATUS(e.statusLimit, e.statusIdle)
			return
		}
		if e.outstanding() > 0 {
			e.clearTXPCM()
			e.txBurstUsers = 0
			e.awaitAck = false
			e.ackWait = 0
			e.rxExpectGear = -1
			e.retries++
			e.endWait()
			e.handleNoAnswer()
			if !e.awaitStatus && e.state == StateConnected {
				e.maybeSendData()
			}
			return
		}
		e.queueACKOVER(e.turnN)
	case turnHanding:
		if cf.Seq == e.overTurn+1 {
			e.heardValid()
			e.takeOVERAsHolder(cf)
		}
	}
}

func (e *Engine) handleACKOVER(cf ctrlFrame) {
	if e.state != StateConnected || cf.Session != e.session {
		return
	}
	if e.turn != turnHanding || cf.Seq != e.overTurn {
		return
	}
	e.heardValid()
	e.becomeListener()
}

func (e *Engine) handleSTATUS(cf ctrlFrame) {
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

func (e *Engine) answerSTATUS(cf ctrlFrame) {
	if e.discWanted {
		e.sendDISC()
		return
	}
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
	lastG := e.lastDecodedG
	if lastG < 0 {
		lastG = e.incomingG
	}
	if lastG >= 0 && rec < lastG {
		e.rxHARQ = map[byte]*fec.HARQBuffer{}
		e.rxGuessed = map[byte]bool{}
		e.rxHARQLeft = map[byte]int{}
	}
	if rec <= 2 {
		e.rxHold = map[byte][]byte{}
		e.rxHARQ = map[byte]*fec.HARQBuffer{}
		e.rxGuessed = map[byte]bool{}
		e.rxHARQLeft = map[byte]int{}
		sack = 0
	}
	typ := proto.FrameACK
	if len(e.txData) > 0 {
		typ = proto.FrameBREAK
	}
	e.queueTurnaroundReply(ctrlFrame{
		Type: byte(typ), Session: e.session, Seq: base, SACK: sack,
		SNR: int(e.snr), Gear: byte(rec),
	})
	e.clearAfterReply()
}

func (e *Engine) heardValid() {
	e.lastHeard = e.now()
	e.heardClock = e.now()
	e.heardSamples = e.samplesNow()
}

func (e *Engine) maybeSendOver() {
	if e.state != StateConnected || e.turn != turnHolder {
		return
	}
	if e.discWanted || e.awaitAck || e.awaitStatus || e.outstanding() > 0 || len(e.txData) > 0 || e.burstOpen() {
		return
	}
	if e.rxOpen || e.rxLockHolding() || len(e.txPCM) > 0 {
		return
	}
	if e.sentThisTurn {
		e.queueOVER()
		return
	}
	if e.caller && e.turnN == 0 && !e.overSent {
		hold := msSamples(proto.OverHoldMs)
		if e.live() {
			if e.samplesNow()-e.issAtSamp < hold {
				return
			}
		} else {
			e.overIdle++
			if e.overIdle < 4 {
				return
			}
		}
		e.queueOVER()
	}
}

func (e *Engine) maybeIdleStatus() {
	if e.state != StateConnected || e.turn != turnHolder {
		return
	}
	if e.discWanted || e.awaitAck || e.awaitStatus || e.outstanding() > 0 || len(e.txData) > 0 || e.burstOpen() {
		return
	}
	if e.rxOpen || e.rxLockHolding() || len(e.txPCM) > 0 {
		return
	}
	if e.caller && e.turnN == 0 && !e.sentThisTurn && !e.overSent {
		return
	}
	idleFor := e.samplesNow() - e.idleSinceSamp
	need := msSamples(proto.IdleStatusPeriodMs)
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
	e.queueSTATUS(e.gear, true)
}

func (e *Engine) maybeIdleHangup() {
	if e.state != StateConnected {
		return
	}
	lim := e.cfg.IdleLimit
	if lim < 0 {
		return
	}
	if lim == 0 {
		lim = time.Duration(proto.IdleLimitSec) * time.Second
	}
	idleSamp := e.samplesNow() - e.idleHeardSamp
	limSamp := int64(lim) * int64(proto.SampleRate) / 1e9
	if e.turn == turnHolder && idleSamp >= limSamp {
		e.discWanted = true
		if !e.awaitAck && !e.rxLockHolding() && !e.rxOpen {
			e.sendDISC()
		}
		return
	}
	extra := secSamples(proto.IdleListenExtraSec)
	if e.turn == turnListener && idleSamp >= limSamp+extra {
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
		e.queueControl(ctrlFrame{
			Type: proto.FrameOVER, Session: e.session, Seq: e.overTurn,
			SNR: int(e.snr), Gear: e.overGear,
		})
		return
	}
	if e.awaitStatus && e.waitExpired() {
		e.endWait()
		if e.discWanted {
			e.sendDISC()
			return
		}
		e.queueSTATUS(e.statusLimit, e.statusIdle)
		return
	}
}

func (e *Engine) maybeListenerDISC() {
	if !e.discWanted || e.turn != turnListener {
		return
	}
	if e.rxLockHolding() {
		e.discQuietSamp = e.samplesNow()
		e.discJitterOn = false
		return
	}
	if e.discQuietSamp == 0 {
		e.discQuietSamp = e.samplesNow()
	}
	// The 7 s quiet wait applies only before the random delay starts. Once the
	// delay is running, discQuietSamp marks its start, so checking 7 s again
	// here would double the wait.
	if !e.discJitterOn && e.samplesNow()-e.discQuietSamp < msSamples(proto.ListenerNoLockMs) {
		return
	}
	if !e.discJitterOn {
		e.discJitter = e.retryJitterSamples()
		e.discJitterOn = true
		e.discQuietSamp = e.samplesNow()
		if e.discJitter == 0 {
			e.sendDISC()
		}
		return
	}
	if e.samplesNow()-e.discQuietSamp >= e.discJitter {
		e.sendDISC()
	}
}

func (e *Engine) sendDISC() {
	e.endWait()
	e.discWanted = false
	e.state = StateDisconnecting
	e.discSince = e.now()
	e.discSinceSamp = e.samplesNow()
	e.discTries = 1
	e.clearTXPCM()
	e.txBurstUsers = 0
	e.replyTX = false
	e.awaitAck = false
	e.awaitOver = false
	e.awaitStatus = false
	e.statusHost = false
	e.connWaitSamp = e.samplesNow()
	e.clearBurstRX()
	e.queueDISC(false)
	e.armTimedReply()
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
