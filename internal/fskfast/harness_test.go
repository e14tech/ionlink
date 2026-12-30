package fskfast

import (
	"math"
	"math/rand"
	"os"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
)

func TestAWGNMarginNoisePower(t *testing.T) {
	const snr = 0.0
	want := expectedNoisePower(nominalFramePower, snr)
	check := func(name string, clip []float64, start, nSamp int) {
		t.Helper()
		if start <= 0 || start+nSamp >= len(clip) {
			t.Fatalf("%s: clip layout start=%d n=%d len=%d", name, start, nSamp, len(clip))
		}
		lead := framePower(clip, 0, start)
		tail := framePower(clip, start+nSamp, len(clip)-(start+nSamp))
		wholeLead := framePower(clip, 0, start)
		for _, got := range []float64{lead, tail, wholeLead} {
			if math.Abs(got-want)/want > 0.12 {
				t.Fatalf("%s margin power %.5f, want %.5f", name, got, want)
			}
		}
		if lead == 0 || tail == 0 {
			t.Fatalf("%s margins are silent", name)
		}
	}

	clip, start, _, _, err := impairBlind(TypeF4, "awgn", pairedTrace{}, snr, 0, defaultSweep())
	if err != nil {
		t.Fatal(err)
	}
	check("blind", clip, start, Samples(TypeF4))

	clip, start, _, _, _, err = impairTimed(TypeF8, "awgn", pairedTrace{}, snr, 0, defaultSweep())
	if err != nil {
		t.Fatal(err)
	}
	check("timed", clip, start, Samples(TypeF8))

	clip, start, _, _, err = impairMixup("F4", "awgn", nil, snr, 0, defaultSweep())
	if err != nil {
		t.Fatal(err)
	}
	check("mixup", clip, start, Samples(TypeF4))
}

func TestFadingMarginNoisePower(t *testing.T) {
	const snr = 0.0
	want := expectedNoisePower(nominalFramePower, snr)
	pay := goldenShort()
	audio, err := Modulate(TypeF4, pay)
	if err != nil {
		t.Fatal(err)
	}
	raw := placeAWGNClip(audio, clipMargin)
	lt := channel.NewLongTraceITU(4242, channel.ITUGood)
	faded, err := lt.FadeAt(raw, 1000)
	if err != nil {
		t.Fatal(err)
	}
	clip := append([]float64(nil), faded[:len(raw)]...)
	addNoiseFromPower(clip, nominalFramePower, snr, rand.New(rand.NewSource(9)))
	start := clipMargin
	lead := framePower(clip, 0, start)
	tail := framePower(clip, start+Samples(TypeF4), len(clip)-(start+Samples(TypeF4)))
	for _, got := range []float64{lead, tail} {
		if got == 0 {
			t.Fatal("fading margin is silent")
		}
		if math.Abs(got-want)/want > 0.25 {
			t.Fatalf("fading margin power %.5f, want about %.5f", got, want)
		}
	}
}

func TestPairedTrialIdentity(t *testing.T) {
	cfg := defaultSweep()
	awgn := pairedTrialAWGN(0, 3, cfg)
	if !bitsEqual(awgn[TypeF4].pay, awgn[TypeF8].pay) {
		t.Fatal("paired AWGN payloads differ")
	}
	if awgn[TypeF4].cfo != awgn[TypeF8].cfo {
		t.Fatal("paired AWGN CFO differs")
	}
	if awgn[TypeF4].timing != awgn[TypeF8].timing {
		t.Fatal("paired AWGN timing error differs")
	}
	if !noiseEqual(awgn[TypeF4].unitNoise, awgn[TypeF8].unitNoise, Samples(TypeF4)) {
		t.Fatal("paired AWGN unit noise differs on the overlapping prefix")
	}

	pay := awgn[TypeF4].pay
	cfo := awgn[TypeF4].cfo
	a4, err := ModulateCFO(TypeF4, pay, cfo)
	if err != nil {
		t.Fatal(err)
	}
	a8, err := ModulateCFO(TypeF8, pay, cfo)
	if err != nil {
		t.Fatal(err)
	}
	raw4 := placeAWGNClip(a4, clipMargin)
	raw8 := placeAWGNClip(a8, clipMargin)
	ltA := channel.NewLongTraceITU(fadingSeed("poor", 1, 0), channel.ITUPoor)
	ltB := channel.NewLongTraceITU(fadingSeed("poor", 1, 1), channel.ITUPoor)
	off := 2500
	f4, err := ltA.FadeAt(raw4, off)
	if err != nil {
		t.Fatal(err)
	}
	f8, err := ltA.FadeAt(raw8, off)
	if err != nil {
		t.Fatal(err)
	}
	if len(f4) < len(raw4) || len(f8) < len(raw8) {
		t.Fatal("FadeAt prefix shorter than the aligned clip")
	}
	recon, err := ltA.FadeAt(raw4, off)
	if err != nil {
		t.Fatal(err)
	}
	if tracesDiffer(f4[:len(raw4)], recon[:len(raw4)]) {
		t.Fatal("reconstructed fading of the same frame differs")
	}
	other, err := ltB.FadeAt(raw4, off)
	if err != nil {
		t.Fatal(err)
	}
	if !tracesDiffer(f4[:len(raw4)], other[:len(raw4)]) {
		t.Fatal("different traces produced identical fading")
	}
	_ = cfg
}

func TestDecodeTypesFromDetectedMatches(t *testing.T) {
	pay := payloadFor(TypeF4)
	audio, err := Modulate(TypeF4, pay)
	if err != nil {
		t.Fatal(err)
	}
	want := DecodeTypes(audio, AllTypes, Options{})
	got := decodeTypesFromDetected(audio, AllTypes, detectFastTypes(audio), Options{})
	if len(got) != len(want) {
		t.Fatalf("decoded %d frames, DecodeTypes gave %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Type != want[i].Type || got[i].Start != want[i].Start || !bitsEqual(got[i].Payload, want[i].Payload) {
			t.Fatalf("result %d %+v, want %+v", i, got[i], want[i])
		}
	}

	// Borrowed starts: an F8-length clip that contains a clean F4 frame still
	// lets mixed-type decoding reuse one detection pass.
	lead := 1200
	buf := concatLead(make([]float64, lead), audio)
	want = DecodeTypes(buf, AllTypes, Options{})
	got = decodeTypesFromDetected(buf, AllTypes, detectFastTypes(buf), Options{})
	if len(got) != len(want) {
		t.Fatalf("borrowed decoded %d frames, DecodeTypes gave %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Type != want[i].Type || got[i].Start != want[i].Start || !bitsEqual(got[i].Payload, want[i].Payload) {
			t.Fatalf("borrowed result %d %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestSweepOverrideParsing(t *testing.T) {
	t.Setenv("IONLINK_FAST_TYPES", "F4,F8")
	t.Setenv("IONLINK_FAST_CHANNELS", "poor")
	t.Setenv("IONLINK_FAST_TRIALS", "12")
	t.Setenv("IONLINK_FAST_SNR_MIN", "-8")
	t.Setenv("IONLINK_FAST_SNR_MAX", "-4")
	cfg, err := parseSweepOverrides(AllTypes, []string{"awgn", "good", "moderate", "poor"}, 100, -14, -2, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.types) != 2 || cfg.channels[0] != "poor" || cfg.trials != 12 || cfg.snrMin != -8 || cfg.snrMax != -4 || !cfg.snrSet {
		t.Fatalf("valid override parsed as %+v", cfg)
	}

	bad := []struct {
		key, val string
	}{
		{"IONLINK_FAST_TYPES", "F4,NOPE"},
		{"IONLINK_FAST_TYPES", "F4,F4"},
		{"IONLINK_FAST_TYPES", "F4,"},
		{"IONLINK_FAST_TYPES", ""},
		{"IONLINK_FAST_CHANNELS", "awgn,slow"},
		{"IONLINK_FAST_TRIALS", "0"},
		{"IONLINK_FAST_TRIALS", "-3"},
		{"IONLINK_FAST_SNR_MIN", "NaN"},
		{"IONLINK_FAST_SNR_MAX", "+Inf"},
	}
	for _, tc := range bad {
		os.Unsetenv("IONLINK_FAST_TYPES")
		os.Unsetenv("IONLINK_FAST_CHANNELS")
		os.Unsetenv("IONLINK_FAST_TRIALS")
		os.Unsetenv("IONLINK_FAST_SNR_MIN")
		os.Unsetenv("IONLINK_FAST_SNR_MAX")
		t.Setenv(tc.key, tc.val)
		if _, err := parseSweepOverrides(AllTypes, []string{"awgn", "good", "moderate", "poor"}, 100, -14, -2, false); err == nil {
			t.Fatalf("%s=%q should be rejected", tc.key, tc.val)
		}
	}
	os.Unsetenv("IONLINK_FAST_TYPES")
	os.Unsetenv("IONLINK_FAST_CHANNELS")
	os.Unsetenv("IONLINK_FAST_TRIALS")
	os.Unsetenv("IONLINK_FAST_SNR_MIN")
	t.Setenv("IONLINK_FAST_SNR_MIN", "-2")
	t.Setenv("IONLINK_FAST_SNR_MAX", "-8")
	if _, err := parseSweepOverrides(AllTypes, []string{"awgn"}, 100, -14, -2, false); err == nil {
		t.Fatal("min above max should be rejected")
	}
}

func noiseEqual(a, b []float64, n int) bool {
	if n > len(a) {
		n = len(a)
	}
	if n > len(b) {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func tracesDiffer(a, b []float64) bool {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	var d float64
	for i := 0; i < n; i++ {
		x := a[i] - b[i]
		d += x * x
	}
	return d > 1e-12
}

func TestPairedUnitNoiseStream(t *testing.T) {
	rng1 := rand.New(rand.NewSource(123))
	rng2 := rand.New(rand.NewSource(123))
	a := unitNoise(rng1, 100)
	b := unitNoise(rng2, 80)
	if !noiseEqual(a, b, 80) {
		t.Fatal("unit noise streams with the same seed diverged")
	}
	_ = channel.ITUGood
}
