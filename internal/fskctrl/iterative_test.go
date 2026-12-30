package fskctrl

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

func TestLogI0KnownValues(t *testing.T) {
	cases := []struct {
		x, want float64
	}{
		{0, 0},
		{1, math.Log(1.2660658777520084)},
		{2, math.Log(2.2795853023360673)},
		{3.75, math.Log(9.118945860844565)},
		{5, math.Log(27.239871823604442)},
		{10, math.Log(2815.716628466254)},
	}
	for _, tc := range cases {
		got := logI0(tc.x)
		if math.Abs(got-tc.want) > 2e-6 {
			t.Fatalf("logI0(%g) = %.12g, want %.12g", tc.x, got, tc.want)
		}
		if logI0(-tc.x) != got && tc.x != 0 {
			t.Fatalf("logI0 should be even at %g", tc.x)
		}
	}
	for _, x := range []float64{20, 50, 100, 1e3, 1e6, 1e12} {
		got := logI0(x)
		if math.IsNaN(got) || math.IsInf(got, 0) {
			t.Fatalf("logI0(%g) not finite: %g", x, got)
		}
		// Asymptotic: log I0(x) ~ x - 0.5 log(2 pi x)
		asym := x - 0.5*math.Log(2*math.Pi*x)
		if math.Abs(got-asym) > 0.05 {
			t.Fatalf("logI0(%g) = %g, asymptotic %g", x, got, asym)
		}
	}
}

func TestForcedIterativeRoundTrip(t *testing.T) {
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		res, _, err := decodeAt(audio, Detection{Length: length, Start: 0}, decodeIterativeOnly)
		if err != nil {
			t.Fatalf("%s clean iterative: %v", length, err)
		}
		if !bitsEqual(res.Payload, pay) || !res.Iterative {
			t.Fatalf("%s clean iterative payload/flag mismatch", length)
		}

		noisy := append([]float64(nil), audio...)
		addAWGN2500(noisy, -8, rand.New(rand.NewSource(8)))
		res, _, err = decodeAt(noisy, Detection{Length: length, Start: 0}, decodeIterativeOnly)
		if err != nil {
			t.Fatalf("%s -8 dB iterative: %v", length, err)
		}
		if !bitsEqual(res.Payload, pay) || !res.Iterative {
			t.Fatalf("%s -8 dB iterative payload/flag mismatch", length)
		}
	}
}

func TestPlainSuccessUnchanged(t *testing.T) {
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		noisy := append([]float64(nil), audio...)
		addAWGN2500(noisy, -8, rand.New(rand.NewSource(21)))
		plain, _, err := decodeAt(noisy, Detection{Length: length, Start: 0}, decodePlainOnly)
		if err != nil {
			t.Fatalf("%s plain -8 dB: %v", length, err)
		}
		got, err := DecodeAt(noisy, Detection{Length: length, Start: 0})
		if err != nil {
			t.Fatal(err)
		}
		if got.Iterative {
			t.Fatalf("%s plain success marked iterative", length)
		}
		if !bitsEqual(got.Payload, plain.Payload) || !bitsEqual(got.Payload, pay) {
			t.Fatalf("%s payload changed on plain success", length)
		}
	}
}

func TestFallbackRecoversPlainFailure(t *testing.T) {
	cases := []struct {
		length Length
		snr    float64
		seed   int64
	}{
		{LengthShort, -16.5, 1},
		{LengthLong, -15.5, 1},
	}
	for _, tc := range cases {
		pay := goldenShortPayload()
		if tc.length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(tc.length, pay)
		if err != nil {
			t.Fatal(err)
		}
		noisy := append([]float64(nil), audio...)
		addAWGN2500(noisy, tc.snr, rand.New(rand.NewSource(tc.seed)))
		if _, _, err := decodeAt(noisy, Detection{Length: tc.length, Start: 0}, decodePlainOnly); err == nil {
			t.Fatalf("%s seed %d: plain unexpectedly succeeded", tc.length, tc.seed)
		}
		res, tr, err := decodeAt(noisy, Detection{Length: tc.length, Start: 0}, decodeDefault)
		if err != nil {
			t.Fatalf("%s seed %d: fallback failed: %v", tc.length, tc.seed, err)
		}
		if !res.Iterative || !bitsEqual(res.Payload, pay) {
			t.Fatalf("%s seed %d: fallback payload/flag mismatch iterative=%v", tc.length, tc.seed, res.Iterative)
		}
		if tr.passes < 1 {
			t.Fatalf("%s seed %d: expected at least one iterative pass", tc.length, tc.seed)
		}
		t.Logf("%s fallback seed %d snr %.1f passes %d", tc.length, tc.seed, tc.snr, tr.passes)
	}
}

func TestIterativeSixPassTiming(t *testing.T) {
	rng := rand.New(rand.NewSource(99))
	for _, length := range []Length{LengthShort, LengthLong} {
		noise := make([]float64, length.Samples())
		for i := range noise {
			noise[i] = rng.NormFloat64() * 0.2
		}
		d := Detection{Length: length, Start: 0}
		// Warm the correlator tables.
		_, _, _ = decodeAt(noise, d, decodeIterativeOnly)
		var best time.Duration
		var tr decodeTrace
		for i := 0; i < 5; i++ {
			t0 := time.Now()
			_, tr, _ = decodeAt(noise, d, decodeIterativeOnly)
			dt := time.Since(t0)
			if i == 0 || dt < best {
				best = dt
			}
		}
		t.Logf("%s 6-pass failure best %s passes=%d crcWords=%d", length, best, tr.passes, len(tr.crcWords))
		if tr.passes != iterMaxPasses {
			t.Fatalf("%s expected %d iterative passes, got %d", length, iterMaxPasses, tr.passes)
		}
		if best > 10*time.Millisecond {
			t.Logf("%s 6-pass failure took %s, above the 10 ms target", length, best)
		}
		if best > 50*time.Millisecond {
			t.Fatalf("%s 6-pass failure took %s", length, best)
		}
	}
}

func BenchmarkIterativeSixPassFailure(b *testing.B) {
	rng := rand.New(rand.NewSource(99))
	for _, length := range []Length{LengthShort, LengthLong} {
		noise := make([]float64, length.Samples())
		for i := range noise {
			noise[i] = rng.NormFloat64() * 0.2
		}
		d := Detection{Length: length, Start: 0}
		b.Run(length.String(), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				_, _, _ = decodeAt(noise, d, decodeIterativeOnly)
			}
		})
	}
}
