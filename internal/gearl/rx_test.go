package gearl

import (
	"math/rand"
	"testing"
	"time"
)

func TestRoundTripCleanAndModerateSNR(t *testing.T) {
	lengths := []int{0, 1, 27}
	for _, n := range lengths {
		pay := testPayload(n, int64(100+n))
		h := testHeader(0x21, 0x07, n)
		audio, err := Modulate(h, pay)
		if err != nil {
			t.Fatal(err)
		}
		for _, disable := range []bool{false, true} {
			opt := Options{DisableIterative: disable}
			res, err := DecodeAtWithOptions(audio, Detection{Start: 0}, opt)
			if err != nil {
				t.Fatalf("clean L=%d disable=%v: %v", n, disable, err)
			}
			if res.Iterative {
				t.Fatalf("clean L=%d marked iterative", n)
			}
			if !bytesEqual(res.Payload, pay) || res.Header.Session != h.Session || res.Header.Seq != h.Seq {
				t.Fatalf("clean L=%d payload/header mismatch", n)
			}

			noisy := append([]float64(nil), audio...)
			addAWGN2500(noisy, 0, rand.New(rand.NewSource(int64(200+n))))
			res, err = DecodeAtWithOptions(noisy, Detection{Start: 0}, opt)
			if err != nil {
				t.Fatalf("0 dB L=%d disable=%v: %v", n, disable, err)
			}
			if !bytesEqual(res.Payload, pay) {
				t.Fatalf("0 dB L=%d payload mismatch", n)
			}
			if res.Iterative {
				t.Fatalf("0 dB L=%d unexpectedly iterative", n)
			}
		}
	}
}

func TestPlainSuccessNotIterative(t *testing.T) {
	pay := testPayload(8, 9)
	h := testHeader(3, 4, 8)
	audio, err := Modulate(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	noisy := append([]float64(nil), audio...)
	addAWGN2500(noisy, -6, rand.New(rand.NewSource(21)))
	plain, err := DecodeAtWithOptions(noisy, Detection{Start: 0}, Options{DisableIterative: true})
	if err != nil {
		t.Fatalf("plain: %v", err)
	}
	got, err := DecodeAt(noisy, Detection{Start: 0})
	if err != nil {
		t.Fatal(err)
	}
	if got.Iterative {
		t.Fatal("plain success marked iterative")
	}
	if !bytesEqual(got.Payload, plain.Payload) || !bytesEqual(got.Payload, pay) {
		t.Fatal("payload changed on plain success")
	}
}

func TestBatchDetectOffsetAndCFO(t *testing.T) {
	pay := testPayload(5, 11)
	h := testHeader(0x44, 0x02, 5)
	ch, err := EncodeChain(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	const lead = 1800
	const cfo = 30.0
	audio := ModulateTones(ch.Tones, cfo)
	leadBuf := make([]float64, lead)
	buf := concatLead(leadBuf, audio)
	dets := Detect(buf)
	found := false
	var d Detection
	for _, cand := range dets {
		if absInt(cand.Start-lead) <= 8 {
			found = true
			d = cand
			break
		}
	}
	if !found {
		t.Fatalf("no detection near start %d: %+v", lead, dets)
	}
	if absFloat(d.FreqHz-cfo) > 1.5 {
		t.Fatalf("CFO %.2f, want %.1f", d.FreqHz, cfo)
	}
	res, err := DecodeAt(buf, d)
	if err != nil {
		t.Fatal(err)
	}
	if !bytesEqual(res.Payload, pay) {
		t.Fatal("decoded payload mismatch")
	}
	got := Decode(buf)
	ok := false
	for _, r := range got {
		if bytesEqual(r.Payload, pay) {
			ok = true
		}
	}
	if !ok {
		t.Fatal("Decode did not return the frame")
	}
}

func TestTimedSearchWindow(t *testing.T) {
	pay := testPayload(3, 15)
	h := testHeader(9, 1, 3)
	ch, err := EncodeChain(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	const lead = 8000
	audio := ModulateTones(ch.Tones, -12.5)
	buf := concatLead(make([]float64, lead), audio)

	res, err := SearchTimed(buf, lead+2000)
	if err != nil {
		t.Fatalf("timed search inside window: %v (start %d freq %.2f)", err, res.Start, res.FreqHz)
	}
	if absInt(res.Start-lead) > 8 {
		t.Fatalf("timed start %d, want %d", res.Start, lead)
	}
	if !bytesEqual(res.Payload, pay) {
		t.Fatal("timed payload mismatch")
	}

	// Expected start more than 0.5 s away from the true start.
	miss, err := SearchTimed(buf, lead+SampleRate)
	if err == nil && bytesEqual(miss.Payload, pay) {
		t.Fatalf("timed search reported a frame outside the window: start %d", miss.Start)
	}
	d, derr := SearchTimedDetection(buf, lead+SampleRate)
	if derr == nil && absInt(d.Start-lead) <= 8 {
		t.Fatalf("timed detection locked onto a frame outside the window: %+v", d)
	}
}

func TestSNREstimateAWGN(t *testing.T) {
	pay := testPayload(10, 4)
	h := testHeader(1, 1, 10)
	audio, err := Modulate(h, pay)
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
		addAWGN2500(noisy, tc.snr, rand.New(rand.NewSource(tc.seed)))
		res, err := DecodeAt(noisy, Detection{Start: 0})
		if err != nil {
			t.Fatalf("SNR %.0f decode: %v", tc.snr, err)
		}
		if !res.SNRValid {
			t.Fatalf("SNR %.0f estimate invalid", tc.snr)
		}
		if absFloat(res.SNRDB-tc.snr) > 2.0 {
			t.Fatalf("SNR %.0f estimate %.2f, error %.2f dB", tc.snr, res.SNRDB, res.SNRDB-tc.snr)
		}
	}
}

func TestDecodeTiming(t *testing.T) {
	pay := testPayload(12, 8)
	h := testHeader(2, 2, 12)
	audio, err := Modulate(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	dets := Detect(audio)
	if len(dets) == 0 {
		t.Fatal("no detection on clean frame")
	}
	t0 := time.Now()
	res, err := DecodeAt(audio, dets[0])
	plainDT := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Iterative {
		t.Fatal("clean decode used iterative fallback")
	}
	t.Logf("plain success decode of a detected frame: %s", plainDT)

	rng := rand.New(rand.NewSource(99))
	noise := make([]float64, Samples)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.2
	}
	_, tr, _ := decodeAt(noise, Detection{Start: 0}, Options{})
	t1 := time.Now()
	_, tr, _ = decodeAt(noise, Detection{Start: 0}, Options{})
	failDT := time.Since(t1)
	t.Logf("full 6-pass fallback failure: %s passes=%d", failDT, tr.passes)
	if tr.passes != iterMaxPasses {
		t.Fatalf("expected %d iterative passes on noise, got %d", iterMaxPasses, tr.passes)
	}
}

func TestFallbackRecoversPlainFailure(t *testing.T) {
	pay := testPayload(16, 77)
	h := testHeader(0x11, 0x22, 16)
	audio, err := Modulate(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	const snr = -16.0
	const seed = 2
	noisy := append([]float64(nil), audio...)
	addAWGN2500(noisy, snr, rand.New(rand.NewSource(seed)))
	if _, err := DecodeAtWithOptions(noisy, Detection{Start: 0}, Options{DisableIterative: true}); err == nil {
		t.Fatal("plain unexpectedly succeeded on the recorded case")
	}
	res, err := DecodeAt(noisy, Detection{Start: 0})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Iterative || !bytesEqual(res.Payload, pay) {
		t.Fatalf("fallback payload/flag mismatch iterative=%v", res.Iterative)
	}
}
