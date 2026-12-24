package arq

import (
	"bytes"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestBytesStayWithIntendedStation(t *testing.T) {
	secret := []byte("bytes for KE0BBB only")

	t.Run("late write after hangup", func(t *testing.T) {
		l := newAudioLink()
		l.connect(t)
		l.e[1].Disconnect()
		if !l.bothIdle(15) {
			t.Fatalf("hang-up left %s / %s", l.e[0].State(), l.e[1].State())
		}
		if n := l.e[0].Write(secret); n != 0 || l.e[0].Buffer() != 0 {
			t.Fatalf("late write accepted %d, buffer %d", n, l.e[0].Buffer())
		}
		l.e[1] = liveEngine(&l.now, "KE0CCC", 0, nil)
		l.e[0].cfg.Session = 55
		l.e[0].Connect("KE0AAA", "KE0CCC")
		l.run(20)
		got := make([]byte, 200)
		k := l.e[1].Read(got)
		if bytes.Contains(got[:k], secret) {
			t.Fatalf("third station received %q", got[:k])
		}
	})

	t.Run("old burst next session", func(t *testing.T) {
		a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, NoCompress: true, MaxRetry: 1, Session: 9})
		a.Connect("KE0AAA", "KE0BBB")
		a.PullTX()
		a.handleControl(phy.ControlFrame{Type: proto.FrameCONACK, Session: 9, Gear: 3})
		a.Write(bytes.Repeat([]byte("x"), 252))
		for i := 0; i < 20 && a.State() == StateConnected; i++ {
			a.PullTX()
			if a.awaitAck && len(a.burst) > 0 {
				a.handleControl(phy.ControlFrame{Type: proto.FrameNAK, Session: 9, Seq: a.burst[0].seq, Gear: 3})
			}
		}
		if a.State() == StateConnected {
			t.Fatal("NAK limit did not end the session")
		}
		a.cfg.Session = 10
		if err := a.Connect("KE0AAA", "KE0CCC"); err != nil {
			t.Fatal(err)
		}
		a.PullTX()
		a.handleControl(phy.ControlFrame{Type: proto.FrameCONACK, Session: 10, Gear: 3})
		if a.Buffer() != 0 || len(a.burst) != 0 {
			t.Fatalf("old bytes survived: buffer %d burst %d", a.Buffer(), len(a.burst))
		}
	})

	t.Run("stranger while calling", func(t *testing.T) {
		for _, sess := range []byte{77, 9} {
			now := time.Unix(1000, 0)
			a := liveEngine(&now, "KE0AAA", 9, nil)
			a.Connect("KE0AAA", "KE0BBB")
			if n := a.Write(bytes.Repeat([]byte("q"), 200)); n != 200 {
				t.Fatalf("queued %d", n)
			}
			tx := a.PullTX()
			now = now.Add(time.Duration(len(tx)) * time.Second / proto.SampleRate)
			a.NoteTXDone()
			f := phy.EncodeControlBW(phy.ControlFrame{Type: proto.FrameCONNECT, Session: sess, Gear: 3, Extra: proto.ProtoVersion}, 2300)
			x := append(append(make([]float64, 6000), f...), make([]float64, 12000)...)
			for p := 0; p+360 <= len(x); p += 360 {
				a.PushRX(x[p : p+360])
				now = now.Add(30 * time.Millisecond)
			}
			if a.State() != StateCalling || a.session != 9 || a.Buffer() != 200 {
				t.Fatalf("stranger %d: state %s session %d queued %d", sess, a.State(), a.session, a.Buffer())
			}
		}
	})
}
