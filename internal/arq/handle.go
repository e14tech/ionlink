package arq

import (
	"time"

	"github.com/e14tech/ionlink/internal/proto"
)

func (e *Engine) maybeGear0() {
	// Weak-signal HF: start Gear 0 when the local SNR is below 0 dB.
	// CONNECT/CONACK no longer carry an SNR field. Invalid SNR leaves gear.
	if !e.snrValid && !e.holdSNROn {
		return
	}
	localWeak := e.snr < -6 && e.snr > -25
	if localWeak {
		e.gear = 0
		e.txGear = 0
	}
}

func (e *Engine) handleControl(cf ctrlFrame) bool {
	defer func() { e.staleCtrl = false }()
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
			if cf.Type == proto.FrameBREAK {
				e.clearPeerSig()
			} else {
				e.notePeerSig(cf)
			}
			e.handleAnswer(cf)
			return true
		}
		return false
	case proto.FramePING:
		return false
	case proto.FrameOVER:
		if e.state != StateConnected || cf.Session != e.session {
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
		e.storePeerSNR(cf)
		e.handleACKOVER(cf)
		return true
	case proto.FrameSTATUS:
		if e.state != StateConnected || cf.Session != e.session {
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
	if e.state == StateConnected {
		if cf.Session == e.session && e.turn == turnListener && e.turnN == 0 && !e.gotData && !e.sentData && e.seq == 0 && callsignsEqual(cf.From, e.peer) {
			e.heardValid()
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
	if cf.FirstGear >= 0 && cf.FirstGear <= proto.MaxGear {
		g := cf.FirstGear
		if e.cfg.Bandwidth == 500 && g > 2 {
			g = 2
		}
		e.gear = g
		e.txGear = g
	}
	e.maybeGear0()
	e.heardValid()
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

func (e *Engine) handleDISC(cf ctrlFrame) bool {
	echo := cf.Echo
	if e.state == StateDisc {
		if !echo && cf.Session == e.endedID && e.now().Before(e.endedTill) {
			e.session = cf.Session
			e.queueTurnaroundReply(ctrlFrame{Type: proto.FrameDISC, Session: cf.Session, Seq: e.discEchoSeq, Echo: true, Gear: byte(e.gear), Long: true, From: e.cfg.MyCall})
			e.session = 0
			return true
		}
		return false
	}
	if cf.Session != e.session {
		return false
	}
	e.heardValid()
	e.finishDeliveredFromPeer(cf.Seq)
	e.discEchoSeq = e.rxSeq + 1
	e.txPCM = nil
	e.replyTX = false
	e.txBurstUsers = 0
	sess := cf.Session
	e.endSession()
	e.endedID = sess
	e.endedTill = e.now().Add(teardownLimit)
	e.clearPeerSig()
	if !echo {
		e.session = sess
		e.queueTurnaroundReply(ctrlFrame{Type: proto.FrameDISC, Session: sess, Seq: e.discEchoSeq, Echo: true, Gear: byte(e.gear), Long: true, From: e.cfg.MyCall})
		e.session = 0
	}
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
