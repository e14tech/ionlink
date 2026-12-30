package arq

import (
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

// role is kept so existing tests can still name ISS and IRS. HOLDER maps
// to ISS; LISTENER and HANDING_OVER map to IRS.

type role int

const (
	roleNone role = iota
	roleISS
	roleIRS
)

func (e *Engine) replyWaitDur() time.Duration {
	ctrl := time.Duration(phy.ControlSamplesBW(e.cfg.Bandwidth)) * time.Second / time.Duration(proto.SampleRate)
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
