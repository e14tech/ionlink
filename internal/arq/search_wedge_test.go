package arq

import (
	"math/rand"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func pushAudio(a *Engine, now *time.Time, x []float64) {
	for len(x) > 0 {
		n := 360
		if n > len(x) {
			n = len(x)
		}
		a.PushRX(x[:n])
		x = x[n:]
		*now = now.Add(30 * time.Millisecond)
	}
}

func connectedCaller(now *time.Time) *Engine {
	a := liveEngine(now, "KE0AAA", 9, nil)
	a.Connect("KE0AAA", "KE0BBB")
	a.PullTX()
	a.NoteTXDone()
	a.handleControl(phy.ControlFrame{Type: proto.FrameCONACK, Session: 9, Gear: 3})
	return a
}

func TestSearchDecodesAfterLongBuffer(t *testing.T) {
	for s := 0; s < 8; s++ {
		rng := rand.New(rand.NewSource(int64(s + 1)))
		now := time.Unix(1000, 0)
		a := connectedCaller(&now)
		a.Write(make([]byte, 252))
		for i := 0; i < 200 && len(a.PullTX()) == 0; i++ {
			now = now.Add(30 * time.Millisecond)
		}
		a.NoteTXDone()
		buf := make([]float64, 40000)
		for k := range buf {
			buf[k] = 0.01 * rng.NormFloat64()
		}
		frame := phy.EncodeControlBW(phy.ControlFrame{Type: proto.FrameNAK, Session: 9, Seq: 1, Gear: 1}, 2300)
		copy(buf[len(buf)-4000-rng.Intn(3000):], frame)
		a.rxPCM = buf
		a.rxScanLen = 0
		a.rxLock = false
		q := make([]float64, 6000)
		for k := range q {
			q[k] = 0.01 * rng.NormFloat64()
		}
		x := append(append(append([]float64{}, q...), frame...), make([]float64, 36000)...)
		got := false
		for p := 0; p+360 <= len(x) && !got; p += 360 {
			pushAudio(a, &now, x[p:p+360])
			if a.rxLock || !a.awaitAck {
				got = true
			}
		}
		if !got {
			t.Fatalf("seed %d: clean control frame was not decoded", s+1)
		}
	}
}

// A clean NAK must decode before the reply wait runs out, even when the last
// scan length is left over from a longer buffer.
func TestLateNAKStillDecodes(t *testing.T) {
	for _, stale := range []int{20000, 32000, 48000} {
		now := time.Unix(1000, 0)
		a := connectedCaller(&now)
		a.Write(make([]byte, 252))
		for i := 0; i < 200 && len(a.PullTX()) == 0; i++ {
			now = now.Add(30 * time.Millisecond)
		}
		now = now.Add(2 * time.Second)
		a.NoteTXDone()
		a.rxScanLen = stale
		nak := phy.EncodeControlBW(phy.ControlFrame{Type: proto.FrameNAK, Session: 9, Seq: a.burst[0].seq, Gear: 1}, 2300)
		pushAudio(a, &now, append(make([]float64, 1200), nak...))
		for i := 0; i < 200 && a.gear != 1; i++ {
			pushAudio(a, &now, make([]float64, 360))
			if a.gear != 1 && len(a.PullTX()) > 0 {
				t.Fatalf("rxScanLen=%d: resent before the NAK decoded", stale)
			}
		}
		if a.gear != 1 {
			t.Fatalf("rxScanLen=%d: NAK never decoded", stale)
		}
	}
}
