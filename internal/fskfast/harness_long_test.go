package fskfast

import (
	"encoding/csv"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
)

func TestLongAWGNMarginNoisePower(t *testing.T) {
	const snr = 0.0
	want := expectedNoisePower(nominalFramePower, snr)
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
		}
		if lead == 0 || tail == 0 {
			t.Fatalf("%s margins are silent", name)
		}
	}

	clip, start, _, _, err := impairBlindLong(TypeFL8, "awgn", pairedLongTrace{}, snr, 0, defaultLongSweep())
	if err != nil {
		t.Fatal(err)
	}
	check("blind-FL8", clip, start, Samples(TypeFL8))

	clip, start, _, _, err = impairBlindLong(TypeF8, "awgn", pairedLongTrace{}, snr, 0, defaultLongSweep())
	if err != nil {
		t.Fatal(err)
	}
	check("blind-F8", clip, start, Samples(TypeF8))

	clip, start, _, _, _, err = impairTimedLong(TypeFL8, "awgn", pairedLongTrace{}, snr, 0, defaultLongSweep())
	if err != nil {
		t.Fatal(err)
	}
	check("timed-FL8", clip, start, Samples(TypeFL8))

	clip, start, _, _, err = impairMixup("FL8", "awgn", nil, snr, 0, defaultLongSweep())
	if err != nil {
		t.Fatal(err)
	}
	check("mixup-FL8", clip, start, Samples(TypeFL8))
}

func TestLongPairedTrialIdentity(t *testing.T) {
	cfg := defaultLongSweep()
	awgn := pairedTrialAWGNLong(12, 3, cfg)
	if len(awgn[TypeFL8].pay) != longPayloadBits {
		t.Fatalf("FL8 payload length %d", len(awgn[TypeFL8].pay))
	}
	if !bitsEqual(awgn[TypeF8].pay, awgn[TypeFL8].pay[:shortPayloadBits]) {
		t.Fatal("paired F8 payload is not the first 34 bits of FL8")
	}
	if awgn[TypeF8].cfo != awgn[TypeFL8].cfo {
		t.Fatal("paired AWGN CFO differs")
	}
	if awgn[TypeF8].timing != awgn[TypeFL8].timing {
		t.Fatal("paired AWGN timing error differs")
	}
	if len(awgn[TypeFL8].unitNoise) != longClipLen() {
		t.Fatalf("FL8 unit noise length %d, want %d", len(awgn[TypeFL8].unitNoise), longClipLen())
	}
	if !noiseEqual(awgn[TypeF8].unitNoise, awgn[TypeFL8].unitNoise, len(awgn[TypeF8].unitNoise)) {
		t.Fatal("paired AWGN unit noise differs")
	}

	onlyFL8 := sweepConfig{types: []Type{TypeFL8}, trials: 100}
	again := pairedTrialAWGNLong(12, 3, onlyFL8)
	if !bitsEqual(again[TypeFL8].pay, awgn[TypeFL8].pay) || again[TypeFL8].cfo != awgn[TypeFL8].cfo {
		t.Fatal("selecting only FL8 changed the FL8 payload or CFO")
	}
	if !noiseEqual(again[TypeFL8].unitNoise, awgn[TypeFL8].unitNoise, longClipLen()) {
		t.Fatal("selecting only FL8 changed the unit noise")
	}

	pay := awgn[TypeFL8].pay
	cfo := awgn[TypeFL8].cfo
	a8, err := ModulateCFO(TypeF8, pay[:shortPayloadBits], cfo)
	if err != nil {
		t.Fatal(err)
	}
	aL, err := ModulateCFO(TypeFL8, pay, cfo)
	if err != nil {
		t.Fatal(err)
	}
	raw8 := placeAWGNClip(a8, clipMargin)
	rawL := placeAWGNClip(aL, clipMargin)
	if len(rawL) > len(raw8) {
		pad := make([]float64, len(rawL))
		copy(pad, raw8)
		raw8 = pad
	}
	ltA := channel.NewLongTraceITU(fadingSeed("poor", 12, 0), channel.ITUPoor)
	off := 2500
	f8, err := ltA.FadeAt(raw8, off)
	if err != nil {
		t.Fatal(err)
	}
	fL, err := ltA.FadeAt(rawL, off)
	if err != nil {
		t.Fatal(err)
	}
	if len(f8) < len(raw8) || len(fL) < len(rawL) {
		t.Fatal("FadeAt prefix shorter than the aligned clip")
	}
	probe := make([]float64, len(rawL))
	for i := range probe {
		probe[i] = 0.15
	}
	pA, err := ltA.FadeAt(probe, off)
	if err != nil {
		t.Fatal(err)
	}
	envA := gainEnvelope(probe, pA[:len(probe)], 96)
	pA2, err := ltA.FadeAt(probe, off)
	if err != nil {
		t.Fatal(err)
	}
	if envelopeDiffer(envA, gainEnvelope(probe, pA2[:len(probe)], 96)) {
		t.Fatal("shared fading realization was not repeatable")
	}
}

func TestLongMixupPlacementsAndTimedStart(t *testing.T) {
	need := mixupPadLen("FL8")
	starts := mixupFrameStarts(need, Samples(TypeFL8))
	for trial := 0; trial < 3; trial++ {
		clip, start, pay, _, err := impairMixup("FL8", "awgn", nil, 30, trial, defaultLongSweep())
		if err != nil {
			t.Fatal(err)
		}
		if start != starts[trial%3] {
			t.Fatalf("FL8 trial %d start %d, want %d", trial, start, starts[trial%3])
		}
		if start < clipMargin || start+Samples(TypeFL8)+clipMargin > len(clip) {
			t.Fatalf("FL8 trial %d start %d lacks 1 s margins in clip len %d", trial, start, len(clip))
		}
		got, err := SearchTimed(clip, TypeFL8, start)
		if err != nil {
			t.Fatalf("FL8 trial %d timed search at returned start: %v", trial, err)
		}
		if !bitsEqual(got.Payload, pay) {
			t.Fatalf("FL8 trial %d timed payload mismatch", trial)
		}
		if payloadSessionFor(TypeFL8, pay) != 1+trial%255 {
			t.Fatalf("FL8 mix-up session bits 6..13 = %d", payloadSessionFor(TypeFL8, pay))
		}
	}
}

func TestLongSweepOverrideParsing(t *testing.T) {
	t.Setenv("IONLINK_FAST_TYPES", "FL8,F8")
	cfg, err := parseSweepOverrides(longSweepTypes(), []string{"awgn", "good", "moderate", "poor"}, 100, -14, -2, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.types) != 2 || cfg.types[0] != TypeFL8 || cfg.types[1] != TypeF8 {
		t.Fatalf("FL8 override parsed as %+v", cfg.types)
	}
	os.Unsetenv("IONLINK_FAST_TYPES")
	t.Setenv("IONLINK_FAST_TYPES", "FL8,NOPE")
	if _, err := parseSweepOverrides(longSweepTypes(), []string{"awgn"}, 100, -14, -2, false); err == nil {
		t.Fatal("invalid FL8 type list should be rejected")
	}
	os.Unsetenv("IONLINK_FAST_TYPES")
	t.Setenv("IONLINK_FAST_TYPES", "FL8,FL8")
	if _, err := parseSweepOverrides(longSweepTypes(), []string{"awgn"}, 100, -14, -2, false); err == nil {
		t.Fatal("duplicate FL8 should be rejected")
	}
}

func TestLongCSVFilledRows(t *testing.T) {
	dir := t.TempDir()
	cfg := defaultLongSweep()
	cfg.csvPrefix = filepath.Join(dir, "fl8")
	kind, ch := "timed", "poor"
	n := 3
	types := longSweepTypes()
	tr := pairedLongTrace{
		traceOf: []int{0, 1, 2},
		start:   []int{12000, 69600, 127200},
	}
	var rows [][]string
	for trial := 0; trial < n; trial++ {
		for _, typ := range types {
			rows = append(rows, []string{
				kind, ch, strconv.Itoa(trial),
				strconv.Itoa(tr.traceOf[trial]), strconv.Itoa(tr.start[trial]),
				typ.String(), "-6.0", typ.String(), "ok", "12000", "1.25", "0.9900", "false",
			})
		}
	}
	writeCSV(t, cfg, "long_timed_poor_-6", rows)
	f, err := os.Open(cfg.csvPrefix + "_long_timed_poor_-6.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1+n*len(types) {
		t.Fatalf("CSV lines %d, want header plus %d rows", len(got), n*len(types))
	}
	for i, row := range got[1:] {
		if len(row) != 13 {
			t.Fatalf("row %d has %d columns", i, len(row))
		}
		for j, cell := range row {
			if cell == "" {
				t.Fatalf("row %d column %d is empty", i, j)
			}
		}
		trial, _ := strconv.Atoi(row[2])
		if row[3] != strconv.Itoa(tr.traceOf[trial]) || row[4] != strconv.Itoa(tr.start[trial]) {
			t.Fatalf("row %d trace labels %s/%s, want %d/%d", i, row[3], row[4], tr.traceOf[trial], tr.start[trial])
		}
	}
}

func TestLongShortNoiseFailsLoudly(t *testing.T) {
	clip := make([]float64, longClipLen())
	short := unitNoise(rand.New(rand.NewSource(1)), 8)
	if err := addUnitNoiseChecked(clip, short, 0); err == nil {
		t.Fatal("short noise vector should fail")
	}
}
