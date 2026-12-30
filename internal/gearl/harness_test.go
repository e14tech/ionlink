package gearl

import (
	"math"
	"math/rand"
	"testing"
)

func TestFadedTrialNoiseIndependentOfFramePower(t *testing.T) {
	// Two faded copies of the same frame, scaled to different powers.
	// Noise added by the sweep harness must not follow the faded power.
	h, pay := distinctPayload(1, 0)
	audio, err := Modulate(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	weak := append([]float64(nil), audio...)
	strong := append([]float64(nil), audio...)
	for i := range weak {
		weak[i] *= 0.25
		strong[i] *= 2.0
	}
	weakClip := concatLead(make([]float64, 800), weak)
	strongClip := concatLead(make([]float64, 800), strong)
	weakNoisy := append([]float64(nil), weakClip...)
	strongNoisy := append([]float64(nil), strongClip...)
	const snr = -12.0
	addNoiseFromPower(weakNoisy, nominalFramePower, snr, rand.New(rand.NewSource(7)))
	addNoiseFromPower(strongNoisy, nominalFramePower, snr, rand.New(rand.NewSource(7)))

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
	tr := fadingTrace{parts: []fadingPart{{
		samples:  weakClip,
		starts:   []int{800},
		cfos:     []float64{0},
		payloads: [][]byte{pay},
		headers:  []Header{h},
	}}}
	trStrong := fadingTrace{parts: []fadingPart{{
		samples:  strongClip,
		starts:   []int{800},
		cfos:     []float64{0},
		payloads: [][]byte{pay},
		headers:  []Header{h},
	}}}
	gotWeak, _, _, _, err := impairTrial("good", tr, snr, 0)
	if err != nil {
		t.Fatal(err)
	}
	gotStrong, _, _, _, err := impairTrial("good", trStrong, snr, 0)
	if err != nil {
		t.Fatal(err)
	}
	pw = noisePower(weakClip, gotWeak)
	ps = noisePower(strongClip, gotStrong)
	if math.Abs(pw-ps)/math.Max(pw, 1e-18) > 1e-9 {
		t.Fatalf("impairTrial noise power depends on faded frame power: weak %.6g strong %.6g", pw, ps)
	}

	if _, _, _, _, err := impairTrial("good", fadingTrace{}, snr, 0); err == nil {
		t.Fatal("missing fading frame must fail")
	}
}
