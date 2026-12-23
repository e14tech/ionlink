package arq

import (
	"math/rand"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

// A connected station that hears nothing valid must free itself.
func TestSilentSessionEnds(t *testing.T) {
	now := time.Unix(1000, 0)
	b := liveEngine(&now, "KE0BBB", 0, nil)
	b.handleControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: 5, Gear: 3, Extra: proto.ProtoVersion})
	start := now
	for b.State() == StateConnected && now.Sub(start) < 2*silentSession {
		if tx := b.PullTX(); len(tx) > 0 {
			now = now.Add(time.Duration(len(tx)) * time.Second / proto.SampleRate)
			b.NoteTXDone()
		}
		b.PushRX(make([]float64, 360))
		now = now.Add(30 * time.Millisecond)
	}
	if d := now.Sub(start); b.State() != StateDisc || d < 80*time.Second || d > 92*time.Second {
		t.Fatalf("state %s after %s", b.State(), d)
	}
}

// Audio heard before a resend can't answer the resend.
func TestResendDropsOldAudio(t *testing.T) {
	now := time.Unix(1000, 0)
	a := connectedCaller(&now)
	a.Write(make([]byte, 252))
	for i := 0; i < 200 && len(a.PullTX()) == 0; i++ {
		now = now.Add(30 * time.Millisecond)
	}
	a.NoteTXDone()
	nak := phy.EncodeControlBW(phy.ControlFrame{Type: proto.FrameNAK, Session: 9, Seq: a.burst[0].seq, Gear: 1}, 2300)
	// Complete but not yet searched when the reply timer runs out.
	a.rxPCM = append([]float64(nil), nak...)
	a.rxScanLen = len(a.rxPCM)
	now = now.Add(10 * time.Second)
	n := 0
	for i := 0; i < 200 && n == 0; i++ {
		n = len(a.PullTX())
		now = now.Add(30 * time.Millisecond)
	}
	if n == 0 {
		t.Fatal("no resend")
	}
	a.NoteTXDone()
	pushAudio(a, &now, make([]float64, 24000))
	if !a.awaitAck || a.gear != 3 {
		t.Fatalf("old NAK was used for the resend: awaitAck %v gear %d", a.awaitAck, a.gear)
	}
}

// The answer to our PING must never acknowledge data.
func TestPingAnswerIsNotAnAck(t *testing.T) {
	now := time.Unix(1000, 0)
	a := connectedCaller(&now)
	a.Write(make([]byte, 252))
	for i := 0; i < 200 && len(a.PullTX()) == 0; i++ {
		now = now.Add(30 * time.Millisecond)
	}
	b := liveEngine(&now, "KE0BBB", 0, nil)
	b.handleControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: 9, Gear: 3, Extra: proto.ProtoVersion})
	var ans phy.ControlFrame
	ok := false
	b.onControl = func(c phy.ControlFrame) { ans, ok = wireControl(c) }
	b.handleControl(phy.ControlFrame{Type: proto.FramePING, Session: 9, Seq: a.burst[0].seq + 1})
	if !ok || ans.Type != proto.FrameACK {
		t.Fatalf("no PING answer: %+v", ans)
	}
	before := len(a.burst)
	a.handleControl(ans)
	if len(a.burst) != before || !a.awaitAck {
		t.Fatalf("PING answer acknowledged data: %d of %d frames left", len(a.burst), before)
	}
}

// A reply decoded only by adding audio from before the resend must not let the
// sender re-cut its frames.
func TestCombinedNAKDoesNotRecut(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, NoCompress: true, Session: 9})
	a.Connect("KE0AAA", "KE0BBB")
	a.PullTX()
	a.handleControl(phy.ControlFrame{Type: proto.FrameCONACK, Session: 9, Gear: 3})
	a.Write(make([]byte, 252))
	a.PullTX()
	nak := phy.EncodeControlBW(phy.ControlFrame{Type: proto.FrameNAK, Session: 9, Seq: a.burst[0].seq, Gear: 1}, 2300)
	size := len(a.burst[0].air)
	a.rxLockDouble, a.rxLockPeak = true, 20
	for s := int64(1); s <= 200; s++ {
		rng := rand.New(rand.NewSource(s))
		noisy := func() ([]float64, []float64, bool) {
			y := append([]float64(nil), nak...)
			for i := range y {
				y[i] += rng.NormFloat64() * 1.2
			}
			llr, ok := phy.DemodControlLLRBW(y, 2300)
			if ok {
				_, alone := phy.DecodeControlFromLLR(llr)
				ok = !alone
			}
			return y, llr, ok
		}
		_, before, ok1 := noisy()
		after, llr, ok2 := noisy()
		if !ok1 || !ok2 {
			continue
		}
		a.clearCtrlChase()
		a.storeCtrlChase(before)
		sum := make([]float64, 216)
		for k := range sum {
			sum[k] = before[k] + llr[k]
		}
		if _, ok := phy.DecodeControlFromLLR(sum); !ok {
			continue
		}
		cf, _, ok := a.decodeControlSearch(after, 0, false)
		if !ok {
			t.Fatalf("seed %d: combined copies did not decode", s)
		}
		a.handleControl(cf)
		if a.awaitAck {
			t.Fatalf("seed %d: NAK ignored", s)
		}
		if len(a.burst[0].air) != size {
			t.Fatalf("seed %d: combined NAK re-cut %d-byte frames to %d", s, size, len(a.burst[0].air))
		}
		return
	}
	t.Fatal("no seed needed both copies")
}

// A station that is calling, or hanging up, must not take a stranger's call.
// It would send bytes meant for its own peer.
func TestConnectIgnoredUnlessIdle(t *testing.T) {
	for _, closing := range []bool{false, true} {
		now := time.Unix(1000, 0)
		a := connectedCaller(&now)
		if closing {
			a.Disconnect()
		} else {
			a = liveEngine(&now, "KE0AAA", 9, nil)
			a.Connect("KE0AAA", "KE0BBB")
			a.Write(make([]byte, 200))
		}
		want, queued := a.State(), len(a.txData)
		cf, ok := wireControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: 5, Gear: 3, Extra: proto.ProtoVersion})
		if !ok {
			t.Fatal("CONNECT did not decode")
		}
		a.handleControl(cf)
		if a.State() != want || a.session != 9 || len(a.txData) != queued {
			t.Fatalf("closing=%v: state %s session %d queued %d of %d", closing, a.State(), a.session, len(a.txData), queued)
		}
	}
}
