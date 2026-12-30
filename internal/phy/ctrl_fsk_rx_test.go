package phy

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

func TestFSKCtrlDetectAndDecodeOffset(t *testing.T) {
	type offsetCase struct {
		name   string
		length FSKCtrlLength
		pay    []byte
		lead   int
		noise  bool
	}
	cases := []offsetCase{
		{"short-silence", FSKCtrlLengthShort, fskCtrlGoldenShortPayload(), 1000, false},
		{"long-silence", FSKCtrlLengthLong, fskCtrlGoldenLongPayload(), 1500, false},
		{"short-noise", FSKCtrlLengthShort, fskCtrlGoldenShortPayload(), 1800, true},
		{"long-noise", FSKCtrlLengthLong, fskCtrlGoldenLongPayload(), 1800, true},
	}
	rng := rand.New(rand.NewSource(7))
	noiseLead := make([]float64, 1800)
	for i := range noiseLead {
		noiseLead[i] = rng.NormFloat64() * 0.02
	}

	for _, tc := range cases {
		audio, err := ModulateFSKCtrl(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		var buf []float64
		if tc.noise {
			buf = fskCtrlConcatLead(noiseLead, audio)
		} else {
			lead := make([]float64, tc.lead)
			buf = fskCtrlConcatLead(lead, audio)
		}
		dets := DetectFSKCtrl(buf)
		found := false
		for _, d := range dets {
			if d.Length == tc.length && d.Start == tc.lead {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: detections %+v, want length %s start %d", tc.name, dets, tc.length, tc.lead)
		}
		got := DecodeFSKCtrl(buf)
		ok := false
		for _, r := range got {
			if r.Length == tc.length && fskCtrlBitsEqual(r.Payload, tc.pay) {
				ok = true
			}
		}
		if !ok {
			t.Fatalf("%s: decode failed, results %d", tc.name, len(got))
		}
	}
}

func TestFSKCtrlNoisyDecodeFixedSeed(t *testing.T) {
	payloads := []struct {
		length FSKCtrlLength
		pay    []byte
		seed   int64
	}{
		{FSKCtrlLengthShort, fskCtrlGoldenShortPayload(), 11},
		{FSKCtrlLengthLong, fskCtrlGoldenLongPayload(), 13},
	}
	decodeOK := func(t *testing.T, length FSKCtrlLength, pay []byte, snr float64, seed int64) {
		t.Helper()
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		rng := rand.New(rand.NewSource(seed))
		noisy := append([]float64(nil), audio...)
		fskCtrlAddAWGN2500(noisy, snr, rng)
		got := DecodeFSKCtrl(noisy)
		for _, r := range got {
			if r.Length == length && fskCtrlBitsEqual(r.Payload, pay) {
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

func TestFSKCtrlFrequencyOffsetDecode(t *testing.T) {
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		ch, err := fskCtrlEncodeChain(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		for _, cfo := range []float64{25, -40} {
			audio := fskCtrlModulateTones(ch.Tones, cfo)
			got := DecodeFSKCtrl(audio)
			ok := false
			for _, r := range got {
				if r.Length == length && fskCtrlBitsEqual(r.Payload, pay) {
					ok = true
					if fskCtrlAbsFloat(r.FreqHz-cfo) > 2 {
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

func TestFSKCtrlNoiseAloneNoFrame(t *testing.T) {
	rng := rand.New(rand.NewSource(99))
	noise := make([]float64, 12*fskCtrlSampleRate)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.2
	}
	got := DecodeFSKCtrl(noise)
	if len(got) != 0 {
		t.Fatalf("noise produced %d decoded frames: %+v", len(got), got)
	}
}

func TestFSKCtrlSNREstimateSyntheticNoise(t *testing.T) {
	audio, err := ModulateFSKCtrl(FSKCtrlLengthShort, fskCtrlGoldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	est := func(snr float64, seed int64) float64 {
		rng := rand.New(rand.NewSource(seed))
		noisy := append([]float64(nil), audio...)
		fskCtrlAddAWGN2500(noisy, snr, rng)
		dets := DetectFSKCtrl(noisy)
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

func TestFSKCtrlCleanRoundTripDecodeAt(t *testing.T) {
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		if len(audio) != length.Samples() {
			t.Fatalf("%s samples %d", length, len(audio))
		}
		res, err := DecodeAtFSKCtrl(audio, FSKCtrlDetection{Length: length, Start: 0})
		if err != nil {
			t.Fatal(err)
		}
		if !fskCtrlBitsEqual(res.Payload, pay) {
			t.Fatalf("%s payload mismatch", length)
		}
	}
}

func fskCtrlAbsFloat(v float64) float64 { return mfskAbsFloat(v) }

func TestFSKCtrlDetectMinus15dB(t *testing.T) {
	cases := []struct {
		length FSKCtrlLength
		pay    []byte
		seed   int64
		lead   int
	}{
		{FSKCtrlLengthShort, fskCtrlGoldenShortPayload(), 101, 1008}, // between 32-sample grid points
		{FSKCtrlLengthLong, fskCtrlGoldenLongPayload(), 202, 1040},
	}
	halfSym := fskCtrlSymSamp / 2
	for _, tc := range cases {
		audio, err := ModulateFSKCtrl(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		lead := make([]float64, tc.lead)
		buf := fskCtrlConcatLead(lead, audio)
		rng := rand.New(rand.NewSource(tc.seed))
		fskCtrlAddAWGN2500(buf, -15, rng)

		dets := DetectFSKCtrl(buf)
		found := false
		var best FSKCtrlDetection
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
		res, decErr := DecodeAtFSKCtrl(buf, FSKCtrlDetection{Length: tc.length, Start: tc.lead, FreqHz: 0})
		if !found {
			t.Fatalf("%s -15 dB seed %d: Detect missed frame; dets=%+v DecodeAt err=%v payloadMatch=%v",
				tc.length, tc.seed, dets, decErr, decErr == nil && fskCtrlBitsEqual(res.Payload, tc.pay))
		}
		if decErr != nil || !fskCtrlBitsEqual(res.Payload, tc.pay) {
			t.Logf("%s -15 dB seed %d: Detect ok start=%d score=%.4f snr=%.2f; DecodeAt at true start err=%v results=%+v",
				tc.length, tc.seed, best.Start, best.Score, best.SNRDB, decErr, DecodeFSKCtrl(buf))
		}
	}
}

func TestFSKCtrlSearchTimedWindow(t *testing.T) {
	pay := fskCtrlGoldenShortPayload()
	audio, err := ModulateFSKCtrl(FSKCtrlLengthShort, pay)
	if err != nil {
		t.Fatal(err)
	}
	trueStart := 8000
	buf := fskCtrlConcatLead(make([]float64, trueStart), audio)

	inside := trueStart - int(0.3*float64(fskCtrlSampleRate))
	got, err := SearchTimedFSKCtrl(buf, FSKCtrlLengthShort, inside)
	if err != nil {
		t.Fatalf("timed search 0.3 s early: %v", err)
	}
	if !fskCtrlBitsEqual(got.Payload, pay) {
		t.Fatal("timed search decoded the wrong payload")
	}

	outside := trueStart - int(0.7*float64(fskCtrlSampleRate))
	if outside < 0 {
		outside = 0
	}
	if _, err := SearchTimedFSKCtrl(buf, FSKCtrlLengthShort, outside); err == nil {
		t.Fatal("timed search should ignore a frame outside the ±0.5 s window")
	}
}

func TestFSKCtrlReservedLongContentKept(t *testing.T) {
	from, err := PackFSKCtrlCallsign("KE0CPH")
	if err != nil {
		t.Fatal(err)
	}

	reservedInner := make([]byte, fskCtrlLongPayloadBits)
	fskCtrlPutBits(reservedInner, 0, FSKCtrlVersionV070, 4)
	fskCtrlPutBits(reservedInner, 4, FSKCtrlPurposeStationID, 2)
	fskCtrlPutBits(reservedInner, 6, 44, 8)
	inner := make([]byte, fskCtrlCallsignBits)
	fskCtrlPutBits(inner, 0, 0, 4) // reserved inner type
	fskCtrlPutBits64(reservedInner, 14, fskCtrlGetBits64(inner, 0, fskCtrlCallsignBits), 41)
	fskCtrlPutBits64(reservedInner, 55, from, 41)
	fskCtrlPutBits(reservedInner, 96, FSKCtrlIDKindACKID<<6, 8)

	audio, err := ModulateFSKCtrl(FSKCtrlLengthLong, reservedInner)
	if err != nil {
		t.Fatal(err)
	}
	res, err := DecodeAtFSKCtrl(audio, FSKCtrlDetection{Length: FSKCtrlLengthLong, Start: 0})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Reserved || res.Long == nil {
		t.Fatalf("reserved inner should keep the long frame: %+v", res)
	}
	if res.Long.Version != FSKCtrlVersionV070 || res.Long.Purpose != FSKCtrlPurposeStationID || res.Long.Session != 44 {
		t.Fatalf("reserved inner header %+v", res.Long)
	}
	if res.Long.From != "KE0CPH" || res.Long.Kind != FSKCtrlIDKindACKID {
		t.Fatalf("reserved inner from/kind %+v", res.Long)
	}
	if !res.Long.Inner.Reserved {
		t.Fatal("inner payload should be flagged reserved")
	}

	badCall := make([]byte, fskCtrlLongPayloadBits)
	fskCtrlPutBits(badCall, 0, FSKCtrlVersionV070, 4)
	fskCtrlPutBits(badCall, 4, FSKCtrlPurposeCall, 2)
	fskCtrlPutBits(badCall, 6, 9, 8)
	fskCtrlPutBits64(badCall, 14, fskCtrlCQRaw, 41)
	fskCtrlPutBits64(badCall, 55, 0, 41) // invalid from
	audio, err = ModulateFSKCtrl(FSKCtrlLengthLong, badCall)
	if err != nil {
		t.Fatal(err)
	}
	res, err = DecodeAtFSKCtrl(audio, FSKCtrlDetection{Length: FSKCtrlLengthLong, Start: 0})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Reserved || res.Long != nil {
		t.Fatalf("invalid callsign should keep raw payload with Long nil: %+v", res)
	}
	if !fskCtrlBitsEqual(res.Payload, badCall) {
		t.Fatal("invalid callsign payload mismatch")
	}
}

func TestFSKCtrlDecodeAtRejectsBadLength(t *testing.T) {
	audio, err := ModulateFSKCtrl(FSKCtrlLengthShort, fskCtrlGoldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeAtFSKCtrl(audio, FSKCtrlDetection{Length: 0, Start: 0}); err == nil {
		t.Fatal("length 0 should be rejected")
	}
	if _, err := DecodeAtFSKCtrl(audio, FSKCtrlDetection{Length: 3, Start: 0}); err == nil {
		t.Fatal("length 3 should be rejected")
	}
}

func TestFSKCtrlModulatorEnvelopeAndPhase(t *testing.T) {
	ch, err := fskCtrlEncodeChain(FSKCtrlLengthShort, fskCtrlGoldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	audio := fskCtrlModulateTones(ch.Tones, 0)
	if len(audio) != FSKCtrlShortSamples {
		t.Fatalf("samples %d", len(audio))
	}

	// Reconstruct the documented continuous-phase waveform and compare.
	phase := 0.0
	maxFreq := fskCtrlToneHz(15, 0)
	maxStep := fskCtrlPeakAmp * 2 * math.Sin(math.Pi*maxFreq/float64(fskCtrlSampleRate)) * 1.05
	for n := 0; n < len(audio); n++ {
		f := fskCtrlInstFreq(ch.Tones, n, 0)
		want := fskCtrlFadeGain(n, len(audio)) * fskCtrlPeakAmp * math.Sin(phase)
		if math.Abs(audio[n]-want) > 1e-12 {
			t.Fatalf("sample %d = %g, want %g", n, audio[n], want)
		}
		if n > 0 && math.Abs(audio[n]-audio[n-1]) > maxStep+1e-9 {
			t.Fatalf("phase jump at sample %d: delta %g > %g", n, math.Abs(audio[n]-audio[n-1]), maxStep)
		}
		phase += 2 * math.Pi * f / float64(fskCtrlSampleRate)
	}

	for n := fskCtrlFadeSamp; n < len(audio)-fskCtrlFadeSamp; n++ {
		if math.Abs(audio[n]) > fskCtrlPeakAmp+1e-12 {
			t.Fatalf("sample %d amplitude %g exceeds peak", n, math.Abs(audio[n]))
		}
	}
	for s := 1; s < fskCtrlShortTotalSyms-1; s++ {
		peak := 0.0
		for i := 0; i < fskCtrlSymSamp; i++ {
			a := math.Abs(audio[s*fskCtrlSymSamp+i])
			if a > peak {
				peak = a
			}
		}
		if peak < fskCtrlPeakAmp*0.98 {
			t.Fatalf("symbol %d peak %g, want near %g", s, peak, fskCtrlPeakAmp)
		}
	}

	// Symbol boundary: last sample of a symbol and first of the next stay continuous.
	for s := 1; s < fskCtrlShortTotalSyms; s++ {
		b := s * fskCtrlSymSamp
		if math.Abs(audio[b]-audio[b-1]) > maxStep+1e-9 {
			t.Fatalf("boundary %d delta %g", s, math.Abs(audio[b]-audio[b-1]))
		}
	}
}

func TestFSKCtrlSearchTimedBothLengthsAndBoundaries(t *testing.T) {
	half := fskCtrlTimedSearchHalfWindow
	cases := []struct {
		length FSKCtrlLength
		pay    []byte
		start  int
	}{
		{FSKCtrlLengthShort, fskCtrlGoldenShortPayload(), 9000},
		{FSKCtrlLengthLong, fskCtrlGoldenLongPayload(), 11000},
	}
	for _, tc := range cases {
		audio, err := ModulateFSKCtrl(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		buf := fskCtrlConcatLead(make([]float64, tc.start), audio)
		try := func(expected int, wantOK bool) {
			t.Helper()
			got, err := SearchTimedFSKCtrl(buf, tc.length, expected)
			if wantOK {
				if err != nil {
					t.Fatalf("%s expected %d: %v", tc.length, expected, err)
				}
				if fskCtrlAbsInt(got.Start-tc.start) > 2 {
					t.Fatalf("%s expected %d: start %d, want %d", tc.length, expected, got.Start, tc.start)
				}
				if !fskCtrlBitsEqual(got.Payload, tc.pay) {
					t.Fatalf("%s expected %d: payload mismatch", tc.length, expected)
				}
				if got.Start < expected-half || got.Start > expected+half {
					t.Fatalf("%s refined start %d outside window around %d", tc.length, got.Start, expected)
				}
			} else if err == nil {
				t.Fatalf("%s expected %d: frame outside window was reported at %d", tc.length, expected, got.Start)
			}
		}
		try(tc.start-int(0.3*float64(fskCtrlSampleRate)), true)
		try(tc.start+int(0.3*float64(fskCtrlSampleRate)), true)
		try(tc.start-half+8, true)
		try(tc.start+half-8, true)
		try(tc.start-half-400, false)
		try(tc.start+half+400, false)
	}
}

func TestFSKCtrlACKIDSpareBitsIgnoredOnReceive(t *testing.T) {
	from, err := PackFSKCtrlCallsign("KE0CPH")
	if err != nil {
		t.Fatal(err)
	}
	inner := FSKCtrlAckIDInner{Type: FSKCtrlShortACK, APP: true, SACK: 0x15, NextExp: 3, Gear: 2, Length: 1}
	raw, err := fskCtrlPackInner(inner)
	if err != nil {
		t.Fatal(err)
	}
	bits := make([]byte, fskCtrlCallsignBits)
	fskCtrlPutBits64(bits, 0, raw, fskCtrlCallsignBits)
	for i := 26; i < 41; i++ {
		bits[i] = 1
	}
	payload := make([]byte, fskCtrlLongPayloadBits)
	fskCtrlPutBits(payload, 0, FSKCtrlVersionV070, 4)
	fskCtrlPutBits(payload, 4, FSKCtrlPurposeStationID, 2)
	fskCtrlPutBits(payload, 6, 21, 8)
	fskCtrlPutBits64(payload, 14, fskCtrlGetBits64(bits, 0, fskCtrlCallsignBits), 41)
	fskCtrlPutBits64(payload, 55, from, 41)
	fskCtrlPutBits(payload, 96, FSKCtrlIDKindACKID<<6, 8)

	got, err := UnpackFSKCtrlLong(payload)
	if err != nil {
		t.Fatal(err)
	}
	if got.Inner.Spare != 0 {
		t.Fatalf("spare = %d, want 0", got.Inner.Spare)
	}
	if got.Inner.Type != FSKCtrlShortACK || !got.Inner.APP || got.Inner.SACK != 0x15 || got.Inner.NextExp != 3 || got.Inner.Gear != 2 || got.Inner.Length != 1 {
		t.Fatalf("inner changed: %+v", got.Inner)
	}

	clean, err := PackFSKCtrlLong(FSKCtrlLongFrame{Purpose: FSKCtrlPurposeStationID, Session: 21, From: "KE0CPH", Kind: FSKCtrlIDKindACKID, Inner: inner})
	if err != nil {
		t.Fatal(err)
	}
	gotClean, err := UnpackFSKCtrlLong(clean)
	if err != nil {
		t.Fatal(err)
	}
	if gotClean.Inner != got.Inner {
		t.Fatalf("spare bits changed unpack: %+v vs %+v", got.Inner, gotClean.Inner)
	}
}

func TestFSKCtrlReceivedStationIDKindsReserved(t *testing.T) {
	from, err := PackFSKCtrlCallsign("KE0CPH")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []int{2, 3} {
		payload := make([]byte, fskCtrlLongPayloadBits)
		fskCtrlPutBits(payload, 0, FSKCtrlVersionV070, 4)
		fskCtrlPutBits(payload, 4, FSKCtrlPurposeStationID, 2)
		fskCtrlPutBits(payload, 6, 7, 8)
		fskCtrlPutBits64(payload, 14, fskCtrlCQRaw, 41)
		fskCtrlPutBits64(payload, 55, from, 41)
		fskCtrlPutBits(payload, 96, kind<<6, 8)
		got, err := UnpackFSKCtrlLong(payload)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Reserved || got.Kind != kind {
			t.Fatalf("kind %d: %+v", kind, got)
		}
	}
}

func TestFSKCtrlDetectCapIsPerThirtySeconds(t *testing.T) {
	var dets []FSKCtrlDetection
	for win := 0; win < 3; win++ {
		base := win * fskCtrlDetectCapWindow
		for i := 0; i < 10; i++ {
			dets = append(dets, FSKCtrlDetection{
				Length: FSKCtrlLengthShort,
				Start:  base + 1000 + i*2000,
				Score:  0.20 + float64(i)*0.01,
			})
		}
	}
	got := fskCtrlCapDetectionsPerWindow(dets)
	if len(got) != 24 {
		t.Fatalf("kept %d detections, want 24", len(got))
	}
	counts := map[int]int{}
	minScore := map[int]float64{}
	for _, d := range got {
		bin := d.Start / fskCtrlDetectCapWindow
		counts[bin]++
		if _, ok := minScore[bin]; !ok || d.Score < minScore[bin] {
			minScore[bin] = d.Score
		}
	}
	for win := 0; win < 3; win++ {
		if counts[win] != 8 {
			t.Fatalf("window %d kept %d, want 8", win, counts[win])
		}
		if minScore[win] < 0.22-1e-9 {
			t.Fatalf("window %d kept a weak candidate score %.2f", win, minScore[win])
		}
	}
}

func TestFSKCtrlFrequencyRefineUsesCoarseBase(t *testing.T) {
	pay := fskCtrlGoldenShortPayload()
	ch, err := fskCtrlEncodeChain(FSKCtrlLengthShort, pay)
	if err != nil {
		t.Fatal(err)
	}
	audio := fskCtrlModulateTones(ch.Tones, 23)
	dets := DetectFSKCtrl(audio)
	found := false
	for _, d := range dets {
		if d.Length == FSKCtrlLengthShort && math.Abs(d.FreqHz-23) <= 2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("CFO 23 Hz not recovered: %+v", dets)
	}
}

func TestFSKCtrlLogI0KnownValues(t *testing.T) {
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
		got := fskCtrlLogI0(tc.x)
		if math.Abs(got-tc.want) > 2e-6 {
			t.Fatalf("logI0(%g) = %.12g, want %.12g", tc.x, got, tc.want)
		}
		if fskCtrlLogI0(-tc.x) != got && tc.x != 0 {
			t.Fatalf("logI0 should be even at %g", tc.x)
		}
	}
	for _, x := range []float64{20, 50, 100, 1e3, 1e6, 1e12} {
		got := fskCtrlLogI0(x)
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

func TestFSKCtrlForcedIterativeRoundTrip(t *testing.T) {
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		res, _, err := fskCtrlDecodeAt(audio, FSKCtrlDetection{Length: length, Start: 0}, fskCtrlDecodeIterativeOnly)
		if err != nil {
			t.Fatalf("%s clean iterative: %v", length, err)
		}
		if !fskCtrlBitsEqual(res.Payload, pay) || !res.Iterative {
			t.Fatalf("%s clean iterative payload/flag mismatch", length)
		}

		noisy := append([]float64(nil), audio...)
		fskCtrlAddAWGN2500(noisy, -8, rand.New(rand.NewSource(8)))
		res, _, err = fskCtrlDecodeAt(noisy, FSKCtrlDetection{Length: length, Start: 0}, fskCtrlDecodeIterativeOnly)
		if err != nil {
			t.Fatalf("%s -8 dB iterative: %v", length, err)
		}
		if !fskCtrlBitsEqual(res.Payload, pay) || !res.Iterative {
			t.Fatalf("%s -8 dB iterative payload/flag mismatch", length)
		}
	}
}

func TestFSKCtrlPlainSuccessUnchanged(t *testing.T) {
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		noisy := append([]float64(nil), audio...)
		fskCtrlAddAWGN2500(noisy, -8, rand.New(rand.NewSource(21)))
		plain, _, err := fskCtrlDecodeAt(noisy, FSKCtrlDetection{Length: length, Start: 0}, fskCtrlDecodePlainOnly)
		if err != nil {
			t.Fatalf("%s plain -8 dB: %v", length, err)
		}
		got, err := DecodeAtFSKCtrl(noisy, FSKCtrlDetection{Length: length, Start: 0})
		if err != nil {
			t.Fatal(err)
		}
		if got.Iterative {
			t.Fatalf("%s plain success marked iterative", length)
		}
		if !fskCtrlBitsEqual(got.Payload, plain.Payload) || !fskCtrlBitsEqual(got.Payload, pay) {
			t.Fatalf("%s payload changed on plain success", length)
		}
	}
}

func TestFSKCtrlFallbackRecoversPlainFailure(t *testing.T) {
	cases := []struct {
		length FSKCtrlLength
		snr    float64
		seed   int64
	}{
		{FSKCtrlLengthShort, -16.5, 1},
		{FSKCtrlLengthLong, -15.5, 1},
	}
	for _, tc := range cases {
		pay := fskCtrlGoldenShortPayload()
		if tc.length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(tc.length, pay)
		if err != nil {
			t.Fatal(err)
		}
		noisy := append([]float64(nil), audio...)
		fskCtrlAddAWGN2500(noisy, tc.snr, rand.New(rand.NewSource(tc.seed)))
		if _, _, err := fskCtrlDecodeAt(noisy, FSKCtrlDetection{Length: tc.length, Start: 0}, fskCtrlDecodePlainOnly); err == nil {
			t.Fatalf("%s seed %d: plain unexpectedly succeeded", tc.length, tc.seed)
		}
		res, tr, err := fskCtrlDecodeAt(noisy, FSKCtrlDetection{Length: tc.length, Start: 0}, fskCtrlDecodeDefault)
		if err != nil {
			t.Fatalf("%s seed %d: fallback failed: %v", tc.length, tc.seed, err)
		}
		if !res.Iterative || !fskCtrlBitsEqual(res.Payload, pay) {
			t.Fatalf("%s seed %d: fallback payload/flag mismatch iterative=%v", tc.length, tc.seed, res.Iterative)
		}
		if tr.passes < 1 {
			t.Fatalf("%s seed %d: expected at least one iterative pass", tc.length, tc.seed)
		}
		t.Logf("%s fallback seed %d snr %.1f passes %d", tc.length, tc.seed, tc.snr, tr.passes)
	}
}

func TestFSKCtrlIterativeSixPassTiming(t *testing.T) {
	rng := rand.New(rand.NewSource(99))
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		noise := make([]float64, length.Samples())
		for i := range noise {
			noise[i] = rng.NormFloat64() * 0.2
		}
		d := FSKCtrlDetection{Length: length, Start: 0}
		// Warm the correlator tables.
		_, _, _ = fskCtrlDecodeAt(noise, d, fskCtrlDecodeIterativeOnly)
		var best time.Duration
		var tr fskCtrlDecodeTrace
		for i := 0; i < 5; i++ {
			t0 := time.Now()
			_, tr, _ = fskCtrlDecodeAt(noise, d, fskCtrlDecodeIterativeOnly)
			dt := time.Since(t0)
			if i == 0 || dt < best {
				best = dt
			}
		}
		t.Logf("%s 6-pass failure best %s passes=%d crcWords=%d", length, best, tr.passes, len(tr.crcWords))
		if tr.passes != fskCtrlIterMaxPasses {
			t.Fatalf("%s expected %d iterative passes, got %d", length, fskCtrlIterMaxPasses, tr.passes)
		}
		if best > 10*time.Millisecond {
			t.Logf("%s 6-pass failure took %s, above the 10 ms target", length, best)
		}
		if best > 50*time.Millisecond {
			t.Fatalf("%s 6-pass failure took %s", length, best)
		}
	}
}

func BenchmarkFSKCtrlIterativeSixPassFailure(b *testing.B) {
	rng := rand.New(rand.NewSource(99))
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		noise := make([]float64, length.Samples())
		for i := range noise {
			noise[i] = rng.NormFloat64() * 0.2
		}
		d := FSKCtrlDetection{Length: length, Start: 0}
		b.Run(length.String(), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				_, _, _ = fskCtrlDecodeAt(noise, d, fskCtrlDecodeIterativeOnly)
			}
		})
	}
}
