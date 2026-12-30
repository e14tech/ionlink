package snrtrack

import (
	"math"
	"math/rand"
	"testing"
)

func TestNoiseWhiteDensity(t *testing.T) {
	for _, bw := range []int{500, 2300} {
		n := NewNoiseTracker()
		rng := rand.New(rand.NewSource(1 + int64(bw)))
		v := 0.04
		sigma := math.Sqrt(v)
		want := v / 6000
		var start int64
		for c := 0; c < noiseHistCap; c++ {
			chunk := gaussChunk(rng, sigma)
			n.AddGap(chunk, start, true)
			start += noiseChunkSamples
		}
		got := n.Snapshot(bw, start)
		if !got.Valid {
			t.Fatalf("bw %d: snapshot invalid", bw)
		}
		err := 10 * math.Log10(got.Density/want)
		if math.Abs(err) > 0.5 {
			t.Fatalf("bw %d: density %.6g want %.6g err %.2f dB", bw, got.Density, want, err)
		}
	}
}

func TestNoiseLongerHistoryLessSpread(t *testing.T) {
	const trials = 40
	v := 0.02
	sigma := math.Sqrt(v)
	want := v / 6000
	var one, long []float64
	for trial := 0; trial < trials; trial++ {
		rng := rand.New(rand.NewSource(100 + int64(trial)))
		n1 := NewNoiseTracker()
		n1.AddGap(gaussChunk(rng, sigma), 0, true)
		s1 := n1.Snapshot(500, noiseChunkSamples)
		if !s1.Valid {
			t.Fatal("single chunk invalid")
		}
		one = append(one, 10*math.Log10(s1.Density/want))

		nL := NewNoiseTracker()
		var start int64
		for c := 0; c < noiseHistCap; c++ {
			nL.AddGap(gaussChunk(rng, sigma), start, true)
			start += noiseChunkSamples
		}
		sL := nL.Snapshot(500, start)
		if !sL.Valid {
			t.Fatal("long history invalid")
		}
		long = append(long, 10*math.Log10(sL.Density/want))
	}
	if stddev(long) >= stddev(one) {
		t.Fatalf("long spread %.3f dB, single %.3f dB", stddev(long), stddev(one))
	}
}

func TestNoiseSplitIndependence(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	audio := make([]float64, noiseChunkSamples*6)
	for i := range audio {
		audio[i] = rng.NormFloat64() * 0.1
	}
	full := NewNoiseTracker()
	full.AddGap(audio, 50, true)
	want := full.Snapshot(2300, 50+int64(len(audio)))

	split := NewNoiseTracker()
	off := 0
	start := int64(50)
	sizes := []int{1, 17, 100, 1024, 3, 500, 2000}
	si := 0
	for off < len(audio) {
		n := sizes[si%len(sizes)]
		si++
		if off+n > len(audio) {
			n = len(audio) - off
		}
		split.AddGap(audio[off:off+n], start, true)
		off += n
		start += int64(n)
	}
	got := split.Snapshot(2300, start)
	if !want.Valid || !got.Valid {
		t.Fatalf("valid full=%v split=%v", want.Valid, got.Valid)
	}
	if math.Abs(got.Density-want.Density) > 1e-12 {
		t.Fatalf("split density %.12g want %.12g", got.Density, want.Density)
	}
}

func TestNoiseIgnoresNonIdle(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	n := NewNoiseTracker()
	quiet := gaussAudio(rng, noiseChunkSamples*4, 0.05)
	n.AddGap(quiet, 0, true)
	before := n.Snapshot(500, int64(len(quiet)))
	loud := gaussAudio(rng, noiseChunkSamples*4, 2)
	n.AddGap(loud, int64(len(quiet)), false)
	after := n.Snapshot(500, int64(len(quiet)+len(loud)))
	if !before.Valid || !after.Valid {
		t.Fatal("expected valid snapshots")
	}
	if math.Abs(after.Density-before.Density) > 1e-12 {
		t.Fatalf("non-idle audio changed density %.6g -> %.6g", before.Density, after.Density)
	}
}

func TestNoiseDigitalSilenceNaNImpulse(t *testing.T) {
	n := NewNoiseTracker()
	n.AddGap(make([]float64, noiseChunkSamples), 0, true)
	if n.Snapshot(500, noiseChunkSamples).Valid {
		t.Fatal("digital silence should be invalid")
	}

	n = NewNoiseTracker()
	nan := gaussAudio(rand.New(rand.NewSource(4)), noiseChunkSamples, 0.1)
	nan[10] = math.NaN()
	n.AddGap(nan, 0, true)
	if n.Snapshot(500, noiseChunkSamples).Valid {
		t.Fatal("NaN chunk should be invalid")
	}

	n = NewNoiseTracker()
	rng := rand.New(rand.NewSource(5))
	clean := gaussAudio(rng, noiseChunkSamples*4, 0.05)
	n.AddGap(clean, 0, true)
	base := n.Snapshot(2300, int64(len(clean)))
	imp := gaussAudio(rng, noiseChunkSamples, 0.05)
	for i := 100; i < 132; i++ {
		imp[i] = 8
	}
	n.AddGap(imp, int64(len(clean)), true)
	after := n.Snapshot(2300, int64(len(clean)+len(imp)))
	if !base.Valid || !after.Valid {
		t.Fatal("expected valid snapshots around impulse")
	}
	if math.Abs(after.Density-base.Density) > 1e-12 {
		t.Fatalf("impulse changed density %.6g -> %.6g", base.Density, after.Density)
	}
}

func TestNoiseFilteredBandAndCarriers(t *testing.T) {
	rng := rand.New(rand.NewSource(9))
	n := NewNoiseTracker()
	var start int64
	for c := 0; c < 8; c++ {
		chunk := bandLimitedNoise(rng, 0.08, 1200, 1450)
		n.AddGap(chunk, start, true)
		start += noiseChunkSamples
	}
	filt := n.Snapshot(500, start)
	if !filt.Valid {
		t.Fatal("filtered snapshot invalid")
	}

	n = NewNoiseTracker()
	start = 0
	for c := 0; c < 8; c++ {
		chunk := gaussChunk(rng, 0.08)
		addTone(chunk, 1500, 0.4)
		n.AddGap(chunk, start, true)
		start += noiseChunkSamples
	}
	car := n.Snapshot(500, start)
	plain := NewNoiseTracker()
	rng2 := rand.New(rand.NewSource(9))
	start = 0
	for c := 0; c < 8; c++ {
		plain.AddGap(gaussChunk(rng2, 0.08), start, true)
		start += noiseChunkSamples
	}
	ref := plain.Snapshot(500, start)
	if !car.Valid || !ref.Valid {
		t.Fatal("carrier snapshots invalid")
	}
	err := 10 * math.Log10(car.Density/ref.Density)
	if math.Abs(err) > 1.0 {
		t.Fatalf("carrier bias %.2f dB", err)
	}

	n = NewNoiseTracker()
	start = 0
	rng3 := rand.New(rand.NewSource(11))
	for c := 0; c < 8; c++ {
		chunk := gaussChunk(rng3, 0.08)
		addTone(chunk, 1500, 0.5)
		n.AddGap(chunk, start, true)
		start += noiseChunkSamples
	}
	one := n.Snapshot(500, start)
	if !one.Valid {
		t.Fatal("one carrier invalid")
	}
	// A second tone 80 Hz away must still be treated as its own peak, not
	// swallowed by spreading the first exclusion.
	n2 := NewNoiseTracker()
	start = 0
	rng4 := rand.New(rand.NewSource(11))
	for c := 0; c < 8; c++ {
		chunk := gaussChunk(rng4, 0.08)
		addTone(chunk, 1500, 0.5)
		addTone(chunk, 1580, 0.5)
		n2.AddGap(chunk, start, true)
		start += noiseChunkSamples
	}
	two := n2.Snapshot(500, start)
	if !two.Valid {
		t.Fatal("two carriers invalid")
	}
	if math.Abs(10*math.Log10(two.Density/one.Density)) > 1.0 {
		t.Fatalf("second carrier changed density too much: %.3f vs %.3f", two.Density, one.Density)
	}
}

func TestNoiseReportsMeanNotMedian(t *testing.T) {
	rng := rand.New(rand.NewSource(21))
	n := NewNoiseTracker()
	v := 0.01
	var start int64
	for c := 0; c < noiseHistCap; c++ {
		n.AddGap(gaussChunk(rng, math.Sqrt(v)), start, true)
		start += noiseChunkSamples
	}
	got := n.Snapshot(2300, start)
	if !got.Valid {
		t.Fatal("invalid")
	}
	wantMean := v / 6000
	wantMedian := wantMean * math.Ln2
	errMean := math.Abs(10 * math.Log10(got.Density/wantMean))
	errMed := math.Abs(10 * math.Log10(got.Density/wantMedian))
	if errMean > 0.5 {
		t.Fatalf("mean error %.2f dB", errMean)
	}
	if errMed < 1.0 {
		t.Fatalf("estimate looks like an uncorrected median (err %.2f dB)", errMed)
	}
}

func TestNoiseBandwidthIndependenceCapacityExpiryReset(t *testing.T) {
	rng := rand.New(rand.NewSource(8))
	n := NewNoiseTracker()
	var start int64
	for c := 0; c < 4; c++ {
		n.AddGap(gaussChunk(rng, 0.05), start, true)
		start += noiseChunkSamples
	}
	a := n.Snapshot(500, start)
	b := n.Snapshot(2300, start)
	if !a.Valid || !b.Valid {
		t.Fatal("both bandwidths should be valid")
	}
	if n.Snapshot(1234, start).Valid {
		t.Fatal("unsupported bandwidth should be invalid")
	}

	// Capacity: 24 quiet chunks after 8 loud ones should match quiet noise.
	n = NewNoiseTracker()
	start = 0
	for c := 0; c < 8; c++ {
		n.AddGap(gaussChunk(rng, 0.4), start, true)
		start += noiseChunkSamples
	}
	for c := 0; c < noiseHistCap; c++ {
		n.AddGap(gaussChunk(rng, 0.05), start, true)
		start += noiseChunkSamples
	}
	quiet := n.Snapshot(500, start)
	wantQuiet := (0.05 * 0.05) / 6000
	if !quiet.Valid {
		t.Fatal("capacity snapshot invalid")
	}
	if math.Abs(10*math.Log10(quiet.Density/wantQuiet)) > 0.6 {
		t.Fatalf("capacity bound failed: %.4g want %.4g", quiet.Density, wantQuiet)
	}

	n = NewNoiseTracker()
	n.AddGap(gaussChunk(rng, 0.05), 0, true)
	if n.Snapshot(500, noiseChunkSamples).Valid == false {
		t.Fatal("fresh chunk should be valid")
	}
	if n.Snapshot(500, noiseChunkSamples+noiseMaxAge+1).Valid {
		t.Fatal("expired chunk should be invalid")
	}

	n.Reset()
	if n.Snapshot(500, 0).Valid {
		t.Fatal("reset should clear history")
	}
}

func TestNoiseExpireBeforeOutlierCheck(t *testing.T) {
	rng := rand.New(rand.NewSource(31))
	n := NewNoiseTracker()
	var start int64
	for c := 0; c < 8; c++ {
		n.AddGap(gaussChunk(rng, 0.05), start, true)
		start += noiseChunkSamples
	}
	late := start + noiseMaxAge + noiseChunkSamples
	n.AddGap(gaussChunk(rng, 0.4), late, true)
	got := n.Snapshot(500, late+noiseChunkSamples)
	if !got.Valid {
		t.Fatal("expired quiet history should not reject the new chunk")
	}
	want := (0.4 * 0.4) / 6000
	if math.Abs(10*math.Log10(got.Density/want)) > 1.0 {
		t.Fatalf("stale history affected density %.4g want %.4g", got.Density, want)
	}
}

func TestNoiseSustainedIncreaseAndJumpReject(t *testing.T) {
	rng := rand.New(rand.NewSource(15))
	n := NewNoiseTracker()
	var start int64
	for c := 0; c < 8; c++ {
		n.AddGap(gaussChunk(rng, 0.05), start, true)
		start += noiseChunkSamples
	}
	low := n.Snapshot(500, start)
	// One leftover loud chunk, as a 110 ms turnaround can produce, is rejected.
	n.AddGap(gaussChunk(rng, 0.4), start, true)
	start += noiseChunkSamples
	held := n.Snapshot(500, start)
	if math.Abs(10*math.Log10(held.Density/low.Density)) > 0.4 {
		t.Fatalf("single loud chunk moved density %.2f dB", 10*math.Log10(held.Density/low.Density))
	}
	for c := 0; c < noiseHistCap; c++ {
		n.AddGap(gaussChunk(rng, 0.4), start, true)
		start += noiseChunkSamples
	}
	high := n.Snapshot(500, start)
	if !high.Valid {
		t.Fatal("sustained increase invalid")
	}
	rise := 10 * math.Log10(high.Density/low.Density)
	if rise < 12 {
		t.Fatalf("sustained rise %.2f dB, want about 18 dB", rise)
	}
}

func gaussChunk(rng *rand.Rand, sigma float64) []float64 {
	return gaussAudio(rng, noiseChunkSamples, sigma)
}

func gaussAudio(rng *rand.Rand, n int, sigma float64) []float64 {
	x := make([]float64, n)
	for i := range x {
		x[i] = rng.NormFloat64() * sigma
	}
	return x
}

func addTone(x []float64, hz, amp float64) {
	for i := range x {
		x[i] += amp * math.Sin(2*math.Pi*hz*float64(i)/noiseSampleRate)
	}
}

func bandLimitedNoise(rng *rand.Rand, sigma, lo, hi float64) []float64 {
	x := gaussChunk(rng, sigma)
	spec := make([]complex128, len(x))
	for i, v := range x {
		spec[i] = complex(v, 0)
	}
	fftRadix2(spec)
	binHz := float64(noiseSampleRate) / float64(len(x))
	for k := 0; k < len(spec); k++ {
		f := float64(k) * binHz
		if k > len(spec)/2 {
			f = float64(len(spec)-k) * binHz
		}
		if f < lo || f > hi {
			spec[k] = 0
		}
	}
	ifftRadix2(spec)
	out := make([]float64, len(x))
	for i := range spec {
		out[i] = real(spec[i])
	}
	return out
}

func ifftRadix2(x []complex128) {
	for i := range x {
		x[i] = complex(real(x[i]), -imag(x[i]))
	}
	fftRadix2(x)
	inv := 1 / float64(len(x))
	for i := range x {
		x[i] = complex(real(x[i])*inv, -imag(x[i])*inv)
	}
}

func stddev(v []float64) float64 {
	if len(v) < 2 {
		return 0
	}
	var sum float64
	for _, x := range v {
		sum += x
	}
	mean := sum / float64(len(v))
	var ss float64
	for _, x := range v {
		d := x - mean
		ss += d * d
	}
	return math.Sqrt(ss / float64(len(v)-1))
}
