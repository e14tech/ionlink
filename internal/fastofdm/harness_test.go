package fastofdm

import (
	"encoding/csv"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/fskfast"
)

func TestAWGNMarginNoisePower(t *testing.T) {
	const snr = 0.0
	want := expectedNoisePower(nominalPwr, snr)
	check := func(name string, clip []float64, start, nSamp int) {
		t.Helper()
		if start <= 0 || start+nSamp >= len(clip) {
			t.Fatalf("%s: clip layout start=%d n=%d len=%d", name, start, nSamp, len(clip))
		}
		lead := framePower(clip, 0, start)
		tail := framePower(clip, start+nSamp, len(clip)-(start+nSamp))
		for _, got := range []float64{lead, tail} {
			if math.Abs(got-want)/want > 0.12 {
				t.Fatalf("%s margin power %.5f, want %.5f", name, got, want)
			}
			if got == 0 {
				t.Fatalf("%s margins are silent", name)
			}
		}
	}

	clip, start, _, _, err := impairBlind("OQ", "awgn", pairedTrace{}, snr, 0, defaultSweep())
	if err != nil {
		t.Fatal(err)
	}
	check("blind", clip, start, Samples(TypeOQ))

	clip, start, _, _, _, err = impairTimed("F8", "awgn", pairedTrace{}, snr, 0, defaultSweep())
	if err != nil {
		t.Fatal(err)
	}
	check("timed", clip, start, fskfast.Samples(fskfast.TypeF8))
}

func TestFadingMarginNoisePower(t *testing.T) {
	const snr = 0.0
	want := expectedNoisePower(nominalPwr, snr)
	pay := goldenShort()
	audio, err := Modulate(TypeOQ, pay)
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
	addNoiseFromPower(clip, nominalPwr, snr, rand.New(rand.NewSource(9)))
	start := clipMargin
	lead := framePower(clip, 0, start)
	tail := framePower(clip, start+Samples(TypeOQ), len(clip)-(start+Samples(TypeOQ)))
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
	names := []string{"F8", "OQ", "OB"}
	for i := 1; i < len(names); i++ {
		if !bitsEqual(awgn[names[0]].pay, awgn[names[i]].pay) {
			t.Fatal("paired AWGN payloads differ")
		}
		if awgn[names[0]].cfo != awgn[names[i]].cfo {
			t.Fatal("paired AWGN CFO differs")
		}
		if awgn[names[0]].timing != awgn[names[i]].timing {
			t.Fatal("paired AWGN timing error differs")
		}
		if !noiseEqual(awgn[names[0]].unitNoise, awgn[names[i]].unitNoise, len(awgn[names[i]].unitNoise)) {
			t.Fatal("paired AWGN unit noise differs on the overlapping prefix")
		}
	}

	pay := awgn["F8"].pay
	cfo := awgn["F8"].cfo
	raws := map[string][]float64{}
	maxLen := 0
	for _, name := range names {
		audio, err := modulateNamed(name, pay, cfo)
		if err != nil {
			t.Fatal(err)
		}
		raws[name] = placeAWGNClip(audio, clipMargin)
		if len(raws[name]) > maxLen {
			maxLen = len(raws[name])
		}
	}
	ltA := channel.NewLongTraceITU(fadingSeed("poor", 1, 0), channel.ITUPoor)
	ltB := channel.NewLongTraceITU(fadingSeed("poor", 1, 1), channel.ITUPoor)
	off := 2500
	probe := make([]float64, maxLen)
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
	if envelopeDiffer(envA, envB) == false {
		t.Fatal("different traces produced the same probe gain envelope")
	}
	pA2, err := ltA.FadeAt(probe, off)
	if err != nil {
		t.Fatal(err)
	}
	if envelopeDiffer(envA, gainEnvelope(probe, pA2[:len(probe)], 96)) {
		t.Fatal("shared fading realization was not repeatable")
	}
	for _, name := range names {
		raw := raws[name]
		faded, err := ltA.FadeAt(raw, off)
		if err != nil {
			t.Fatal(err)
		}
		if len(faded) < len(raw) {
			t.Fatal("FadeAt prefix shorter than the aligned clip")
		}
		recon, err := ltA.FadeAt(raw, off)
		if err != nil {
			t.Fatal(err)
		}
		if tracesDiffer(faded[:len(raw)], recon[:len(raw)]) {
			t.Fatalf("%s reconstructed fading differs", name)
		}
	}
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

func TestSweepOverrideParsing(t *testing.T) {
	t.Setenv("IONLINK_OFDM_TYPES", "F8,OQ,OB")
	t.Setenv("IONLINK_OFDM_CHANNELS", "poor")
	t.Setenv("IONLINK_OFDM_TRIALS", "12")
	t.Setenv("IONLINK_OFDM_SNR_MIN", "-8")
	t.Setenv("IONLINK_OFDM_SNR_MAX", "-4")
	cfg, err := parseSweepOverrides([]string{"F8", "OQ", "OB"}, []string{"awgn", "good", "moderate", "poor"}, 100, -14, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.types) != 3 || cfg.channels[0] != "poor" || cfg.trials != 12 || cfg.snrMin != -8 || cfg.snrMax != -4 || !cfg.snrSet {
		t.Fatalf("valid override parsed as %+v", cfg)
	}

	bad := []struct {
		key, val string
	}{
		{"IONLINK_OFDM_TYPES", "F8,NOPE"},
		{"IONLINK_OFDM_TYPES", "F8,F8"},
		{"IONLINK_OFDM_TYPES", "F8,"},
		{"IONLINK_OFDM_TYPES", ""},
		{"IONLINK_OFDM_CHANNELS", "awgn,slow"},
		{"IONLINK_OFDM_TRIALS", "0"},
		{"IONLINK_OFDM_TRIALS", "-3"},
		{"IONLINK_OFDM_SNR_MIN", "NaN"},
		{"IONLINK_OFDM_SNR_MAX", "+Inf"},
		{"IONLINK_OFDM_THRESH", "0"},
		{"IONLINK_OFDM_THRESH", "1.5"},
		{"IONLINK_OFDM_THRESH", "NaN"},
	}
	for _, tc := range bad {
		os.Unsetenv("IONLINK_OFDM_TYPES")
		os.Unsetenv("IONLINK_OFDM_CHANNELS")
		os.Unsetenv("IONLINK_OFDM_TRIALS")
		os.Unsetenv("IONLINK_OFDM_SNR_MIN")
		os.Unsetenv("IONLINK_OFDM_SNR_MAX")
		os.Unsetenv("IONLINK_OFDM_THRESH")
		t.Setenv(tc.key, tc.val)
		if _, err := parseSweepOverrides([]string{"F8", "OQ", "OB"}, []string{"awgn", "good", "moderate", "poor"}, 100, -14, 10, false); err == nil {
			t.Fatalf("%s=%q should be rejected", tc.key, tc.val)
		}
	}
	os.Unsetenv("IONLINK_OFDM_TYPES")
	os.Unsetenv("IONLINK_OFDM_CHANNELS")
	os.Unsetenv("IONLINK_OFDM_TRIALS")
	os.Unsetenv("IONLINK_OFDM_SNR_MIN")
	t.Setenv("IONLINK_OFDM_SNR_MIN", "-2")
	t.Setenv("IONLINK_OFDM_SNR_MAX", "-8")
	if _, err := parseSweepOverrides([]string{"F8"}, []string{"awgn"}, 100, -14, 10, false); err == nil {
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

func TestCSVOneFilledRowPerTrial(t *testing.T) {
	dir := t.TempDir()
	cfg := defaultSweep()
	cfg.csvPrefix = filepath.Join(dir, "probe")
	cfg.trials = 3
	rows := [][]string{}
	for trial := 0; trial < cfg.trials; trial++ {
		for _, name := range []string{"F8", "OQ"} {
			rows = append(rows, []string{
				"timed", "awgn", itoa(trial), "0", "0", name, "0.0", name, "ok", "1200", "12.50", "false",
			})
		}
	}
	writeCSV(t, cfg, "timed_awgn_0", rows)
	f, err := os.Open(cfg.csvPrefix + "_timed_awgn_0.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1+cfg.trials*2 {
		t.Fatalf("CSV rows %d, want header plus %d", len(got), cfg.trials*2)
	}
	for i, row := range got[1:] {
		if row[2] == "" || row[3] == "" || row[4] == "" || row[8] == "" || row[9] == "" || row[10] == "" {
			t.Fatalf("CSV row %d is not filled: %v", i, row)
		}
	}
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	n := v
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func TestPairedUnitNoiseStream(t *testing.T) {
	rng1 := rand.New(rand.NewSource(123))
	rng2 := rand.New(rand.NewSource(123))
	a := unitNoise(rng1, 100)
	b := unitNoise(rng2, 80)
	if !noiseEqual(a, b, 80) {
		t.Fatal("unit noise streams with the same seed diverged")
	}
}

func TestSubsetDoesNotChangeSeeds(t *testing.T) {
	a := distinctPayload(1, 4, -1)
	b := distinctPayload(1, 4, -1)
	if !bitsEqual(a, b) {
		t.Fatal("payload seed is not stable")
	}
	if distinctCFO(2, 7) != distinctCFO(2, 7) {
		t.Fatal("CFO seed is not stable")
	}
	if fadingSeed("good", 1, 0) == fadingSeed("poor", 1, 0) {
		t.Fatal("channel seeds collided")
	}
}
