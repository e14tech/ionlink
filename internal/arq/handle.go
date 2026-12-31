package arq

import (
	"time"

	"github.com/e14tech/ionlink/internal/proto"
)

func (e *Engine) firstChoiceSNR() (float64, bool) {
	if e.holdSNROn {
		return e.holdSNR, true
	}
	if e.snrValid {
		return e.snr, true
	}
	if e.ctrlSNRValid {
		return e.ctrlSNR, true
	}
	return 0, false
}

func (e *Engine) maybeGear0() {
	// First gear only: use local data SNR when valid, otherwise a valid
	// control-frame SNR. An invalid SNR leaves the gear unchanged.
	s, ok := e.firstChoiceSNR()
	if !ok {
		return
	}
	g := proto.ClampGear(e.recommendGearFromSNR(s), e.cfg.Bandwidth)
	e.gear = g
	e.txGear = g
}

func (e *Engine) handleControl(cf ctrlFrame) bool {
	defer func() { e.staleCtrl = false }()
	if cf.Type == ctrlID || cf.StationID {
		if !e.stationIDPasses(cf) {
			return false
		}
		if cf.Type == ctrlID && cf.Final {
			return e.handleFinalID(cf)
		}
		e.notePeerID()
		if cf.Type == ctrlID {
			return e.handleStandaloneID(cf)
		}
	}
	switch cf.Type {
	case proto.FrameCONNECT:
		return e.handleCONNECT(cf)
	case proto.FrameCONACK:
		return e.handleCONACK(cf)
	case ctrlRefuse:
		return e.handleRefusal(cf)
	case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK:
		if e.state == StateConnected && cf.Session == e.session {
			if e.turn == turnHanding {
				return false
			}
			if cf.Type == proto.FrameBREAK && e.turn == turnHolder && !e.awaitAck && !e.awaitStatus {
				return false
			}
			if cf.StationID && !e.awaitAck && !e.awaitStatus {
				return false
			}
			if cf.Type == proto.FrameBREAK {
				e.clearPeerSig()
			} else {
				e.notePeerSig(cf)
			}
			applied := e.handleAnswer(cf)
			if cf.StationID && !applied {
				return false
			}
			return true
		}
		return false
	case proto.FramePING:
		return false
	case proto.FrameOVER:
		if e.state != StateConnected || cf.Session != e.session {
			return false
		}
		if cf.StationID && !e.overTurnOK(cf) {
			return false
		}
		e.storePeerSNR(cf)
		e.clearPeerSig()
		e.handleOVER(cf)
		return true
	case proto.FrameACKOVER:
		if e.state != StateConnected || cf.Session != e.session {
			return false
		}
		if cf.StationID && (e.turn != turnHanding || cf.Seq != e.overTurn) {
			return false
		}
		e.storePeerSNR(cf)
		e.handleACKOVER(cf)
		return true
	case proto.FrameSTATUS:
		if e.state != StateConnected || cf.Session != e.session {
			return false
		}
		if cf.StationID && !e.statusTurnOK(cf) {
			return false
		}
		e.storePeerSNR(cf)
		e.handleSTATUS(cf)
		return true
	case proto.FrameDISC:
		return e.handleDISC(cf)
	}
	return false
}

func (e *Engine) handleCONNECT(cf ctrlFrame) bool {
	// Check order: not addressed to us or CQ (ignore); not idle or LISTEN OFF
	// (ignore); version != 9 (refuse 3); test_only (ignore); bandwidth.
	if !e.addressedToUs(cf.To) {
		return false
	}
	if e.radioFault || e.finalPending || e.finalOnAir {
		return false
	}
	if e.state == StateConnected {
		if cf.Session == e.session && e.turn == turnListener && e.turnN == 0 && !e.gotData && !e.sentData && e.seq == 0 && callsignsEqual(cf.From, e.peer) {
			e.heardValid()
			e.notePeerID()
			e.queueCONACK()
			return true
		}
		return false
	}
	if e.state != StateDisc || !e.cfg.Listen {
		// LISTEN OFF stays silent. While calling, connected or disconnecting,
		// ignore other calls.
		return false
	}
	if cf.Version != proto.ProtoVersion {
		e.queueRefusal(refuseVersion, cf.Session, cf.From)
		return true
	}
	if cf.TestOnly {
		return false
	}
	if bandwidthFromCode(cf.Bandwidth) != e.cfg.Bandwidth {
		e.queueRefusal(refuseBandwidth, cf.Session, cf.From)
		return true
	}
	if cf.Session == 0 {
		return false
	}
	e.clearDiscHold()
	if len(e.txData) > 0 {
		e.txData = nil
		e.emit("BUFFER 0")
	}
	e.resetSessionFields()
	e.session = cf.Session
	e.peer = cf.From
	e.state = StateConnected
	e.caller = false
	e.turnN = 0
	e.setTurn(turnListener)
	e.lastHeard = e.now()
	e.heardClock = e.now()
	e.heardSamples = e.samplesNow()
	e.idleHeardSamp = e.samplesNow()
	e.heardValid()
	e.notePeerID()
	e.queueCONACK()
	e.emit("CONNECTED " + e.cfg.MyCall)
	return true
}

func (e *Engine) handleCONACK(cf ctrlFrame) bool {
	if e.state != StateCalling || cf.Session != e.session {
		return false
	}
	if !e.addressedToUs(cf.To) || !callsignsEqual(cf.From, e.peer) {
		return false
	}
	if cf.Version != proto.ProtoVersion {
		return false
	}
	e.state = StateConnected
	e.lastHeard = e.now()
	e.heardClock = e.now()
	e.heardSamples = e.samplesNow()
	e.idleHeardSamp = e.samplesNow()
	e.caller = true
	e.turnN = 0
	e.setTurn(turnHolder)
	e.overIdle = 0
	e.callWait = 0
	e.waitSince = time.Time{}
	e.issAtSamp = e.samplesNow()
	e.hostQueued = len(e.txData) > 0
	e.incomingG = -1
	e.resetRXSession()
	if proto.GearActive(cf.FirstGear) {
		g := e.clampNamedGear(cf.FirstGear)
		e.gear = g
		e.txGear = g
	}
	e.maybeGear0()
	e.heardValid()
	e.notePeerID()
	e.disarmTimedReply()
	e.emit("CONNECTED " + e.peer)
	return true
}

func (e *Engine) handleRefusal(cf ctrlFrame) bool {
	if e.state != StateCalling || cf.Session != e.session {
		return false
	}
	if !e.addressedToUs(cf.To) || !callsignsEqual(cf.From, e.peer) {
		return false
	}
	e.endSession()
	e.emit("DISCONNECTED REFUSED " + refusalName(cf.Reason))
	return true
}

func (e *Engine) overTurnOK(cf ctrlFrame) bool {
	switch e.turn {
	case turnListener:
		return cf.Seq == e.turnN+1
	case turnHolder:
		return cf.Seq == e.turnN
	case turnHanding:
		return cf.Seq == e.overTurn+1
	}
	return false
}

func (e *Engine) statusTurnOK(cf ctrlFrame) bool {
	if e.turn == turnHanding && cf.Seq == e.overTurn {
		return true
	}
	return e.turn == turnListener && cf.Seq == e.turnN
}

func (e *Engine) handleStandaloneID(cf ctrlFrame) bool {
	if cf.Final {
		return e.handleFinalID(cf)
	}
	if e.state != StateConnected || cf.Session != e.session {
		return false
	}
	e.heardValid()
	if e.turn == turnHolder && (e.awaitAck || e.awaitStatus) {
		e.endWait()
		e.awaitAck = false
		waitingStatus := e.awaitStatus
		e.awaitStatus = false
		if e.outstanding() > 0 || waitingStatus {
			limit := e.statusLimit
			if limit == 0 {
				limit = e.gear
			}
			e.queueSTATUS(limit, e.statusIdle)
		}
	}
	return true
}

func (e *Engine) handleFinalID(cf ctrlFrame) bool {
	if cf.Version != proto.ProtoVersion {
		return false
	}
	if e.discHoldActive() {
		return false
	}
	if e.state == StateDisc && !e.finalPending {
		return false
	}
	if cf.Session != e.session && !(e.finalPending && cf.Session == e.finalSess) {
		return false
	}
	if e.state == StateConnected || e.state == StateDisconnecting || e.finalPending {
		if e.finalPending && e.finalReason == finalPeer {
			return true
		}
		delay := msSamples(proto.ReplyDelayMs)
		if e.finalPending {
			// Already waiting to send our own fade/abort/close ID: send it
			// after the reply delay instead of starting a second one.
			e.finalReady = e.samplesNow() + delay
			e.finalReason = finalPeer
			e.clearTXPCM()
			return true
		}
		e.beginFinalID(finalPeer, delay)
		return true
	}
	return false
}

func (e *Engine) handleDISC(cf ctrlFrame) bool {
	echo := cf.Echo
	if cf.From != "" && e.peer != "" && e.state != StateDisc && !callsignsEqual(cf.From, e.peer) {
		return false
	}
	if e.state == StateDisc {
		if !echo && e.discHoldActive() && cf.Session == e.endedID && (cf.From == "" || e.endedPeer == "" || callsignsEqual(cf.From, e.endedPeer)) {
			e.session = cf.Session
			e.queueTurnaroundReply(ctrlFrame{Type: proto.FrameDISC, Session: cf.Session, Seq: e.discEchoSeq, Echo: true, Gear: e.txWireGear(e.gear), Long: true, From: e.cfg.MyCall})
			e.session = 0
			return true
		}
		return false
	}
	if cf.Session != e.session {
		return false
	}
	if cf.StationID || cf.Long {
		e.notePeerID()
	}
	e.heardValid()
	e.finishDeliveredFromPeer(cf.Seq)
	e.discEchoSeq = e.rxSeq + 1
	e.clearTXPCM()
	e.replyTX = false
	e.txBurstUsers = 0
	sess := cf.Session
	peer := e.peer
	if cf.From != "" {
		peer = cf.From
	}
	e.endSession()
	e.clearPeerSig()
	if echo {
		e.emit("DISCONNECTED")
		return true
	}
	e.endedID = sess
	e.endedPeer = peer
	e.endedHoldArmed = true
	e.endedHoldOn = false
	e.session = sess
	e.queueTurnaroundReply(ctrlFrame{Type: proto.FrameDISC, Session: sess, Seq: e.discEchoSeq, Echo: true, Gear: e.txWireGear(e.gear), Long: true, From: e.cfg.MyCall})
	e.session = 0
	e.emit("DISCONNECTED")
	return true
}

func (e *Engine) storePeerSNR(cf ctrlFrame) {
	e.peerSNR = cf.SNR
	e.peerSNRValid = true
}

func (e *Engine) notePeerSig(cf ctrlFrame) {
	if cf.Type == proto.FrameNAK {
		return
	}
	if cf.APP == e.peerSig {
		return
	}
	e.peerSig = cf.APP
	if e.peerSig {
		e.emit("PEER_SIG ON")
	} else {
		e.emit("PEER_SIG OFF")
	}
}

func (e *Engine) clearPeerSig() {
	if e.peerSig {
		e.peerSig = false
		e.emit("PEER_SIG OFF")
	} else {
		e.peerSig = false
	}
}

// SetAppSig sets the APP flag sent in the next ACK, NAK or BREAK.
func (e *Engine) SetAppSig(on bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.appSig = on
}
