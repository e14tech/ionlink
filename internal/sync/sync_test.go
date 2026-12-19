package sync

import (
	"math"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
)

func TestChirpCFOAndTiming(t *testing.T) {
	pre := Preamble(0.2)
	for _, cfo := range []float64{-200, -75, 0, 120, 200} {
		pad := make([]float64, 360)
		buf := append(append(pad, pre...), make([]float64, 200)...)
		shifted := channel.Apply(buf, channel.Config{CFOHz: cfo, NoAWGN: true, Seed: 1})
		r := Detect(shifted, 0.15)
		if !r.Found {
			t.Fatalf("cfo %.0f not found peak %.3f", cfo, r.Peak)
		}
		if absInt(r.Offset-360) > 4 {
			t.Fatalf("cfo %.0f offset %d", cfo, r.Offset)
		}
		if math.Abs(r.CFOHz-cfo) > 3 {
			t.Fatalf("cfo %.0f estimated %.2f", cfo, r.CFOHz)
		}
	}
}

func TestChirpLowSNR(t *testing.T) {
	pre := Preamble(0.2)
	for _, snr := range []float64{-12, -14} {
		ok := 0
		trials := 6
		for seed := int64(1); seed <= int64(trials); seed++ {
			pad := make([]float64, 300)
			buf := append(append(pad, pre...), make([]float64, 300)...)
			noisy := channel.Apply(buf, channel.Config{SNRDb: snr, CFOHz: 60, Seed: seed})
			r := Detect(noisy, 0.10)
			if r.Found && absInt(r.Offset-300) <= 10 && math.Abs(r.CFOHz-60) < 10 {
				ok++
			}
		}
		need := 5
		if snr <= -14 {
			need = 4
		}
		if ok < need {
			t.Fatalf("snr %.0f success %d/%d", snr, ok, trials)
		}
	}
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
