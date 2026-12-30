package arq

import (
	"bytes"
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
	syncx "github.com/e14tech/ionlink/internal/sync"
)

// searchListener is a connected listener (session 9) sitting on gear, 2300 Hz, live timing.
func searchListener(now *time.Time, gear int) *Engine {
	b := liveEngine(now, "KE0BBB", 0, nil)
	b.handleControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: 9, Gear: byte(gear), Extra: proto.ProtoVersion})
	b.PullTX()
	b.NoteTXDone()
	b.rxPCM = nil
	b.gear, b.txGear, b.rxExpectGear = gear, gear, -1
	return b
}

// searchFeed plays audio in 30 ms pieces with white noise of the given level
// and returns the bytes delivered. after, if set, runs after every piece.
func searchFeed(rx *Engine, now *time.Time, audio []float64, noise float64, after func()) []byte {
	r := rand.New(rand.NewSource(3))
	var got []byte
	for i := 0; i < len(audio); i += 360 {
		c := make([]float64, 360)
		copy(c, audio[i:min(i+360, len(audio))])
		for j := range c {
			c[j] += r.NormFloat64() * noise
		}
		rx.PushRX(c)
		*now = now.Add(30 * time.Millisecond)
		if n := rx.RxAvailable(); n > 0 {
			b := make([]byte, n)
			got = append(got, b[:rx.Read(b)]...)
		}
		if after != nil {
			after()
		}
	}
	return got
}

func padBoth(x []float64, pad int) []float64 {
	y := make([]float64, pad, 2*pad+len(x))
	y = append(y, x...)
	return append(y, make([]float64, pad)...)
}

// ituClip sends x through an ITU channel. snr is over sig samples of signal,
// so the silence around it doesn't change the noise level.
func ituClip(x []float64, sig int, preset string, snr float64, seed int64) []float64 {
	return channel.ApplyITU(x, channel.PresetByName(preset), snr-10*math.Log10(float64(len(x))/float64(sig)), 0, seed)
}

// levelOf is the RMS level of x.
func levelOf(x []float64) float64 {
	var sum float64
	for _, v := range x {
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(x)))
}

func randBytes(seed int64, n int) []byte {
	p := make([]byte, n)
	rand.New(rand.NewSource(seed)).Read(p)
	return p
}

// Section 0. A gear 3 frame goes silent at the receiver's own frame length.
// Fails if the receiver gives the frame up before a whole gear 3 frame is in.
func TestSilentTailKeepsLongerFrame(t *testing.T) {
	const lead, gap = 3600, 6000
	for _, rg := range []int{4, 5, 6, 7, 8} {
		t.Run(fmt.Sprintf("receiver gear %d", rg), func(t *testing.T) {
			now := time.Unix(1000, 0)
			rx := searchListener(&now, rg)
			p := randBytes(5, 20)
			f := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1, Gear: 3}, p)
			audio := make([]float64, lead+2*len(f)+gap+24000)
			copy(audio[lead:], f)
			clear(audio[lead+phy.FrameSamples(rg) : lead+len(f)])
			copy(audio[lead+len(f)+gap:], f)
			locked := false
			got := searchFeed(rx, &now, audio, 1e-4, func() {
				at := int(rx.rxSamples) - lead
				if at < phy.FrameSamples(rg) || at >= phy.FrameSamples(3) {
					return
				}
				// The cut before the chirp is allowed, the chirp itself must still be there.
				start := int(rx.rxSamples) - len(rx.rxPCM) - lead
				if !rx.rxLock || start > 0 {
					t.Fatalf("frame given up %d samples after its chirp (lock %v, buffer starts at %d)", at, rx.rxLock, start)
				}
				locked = true
			})
			if !locked {
				t.Fatal("the first copy was never locked")
			}
			if !bytes.Equal(got, p) {
				t.Fatalf("got %d bytes, want the 20 sent", len(got))
			}
		})
	}
}

// Section 4.3. A quiet lone chirp sits exactly one gear 3 frame before a real
// gear 3 frame. Fails if the released weak lock is taken again.
func TestReleasedWeakLockNotTakenAgain(t *testing.T) {
	const lead = 3600
	for _, c := range []struct{ chirp, noise float64 }{{0.03, 0.10}, {0.05, 0}} {
		t.Run(fmt.Sprintf("chirp %.2f noise %.2f", c.chirp, c.noise), func(t *testing.T) {
			now := time.Unix(1000, 0)
			rx := searchListener(&now, 3)
			p := randBytes(5, proto.MaxPayload(3))
			fs := phy.FrameSamples(3)
			f := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1, Gear: 3}, p)
			level := levelOf(f[:proto.ChirpSamples])
			audio := make([]float64, lead+2*fs+24000)
			copy(audio[lead:], syncx.PreambleBW(level*c.chirp, 2300))
			copy(audio[lead+fs:], f)
			weak := false
			got := searchFeed(rx, &now, audio, 1e-4+c.noise*level, func() {
				at := int(rx.rxSamples) - len(rx.rxPCM) + rx.rxLockOff - lead
				weak = weak || rx.rxLock && absInt(at) < 48
			})
			if !weak {
				t.Fatal("the lone chirp was never locked, so this tested nothing")
			}
			if !bytes.Equal(got, p) {
				t.Fatalf("got %d bytes, want %d: the real frame was lost", len(got), len(p))
			}
		})
	}
}

// Section 4.2. OVER through fading. Fails if a control frame is given up
// before all of it has arrived. ITU good is only a fixed notch on clips this
// short (the fading simulator freezes it), so only ITU poor really moves.
func TestOVERHeardInFading(t *testing.T) {
	over := phy.EncodeControlBW(phy.ControlFrame{Type: proto.FrameOVER, Session: 9, Seq: 1, Gear: 3, Extra: proto.ProtoVersion}, 2300)
	for _, ch := range []string{"good", "poor"} {
		for _, snr := range []float64{-2, 4} {
			t.Run(fmt.Sprintf("ITU %s %+.0f dB", ch, snr), func(t *testing.T) {
				heard := 0
				for seed := int64(1); seed <= 3; seed++ {
					now := time.Unix(1000, 0)
					rx := searchListener(&now, 3)
					searchFeed(rx, &now, ituClip(padBoth(over, 12000), len(over), ch, snr, seed), 0, nil)
					if rx.turn == turnHolder {
						heard++
					}
				}
				if heard < 2 {
					t.Fatalf("OVER heard %d of 3 times, want at least 2", heard)
				}
			})
		}
	}
}

// Section 4.2 part b. OVER with one of its two chirps silenced. Fails if a
// connected listener doesn't try a single chirp as the second one.
func TestOVERHeardWithOneChirp(t *testing.T) {
	over := phy.EncodeControlBW(phy.ControlFrame{Type: proto.FrameOVER, Session: 9, Seq: 1, Gear: 3, Extra: proto.ProtoVersion}, 2300)
	for _, gone := range []int{1, 2} {
		for _, snr := range []float64{-2, 4} {
			t.Run(fmt.Sprintf("chirp %d gone %+.0f dB", gone, snr), func(t *testing.T) {
				noise := levelOf(over) * math.Sqrt(2.4/math.Pow(10, snr/10))
				f := append([]float64(nil), over...)
				clear(f[(gone-1)*proto.ChirpSamples : gone*proto.ChirpSamples])
				now := time.Unix(1000, 0)
				rx := searchListener(&now, 3)
				single := false
				searchFeed(rx, &now, padBoth(f, 12000), noise, func() {
					single = single || rx.rxLock && !rx.rxLockDouble
				})
				if !single {
					t.Fatal("no single-chirp lock, so this tested nothing")
				}
				if rx.turn != turnHolder {
					t.Fatal("OVER not heard")
				}
			})
		}
	}
}

// N9. A control frame for another session, or of a type that can't come now,
// sits under a good gear 0 data frame. Its CRC is good. Fails if the receiver
// takes it and throws the data frame away.
func TestWrongControlDoesNotEatData(t *testing.T) {
	for _, bad := range []phy.ControlFrame{
		{Type: proto.FrameACK, Session: 71, Seq: 2, Gear: 3},
		{Type: proto.FrameCONNECT, Session: 9, Gear: 3, Extra: proto.ProtoVersion},
	} {
		for _, bw := range []int{500, 2300} {
			t.Run(fmt.Sprintf("type %#x session %d, %d Hz", bad.Type, bad.Session, bw), func(t *testing.T) {
				now := time.Unix(1000, 0)
				rx := New(Config{MyCall: "KE0BBB", Bandwidth: bw, Listen: true, StartGear: 3, Session: 9, LiveTiming: true, Now: func() time.Time { return now }, NoCompress: true, IdleLimit: -1})
				rx.state, rx.session = StateConnected, 9
				rx.gear, rx.txGear = 1, 1
				rx.setTurn(turnListener)
				p := randBytes(5, 20)
				f := phy.EncodeDataFrame(0, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1}, p)
				ctl := phy.EncodeControlBW(bad, bw)
				mixed := append([]float64(nil), f...)
				for i := proto.ChirpSamples; i < len(ctl); i++ {
					mixed[i] += 0.5 * ctl[i]
				}
				// The control frame really can be read out of the mix.
				if cf, ok := phy.DecodeControlFast(mixed[:len(ctl)]); !ok || cf.Session != bad.Session || cf.Type != bad.Type {
					t.Fatalf("control frame not readable in the mix (ok %v), so this tests nothing", ok)
				}
				audio := make([]float64, 3600+len(mixed)+24000)
				copy(audio[3600:], mixed)
				if got := searchFeed(rx, &now, audio, 1e-4, nil); !bytes.Equal(got, p) {
					t.Fatalf("got %d bytes, want the 20 sent", len(got))
				}
			})
		}
	}
}

// Section 4.4. A gear 0 frame in ITU poor, then a gear 3 burst 5 s later.
// Many gear 3 frames are lost to this fading even alone, so the burst after
// gear 0 is compared with the same burst without gear 0.
func TestGear3BurstAfterGear0InFading(t *testing.T) {
	nb := proto.DefaultBurst(3)
	after, alone := 0, 0
	for seed := int64(1); seed <= 2; seed++ {
		p0 := randBytes(seed, proto.MaxPayload(0))
		x := phy.EncodeDataFrame(0, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1}, p0)
		x = append(x, make([]float64, 5*proto.SampleRate)...)
		off := len(x)
		pays := make([][]byte, nb)
		for j := range pays {
			pays[j] = randBytes(1000*seed+int64(j), proto.MaxPayload(3))
			x = append(x, phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: byte(2 + j), Gear: 3, FramesLeft: byte(nb - 1 - j)}, pays[j])...)
		}
		only := append(make([]float64, off), x[off:]...)
		for _, clip := range [][]float64{x, only} {
			now := time.Unix(1000, 0)
			rx := searchListener(&now, 3)
			held := map[byte][]byte{}
			got := searchFeed(rx, &now, ituClip(padBoth(clip, 12000), len(clip), "poor", 30, seed), 0, func() {
				for q, v := range rx.rxHold {
					held[q] = append([]byte(nil), v...)
				}
			})
			n := 0
			for j, p := range pays {
				if bytes.Contains(got, p) || bytes.Equal(held[byte(2+j)], p) {
					n++
				}
			}
			if &clip[0] == &x[0] {
				after += n
				if !bytes.HasPrefix(got, p0) {
					t.Fatalf("seed %d: gear 0 frame not delivered", seed)
				}
			} else {
				alone += n
			}
		}
	}
	t.Logf("gear 3 frames kept: %d after gear 0, %d alone, of %d", after, alone, 2*nb)
	if after == 0 || after < alone-1 {
		t.Fatalf("gear 3 frames kept: %d after gear 0, %d alone", after, alone)
	}
}
