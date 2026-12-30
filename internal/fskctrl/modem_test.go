package fskctrl

import (
	"math/rand"
	"testing"
)

func TestDetectAndDecodeOffset(t *testing.T) {
	type offsetCase struct {
		name   string
		length Length
		pay    []byte
		lead   int
		noise  bool
	}
	cases := []offsetCase{
		{"short-silence", LengthShort, goldenShortPayload(), 1000, false},
		{"long-silence", LengthLong, goldenLongPayload(), 1500, false},
		{"short-noise", LengthShort, goldenShortPayload(), 1800, true},
		{"long-noise", LengthLong, goldenLongPayload(), 1800, true},
	}
	rng := rand.New(rand.NewSource(7))
	noiseLead := make([]float64, 1800)
	for i := range noiseLead {
		noiseLead[i] = rng.NormFloat64() * 0.02
	}

	for _, tc := range cases {
		audio, err := Modulate(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		var buf []float64
		if tc.noise {
			buf = concatLead(noiseLead, audio)
		} else {
			lead := make([]float64, tc.lead)
			buf = concatLead(lead, audio)
		}
		dets := Detect(buf)
		found := false
		for _, d := range dets {
			if d.Length == tc.length && d.Start == tc.lead {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: detections %+v, want length %s start %d", tc.name, dets, tc.length, tc.lead)
		}
		got := Decode(buf)
		ok := false
		for _, r := range got {
			if r.Length == tc.length && bitsEqual(r.Payload, tc.pay) {
				ok = true
			}
		}
		if !ok {
			t.Fatalf("%s: decode failed, results %d", tc.name, len(got))
		}
	}
}

func TestNoisyDecodeFixedSeed(t *testing.T) {
	payloads := []struct {
		length Length
		pay    []byte
		seed   int64
	}{
		{LengthShort, goldenShortPayload(), 11},
		{LengthLong, goldenLongPayload(), 13},
	}
	decodeOK := func(t *testing.T, length Length, pay []byte, snr float64, seed int64) {
		t.Helper()
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		rng := rand.New(rand.NewSource(seed))
		noisy := append([]float64(nil), audio...)
		addAWGN2500(noisy, snr, rng)
		got := Decode(noisy)
		for _, r := range got {
			if r.Length == length && bitsEqual(r.Payload, pay) {
				return
			}
		}
		t.Fatalf("%s SNR %.0f dB seed %d failed to decode", length, snr, seed)
	}
	for _, p := range payloads {
		decodeOK(t, p.length, p.pay, 5, p.seed+50)
		decodeOK(t, p.length, p.pay, -8, p.seed-80)
		decodeOK(t, p.length, p.pay, -8, p.seed+800)
	}
}

func TestFrequencyOffsetDecode(t *testing.T) {
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		ch, err := EncodeChain(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		for _, cfo := range []float64{25, -40} {
			audio := ModulateTones(ch.Tones, cfo)
			got := Decode(audio)
			ok := false
			for _, r := range got {
				if r.Length == length && bitsEqual(r.Payload, pay) {
					ok = true
					if absFloat(r.FreqHz-cfo) > 2 {
						t.Fatalf("%s CFO %.0f detected %.1f", length, cfo, r.FreqHz)
					}
				}
			}
			if !ok {
				t.Fatalf("%s CFO %.0f failed to decode", length, cfo)
			}
		}
	}
}

func TestNoiseAloneNoFrame(t *testing.T) {
	rng := rand.New(rand.NewSource(99))
	noise := make([]float64, 12*SampleRate)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.2
	}
	got := Decode(noise)
	if len(got) != 0 {
		t.Fatalf("noise produced %d decoded frames: %+v", len(got), got)
	}
}

func TestSNREstimateSyntheticNoise(t *testing.T) {
	audio, err := Modulate(LengthShort, goldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	est := func(snr float64, seed int64) float64 {
		rng := rand.New(rand.NewSource(seed))
		noisy := append([]float64(nil), audio...)
		addAWGN2500(noisy, snr, rng)
		dets := Detect(noisy)
		if len(dets) == 0 {
			t.Fatalf("no detection at SNR %.0f", snr)
		}
		return dets[0].SNRDB
	}
	hi := est(5, 21)
	lo := est(-8, 22)
	if hi <= lo {
		t.Fatalf("SNR estimate did not increase with SNR: +5 dB -> %.2f, -8 dB -> %.2f", hi, lo)
	}
	if hi < 1 || hi > 10 {
		t.Fatalf("+5 dB estimate %.2f out of range", hi)
	}
	if lo < -13 || lo > -3 {
		t.Fatalf("-8 dB estimate %.2f out of range", lo)
	}
}

func TestCleanRoundTripDecodeAt(t *testing.T) {
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		if len(audio) != length.Samples() {
			t.Fatalf("%s samples %d", length, len(audio))
		}
		res, err := DecodeAt(audio, Detection{Length: length, Start: 0})
		if err != nil {
			t.Fatal(err)
		}
		if !bitsEqual(res.Payload, pay) {
			t.Fatalf("%s payload mismatch", length)
		}
	}
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
