package arq

import (
	"math/rand"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestSNROverwriteAndIdleACK(t *testing.T) {
	e := New(Config{MyCall: "B", Session: 9})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnHolder)
	e.snr = -13
	before := e.recommendGear()
	cf, ok := wireControl(phy.ControlFrame{Type: proto.FrameACK, Session: 9, Seq: 1, SNR: 14, Gear: 3})
	if !ok {
		t.Fatal("ACK did not survive the wire")
	}
	e.handleControl(cf)
	if e.recommendGear() != before {
		t.Fatalf("peer SNR changed local gear from %d to %d", before, e.recommendGear())
	}
	if int(e.snr) != -13 {
		t.Fatalf("measured SNR became %.0f", e.snr)
	}
}

func TestReceiverStepDownDoesNotMutateOwnGear(t *testing.T) {
	e := New(Config{MyCall: "B", Session: 9, StartGear: 8})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnListener)
	e.gear, e.txGear, e.incomingG, e.snr = 8, 8, 3, 20
	for i := 0; i < 4; i++ {
		e.rxOpen, e.rxBurstKnown, e.rxBurstDecoded, e.rxLastLeft = true, true, true, 1
		e.closeRXBurst()
		if e.gear != 8 {
			t.Fatalf("NAK %d changed receiver sending gear to %d", i+1, e.gear)
		}
	}
}

func TestPrevBurstNDoesNotCauseEarlyReply(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	clk := func() time.Time { return now }
	rx := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 5, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	rx.state, rx.session = StateConnected, 7
	rx.setTurn(turnListener)
	rx.rxBurstKnown = false
	// A previous burst is received first so a leftover burst length cannot
	// make the next reply early.
	prev := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 5, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	prev.state, prev.session = StateConnected, 7
	prev.setTurn(turnHolder)
	prev.Write(payloadN(proto.MaxPayload(5), 1))
	if b0 := prev.PullTX(); len(b0) > 0 {
		rx.PushRX(b0)
		rx.PushRX(make([]float64, proto.SampleRate))
		_ = rx.PullTX()
	}
	tx := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 5, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	tx.state, tx.session = StateConnected, 7
	tx.setTurn(turnHolder)
	tx.Write(payloadN(proto.MaxPayload(5)*4, 3))
	b := tx.PullTX()
	if len(b) == 0 {
		t.Fatal("no burst")
	}
	fl := phy.FrameSamples(5)
	rng := rand.New(rand.NewSource(42))
	for i := proto.ChirpSamples; i < fl; i++ {
		b[i] = rng.NormFloat64() * 0.2
	}
	replyAt := -1.0
	for o := 0; o < len(b)+proto.SampleRate*3; o += 360 {
		c := make([]float64, 360)
		if o < len(b) {
			copy(c, b[o:])
		}
		rx.PushRX(c)
		if r := rx.PullTX(); len(r) > 0 {
			replyAt = float64(o) / 12000
			break
		}
		now = now.Add(30 * time.Millisecond)
	}
	if replyAt < 0 {
		t.Fatal("no reply")
	}
	if replyAt < float64(len(b))/12000 {
		t.Fatalf("reply at %.3f before burst end %.3f", replyAt, float64(len(b))/12000)
	}
}

func TestLostOVERRepeatsUntilHeard(t *testing.T) {
	l := specLink(t)
	if l.e[0].turn != turnHolder {
		t.Fatalf("after connect station 0 turn %v, want holder", l.e[0].turn)
	}
	dropped := 0
	l.drop = func(k, n int) bool {
		if k == 0 && dropped < 1 && len(l.pcm[0]) > 0 {
			if cf, ok := phy.DecodeControl(l.pcm[0]); ok && cf.Type == proto.FrameOVER {
				dropped++
				return true
			}
		}
		return false
	}
	pay := payloadN(12, 2)
	l.e[1].Write(pay)
	waitExact(t, l, 0, pay, 40)
	if dropped != 1 {
		t.Fatalf("dropped OVER %d times, want 1", dropped)
	}
}

func TestDISCClearsQueuedTX(t *testing.T) {
	now := time.Unix(1000, 0)
	a := liveEngine(&now, "KE0AAA", 9, nil)
	a.state, a.session = StateConnected, 9
	a.setTurn(turnHolder)
	a.Write(payloadN(20, 4))
	a.maybeSendData()
	if len(a.txPCM) == 0 {
		t.Fatal("expected queued txPCM")
	}
	cf, ok := wireControl(phy.ControlFrame{Type: proto.FrameDISC, Session: 9, Seq: 0, BurstLen: 1, Extra: proto.ProtoVersion})
	if !ok {
		t.Fatal("DISC did not decode")
	}
	a.handleControl(cf)
	if a.State() != StateDisc {
		t.Fatalf("state %s", a.State())
	}
	if len(a.txPCM) > 0 {
		if cf2, ok := phy.DecodeControl(a.txPCM); !ok || cf2.Type != proto.FrameDISC {
			t.Fatal("queued data audio was not cleared")
		}
	}
}

func TestOVEROnHolderDoesNotChangeGear(t *testing.T) {
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 5, Session: 9})
	b.state, b.session, b.gear, b.txGear = StateConnected, 9, 5, 5
	b.setTurn(turnHolder)
	b.turnN = 0
	cf, ok := wireControl(phy.ControlFrame{Type: proto.FrameOVER, Session: 9, Seq: 0, Gear: 2, Extra: proto.ProtoVersion})
	if !ok {
		t.Fatal("OVER did not decode")
	}
	b.handleControl(cf)
	if b.gear != 5 {
		t.Fatalf("repeated OVER changed gear to %d", b.gear)
	}
}

func TestACKOVERAndSTATUSSurviveWire(t *testing.T) {
	for _, ty := range []byte{proto.FrameACKOVER, proto.FrameSTATUS, proto.FrameOVER} {
		in := phy.ControlFrame{Type: ty, Session: 9, Seq: 17, SNR: 6, Gear: 3, Extra: proto.ProtoVersion}
		out, ok := wireControl(in)
		if !ok {
			t.Fatalf("type 0x%02x did not decode", ty)
		}
		if out.Type != ty || out.Seq != 17 || out.Gear != 3 {
			t.Fatalf("type 0x%02x changed: %+v", ty, out)
		}
	}
}

func TestHostPingSendsStatus(t *testing.T) {
	l := specLink(t)
	if l.e[0].turn != turnHolder {
		t.Fatal("station 0 should hold the turn")
	}
	// Let the post-connect busy hang expire on the sample clock.
	l.run(0.5)
	idle := l.e[0].idleHeardSamp
	if err := l.e[0].Ping(); err != nil {
		t.Fatal(err)
	}
	if l.e[0].idleHeardSamp != idle {
		t.Fatal("PING moved the idle limit")
	}
	pcm := l.e[0].PullTX()
	cf, ok := phy.DecodeControl(pcm)
	if !ok || cf.Type != proto.FrameSTATUS {
		t.Fatalf("host PING sent %+v", cf)
	}
	l.e[0].Write(payloadN(8, 1))
	if err := l.e[0].Ping(); err == nil {
		t.Fatal("PING should fail while data is queued")
	}
}

func TestGear3FrameOnHigherReceiver(t *testing.T) {
	for _, sit := range []int{4, 5, 8} {
		now := time.Unix(1000, 0)
		clk := func() time.Time { return now }
		tx := New(Config{MyCall: "A", Bandwidth: 2300, StartGear: 3, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
		rx := New(Config{MyCall: "B", Bandwidth: 2300, StartGear: sit, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
		tx.state, rx.state = StateConnected, StateConnected
		tx.setTurn(turnHolder)
		rx.setTurn(turnListener)
		tx.session, rx.session = 7, 7
		rx.ForceGear(sit)
		pay := payloadN(40, byte(sit))
		tx.ForceGear(3)
		tx.Write(pay)
		burst := tx.PullTX()
		if len(burst) == 0 {
			t.Fatalf("sit %d: no burst", sit)
		}
		for off := 0; off < len(burst)+proto.SampleRate; off += 360 {
			end := off + 360
			chunk := make([]float64, 360)
			if off < len(burst) {
				if end > len(burst) {
					end = len(burst)
				}
				copy(chunk, burst[off:end])
			}
			rx.PushRX(chunk)
			now = now.Add(30 * time.Millisecond)
			if rx.RxAvailable() >= len(pay) {
				break
			}
		}
		got := make([]byte, len(pay)+4)
		n := rx.Read(got)
		if n != len(pay) || string(got[:n]) != string(pay) {
			t.Fatalf("receiver on gear %d got %d bytes on the first gear 3 transmission", sit, n)
		}
	}
}

func TestOVERGearBeatsOldPoll(t *testing.T) {
	e := New(Config{MyCall: "B", Session: 9, StartGear: 3, NoCompress: true})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnListener)
	e.turnN = 0
	e.pollGear = 3
	e.Write(payloadN(20, 5))
	cf, ok := wireControl(phy.ControlFrame{Type: proto.FrameOVER, Session: 9, Seq: 1, Gear: 4, Extra: proto.ProtoVersion})
	if !ok {
		t.Fatal("OVER did not decode")
	}
	e.handleControl(cf)
	pcm := e.PullTX()
	if e.txGear != 4 || e.gear != 4 || gearFromAudio(pcm) != 4 {
		t.Fatalf("gear %d txGear %d audio %d, want 4 from OVER", e.gear, e.txGear, gearFromAudio(pcm))
	}
}
