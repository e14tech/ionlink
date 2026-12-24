package arq

import (
	"math/rand"
	"testing"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestClippedCONNECTStillConnects(t *testing.T) {
	cuts := []int{0, 40, 80, 120, 140, 160}
	for _, cutMs := range cuts {
		for seed := int64(1); seed <= 2; seed++ {
			eng := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, NoCompress: true, Session: 5})
			frame := phy.EncodeControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: 5, SNR: 8, Gear: 3})
			rx := clipLeadAWGN(frame, cutMs, seed)
			pushChunks(eng, rx, 360)
			if eng.State() != StateConnected {
				t.Fatalf("cut %d ms seed %d: state %s, want CONNECTED", cutMs, seed, eng.State())
			}
		}
	}
}

func TestClippedCONACKStillConnects(t *testing.T) {
	cuts := []int{0, 80, 120, 160}
	for _, cutMs := range cuts {
		for seed := int64(1); seed <= 2; seed++ {
			caller := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, Session: 11, NoCompress: true})
			caller.Connect("KE0AAA", "KE0BBB")
			if tx := caller.PullTX(); len(tx) == 0 {
				t.Fatal("expected CONNECT burst")
			}
			caller.NoteTXDone()
			frame := phy.EncodeControl(phy.ControlFrame{Type: proto.FrameCONACK, Session: 11, SNR: 8, Gear: 3})
			rx := clipLeadAWGN(frame, cutMs, seed)
			pushChunks(caller, rx, 360)
			if caller.State() != StateConnected {
				t.Fatalf("cut %d ms seed %d: state %s, want CONNECTED", cutMs, seed, caller.State())
			}
		}
	}
}

func clipLeadAWGN(frame []float64, cutMs int, seed int64) []float64 {
	cut := proto.SampleRate * cutMs / 1000
	if cut > len(frame) {
		cut = len(frame)
	}
	quiet := proto.SampleRate / 2
	out := make([]float64, quiet+len(frame)-cut+quiet)
	copy(out[quiet:], frame[cut:])
	rng := rand.New(rand.NewSource(seed + int64(cutMs)*17))
	for i := range out {
		out[i] += rng.NormFloat64() * 0.01
	}
	return out
}

func pushChunks(eng *Engine, samples []float64, chunk int) {
	for off := 0; off < len(samples); off += chunk {
		end := off + chunk
		if end > len(samples) {
			end = len(samples)
		}
		eng.PushRX(samples[off:end])
	}
}
