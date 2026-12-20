package sync

import (
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
)

func TestDetectDoesNotReplaceLockWithWeakerGlobalPeak(t *testing.T) {
	pre := Preamble(0.2)
	pad := make([]float64, 300)
	buf := append(append(pad, pre...), make([]float64, 400)...)

	foundWeakLock := false
	for seed := int64(1); seed <= 40; seed++ {
		noisy := channel.Apply(buf, channel.Config{SNRDb: -10, CFOHz: 25, Seed: seed})
		r := Detect(noisy, 0.10)
		if !r.Found {
			continue
		}
		if r.Peak < 0.50 {
			foundWeakLock = true
		}
		if r.Peak >= 0.40 && absInt(r.Offset-300) > 12 {
			t.Fatalf("seed %d: lock peak %.3f offset %d, global search likely overwrote a valid lock", seed, r.Peak, r.Offset)
		}
	}
	if !foundWeakLock {
		// Still require the clean path: a strong lock must keep its offset.
		r := Detect(buf, 0.10)
		if !r.Found || absInt(r.Offset-300) > 4 {
			t.Fatalf("clean detect offset %d peak %.3f", r.Offset, r.Peak)
		}
	}
}

func TestDetectKeepsLocalPeakWhenGlobalIsWeaker(t *testing.T) {
	pre := Preamble(0.22)
	buf := append(make([]float64, 240), pre...)
	buf = append(buf, make([]float64, 240)...)
	// A second, weaker chirp later in the buffer must not steal a valid lock.
	weak := Preamble(0.04)
	buf = append(buf, weak...)
	r := Detect(buf, 0.12)
	if !r.Found {
		t.Fatal("preamble")
	}
	if absInt(r.Offset-240) > 8 {
		t.Fatalf("offset %d, want near 240 (weaker later chirp should not win)", r.Offset)
	}
}
