package sync

import (
	"math"
	"math/rand"
	"strconv"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/proto"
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

func detectNoPanic(t *testing.T, samples []float64, minPeak float64) Result {
	t.Helper()
	defer func() {
		if rec := recover(); rec != nil {
			t.Fatalf("Detect panicked on %d samples: %v", len(samples), rec)
		}
	}()
	r := Detect(samples, minPeak)
	if r.Found && (r.Offset < 0 || r.Offset >= len(samples)) {
		t.Fatalf("Detect offset %d out of range for %d samples", r.Offset, len(samples))
	}
	return r
}

func lastValidUpIndex(n int) int {
	corrLen := n - proto.ChirpHalfSamp + 1
	// lo = i + ChirpHalfSamp - maxShift; last i with lo <= corrLen-1.
	return corrLen - 1 - (proto.ChirpHalfSamp - 280)
}

func TestDownChirpWindowLiveTail(t *testing.T) {
	// Live capture on Ubuntu produced a 9120-sample Detect buffer.
	const liveN = 9120
	corrLen := liveN - proto.ChirpHalfSamp + 1
	if corrLen != liveN-proto.ChirpHalfSamp+1 {
		t.Fatalf("corrLen %d", corrLen)
	}
	// Last up-index whose down window still clamps to the final lag.
	iLast := corrLen - 1 - proto.ChirpHalfSamp + 280
	lo, hi, ok := downChirpWindow(iLast, corrLen, 280)
	if !ok || hi != corrLen-1 {
		t.Fatalf("i=%d window lo=%d hi=%d ok=%v corrLen=%d", iLast, lo, hi, ok, corrLen)
	}
	if _, _, ok := downChirpWindow(iLast+1, corrLen, 280); ok {
		t.Fatalf("i=%d should have an empty down-chirp window", iLast+1)
	}
}

func TestDetectTailBoundsLiveLengths(t *testing.T) {
	up := UpChirp(0.35)
	pre := Preamble(0.25)
	lengths := []int{960, 961, 1024, 1440, 1920, 2048, 4096, 8000, 8639, 8640, 8641, 9120, 9600, 10000, 12000, 12001}
	for _, n := range lengths {
		n := n
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			detectNoPanic(t, make([]float64, n), 0.18)

			impulse := make([]float64, n)
			impulse[n-1] = 1
			if n > 8 {
				impulse[n-8] = -0.9
			}
			detectNoPanic(t, impulse, 0.18)

			if last := lastValidUpIndex(n); last >= 0 && last+len(up) <= n {
				tailUp := make([]float64, n)
				copy(tailUp[last:], up)
				detectNoPanic(t, tailUp, 0.18)
			}

			if n >= len(up) {
				endUp := make([]float64, n)
				copy(endUp[n-len(up):], up)
				detectNoPanic(t, endUp, 0.18)
			}

			if n >= len(pre) {
				endPre := make([]float64, n)
				copy(endPre[n-len(pre):], pre)
				r := detectNoPanic(t, endPre, 0.15)
				if !r.Found {
					t.Fatalf("tail preamble not found peak %.3f", r.Peak)
				}
			}
		})
	}
}

func TestDetectLive9120CrashBuffer(t *testing.T) {
	// Exact length from the live-audio panic: index 8641 with length 8641.
	const n = 9120
	up := UpChirp(0.4)
	buf := make([]float64, n)
	copy(buf[8440:], up)
	detectNoPanic(t, buf, 0.18)

	rng := rand.New(rand.NewSource(7))
	noise := make([]float64, n)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.08
	}
	noise[n-1] = 0.95
	noise[n-17] = -0.85
	detectNoPanic(t, noise, 0.18)
}

func TestDetectNoiseStreamingChunks(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	var stream []float64
	chunkSizes := []int{160, 240, 360, 480, 512, 1200}
	for _, chunk := range chunkSizes {
		for step := 0; step < 8; step++ {
			part := make([]float64, chunk)
			for i := range part {
				part[i] = rng.NormFloat64() * 0.1
			}
			if step == 5 && chunk > 4 {
				part[chunk-1] = 0.8
				part[0] = -0.7
			}
			stream = append(stream, part...)
			if len(stream) >= proto.ChirpSamples {
				detectNoPanic(t, stream, 0.18)
			}
			if len(stream) > proto.SampleRate {
				stream = append([]float64(nil), stream[len(stream)-proto.ChirpSamples*2:]...)
			}
		}
	}

	for _, n := range []int{1024, 1920, 4096, 9120, 12000} {
		noise := make([]float64, n)
		for i := range noise {
			noise[i] = rng.NormFloat64() * 0.12
		}
		detectNoPanic(t, noise, 0.18)
	}
}

func TestDetectDoubleChirpLocksEitherCopy(t *testing.T) {
	pre := DoublePreamble(0.25)
	pad := 240
	buf := append(make([]float64, pad), pre...)
	buf = append(buf, make([]float64, 400)...)
	r := Detect(buf, 0.15)
	if !r.Found {
		t.Fatal("double chirp not found")
	}
	if absInt(r.Offset-pad) > 8 {
		t.Fatalf("double chirp offset %d, want %d", r.Offset, pad)
	}
	if !r.Double {
		t.Fatal("expected Double=true")
	}
	// Second copy alone, with the first copy attenuated as AGC settle.
	buf2 := append(make([]float64, pad), Preamble(0.04)...)
	buf2 = append(buf2, Preamble(0.25)...)
	buf2 = append(buf2, make([]float64, 200)...)
	r2 := Detect(buf2, 0.12)
	if !r2.Found {
		t.Fatal("second copy not found")
	}
	if absInt(r2.Offset-pad) > 12 {
		t.Fatalf("rewound offset %d, want near %d (copy %d)", r2.Offset, pad, r2.Copy)
	}
}

func TestDetectCombinesWeakDoubleChirp(t *testing.T) {
	// Each copy is below the single-chirp lock threshold; the non-coherent
	// pair sum should still recover the control preamble.
	pre := DoublePreamble(0.045)
	pad := 200
	buf := append(make([]float64, pad), pre...)
	buf = append(buf, make([]float64, 300)...)
	noisy := channel.Apply(buf, channel.Config{SNRDb: -2, Seed: 11, NoAWGN: false})
	r := Detect(noisy, 0.18)
	if !r.Found {
		t.Fatalf("combined double chirp missed peak %.3f", r.Peak)
	}
	if absInt(r.Offset-pad) > 16 {
		t.Fatalf("combined offset %d, want near %d", r.Offset, pad)
	}
}

func TestDetectCandidatesFindsPeak(t *testing.T) {
	pre := Preamble(0.3)
	buf := append(make([]float64, 180), pre...)
	buf = append(buf, make([]float64, 300)...)
	cs := DetectCandidates(buf, 0.15, 4)
	if len(cs) == 0 || !cs[0].Found {
		t.Fatal("no candidates")
	}
	if absInt(cs[0].Offset-180) > 8 {
		t.Fatalf("candidate offset %d", cs[0].Offset)
	}
}

func TestDetectFindsChirpAfterOddPrefix(t *testing.T) {
	pre := Preamble(0.4)
	// A 143-sample prefix puts the chirp between stride-4 search points.
	// The coarse pass used to lock a weaker sidelobe and miss the preamble.
	buf := append(make([]float64, 143), pre...)
	buf = append(buf, make([]float64, 400)...)
	r := Detect(buf, 0.18)
	if !r.Found || r.Peak < 0.7 {
		t.Fatalf("chirp missed after 143-sample prefix: found=%v off=%d peak=%.3f", r.Found, r.Offset, r.Peak)
	}
	if r.Offset < 135 || r.Offset > 150 {
		t.Fatalf("chirp offset %d, want about 143", r.Offset)
	}
}
