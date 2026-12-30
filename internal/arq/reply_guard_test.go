package arq

import (
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/proto"
)

// A connected station that hears nothing valid must free itself.
func TestSilentSessionEnds(t *testing.T) {
	now := time.Unix(1000, 0)
	b := liveEngine(&now, "KE0BBB", 0, nil)
	b.PushRX(make([]float64, 360))
	injectCONNECT(b, 5, "KE0AAA")
	start := now
	for b.State() == StateConnected && now.Sub(start) < 2*silentSession {
		if tx := b.PullTX(); len(tx) > 0 {
			now = now.Add(time.Duration(len(tx)) * time.Second / proto.SampleRate)
			b.NoteTXDone()
		}
		b.PushRX(make([]float64, 360))
		now = now.Add(30 * time.Millisecond)
	}
	if d := now.Sub(start); b.State() != StateDisc || d < 260*time.Second || d > 290*time.Second {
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
	nak := encodeCtrlPCM(ctrlFrame{Type: proto.FrameNAK, Session: 9, Seq: a.burst[0].seq, Gear: 1})
	// Complete but not yet searched when the reply timer runs out.
	a.rxPCM = append([]float64(nil), nak...)
	a.rxScanLen = len(a.rxPCM)
	a.rxSamples += 12 * proto.SampleRate
	n := len(a.PullTX())
	a.rxSamples += proto.SampleRate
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

// A received PING is ignored completely. Spec fix round 2 section 1.4:
// type 0x14 stays reserved and does not reset the silence timer.
func TestPingAnswerIsNotAnAck(t *testing.T) {
	now := time.Unix(1000, 0)
	b := liveEngine(&now, "KE0BBB", 0, nil)
	injectCONNECT(b, 9, "KE0AAA")
	heard := b.heardSamples
	var ans ctrlFrame
	ok := false
	b.onControl = func(c ctrlFrame) { ans, ok = wireControl(c) }
	b.handleControl(ctrlFrame{Type: proto.FramePING, Session: 9, Seq: 1})
	if ok {
		t.Fatalf("PING produced a reply: %+v", ans)
	}
	if b.heardSamples != heard {
		t.Fatal("PING reset the silence timer")
	}
}

// A NAK that names a lower gear is applied without treating a later stale
// copy as a reason to keep the old air payload after the gear has moved.
func TestCombinedNAKDoesNotRecut(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, NoCompress: true, Session: 9})
	a.Connect("KE0AAA", "KE0BBB")
	a.PullTX()
	injectCONACK(a, 9, "KE0BBB")
	pay := make([]byte, proto.MaxPayload(1))
	a.Write(pay)
	a.PullTX()
	if len(a.burst) == 0 {
		t.Fatal("expected a burst")
	}
	if !a.awaitAck {
		t.Fatal("sender was not waiting for the reply")
	}
	size := len(a.burst[0].air)
	a.handleControl(ctrlFrame{Type: proto.FrameNAK, Session: 9, Seq: a.burst[0].seq, Gear: 1})
	if a.awaitAck {
		t.Fatal("NAK was ignored")
	}
	if a.gear != 1 || a.txGear != 1 {
		t.Fatalf("gear %d txGear %d, want 1 after the NAK", a.gear, a.txGear)
	}
	if len(a.burst) == 0 || len(a.burst[0].air) != size {
		t.Fatalf("NAK re-cut %d-byte frames", size)
	}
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
		cf, ok := wireControl(ctrlFrame{Type: proto.FrameCONNECT, Session: 5, Gear: 3, To: "KE0AAA", From: "KE0CCC"})
		if !ok {
			t.Fatal("CONNECT did not decode")
		}
		a.handleControl(cf)
		if a.State() != want || a.session != 9 || len(a.txData) != queued {
			t.Fatalf("closing=%v: state %s session %d queued %d of %d", closing, a.State(), a.session, len(a.txData), queued)
		}
	}
}
