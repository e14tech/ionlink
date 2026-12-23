package arq

import (
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestHangupDISCCounts(t *testing.T) {
	cases := []struct {
		name string
		want int
	}{
		{"normal", 2},
		{"called hangs up", 2},
		{"first DISC lost", 3},
		{"first echo lost", 4},
		{"both at once", 8},
		{"both 0.3 s apart", 8},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := newAudioLink()
			l.connect(t)
			l.n = [2]int{}
			l.sent, l.from = nil, nil
			switch c.name {
			case "first DISC lost":
				l.drop = func(k, n int) bool { return k == 0 && n == 1 }
			case "first echo lost":
				l.drop = func(k, n int) bool { return k == 1 && n == 1 }
			}
			if c.name == "called hangs up" {
				l.e[1].Disconnect()
			} else {
				l.e[0].Disconnect()
			}
			if c.name == "both 0.3 s apart" {
				l.run(0.3)
			}
			if len(c.name) >= 4 && c.name[:4] == "both" {
				l.e[1].Disconnect()
			}
			if !l.bothIdle(60) {
				t.Fatalf("still %s / %s", l.e[0].State(), l.e[1].State())
			}
			got := countDISC(l.sent)
			if c.want < 8 && got != c.want {
				t.Fatalf("DISC frames %d, want %d", got, c.want)
			}
			if got > c.want {
				t.Fatalf("DISC frames %d, want at most %d", got, c.want)
			}
			if l.e[0].State() != StateDisc || l.e[1].State() != StateDisc {
				t.Fatalf("ended %s / %s", l.e[0].State(), l.e[1].State())
			}
		})
	}
}

func TestHangupNoPeerEnds(t *testing.T) {
	for _, called := range []bool{false, true} {
		now := time.Unix(1000, 0)
		a := liveEngine(&now, "KE0AAA", 9, nil)
		if called {
			a.handleControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: 9, Gear: 3, Extra: proto.ProtoVersion})
		} else {
			a.Connect("KE0AAA", "KE0BBB")
			a.PullTX()
			a.NoteTXDone()
			a.handleControl(phy.ControlFrame{Type: proto.FrameCONACK, Session: 9, Gear: 3})
		}
		for i := 0; i < 100; i++ {
			if len(a.PullTX()) > 0 {
				now = now.Add(time.Second)
				a.NoteTXDone()
			}
			now = now.Add(30 * time.Millisecond)
		}
		a.PushRX(make([]float64, 360))
		a.Disconnect()
		start := now
		sent := 0
		limit := 30*time.Second + 2*time.Second
		for a.State() != StateDisc && now.Sub(start) < limit+time.Second {
			if tx := a.PullTX(); len(tx) > 0 {
				if cf, ok := phy.DecodeControl(tx); ok && cf.Type == proto.FrameDISC {
					sent++
				}
				now = now.Add(time.Duration(len(tx)) * time.Second / proto.SampleRate)
				a.NoteTXDone()
			}
			a.PushRX(make([]float64, 360))
			now = now.Add(30 * time.Millisecond)
		}
		if a.State() != StateDisc {
			t.Fatalf("called=%v still %s after %s", called, a.State(), now.Sub(start))
		}
		if now.Sub(start) > limit {
			t.Fatalf("called=%v teardown took %s", called, now.Sub(start))
		}
		if sent > 4 {
			t.Fatalf("called=%v sent %d DISC frames", called, sent)
		}
	}
}
