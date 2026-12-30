package arq

import (
	"bytes"
	"math/rand"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func spoilBody(pcm []float64, from, to int) []float64 {
	out := append([]float64(nil), pcm...)
	if to > len(out) {
		to = len(out)
	}
	for i := from; i < to; i++ {
		out[i] = 0
	}
	return out
}

func feedLive(rx *Engine, now *time.Time, audio []float64) {
	for i := 0; i < len(audio); i += 360 {
		c := make([]float64, 360)
		copy(c, audio[i:min(i+360, len(audio))])
		rx.PushRX(c)
		*now = now.Add(30 * time.Millisecond)
	}
}

// R1. Fails if a second 500 Hz call after BW500 sends the first burst on gear 3.
func TestSecondCall500HzStartsAtGear2(t *testing.T) {
	now := time.Unix(1000, 0)
	a := liveEngine(&now, "KE0AAA", 9, nil)
	b := liveEngine(&now, "KE0BBB", 0, nil)
	a.SetBandwidth(500)
	b.SetBandwidth(500)
	if err := a.Connect("KE0AAA", "KE0BBB"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 400 && (a.State() != StateConnected || b.State() != StateConnected); i++ {
		if tx := a.PullTX(); len(tx) > 0 {
			b.PushRX(tx)
			a.NoteTXDone()
		}
		if tx := b.PullTX(); len(tx) > 0 {
			a.PushRX(tx)
			b.NoteTXDone()
		}
		a.PushRX(make([]float64, 360))
		b.PushRX(make([]float64, 360))
		now = now.Add(30 * time.Millisecond)
	}
	if a.State() != StateConnected {
		t.Fatal("500 Hz call did not connect")
	}
	pay := payloadN(12, 1)
	a.Write(pay)
	var burst []float64
	for i := 0; i < 40 && len(burst) == 0; i++ {
		a.PushRX(make([]float64, 360))
		burst = a.PullTX()
		now = now.Add(30 * time.Millisecond)
	}
	g := gearFromAudio(burst)
	if g < 0 || g > 2 {
		t.Fatalf("first 500 Hz burst gear %d, want 2 or lower", g)
	}
}

// S3. Fails if a 1200-sample live read after a failed frame throws away the next frame.
func TestLiveStallKeepsFollowingFrame(t *testing.T) {
	now := time.Unix(1000, 0)
	clk := func() time.Time { return now }
	tx := New(Config{MyCall: "A", Bandwidth: 2300, StartGear: 5, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	rx := New(Config{MyCall: "B", Bandwidth: 2300, StartGear: 5, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	tx.state, rx.state = StateConnected, StateConnected
	tx.setTurn(turnHolder)
	rx.setTurn(turnListener)
	tx.session, rx.session = 7, 7
	pay := payloadN(proto.MaxPayload(5)*2, 3)
	tx.Write(pay)
	burst := tx.PullTX()
	one := phy.FrameSamples(5)
	if len(burst) < 2*one {
		t.Fatal("need two frames")
	}
	// 0.3 s lead silence keeps the burst away from absolute sample 0.
	feedLive(rx, &now, make([]float64, 3600))
	bad := spoilBody(burst, proto.ChirpSamples, one)
	rx.PushRX(bad[:one])
	rx.PushRX(bad[one : one+1200])
	feedLive(rx, &now, append(bad[one+1200:], make([]float64, proto.SampleRate)...))
	want2 := pay[proto.MaxPayload(5):]
	got := make([]byte, len(pay)+4)
	n := rx.Read(got)
	ok := n >= len(want2) && bytes.Contains(got[:n], want2)
	if !ok {
		// Seq 1 was spoiled, so in-order delivery holds seq 2 in rxHold.
		for _, v := range rx.rxHold {
			if bytes.Equal(v, want2) {
				ok = true
			}
		}
	}
	if !ok {
		t.Fatalf("frame 2 was not kept after the live stall (read=%d, hold=%d)", n, len(rx.rxHold))
	}
}

// S4. Fails if STATUS leaves the previous receive burst active.
func TestCancelQueuedReplyClearsBurst(t *testing.T) {
	e := New(Config{MyCall: "B", Session: 9, StartGear: 5})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnListener)
	e.rxBurstActive = true
	e.rxPendSoft = []softPend{{at: 1, gear: 5, llr: []float64{1}, peak: 40}}
	e.rxBurstList = []byte{1}
	e.rxBurstGear = 5
	e.rxBurstDecoded = true
	e.handleControl(phy.ControlFrame{Type: proto.FrameSTATUS, Session: 9, Seq: 0, Gear: 5, Extra: proto.ProtoVersion})
	if e.rxBurstActive || len(e.rxPendSoft) != 0 || len(e.rxBurstList) != 0 || e.rxBurstGear != -1 || e.rxBurstDecoded {
		t.Fatalf("burst leftover active=%v pend=%d list=%d gear=%d decoded=%v", e.rxBurstActive, len(e.rxPendSoft), len(e.rxBurstList), e.rxBurstGear, e.rxBurstDecoded)
	}
}

// N6. Fails if a clean frame is missed because the receiver sits on another gear.
func TestCleanFrameEveryGearPair(t *testing.T) {
	check := func(bw int, gears []int) {
		for _, send := range gears {
			p := payloadN(proto.MaxPayload(send), byte(send+1))
			f := phy.EncodeDataFrame(send, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1, Gear: byte(send)}, p)
			for _, sit := range gears {
				now := time.Unix(1000, 0)
				rx := New(Config{MyCall: "B", Bandwidth: bw, Listen: true, StartGear: sit, Session: 9, LiveTiming: true, Now: func() time.Time { return now }, NoCompress: true, IdleLimit: -1})
				rx.state, rx.session = StateConnected, 9
				rx.gear, rx.txGear = sit, sit
				rx.setTurn(turnListener)
				audio := append(append([]float64{}, f...), make([]float64, 24000)...)
				got := searchFeed(rx, &now, audio, 1e-4, nil)
				if !bytes.Equal(got, p) {
					t.Fatalf("%d Hz send %d sit %d got %d bytes", bw, send, sit, len(got))
				}
			}
		}
	}
	// 2300 Hz receivers hear gears 0-2 on the 500 Hz chirp: 9 by 9 = 81 pairs.
	check(2300, []int{0, 1, 2, 3, 4, 5, 6, 7, 8})
	check(500, []int{0, 1, 2})
}

// N7. Fails if a spoiled first frame costs the later frames.
func TestSpoiledFirstKeepsLaterFrames(t *testing.T) {
	for _, sit := range []int{3, 5} {
		for _, fade := range []bool{false, true} {
			now := time.Unix(1000, 0)
			clk := func() time.Time { return now }
			tx := New(Config{MyCall: "A", Bandwidth: 2300, StartGear: 5, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
			rx := New(Config{MyCall: "B", Bandwidth: 2300, StartGear: sit, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
			tx.state, rx.state = StateConnected, StateConnected
			tx.setTurn(turnHolder)
			rx.setTurn(turnListener)
			tx.session, rx.session = 7, 7
			rx.gear, rx.txGear = sit, sit
			n := proto.DefaultBurst(5)
			pay := payloadN(proto.MaxPayload(5)*n, 4)
			tx.Write(pay)
			burst := tx.PullTX()
			one := phy.FrameSamples(5)
			bad := spoilBody(burst, proto.ChirpSamples, one)
			if fade {
				// A 0.05 fade alone still decodes frame 1, so add noise on top of
				// the fade to make frame 1 really fail.
				bad = append([]float64(nil), burst...)
				rng := rand.New(rand.NewSource(11))
				for i := proto.ChirpSamples; i < one && i < len(bad); i++ {
					bad[i] = bad[i]*0.05 + rng.NormFloat64()*0.3
				}
			}
			feedLive(rx, &now, append(bad, make([]float64, proto.SampleRate)...))
			first := pay[:proto.MaxPayload(5)]
			want := pay[proto.MaxPayload(5) : 2*proto.MaxPayload(5)]
			held, heldFirst := false, false
			for _, v := range rx.rxHold {
				if len(v) > 0 && bytes.Equal(v, want) {
					held = true
				}
				if len(v) > 0 && bytes.Equal(v, first) {
					heldFirst = true
				}
			}
			got := make([]byte, rx.RxAvailable())
			nread := rx.Read(got)
			// Frame 1 must really have failed: nothing delivered yet and rxSeq
			// still 0, and frame 1's bytes neither delivered nor held.
			if nread != 0 || rx.rxSeq != 0 || heldFirst || bytes.Contains(got[:nread], first) {
				t.Fatalf("sit %d fade=%v frame 1 did not fail (nread %d rxSeq %d held %v)", sit, fade, nread, rx.rxSeq, heldFirst)
			}
			if !held && (nread < len(want) || !bytes.Equal(got[:len(want)], want) && !bytes.Equal(got[max(0, nread-len(want)):nread], want)) {
				t.Fatalf("sit %d fade=%v later frame bytes were not exact", sit, fade)
			}
		}
	}
}

// Mixed gears. Fails if a spoiled first frame on another gear drops later frames.
func TestMixedGearSpoiledFirstKeepsRest(t *testing.T) {
	for _, sit := range []int{3, 4, 6, 8} {
		for _, send := range []int{3, 4, 5, 6, 7, 8} {
			if send == sit {
				continue
			}
			for _, spoil := range []string{"silence", "pattern", "fade"} {
				now := time.Unix(1000, 0)
				clk := func() time.Time { return now }
				tx := New(Config{MyCall: "A", Bandwidth: 2300, StartGear: send, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
				rx := New(Config{MyCall: "B", Bandwidth: 2300, StartGear: sit, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
				tx.state, rx.state = StateConnected, StateConnected
				tx.setTurn(turnHolder)
				rx.setTurn(turnListener)
				tx.session, rx.session = 7, 7
				rx.ForceGear(sit)
				n := proto.DefaultBurst(send)
				if n < 2 {
					n = 2
				}
				pay := payloadN(proto.MaxPayload(send)*n, byte(send))
				tx.ForceGear(send)
				tx.Write(pay)
				burst := tx.PullTX()
				one := phy.FrameSamples(send)
				bad := append([]float64(nil), burst...)
				switch spoil {
				case "silence":
					bad = spoilBody(burst, proto.ChirpSamples, one)
				case "pattern":
					for i := proto.ChirpSamples; i < one && i < len(bad); i++ {
						bad[i] = 0.15 * float64((i%5)-2)
					}
				default:
					// Fade plus noise so frame 1 really fails to decode (scaling alone
					// with zero noise still decodes cleanly).
					for i := proto.ChirpSamples; i < one && i < len(bad); i++ {
						bad[i] = bad[i]*0.05 + 0.12*float64((i%5)-2)
					}
				}
				// 0.3 s lead silence keeps the burst away from absolute sample 0.
				lead := make([]float64, 3600)
				feedLive(rx, &now, append(append(lead, bad...), make([]float64, proto.SampleRate)...))
				want := pay[proto.MaxPayload(send) : 2*proto.MaxPayload(send)]
				ok := false
				for _, v := range rx.rxHold {
					if len(v) > 0 && bytes.Equal(v, want) {
						ok = true
					}
				}
				got := make([]byte, rx.RxAvailable()+4)
				nread := rx.Read(got)
				if nread >= len(want) && (bytes.Equal(got[:len(want)], want) || bytes.Equal(got[nread-len(want):nread], want)) {
					ok = true
				}
				if !ok {
					t.Fatalf("sit %d send %d spoil=%s lost later frames", sit, send, spoil)
				}
			}
		}
	}
}

func TestPlaceFailedSlot(t *testing.T) {
	frame := phy.FrameSamples(7)
	if slot, ok := placeFailedSlot(1000, 1000, frame); !ok || slot != 0 {
		t.Fatalf("exact slot 0: %d %v", slot, ok)
	}
	if slot, ok := placeFailedSlot(1000+int64(frame), 1000, frame); !ok || slot != 1 {
		t.Fatalf("exact slot 1: %d %v", slot, ok)
	}
	if _, ok := placeFailedSlot(1000+120, 1000, frame); !ok {
		t.Fatal("+120 edge rejected")
	}
	if _, ok := placeFailedSlot(1000-120, 1000, frame); !ok {
		t.Fatal("-120 edge rejected")
	}
	if _, ok := placeFailedSlot(1000+121, 1000, frame); ok {
		t.Fatal("outside tolerance accepted")
	}
	f8 := phy.FrameSamples(8)
	if slot, ok := placeFailedSlot(50+int64(2*f8), 50, f8); !ok || slot != 2 {
		t.Fatalf("gear 8 slot: %d %v", slot, ok)
	}
}

// Sparky A. Fails if frame 1's soft bits are missing or stored under the wrong number.
func TestFailedThenDecodedKeepsSoftBits(t *testing.T) {
	now := time.Unix(1000, 0)
	clk := func() time.Time { return now }
	tx := New(Config{MyCall: "A", Bandwidth: 2300, StartGear: 5, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	rx := New(Config{MyCall: "B", Bandwidth: 2300, StartGear: 5, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	tx.state, rx.state = StateConnected, StateConnected
	tx.setTurn(turnHolder)
	rx.setTurn(turnListener)
	tx.session, rx.session = 7, 7
	// Use 3 frames so the burst is still open (no reply yet) when frame 2 decodes
	// and places frame 1's pending soft bits under seq 1.
	tx.Write(payloadN(proto.MaxPayload(5)*3, 5))
	burst := tx.PullTX()
	one := phy.FrameSamples(5)
	// 0.3 s lead silence keeps the burst away from absolute sample 0.
	bad := append(make([]float64, 3600), spoilBody(burst, proto.ChirpSamples, one)...)
	saw := false
	for off := 0; off < len(bad)+24000; off += 360 {
		c := make([]float64, 360)
		if off < len(bad) {
			copy(c, bad[off:min(off+360, len(bad))])
		}
		rx.PushRX(c)
		now = now.Add(30 * time.Millisecond)
		if hb := rx.rxHARQ[1]; hb != nil && hb.Passes == 1 && len(rx.txPCM) == 0 {
			saw = true
			break
		}
	}
	if !saw {
		t.Fatal("frame 1 soft bits were not under 1 with Passes 1 before the reply")
	}
}

// S2. Fails if a listener DISC goes out as soon as a late lock ends.
func TestListenerHangupWaitsAfterLock(t *testing.T) {
	now := time.Unix(1000, 0)
	b := liveEngine(&now, "KE0BBB", 9, nil)
	b.cfg.IdleLimit = -1
	b.state, b.session = StateConnected, 9
	b.setTurn(turnListener)
	b.Disconnect()
	start := b.samplesNow()
	for b.samplesNow()-start < int64(6.5*proto.SampleRate) {
		b.PushRX(make([]float64, 360))
		_ = b.PullTX()
		now = now.Add(30 * time.Millisecond)
	}
	b.setRXLock(true)
	for b.samplesNow()-start < int64(7.5*proto.SampleRate) {
		b.PushRX(make([]float64, 360))
		_ = b.PullTX()
		now = now.Add(30 * time.Millisecond)
	}
	b.setRXLock(false)
	ended := now
	sent := false
	for now.Sub(ended) < 9*time.Second {
		b.PushRX(make([]float64, 360))
		if tx := b.PullTX(); len(tx) > 0 {
			if cf, ok := phy.DecodeControl(tx); ok && cf.Type == proto.FrameDISC {
				sent = true
				break
			}
		}
		now = now.Add(30 * time.Millisecond)
	}
	if !sent {
		t.Fatal("DISC never went out")
	}
	if now.Sub(ended) < 6*time.Second {
		t.Fatalf("DISC %s after the lock ended, want about 7 s", now.Sub(ended))
	}
}

// G2. Fails if a new session keeps the previous burst gear.
func TestNewSessionResetsBurstGear(t *testing.T) {
	e := New(Config{MyCall: "B", Listen: true, Session: 9, StartGear: 3})
	e.rxBurstGear = 5
	e.handleControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: 9, Gear: 3, Extra: proto.ProtoVersion})
	if e.rxBurstGear != -1 {
		t.Fatalf("rxBurstGear %d after a new session", e.rxBurstGear)
	}
}

// m2. Fails if Ping queues STATUS while audio is already waiting.
func TestPingFailsWhenAudioQueued(t *testing.T) {
	e := New(Config{MyCall: "A", Session: 9, StartGear: 3})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnHolder)
	e.queueControl(phy.ControlFrame{Type: proto.FrameACKOVER, Session: 9, Seq: 1, Extra: proto.ProtoVersion})
	if err := e.Ping(); err == nil {
		t.Fatal("Ping succeeded with audio queued")
	}
	if cf, ok := phy.DecodeControl(e.txPCM); ok && cf.Type == proto.FrameSTATUS {
		t.Fatal("STATUS was added")
	}
}

// Gear 0 heard on every 2300 Hz receiver gear.
func TestGear0HeardOnEveryReceiverGear(t *testing.T) {
	p := payloadN(20, 2)
	f := phy.EncodeDataFrame(0, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1}, p)
	for _, sit := range []int{3, 4, 5, 6, 7, 8} {
		now := time.Unix(1000, 0)
		rx := searchListener(&now, sit)
		got := searchFeed(rx, &now, append(append([]float64{}, f...), make([]float64, 24000)...), 1e-4, nil)
		if !bytes.Equal(got, p) {
			t.Fatalf("receiver gear %d missed gear 0", sit)
		}
	}
}

func TestReplyTimingT10(t *testing.T) {
	for gear := 0; gear <= 8; gear++ {
		now := time.Unix(1_700_000_000, 0)
		clk := func() time.Time { return now }
		bw := 2300
		if gear <= 2 {
			bw = 500
		}
		n := proto.DefaultBurst(gear)
		tx := New(Config{MyCall: "A", Bandwidth: bw, StartGear: gear, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
		rx := New(Config{MyCall: "B", Bandwidth: bw, StartGear: gear, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
		tx.state, rx.state = StateConnected, StateConnected
		tx.setTurn(turnHolder)
		rx.setTurn(turnListener)
		tx.session, rx.session = 7, 7
		tx.ForceGear(gear)
		rx.ForceGear(gear)
		tx.Write(payloadN(proto.MaxPayload(gear)*n, 7))
		burst := tx.PullTX()
		if len(burst) == 0 {
			t.Fatalf("gear %d: no burst", gear)
		}
		replyAt := -1.0
		for off := 0; off < len(burst)+proto.SampleRate*2; off += 360 {
			c := make([]float64, 360)
			if off < len(burst) {
				copy(c, burst[off:min(off+360, len(burst))])
			}
			rx.PushRX(c)
			if rep := rx.PullTX(); len(rep) > 0 {
				replyAt = float64(off) / 12000
				break
			}
			now = now.Add(30 * time.Millisecond)
		}
		want := float64(len(burst))/12000 + 0.110
		if replyAt < 0 || replyAt < want-0.200 || replyAt > want+0.200 {
			t.Fatalf("gear %d reply at %.3f, want %.3f within 200 ms", gear, replyAt, want)
		}
	}
}
