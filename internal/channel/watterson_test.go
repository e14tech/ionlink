package channel

import (
	"math"
	"testing"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

func TestITUPresets(t *testing.T) {
	if ITUGood.DelayMs != 0.5 || ITUGood.DopplerHz != 0.1 {
		t.Fatal("good")
	}
	if ITUModerate.DelayMs != 1.0 || ITUModerate.DopplerHz != 0.5 {
		t.Fatal("moderate")
	}
	if ITUPoor.DelayMs != 2.0 || ITUPoor.DopplerHz != 1.0 {
		t.Fatal("poor")
	}
	if ITUDisturbed.DelayMs != 2.0 || ITUDisturbed.DopplerHz != 2.5 {
		t.Fatal("disturbed")
	}
}

func TestWattersonChangesSignal(t *testing.T) {
	x := make([]float64, 2400)
	for i := range x {
		x[i] = 0.2 * math.Sin(2*math.Pi*1500*float64(i)/float64(proto.SampleRate))
	}
	y := Apply(x, Config{ITU: "moderate", SNRDb: 30, Seed: 3})
	if len(y) < len(x) {
		t.Fatal("length")
	}
	var diff float64
	for i := range x {
		d := x[i] - y[i]
		diff += d * d
	}
	if diff == 0 {
		t.Fatal("Watterson channel left the signal unchanged")
	}
	if dsp.RMS(y) == 0 {
		t.Fatal("silent output")
	}
}

func TestPreambleSyncAndCFOOnITUGoodModerate(t *testing.T) {
	pre := sync.Preamble(0.2)
	pad := make([]float64, 360)
	buf := append(append(pad, pre...), make([]float64, 400)...)
	for _, name := range []string{"good", "moderate"} {
		ok := 0
		for seed := int64(1); seed <= 8; seed++ {
			impaired := Apply(buf, Config{ITU: name, SNRDb: 18, CFOHz: 40, Seed: seed})
			r := sync.Detect(impaired, 0.10)
			if r.Found && absInt(r.Offset-360) <= 12 && math.Abs(r.CFOHz-40) < 12 {
				ok++
			}
		}
		if ok < 6 {
			t.Fatalf("%s preamble/CFO success %d/8", name, ok)
		}
	}
}

func TestGearDecodeOnITUGood(t *testing.T) {
	payload := []byte("itu-good")
	frame := phy.EncodeDataFrame(4, phy.DataHeader{Type: proto.FrameDATA, Session: 1, Seq: 1}, payload)
	// Multipath delay can shift the detected preamble by a few samples.
	frame = append(frame, make([]float64, 64)...)
	ok := 0
	for seed := int64(1); seed <= 6; seed++ {
		impaired := Apply(frame, Config{ITU: "good", SNRDb: 20, Seed: seed})
		r := sync.Detect(impaired, 0.10)
		if !r.Found {
			continue
		}
		need := phy.FrameSamples(4)
		decoded := false
		for d := -6; d <= 6; d++ {
			off := r.Offset + d
			if off < 0 || off+need > len(impaired) {
				continue
			}
			aligned := impaired[off:]
			if math.Abs(r.CFOHz) > 0.5 {
				aligned = sync.ApplyCFOCorrection(aligned, r.CFOHz)
			}
			dec := phy.DecodeDataFrame(aligned[:need], 4, nil)
			if dec.OK && string(dec.Payload) == string(payload) {
				decoded = true
				break
			}
		}
		if decoded {
			ok++
		}
	}
	if ok < 4 {
		t.Fatalf("ITU Good gear-4 decode %d/6", ok)
	}
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
