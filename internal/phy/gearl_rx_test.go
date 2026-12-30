package phy

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

func TestGearLRoundTripCleanAndModerateSNR(t *testing.T) {
	lengths := []int{0, 1, 27}
	for _, n := range lengths {
		pay := gearLTestPayload(n, int64(100+n))
		h := gearLTestHeader(0x21, 0x07, n)
		audio, err := ModulateGearL(h, pay)
		if err != nil {
			t.Fatal(err)
		}
		for _, disable := range []bool{false, true} {
			opt := GearLOptions{DisableIterative: disable}
			res, err := DecodeAtGearLWithOptions(audio, GearLDetection{Start: 0}, opt)
			if err != nil {
				t.Fatalf("clean L=%d disable=%v: %v", n, disable, err)
			}
			if res.Iterative {
				t.Fatalf("clean L=%d marked iterative", n)
			}
			if !gearLBytesEqual(res.Payload, pay) || res.Header.Session != h.Session || res.Header.Seq != h.Seq {
				t.Fatalf("clean L=%d payload/header mismatch", n)
			}

			noisy := append([]float64(nil), audio...)
			gearLAddAWGN2500(noisy, 0, rand.New(rand.NewSource(int64(200+n))))
			res, err = DecodeAtGearLWithOptions(noisy, GearLDetection{Start: 0}, opt)
			if err != nil {
				t.Fatalf("0 dB L=%d disable=%v: %v", n, disable, err)
			}
			if !gearLBytesEqual(res.Payload, pay) {
				t.Fatalf("0 dB L=%d payload mismatch", n)
			}
			if res.Iterative {
				t.Fatalf("0 dB L=%d unexpectedly iterative", n)
			}
		}
	}
}

func TestGearLPlainSuccessNotIterative(t *testing.T) {
	pay := gearLTestPayload(8, 9)
	h := gearLTestHeader(3, 4, 8)
	audio, err := ModulateGearL(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	noisy := append([]float64(nil), audio...)
	gearLAddAWGN2500(noisy, -6, rand.New(rand.NewSource(21)))
	plain, err := DecodeAtGearLWithOptions(noisy, GearLDetection{Start: 0}, GearLOptions{DisableIterative: true})
	if err != nil {
		t.Fatalf("plain: %v", err)
	}
	got, err := DecodeAtGearL(noisy, GearLDetection{Start: 0})
	if err != nil {
		t.Fatal(err)
	}
	if got.Iterative {
		t.Fatal("plain success marked iterative")
	}
	if !gearLBytesEqual(got.Payload, plain.Payload) || !gearLBytesEqual(got.Payload, pay) {
		t.Fatal("payload changed on plain success")
	}
}

func TestGearLBatchDetectOffsetAndCFO(t *testing.T) {
	pay := gearLTestPayload(5, 11)
	h := gearLTestHeader(0x44, 0x02, 5)
	ch, err := gearLEncodeChain(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	const lead = 1800
	const cfo = 30.0
	audio := gearLModulateTones(ch.Tones, cfo)
	leadBuf := make([]float64, lead)
	buf := gearLConcatLead(leadBuf, audio)
	dets := DetectGearL(buf)
	found := false
	var d GearLDetection
	for _, cand := range dets {
		if gearLAbsInt(cand.Start-lead) <= 8 {
			found = true
			d = cand
			break
		}
	}
	if !found {
		t.Fatalf("no detection near start %d: %+v", lead, dets)
	}
	if gearLAbsFloat(d.FreqHz-cfo) > 1.5 {
		t.Fatalf("CFO %.2f, want %.1f", d.FreqHz, cfo)
	}
	res, err := DecodeAtGearL(buf, d)
	if err != nil {
		t.Fatal(err)
	}
	if !gearLBytesEqual(res.Payload, pay) {
		t.Fatal("decoded payload mismatch")
	}
	got := DecodeGearL(buf)
	ok := false
	for _, r := range got {
		if gearLBytesEqual(r.Payload, pay) {
			ok = true
		}
	}
	if !ok {
		t.Fatal("Decode did not return the frame")
	}
}

func TestGearLTimedSearchWindow(t *testing.T) {
	pay := gearLTestPayload(3, 15)
	h := gearLTestHeader(9, 1, 3)
	ch, err := gearLEncodeChain(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	const lead = 8000
	audio := gearLModulateTones(ch.Tones, -12.5)
	buf := gearLConcatLead(make([]float64, lead), audio)

	res, err := SearchTimedGearL(buf, lead+2000)
	if err != nil {
		t.Fatalf("timed search inside window: %v (start %d freq %.2f)", err, res.Start, res.FreqHz)
	}
	if gearLAbsInt(res.Start-lead) > 8 {
		t.Fatalf("timed start %d, want %d", res.Start, lead)
	}
	if !gearLBytesEqual(res.Payload, pay) {
		t.Fatal("timed payload mismatch")
	}

	// Expected start more than 0.5 s away from the true start.
	miss, err := SearchTimedGearL(buf, lead+gearLSampleRate)
	if err == nil && gearLBytesEqual(miss.Payload, pay) {
		t.Fatalf("timed search reported a frame outside the window: start %d", miss.Start)
	}
	d, derr := gearLSearchTimedDetection(buf, lead+gearLSampleRate)
	if derr == nil && gearLAbsInt(d.Start-lead) <= 8 {
		t.Fatalf("timed detection locked onto a frame outside the window: %+v", d)
	}
}

func TestGearLSNREstimateAWGN(t *testing.T) {
	pay := gearLTestPayload(10, 4)
	h := gearLTestHeader(1, 1, 10)
	audio, err := ModulateGearL(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		snr  float64
		seed int64
	}{
		{10, 31},
		{0, 32},
		{-8, 33},
	} {
		noisy := append([]float64(nil), audio...)
		gearLAddAWGN2500(noisy, tc.snr, rand.New(rand.NewSource(tc.seed)))
		res, err := DecodeAtGearL(noisy, GearLDetection{Start: 0})
		if err != nil {
			t.Fatalf("SNR %.0f decode: %v", tc.snr, err)
		}
		if !res.SNRValid {
			t.Fatalf("SNR %.0f estimate invalid", tc.snr)
		}
		if gearLAbsFloat(res.SNRDB-tc.snr) > 2.0 {
			t.Fatalf("SNR %.0f estimate %.2f, error %.2f dB", tc.snr, res.SNRDB, res.SNRDB-tc.snr)
		}
	}
}

func TestGearLDecodeTiming(t *testing.T) {
	pay := gearLTestPayload(12, 8)
	h := gearLTestHeader(2, 2, 12)
	audio, err := ModulateGearL(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	dets := DetectGearL(audio)
	if len(dets) == 0 {
		t.Fatal("no detection on clean frame")
	}
	t0 := time.Now()
	res, err := DecodeAtGearL(audio, dets[0])
	plainDT := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Iterative {
		t.Fatal("clean decode used iterative fallback")
	}
	t.Logf("plain success decode of a detected frame: %s", plainDT)

	rng := rand.New(rand.NewSource(99))
	noise := make([]float64, GearLSamples)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.2
	}
	_, tr, _ := gearLDecodeAt(noise, GearLDetection{Start: 0}, GearLOptions{})
	t1 := time.Now()
	_, tr, _ = gearLDecodeAt(noise, GearLDetection{Start: 0}, GearLOptions{})
	failDT := time.Since(t1)
	t.Logf("full 6-pass fallback failure: %s passes=%d", failDT, tr.passes)
	if tr.passes != gearLIterMaxPasses {
		t.Fatalf("expected %d iterative passes on noise, got %d", gearLIterMaxPasses, tr.passes)
	}
}

func TestGearLFallbackRecoversPlainFailure(t *testing.T) {
	pay := gearLTestPayload(16, 77)
	h := gearLTestHeader(0x11, 0x22, 16)
	audio, err := ModulateGearL(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	const snr = -16.0
	const seed = 2
	noisy := append([]float64(nil), audio...)
	gearLAddAWGN2500(noisy, snr, rand.New(rand.NewSource(seed)))
	if _, err := DecodeAtGearLWithOptions(noisy, GearLDetection{Start: 0}, GearLOptions{DisableIterative: true}); err == nil {
		t.Fatal("plain unexpectedly succeeded on the recorded case")
	}
	res, err := DecodeAtGearL(noisy, GearLDetection{Start: 0})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Iterative || !gearLBytesEqual(res.Payload, pay) {
		t.Fatalf("fallback payload/flag mismatch iterative=%v", res.Iterative)
	}
}

func TestGearLFadedTrialNoiseIndependentOfFramePower(t *testing.T) {
	// Two faded copies of the same frame, scaled to different powers.
	// Noise added by the sweep harness must not follow the faded power.
	h, pay := gearLDistinctPayload(1, 0)
	audio, err := ModulateGearL(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	weak := append([]float64(nil), audio...)
	strong := append([]float64(nil), audio...)
	for i := range weak {
		weak[i] *= 0.25
		strong[i] *= 2.0
	}
	weakClip := gearLConcatLead(make([]float64, 800), weak)
	strongClip := gearLConcatLead(make([]float64, 800), strong)
	weakNoisy := append([]float64(nil), weakClip...)
	strongNoisy := append([]float64(nil), strongClip...)
	const snr = -12.0
	gearLAddNoiseFromPower(weakNoisy, gearLNominalFramePower, snr, rand.New(rand.NewSource(7)))
	gearLAddNoiseFromPower(strongNoisy, gearLNominalFramePower, snr, rand.New(rand.NewSource(7)))

	noisePower := func(clean, noisy []float64) float64 {
		var p float64
		for i := range clean {
			d := noisy[i] - clean[i]
			p += d * d
		}
		return p / float64(len(clean))
	}
	pw := noisePower(weakClip, weakNoisy)
	ps := noisePower(strongClip, strongNoisy)
	if pw <= 0 || ps <= 0 {
		t.Fatalf("noise power weak %.6g strong %.6g", pw, ps)
	}
	if math.Abs(pw-ps)/pw > 1e-12 {
		t.Fatalf("noise power depends on faded frame power: weak %.6g strong %.6g", pw, ps)
	}

	// The same harness path used by fading trials must also ignore frame power.
	tr := gearLFadingTrace{parts: []gearLFadingPart{{
		samples:  weakClip,
		starts:   []int{800},
		cfos:     []float64{0},
		payloads: [][]byte{pay},
		headers:  []GearLHeader{h},
	}}}
	trStrong := gearLFadingTrace{parts: []gearLFadingPart{{
		samples:  strongClip,
		starts:   []int{800},
		cfos:     []float64{0},
		payloads: [][]byte{pay},
		headers:  []GearLHeader{h},
	}}}
	gotWeak, _, _, _, err := gearLImpairTrial("good", tr, snr, 0)
	if err != nil {
		t.Fatal(err)
	}
	gotStrong, _, _, _, err := gearLImpairTrial("good", trStrong, snr, 0)
	if err != nil {
		t.Fatal(err)
	}
	pw = noisePower(weakClip, gotWeak)
	ps = noisePower(strongClip, gotStrong)
	if math.Abs(pw-ps)/math.Max(pw, 1e-18) > 1e-9 {
		t.Fatalf("impairTrial noise power depends on faded frame power: weak %.6g strong %.6g", pw, ps)
	}

	if _, _, _, _, err := gearLImpairTrial("good", gearLFadingTrace{}, snr, 0); err == nil {
		t.Fatal("missing fading frame must fail")
	}
}
