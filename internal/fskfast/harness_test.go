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
	if len(raw8) > len(raw4) {
		pad := make([]float64, len(raw8))
		copy(pad, raw4)
		raw4 = pad
	}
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
	probe := make([]float64, len(raw4))
	for i := range probe {
		probe[i] = 0.15
	}
	pA, err := ltA.FadeAt(probe, off)
	if err != nil {
		t.Fatal(err)
	}
	pB, err := ltB.FadeAt(probe, off)
	if err != nil {
		t.Fatal(err)
	}
	envA := gainEnvelope(probe, pA[:len(probe)], 96)
	envB := gainEnvelope(probe, pB[:len(probe)], 96)
	if len(envA) == 0 || len(envA) != len(envB) {
		t.Fatalf("probe envelopes lengths %d and %d", len(envA), len(envB))
	}
	if !envelopeDiffer(envA, envB) {
		t.Fatal("different traces produced the same probe gain envelope")
	}
	// F4 and F8 use different tone grids, so their faded waveforms are not
	// comparable sample by sample. The shared realization is the probe
	// envelope from the same trace and offset used for both candidates.
	env4 := gainEnvelope(raw4, f4[:len(raw4)], 96)
	env8 := gainEnvelope(raw8, f8[:len(raw8)], 96)
	if len(env4) == 0 || len(env8) == 0 {
		t.Fatal("empty F4/F8 gain envelopes")
	}
	pA2, err := ltA.FadeAt(probe, off)
	if err != nil {
		t.Fatal(err)
	}
	if envelopeDiffer(envA, gainEnvelope(probe, pA2[:len(probe)], 96)) {
		t.Fatal("shared fading realization was not repeatable")
	}
	_ = cfg
}

func gainEnvelope(orig, faded []float64, hop int) []float64 {
	n := len(orig)
	if len(faded) < n {
		n = len(faded)
	}
	if hop < 1 {
		hop = 1
	}
	var out []float64
	for start := 0; start+hop <= n; start += hop {
		var po, pf float64
		for i := 0; i < hop; i++ {
			po += orig[start+i] * orig[start+i]
			pf += faded[start+i] * faded[start+i]
		}
		if po < 1e-10 {
			out = append(out, 0)
			continue
		}
		out = append(out, math.Sqrt(pf/po))
	}
	return out
}

func envelopeDiffer(a, b []float64) bool {
	var d float64
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		x := a[i] - b[i]
		d += x * x
	}
	return d > 1e-8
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
	os.Unsetenv("IONLINK_FAST_TYPES")
	t.Setenv("IONLINK_FAST_TYPES", "FL8")
	cfg, err = parseSweepOverrides(AllTypes, []string{"awgn", "good", "moderate", "poor"}, 100, -14, -2, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.types) != 1 || cfg.types[0] != TypeFL8 {
		t.Fatalf("FL8 override parsed as %+v", cfg.types)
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

func TestMixupPlacementsAndTimedStart(t *testing.T) {
	for _, sent := range []string{"F4", "F8"} {
		typ := TypeF4
		if sent == "F8" {
			typ = TypeF8
		}
		need := mixupPadLen(sent)
		starts := mixupFrameStarts(need, Samples(typ))
		for trial := 0; trial < 3; trial++ {
			clip, start, pay, _, err := impairMixup(sent, "awgn", nil, 30, trial, defaultSweep())
			if err != nil {
				t.Fatal(err)
			}
			if start != starts[trial%3] {
				t.Fatalf("%s trial %d start %d, want %d", sent, trial, start, starts[trial%3])
			}
			if start < clipMargin || start+Samples(typ)+clipMargin > len(clip) {
				t.Fatalf("%s trial %d start %d lacks 1 s margins in clip len %d", sent, trial, start, len(clip))
			}
			got, err := SearchTimed(clip, typ, start)
			if err != nil {
				t.Fatalf("%s trial %d timed search at returned start: %v", sent, trial, err)
			}
			if !bitsEqual(got.Payload, pay) {
				t.Fatalf("%s trial %d timed payload mismatch", sent, trial)
			}
		}
	}
}

func TestAutoExtensionDirections(t *testing.T) {
	levels := []float64{-8, -6, -4}
	downPts := []ratePoint{{-8, 0.95}, {-6, 0.97}, {-4, 0.99}}
	upPts := []ratePoint{{-8, 0.10}, {-6, 0.20}, {-4, 0.40}}
	cross := map[Type]map[string][]ratePoint{
		TypeF4: {"awgn": downPts},
	}
	down, up := extensionDirs([]Type{TypeF4}, cross, "awgn", levels)
	if !down || up {
		t.Fatalf("downward case down=%v up=%v", down, up)
	}
	next, run := applyExtension(levels, down, up)
	if len(run) != 1 || run[0] != -10 {
		t.Fatalf("downward run %v, want [-10]", run)
	}
	if len(next) != 4 || next[0] != -10 || next[1] != -8 {
		t.Fatalf("downward levels %v", next)
	}

	cross[TypeF4]["awgn"] = upPts
	down, up = extensionDirs([]Type{TypeF4}, cross, "awgn", levels)
	if down || !up {
		t.Fatalf("upward case down=%v up=%v", down, up)
	}
	next, run = applyExtension(levels, down, up)
	if len(run) != 1 || run[0] != -2 {
		t.Fatalf("upward run %v, want [-2]", run)
	}
	if next[len(next)-1] != -2 {
		t.Fatalf("upward levels %v", next)
	}

	pts := insertRatePoint([]ratePoint{{-4, 0.4}, {-8, 0.1}}, ratePoint{-6, 0.2})
	pts = insertRatePoint(pts, ratePoint{-6, 0.25})
	if len(pts) != 3 || pts[0].snr != -8 || pts[1].snr != -6 || pts[2].snr != -4 || pts[1].rate != 0.25 {
		t.Fatalf("sorted unique points %+v", pts)
	}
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
