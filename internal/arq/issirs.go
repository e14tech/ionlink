package arq

import (
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

type role int

const (
	roleNone role = iota
	roleISS
	roleIRS
)

func (e *Engine) maybeSendOver() {
	if e.state != StateConnected || e.role != roleISS {
		return
	}
	if e.awaitAck || e.outstanding() > 0 || len(e.txData) > 0 {
		return
	}
	if e.rxOpen || e.rxLockHolding() {
		return
	}
	if e.overSent || e.awaitOver {
		return
	}
	if len(e.txPCM) > 0 {
		return
	}
	// Hold OVER so the host can Write after CONNECTED. An 80 ms idle is
	// shorter than the paced harness drain and a real host scheduling gap,
	// which let ISS pass the token before the first payload was queued.
	if !e.hostQueued {
		if e.issAt.IsZero() {
			e.issAt = e.now()
			return
		}
		hold := 800 * time.Millisecond
		if e.live() && e.now().Sub(e.issAt) < hold {
			return
		}
		if !e.live() {
			e.overIdle++
			if e.overIdle < 4 {
				return
			}
		}
	} else if e.live() {
		if e.waitSince.IsZero() {
			e.waitSince = e.now()
			return
		}
		if e.now().Sub(e.waitSince) < 80*time.Millisecond {
			return
		}
	} else {
		e.overIdle++
		if e.overIdle < 2 {
			return
		}
	}
	e.overIdle = 0
	e.queueControl(phy.ControlFrame{Type: proto.FrameOVER, Session: e.session, SNR: int(e.snr), Gear: byte(e.gear)})
	e.overSent = true
	e.awaitOver = true
}

func (e *Engine) replyWaitDur() time.Duration {
	ctrl := time.Duration(phy.ControlSamples()) * time.Second / time.Duration(proto.SampleRate)
	turn := time.Duration(proto.TurnaroundMs) * time.Millisecond
	margin := time.Duration(proto.ReplyMarginMs) * time.Millisecond
	replyMax := ctrl
	if e.lastTXOver {
		g := e.incomingG
		if g < 0 {
			g = 0
		}
		replyMax = time.Duration(phy.FrameSamples(g)) * time.Second / time.Duration(proto.SampleRate)
		if gear0 := time.Duration(phy.FrameSamples(0)) * time.Second / time.Duration(proto.SampleRate); replyMax < gear0 {
			replyMax = gear0
		}
	}
	computed := turn + replyMax + margin
	if e.lastTXSamples > 0 && !e.txDone {
		air := time.Duration(e.lastTXSamples) * time.Second / time.Duration(proto.SampleRate)
		computed = air + turn + replyMax + margin
	}
	if e.cfg.ReplyWait > 0 && e.cfg.ReplyWait < 200*time.Millisecond {
		// Unit tests set a short ReplyWait as the intended turnaround.
		return e.cfg.ReplyWait
	}
	if e.cfg.ReplyWait > computed {
		return e.cfg.ReplyWait
	}
	if computed < 200*time.Millisecond {
		computed = 200 * time.Millisecond
	}
	return computed
}
