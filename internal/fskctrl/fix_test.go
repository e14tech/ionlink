package fskctrl

import (
	"math"
	"math/rand"
	"testing"
)

func TestDetectMinus15dB(t *testing.T) {
	cases := []struct {
		length Length
		pay    []byte
		seed   int64
		lead   int
	}{
		{LengthShort, goldenShortPayload(), 101, 1008}, // between 32-sample grid points
		{LengthLong, goldenLongPayload(), 202, 1040},
	}
	halfSym := SymSamp / 2
	for _, tc := range cases {
		audio, err := Modulate(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		lead := make([]float64, tc.lead)
		buf := concatLead(lead, audio)
		rng := rand.New(rand.NewSource(tc.seed))
		addAWGN2500(buf, -15, rng)

		dets := Detect(buf)
		found := false
		var best Detection
		for _, d := range dets {
			if d.Length != tc.length {
				continue
			}
			delta := d.Start - tc.lead
			if delta < 0 {
				delta = -delta
			}
			if delta <= halfSym {
				found = true
				best = d
			}
		}
		res, decErr := DecodeAt(buf, Detection{Length: tc.length, Start: tc.lead, FreqHz: 0})
		if !found {
			t.Fatalf("%s -15 dB seed %d: Detect missed frame; dets=%+v DecodeAt err=%v payloadMatch=%v",
				tc.length, tc.seed, dets, decErr, decErr == nil && bitsEqual(res.Payload, tc.pay))
		}
		if decErr != nil || !bitsEqual(res.Payload, tc.pay) {
			t.Logf("%s -15 dB seed %d: Detect ok start=%d score=%.4f snr=%.2f; DecodeAt at true start err=%v results=%+v",
				tc.length, tc.seed, best.Start, best.Score, best.SNRDB, decErr, Decode(buf))
		}
	}
}

func TestSearchTimedWindow(t *testing.T) {
	pay := goldenShortPayload()
	audio, err := Modulate(LengthShort, pay)
	if err != nil {
		t.Fatal(err)
	}
	trueStart := 8000
	buf := concatLead(make([]float64, trueStart), audio)

	inside := trueStart - int(0.3*float64(SampleRate))
	got, err := SearchTimed(buf, LengthShort, inside)
	if err != nil {
		t.Fatalf("timed search 0.3 s early: %v", err)
	}
	if !bitsEqual(got.Payload, pay) {
		t.Fatal("timed search decoded the wrong payload")
	}

	outside := trueStart - int(0.7*float64(SampleRate))
	if outside < 0 {
		outside = 0
	}
	if _, err := SearchTimed(buf, LengthShort, outside); err == nil {
		t.Fatal("timed search should ignore a frame outside the ±0.5 s window")
	}
}

func TestReservedLongContentKept(t *testing.T) {
	from, err := PackCallsign("KE0CPH")
	if err != nil {
		t.Fatal(err)
	}

	reservedInner := make([]byte, LongPayloadBits)
	putBits(reservedInner, 0, VersionV070, 4)
	putBits(reservedInner, 4, PurposeStationID, 2)
	putBits(reservedInner, 6, 44, 8)
	inner := make([]byte, CallsignBits)
	putBits(inner, 0, 0, 4) // reserved inner type
	putBits64(reservedInner, 14, getBits64(inner, 0, CallsignBits), 41)
	putBits64(reservedInner, 55, from, 41)
	putBits(reservedInner, 96, IDKindACKID<<6, 8)

	audio, err := Modulate(LengthLong, reservedInner)
	if err != nil {
		t.Fatal(err)
	}
	res, err := DecodeAt(audio, Detection{Length: LengthLong, Start: 0})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Reserved || res.Long == nil {
		t.Fatalf("reserved inner should keep the long frame: %+v", res)
	}
	if res.Long.Version != VersionV070 || res.Long.Purpose != PurposeStationID || res.Long.Session != 44 {
		t.Fatalf("reserved inner header %+v", res.Long)
	}
	if res.Long.From != "KE0CPH" || res.Long.Kind != IDKindACKID {
		t.Fatalf("reserved inner from/kind %+v", res.Long)
	}
	if !res.Long.Inner.Reserved {
		t.Fatal("inner payload should be flagged reserved")
	}

	badCall := make([]byte, LongPayloadBits)
	putBits(badCall, 0, VersionV070, 4)
	putBits(badCall, 4, PurposeCall, 2)
	putBits(badCall, 6, 9, 8)
	putBits64(badCall, 14, CQRaw, 41)
	putBits64(badCall, 55, 0, 41) // invalid from
	audio, err = Modulate(LengthLong, badCall)
	if err != nil {
		t.Fatal(err)
	}
	res, err = DecodeAt(audio, Detection{Length: LengthLong, Start: 0})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Reserved || res.Long != nil {
		t.Fatalf("invalid callsign should keep raw payload with Long nil: %+v", res)
	}
	if !bitsEqual(res.Payload, badCall) {
		t.Fatal("invalid callsign payload mismatch")
	}
}

func TestDecodeAtRejectsBadLength(t *testing.T) {
	audio, err := Modulate(LengthShort, goldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeAt(audio, Detection{Length: 0, Start: 0}); err == nil {
		t.Fatal("length 0 should be rejected")
	}
	if _, err := DecodeAt(audio, Detection{Length: 3, Start: 0}); err == nil {
		t.Fatal("length 3 should be rejected")
	}
}

func TestModulatorEnvelopeAndPhase(t *testing.T) {
	ch, err := EncodeChain(LengthShort, goldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	audio := ModulateTones(ch.Tones, 0)
	if len(audio) != ShortSamples {
		t.Fatalf("samples %d", len(audio))
	}

	// Reconstruct the documented continuous-phase waveform and compare.
	phase := 0.0
	maxFreq := ToneHz(15, 0)
	maxStep := PeakAmp * 2 * math.Sin(math.Pi*maxFreq/float64(SampleRate)) * 1.05
	for n := 0; n < len(audio); n++ {
		f := instFreq(ch.Tones, n, 0)
		want := fadeGain(n, len(audio)) * PeakAmp * math.Sin(phase)
		if math.Abs(audio[n]-want) > 1e-12 {
			t.Fatalf("sample %d = %g, want %g", n, audio[n], want)
		}
		if n > 0 && math.Abs(audio[n]-audio[n-1]) > maxStep+1e-9 {
			t.Fatalf("phase jump at sample %d: delta %g > %g", n, math.Abs(audio[n]-audio[n-1]), maxStep)
		}
		phase += 2 * math.Pi * f / float64(SampleRate)
	}

	for n := FadeSamp; n < len(audio)-FadeSamp; n++ {
		if math.Abs(audio[n]) > PeakAmp+1e-12 {
			t.Fatalf("sample %d amplitude %g exceeds peak", n, math.Abs(audio[n]))
		}
	}
	for s := 1; s < ShortTotalSyms-1; s++ {
		peak := 0.0
		for i := 0; i < SymSamp; i++ {
			a := math.Abs(audio[s*SymSamp+i])
			if a > peak {
				peak = a
			}
		}
		if peak < PeakAmp*0.98 {
			t.Fatalf("symbol %d peak %g, want near %g", s, peak, PeakAmp)
		}
	}

	// Symbol boundary: last sample of a symbol and first of the next stay continuous.
	for s := 1; s < ShortTotalSyms; s++ {
		b := s * SymSamp
		if math.Abs(audio[b]-audio[b-1]) > maxStep+1e-9 {
			t.Fatalf("boundary %d delta %g", s, math.Abs(audio[b]-audio[b-1]))
		}
	}
}
