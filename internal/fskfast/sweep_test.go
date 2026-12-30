package fskfast

import (
	"encoding/csv"
	"fmt"
	"math"
	"math/rand"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/fskmedium"
	"github.com/e14tech/ionlink/internal/phy"
)

// Reviewers run sweeps one at a time, anchored so one name does not start another:
//
//	IONLINK_FSK_SWEEP=1 go test ./internal/fskfast/ -run '^TestSweepFastTimed$' -v -timeout 120m
//
// Example selection:
//
//	IONLINK_FSK_SWEEP=1 IONLINK_FAST_TYPES=F4,F8 IONLINK_FAST_CHANNELS=poor IONLINK_FAST_TRIALS=300 IONLINK_FAST_SNR_MIN=-8 IONLINK_FAST_SNR_MAX=-4 go test ./internal/fskfast/ -run '^TestSweepFastTimed$' -v -timeout 120m
//
// Overrides for every sweep:
//
//	IONLINK_FAST_TYPES, IONLINK_FAST_CHANNELS, IONLINK_FAST_TRIALS,
//	IONLINK_FAST_SNR_MIN, IONLINK_FAST_SNR_MAX, IONLINK_FAST_CSV
//
// Invalid overrides fail the test. Selecting a subset does not change the
// seeds or generated audio of the remaining types and channels.
// SNR levels within a channel reuse the same trials and unit noise.

const (
	nFadingTraces   = 10
	minTraceSeconds = 300
	clipMargin      = sampleRate
)

type sweepConfig struct {
	types     []Type
	channels  []string
	trials    int
	snrMin    float64
	snrMax    float64
	snrSet    bool
	csvPrefix string
	mixup     bool
}

func defaultSweep() sweepConfig {
	return sweepConfig{
		types:    append([]Type(nil), AllTypes...),
		channels: []string{"awgn", "good", "moderate", "poor"},
		trials:   100,
		snrMin:   -14,
		snrMax:   -2,
	}
}

func lookupEnv(name string) (string, bool) {
	return os.LookupEnv(name)
}

func parseSweepOverrides(defTypes []Type, defChannels []string, defTrials int, defMin, defMax float64, mixup bool) (sweepConfig, error) {
	cfg := sweepConfig{
		types:    append([]Type(nil), defTypes...),
		channels: append([]string(nil), defChannels...),
		trials:   defTrials,
		snrMin:   defMin,
		snrMax:   defMax,
		mixup:    mixup,
	}
	if s, ok := lookupEnv("IONLINK_FAST_TYPES"); ok {
		if mixup {
			if _, err := parseMixupSentList(s); err != nil {
				return cfg, err
			}
		} else {
			types, err := parseTypeList(s)
			if err != nil {
				return cfg, err
			}
			cfg.types = types
		}
	}
	if s, ok := lookupEnv("IONLINK_FAST_CHANNELS"); ok {
		chs, err := parseChannelList(s)
		if err != nil {
			return cfg, err
		}
		cfg.channels = chs
	}
	if s, ok := lookupEnv("IONLINK_FAST_TRIALS"); ok {
		n, err := parsePositiveInt("IONLINK_FAST_TRIALS", s)
		if err != nil {
			return cfg, err
		}
		cfg.trials = n
	}
	minSet, maxSet := false, false
	if s, ok := lookupEnv("IONLINK_FAST_SNR_MIN"); ok {
		v, err := parseFiniteFloat("IONLINK_FAST_SNR_MIN", s)
		if err != nil {
			return cfg, err
		}
		cfg.snrMin = v
		minSet = true
	}
	if s, ok := lookupEnv("IONLINK_FAST_SNR_MAX"); ok {
		v, err := parseFiniteFloat("IONLINK_FAST_SNR_MAX", s)
		if err != nil {
			return cfg, err
		}
		cfg.snrMax = v
		maxSet = true
	}
	cfg.snrSet = minSet || maxSet
	if cfg.snrMin > cfg.snrMax {
		return cfg, fmt.Errorf("IONLINK_FAST_SNR_MIN %.3f is above IONLINK_FAST_SNR_MAX %.3f", cfg.snrMin, cfg.snrMax)
	}
	if s, ok := lookupEnv("IONLINK_FAST_CSV"); ok {
		if strings.TrimSpace(s) == "" {
			return cfg, fmt.Errorf("IONLINK_FAST_CSV is empty")
		}
		cfg.csvPrefix = s
	}
	return cfg, nil
}

func parseTypeList(s string) ([]Type, error) {
	if strings.TrimSpace(s) == "" {
		return nil, fmt.Errorf("IONLINK_FAST_TYPES is empty")
	}
	parts, err := splitCSVStrict(s)
	if err != nil {
		return nil, fmt.Errorf("IONLINK_FAST_TYPES: %w", err)
	}
	var out []Type
	seen := map[Type]bool{}
	for _, part := range parts {
		var typ Type
		switch part {
		case "F4", "f4":
			typ = TypeF4
		case "F8", "f8":
			typ = TypeF8
		case "FL8", "fl8":
			typ = TypeFL8
		default:
			return nil, fmt.Errorf("IONLINK_FAST_TYPES has invalid type %q", part)
		}
		if seen[typ] {
			return nil, fmt.Errorf("IONLINK_FAST_TYPES has duplicate %q", part)
		}
		seen[typ] = true
		out = append(out, typ)
	}
	return out, nil
}

func parseMixupSentList(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, fmt.Errorf("IONLINK_FAST_TYPES is empty")
	}
	parts, err := splitCSVStrict(s)
	if err != nil {
		return nil, fmt.Errorf("IONLINK_FAST_TYPES: %w", err)
	}
	var out []string
	seen := map[string]bool{}
	for _, part := range parts {
		name := part
		switch part {
		case "F4", "f4":
			name = "F4"
		case "F8", "f8":
			name = "F8"
		case "FL8", "fl8":
			name = "FL8"
		case "M-A", "MA", "m-a", "ma":
			name = "M-A"
		case "ML-B", "MLB", "ml-b", "mlb":
			name = "ML-B"
		case "slow-short", "slow_short", "short":
			name = "slow-short"
		case "slow-long", "slow_long", "long":
			name = "slow-long"
		case "gear-L", "gearL", "gear-l", "gearl":
			name = "gear-L"
		default:
			return nil, fmt.Errorf("IONLINK_FAST_TYPES has invalid type %q", part)
		}
		if seen[name] {
			return nil, fmt.Errorf("IONLINK_FAST_TYPES has duplicate %q", part)
		}
		seen[name] = true
		out = append(out, name)
	}
	return out, nil
}

func parseChannelList(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, fmt.Errorf("IONLINK_FAST_CHANNELS is empty")
	}
	parts, err := splitCSVStrict(s)
	if err != nil {
		return nil, fmt.Errorf("IONLINK_FAST_CHANNELS: %w", err)
	}
	var out []string
	seen := map[string]bool{}
	for _, part := range parts {
		switch part {
		case "awgn", "good", "moderate", "poor":
		default:
			return nil, fmt.Errorf("IONLINK_FAST_CHANNELS has invalid channel %q", part)
		}
		if seen[part] {
			return nil, fmt.Errorf("IONLINK_FAST_CHANNELS has duplicate %q", part)
		}
		seen[part] = true
		out = append(out, part)
	}
	return out, nil
}

func splitCSVStrict(s string) ([]string, error) {
	raw := strings.Split(s, ",")
	var out []string
	for _, part := range raw {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("empty item")
		}
		out = append(out, part)
	}
	return out, nil
}

func parsePositiveInt(name, s string) (int, error) {
	if strings.TrimSpace(s) == "" {
		return 0, fmt.Errorf("%s is empty", name)
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s=%q is not a positive integer", name, s)
	}
	return n, nil
}

func parseFiniteFloat(name, s string) (float64, error) {
	if strings.TrimSpace(s) == "" {
		return 0, fmt.Errorf("%s is empty", name)
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("%s=%q is not a finite number", name, s)
	}
	return v, nil
}

func mustSweepConfig(t *testing.T, defTypes []Type, defChannels []string, defTrials int, defMin, defMax float64, mixup bool) sweepConfig {
	t.Helper()
	cfg, err := parseSweepOverrides(defTypes, defChannels, defTrials, defMin, defMax, mixup)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("effective types %v channels %v trials %d snr %.1f..%.1f snrSet=%v csv %q",
		cfg.types, cfg.channels, cfg.trials, cfg.snrMin, cfg.snrMax, cfg.snrSet, cfg.csvPrefix)
	return cfg
}

func fadingSeed(ch string, sweep, trace int) int64 {
	return int64(sweep)*1_000_000 + channelID(ch)*10_000 + int64(trace)*17 + 91
}

func payloadSeed(sweep, trial int) int64 {
	return 0x51A7_0000 + int64(sweep)*100_000 + int64(trial)
}

func noiseSeed(sweep int, ch string, trial int) int64 {
	return 0xA11CE + int64(sweep)*1_000_000 + channelID(ch)*10_000 + int64(trial)
}

func channelID(ch string) int64 {
	switch ch {
	case "good":
		return 2
	case "moderate":
		return 3
	case "poor":
		return 4
	default:
		return 1
	}
}

func ituPreset(ch string) channel.ITUPreset {
	switch ch {
	case "good":
		return channel.ITUGood
	case "poor":
		return channel.ITUPoor
	default:
		return channel.ITUModerate
	}
}

func distinctPayload(sweep, trial, session int) []byte {
	rng := rand.New(rand.NewSource(payloadSeed(sweep, trial)))
	bits := make([]byte, shortPayloadBits)
	for i := range bits {
		bits[i] = byte(rng.Intn(2))
	}
	if session >= 0 {
		putBits(bits, 0, 2, 4)
		putBits(bits, sessionBitOff, session, sessionBitLen)
	}
	return bits
}

func distinctCFO(sweep, trial int) float64 {
	rng := rand.New(rand.NewSource(payloadSeed(sweep, trial) + 99))
	return -50 + rng.Float64()*100
}

func unitNoise(rng *rand.Rand, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = rng.NormFloat64()
	}
	return out
}

func addUnitNoise(samples, unit []float64, snrDB float64) {
	sigma := math.Sqrt(expectedNoisePower(nominalFramePower, snrDB))
	n := len(samples)
	if len(unit) < n {
		n = len(unit)
	}
	for i := 0; i < n; i++ {
		samples[i] += unit[i] * sigma
	}
}

type pairedTrace struct {
	ch      string
	sweep   int
	nTraces int
	seconds int
	faded   [2][][]float64 // [trace][typeIndex]
	start   []int
	offset  []int
	cfo     []float64
	pay     [][]byte
	traceOf []int
}

func typeIndex(t Type) int {
	if t == TypeF8 {
		return 1
	}
	return 0
}

func framesPerTrace(trials int) int {
	n := (trials + nFadingTraces - 1) / nFadingTraces
	if n < 1 {
		n = 1
	}
	return n
}

func traceSecondsFor(trials, frameSamp int) int {
	per := framesPerTrace(trials)
	need := clipMargin + per*(frameSamp+3*sampleRate) + clipMargin
	sec := (need + sampleRate - 1) / sampleRate
	if sec < minTraceSeconds {
		sec = minTraceSeconds
	}
	return sec
}

func buildPairedTraces(t *testing.T, ch string, sweep, nTraces int, cfg sweepConfig) pairedTrace {
	t.Helper()
	if nTraces < 1 {
		nTraces = nFadingTraces
	}
	trials := cfg.trials
	if trials < nTraces {
		trials = nTraces
	}
	sec := traceSecondsFor(trials, Samples(TypeF8))
	tr := pairedTrace{ch: ch, sweep: sweep, nTraces: nTraces, seconds: sec}
	per := framesPerTrace(trials)
	for ti := 0; ti < nTraces; ti++ {
		seed := fadingSeed(ch, sweep, ti)
		t.Logf("paired fading %s sweep %d trace %d seed %d seconds %d", ch, sweep, ti, seed, sec)
		lt := channel.NewLongTraceITU(seed, ituPreset(ch))
		if lt == nil {
			t.Fatalf("nil long trace for %s seed %d", ch, seed)
		}
		delay := lt.DelaySamples()
		n := sec * sampleRate
		if n+delay > lt.Len() {
			n = lt.Len() - delay
		}
		if n < sec*sampleRate {
			t.Fatalf("%s trace %d usable length %d is shorter than %d s", ch, ti, n, sec)
		}
		raw := [2][]float64{make([]float64, n), make([]float64, n)}
		pos := clipMargin
		for k := 0; k < per; k++ {
			trial := ti*per + k
			pay := distinctPayload(sweep, trial, -1)
			cfo := distinctCFO(sweep, trial)
			if pos+Samples(TypeF8)+clipMargin > n {
				t.Fatalf("%s trace %d cannot hold trial %d", ch, ti, trial)
			}
			for _, typ := range AllTypes {
				audio, err := ModulateCFO(typ, pay, cfo)
				if err != nil {
					t.Fatalf("%s modulation error: %v", typ, err)
				}
				copy(raw[typeIndex(typ)][pos:], audio)
			}
			tr.start = append(tr.start, pos)
			tr.offset = append(tr.offset, 0)
			tr.cfo = append(tr.cfo, cfo)
			tr.pay = append(tr.pay, pay)
			tr.traceOf = append(tr.traceOf, ti)
			pos += Samples(TypeF8) + 3*sampleRate
		}
		var faded [2][]float64
		for i := 0; i < 2; i++ {
			out, err := lt.FadeAt(raw[i], 0)
			if err != nil {
				t.Fatalf("FadeAt %s trace %d: %v", ch, ti, err)
			}
			if len(out) < n {
				t.Fatalf("FadeAt returned %d samples, want at least %d", len(out), n)
			}
			faded[i] = append([]float64(nil), out[:n]...)
		}
		tr.faded[0] = append(tr.faded[0], faded[0])
		tr.faded[1] = append(tr.faded[1], faded[1])
		verifyPairedTrace(t, tr, ti)
	}
	return tr
}

func verifyPairedTrace(t *testing.T, tr pairedTrace, ti int) {
	t.Helper()
	if ti >= len(tr.faded[0]) || ti >= len(tr.faded[1]) {
		t.Fatalf("missing faded trace %d", ti)
	}
	if tracesDiffer(tr.faded[0][ti], tr.faded[1][ti]) == false {
		t.Fatalf("F4 and F8 faded traces %d are identical; waveforms should differ", ti)
	}
	if ti > 0 && tracesDiffer(tr.faded[0][ti], tr.faded[0][ti-1]) == false {
		t.Fatalf("fading traces %d and %d are identical", ti-1, ti)
	}
	for trial, idx := range tr.traceOf {
		if idx != ti {
			continue
		}
		st := tr.start[trial]
		if st < clipMargin || st+Samples(TypeF8)+clipMargin > len(tr.faded[0][ti]) {
			t.Fatalf("trace %d trial %d start %d lacks margins", ti, trial, st)
		}
	}
}

func (tr pairedTrace) trial(trial int) (traceIdx, start int, cfo float64, pay []byte, ok bool) {
	if trial < 0 || trial >= len(tr.start) {
		return 0, 0, 0, nil, false
	}
	return tr.traceOf[trial], tr.start[trial], tr.cfo[trial], tr.pay[trial], true
}

type fadedClip struct {
	samples []float64
	start   int
	offset  int
}

func fadePairedClip(tr pairedTrace, typ Type, trial int) (fadedClip, error) {
	ti, st, _, _, ok := tr.trial(trial)
	if !ok {
		return fadedClip{}, fmt.Errorf("missing fading frame trial %d", trial)
	}
	buf := tr.faded[typeIndex(typ)][ti]
	n := Samples(typ)
	from := st - clipMargin
	to := st + n + clipMargin
	if from < 0 || to > len(buf) {
		return fadedClip{}, fmt.Errorf("trace lacks margin around start %d", st)
	}
	return fadedClip{samples: append([]float64(nil), buf[from:to]...), start: clipMargin, offset: tr.offset[trial]}, nil
}

type pairAWGN struct {
	pay       []byte
	cfo       float64
	timing    int
	unitNoise []float64
	audio     []float64
}

func pairedTrialAWGN(sweep, trial int, cfg sweepConfig) map[Type]pairAWGN {
	_ = cfg
	pay := distinctPayload(sweep, trial, -1)
	cfo := distinctCFO(sweep, trial)
	rng := rand.New(rand.NewSource(payloadSeed(sweep, trial) + 7))
	maxOff := int(0.45 * float64(sampleRate))
	timing := rng.Intn(2*maxOff+1) - maxOff
	maxLen := clipMargin + Samples(TypeF8) + clipMargin
	noise := unitNoise(rand.New(rand.NewSource(noiseSeed(sweep, "awgn", trial))), maxLen)
	out := map[Type]pairAWGN{}
	for _, typ := range AllTypes {
		audio, err := ModulateCFO(typ, pay, cfo)
		if err != nil {
			panic(err)
		}
		out[typ] = pairAWGN{pay: pay, cfo: cfo, timing: timing, unitNoise: noise, audio: audio}
	}
	return out
}

func impairSensitivity(typ Type, chName string, tr pairedTrace, snr float64, trial int, cfg sweepConfig) (clip []float64, start int, cfo float64, pay []byte, usedFallbackHint bool, err error) {
	_ = usedFallbackHint
	s := specOf(typ)
	if chName != "awgn" {
		ti, st, fc, p, ok := tr.trial(trial)
		if !ok {
			return nil, 0, 0, nil, false, fmt.Errorf("%s %s trial %d: missing fading frame", typ, chName, trial)
		}
		buf := tr.faded[typeIndex(typ)][ti]
		if st < 0 || st+s.samples() > len(buf) {
			return nil, 0, 0, nil, false, fmt.Errorf("%s %s trial %d: frame exceeds trace", typ, chName, trial)
		}
		clip = append([]float64(nil), buf[st:st+s.samples()]...)
		unit := unitNoise(rand.New(rand.NewSource(noiseSeed(cfgSweep(cfg), chName, trial))), len(clip))
		addUnitNoise(clip, unit, snr)
		return clip, 0, fc, p, false, nil
	}
	pair := pairedTrialAWGN(1, trial, cfg)
	p := pair[typ]
	clip = append([]float64(nil), p.audio...)
	addUnitNoise(clip, p.unitNoise, snr)
	return clip, 0, p.cfo, p.pay, false, nil
}

func cfgSweep(cfg sweepConfig) int {
	_ = cfg
	return 1
}

func impairBlind(typ Type, chName string, tr pairedTrace, snr float64, trial int, cfg sweepConfig) (clip []float64, start int, cfo float64, pay []byte, err error) {
	if chName != "awgn" {
		fc, err2 := fadePairedClip(tr, typ, trial)
		if err2 != nil {
			return nil, 0, 0, nil, err2
		}
		_, _, cfo, pay, ok := tr.trial(trial)
		if !ok {
			return nil, 0, 0, nil, fmt.Errorf("missing trial %d", trial)
		}
		clip = fc.samples
		unit := unitNoise(rand.New(rand.NewSource(noiseSeed(3, chName, trial))), len(clip))
		addUnitNoise(clip, unit, snr)
		return clip, fc.start, cfo, pay, nil
	}
	pair := pairedTrialAWGN(3, trial, cfg)
	p := pair[typ]
	clip = placeAWGNClip(p.audio, clipMargin)
	unit := unitNoise(rand.New(rand.NewSource(noiseSeed(3, "awgn", trial))), clipMargin+Samples(TypeF8)+clipMargin)
	addUnitNoise(clip, unit, snr)
	return clip, clipMargin, p.cfo, p.pay, nil
}

func impairTimedClip(typ Type, chName string, tr pairedTrace, snr float64, trial int, cfg sweepConfig) (clip []float64, start int, cfo float64, pay []byte, err error) {
	if chName != "awgn" {
		fc, err2 := fadePairedClip(tr, typ, trial)
		if err2 != nil {
			return nil, 0, 0, nil, err2
		}
		_, _, cfo, pay, ok := tr.trial(trial)
		if !ok {
			return nil, 0, 0, nil, fmt.Errorf("missing trial %d", trial)
		}
		clip = fc.samples
		unit := unitNoise(rand.New(rand.NewSource(noiseSeed(2, chName, trial))), len(clip))
		addUnitNoise(clip, unit, snr)
		return clip, fc.start, cfo, pay, nil
	}
	pair := pairedTrialAWGN(2, trial, cfg)
	p := pair[typ]
	clip = placeAWGNClip(p.audio, clipMargin)
	unit := unitNoise(rand.New(rand.NewSource(noiseSeed(2, "awgn", trial))), clipMargin+Samples(TypeF8)+clipMargin)
	addUnitNoise(clip, unit, snr)
	return clip, clipMargin, p.cfo, p.pay, nil
}

func impairTimed(typ Type, chName string, tr pairedTrace, snr float64, trial int, cfg sweepConfig) (clip []float64, start int, cfo float64, pay []byte, expect int, err error) {
	clip, start, cfo, pay, err = impairTimedClip(typ, chName, tr, snr, trial, cfg)
	if err != nil {
		return nil, 0, 0, nil, 0, err
	}
	rng := rand.New(rand.NewSource(payloadSeed(2, trial) + 7))
	maxOff := int(0.45 * float64(sampleRate))
	off := rng.Intn(2*maxOff+1) - maxOff
	return clip, start, cfo, pay, start + off, nil
}

func padClip(clip []float64, need int) []float64 {
	if len(clip) >= need {
		return clip
	}
	out := make([]float64, need)
	copy(out, clip)
	return out
}

func mixupPadLen(sent string) int {
	switch sent {
	case "F4", "F8", "FL8":
		return clipMargin + phy.FSKCtrlLongSamples + clipMargin
	default:
		return clipMargin + phy.GearLSamples + clipMargin
	}
}

func mixupFrameStarts(need, frameSamp int) [3]int {
	return [3]int{
		clipMargin,
		(need - frameSamp) / 2,
		need - frameSamp - clipMargin,
	}
}

func traceSlot(trial int) (traceIdx, slot int) {
	return trial % nFadingTraces, trial / nFadingTraces
}

func fadePrefix(lt *channel.LongTrace, raw []float64, offset int) ([]float64, error) {
	if lt == nil {
		return nil, fmt.Errorf("nil long trace")
	}
	faded, err := lt.FadeAt(raw, offset)
	if err != nil {
		return nil, err
	}
	if len(faded) < len(raw) {
		return nil, fmt.Errorf("FadeAt prefix %d shorter than clip %d", len(faded), len(raw))
	}
	return append([]float64(nil), faded[:len(raw)]...), nil
}

func buildLongTraces(t *testing.T, ch string, sweep int) []*channel.LongTrace {
	t.Helper()
	out := make([]*channel.LongTrace, nFadingTraces)
	for i := 0; i < nFadingTraces; i++ {
		seed := fadingSeed(ch, sweep, i)
		t.Logf("long trace %s sweep %d index %d seed %d", ch, sweep, i, seed)
		lt := channel.NewLongTraceITU(seed, ituPreset(ch))
		if lt == nil {
			t.Fatalf("nil long trace for %s seed %d", ch, seed)
		}
		out[i] = lt
	}
	return out
}

func mixupSectionLen(sent string, delay int) int {
	n := Samples(TypeF8)
	switch sent {
	case "F4", "F8":
		n = Samples(TypeF8)
	case "FL8":
		n = Samples(TypeFL8)
	case "M-A":
		n = fskmedium.Samples(fskmedium.TypeMA)
	case "ML-B":
		n = fskmedium.Samples(fskmedium.TypeMLB)
	case "slow-short":
		n = phy.FSKCtrlShortSamples
	case "slow-long":
		n = phy.FSKCtrlLongSamples
	case "gear-L":
		n = phy.GearLSamples
	}
	return clipMargin + n + clipMargin + delay + sampleRate
}

func impairMixup(sent, chName string, traces []*channel.LongTrace, snr float64, trial int, cfg sweepConfig) (clip []float64, start int, pay []byte, session int, err error) {
	_ = cfg
	session = 1 + trial%255
	margin := clipMargin
	if sent == "F4" || sent == "F8" || sent == "FL8" {
		typ := TypeF4
		if sent == "F8" {
			typ = TypeF8
		}
		if sent == "FL8" {
			typ = TypeFL8
		}
		if typ == TypeFL8 {
			pay = distinctLongPayload(5, trial, session)
		} else {
			pay = distinctPayload(5, trial, session)
		}
		cfo := distinctCFO(5, trial)
		audio, err := ModulateCFO(typ, pay, cfo)
		if err != nil {
			return nil, 0, nil, 0, err
		}
		raw := placeAWGNClip(audio, margin)
		if chName != "awgn" {
			if len(traces) != nFadingTraces {
				return nil, 0, nil, 0, fmt.Errorf("mixup fading traces missing")
			}
			ti, slot := traceSlot(trial)
			lt := traces[ti]
			off := slot * mixupSectionLen(sent, lt.DelaySamples())
			clip, err = fadePrefix(lt, raw, off)
			if err != nil {
				return nil, 0, nil, 0, err
			}
		} else {
			clip = raw
		}
		need := mixupPadLen(sent)
		frameAt := mixupFrameStarts(need, Samples(typ))[trial%3]
		if frameAt < margin || frameAt+Samples(typ)+margin > need {
			return nil, 0, nil, 0, fmt.Errorf("mixup placement %d lacks 1 s margins", frameAt)
		}
		padded := make([]float64, need)
		copy(padded[frameAt-margin:], clip)
		start = frameAt
		clip = padded
		unit := unitNoise(rand.New(rand.NewSource(noiseSeed(5, chName, trial))), len(clip))
		addUnitNoise(clip, unit, snr)
		return clip, start, pay, session, nil
	}

	var audio []float64
	switch sent {
	case "M-A":
		pay = distinctPayload(5, trial, session)
		audio, err = fskmedium.Modulate(fskmedium.TypeMA, pay)
	case "ML-B":
		pay = mixupLongPayload(trial, session)
		audio, err = fskmedium.Modulate(fskmedium.TypeMLB, pay)
	case "slow-short":
		pay = distinctPayload(5, trial, session)
		audio, err = phy.ModulateFSKCtrl(phy.FSKCtrlLengthShort, pay)
	case "slow-long":
		pay = mixupLongPayload(trial, session)
		audio, err = phy.ModulateFSKCtrl(phy.FSKCtrlLengthLong, pay)
	case "gear-L":
		h, p := mixupGearL(trial, session)
		pay = p
		audio, err = phy.ModulateGearL(h, p)
	default:
		return nil, 0, nil, 0, fmt.Errorf("unknown sent type %s", sent)
	}
	if err != nil {
		return nil, 0, nil, 0, err
	}
	cfo := distinctCFO(5, trial)
	if cfo != 0 {
		audio = shiftClipCFO(audio, cfo)
	}
	if chName != "awgn" {
		if len(traces) != nFadingTraces {
			return nil, 0, nil, 0, fmt.Errorf("mixup fading traces missing")
		}
		ti, slot := traceSlot(trial)
		lt := traces[ti]
		raw := placeAWGNClip(audio, margin)
		off := slot * mixupSectionLen(sent, lt.DelaySamples())
		clip, err = fadePrefix(lt, raw, off)
		if err != nil {
			return nil, 0, nil, 0, err
		}
	} else {
		clip = placeAWGNClip(audio, margin)
	}
	start = margin
	need := mixupPadLen(sent)
	clip = padClip(clip, need)
	unit := unitNoise(rand.New(rand.NewSource(noiseSeed(5, chName, trial))), len(clip))
	addUnitNoise(clip, unit, snr)
	return clip, start, pay, session, nil
}

func mixupLongPayload(trial, session int) []byte {
	bits := make([]byte, 104)
	rng := rand.New(rand.NewSource(payloadSeed(5, trial) + 3))
	for i := range bits {
		bits[i] = byte(rng.Intn(2))
	}
	putBits(bits, 6, session, 8)
	return bits
}

func distinctLongPayload(sweep, trial, session int) []byte {
	rng := rand.New(rand.NewSource(payloadSeed(sweep, trial)))
	bits := make([]byte, longPayloadBits)
	for i := range bits {
		bits[i] = byte(rng.Intn(2))
	}
	if session >= 0 {
		putBits(bits, 0, 9, 4)
		putBits(bits, longSessionBitOff, session, sessionBitLen)
	}
	return bits
}

func mixupGearL(trial, session int) (phy.GearLHeader, []byte) {
	n := 12
	pay := make([]byte, n)
	rng := rand.New(rand.NewSource(int64(0x6EA7) + int64(trial)))
	for i := range pay {
		pay[i] = byte(rng.Intn(256))
	}
	h := phy.GearLHeader{Type: phy.GearLDataType, Session: byte(session), Seq: byte(trial), Length: n}
	return h, pay
}

func detectFastTypes(clip []float64) map[Type][]Detection {
	out := make(map[Type][]Detection, len(AllTypes))
	for _, typ := range AllTypes {
		out[typ] = DetectType(clip, typ)
	}
	return out
}

func decodeTypesFromDetected(samples []float64, allowed []Type, detected map[Type][]Detection, opt Options) []Result {
	types := allowedTypes(allowed)
	perType := make(map[Type][]Detection, len(types))
	var starts []int
	for _, t := range types {
		dets := append([]Detection(nil), detected[t]...)
		perType[t] = dets
		for _, d := range dets {
			starts = append(starts, d.Start)
		}
	}
	for _, t := range types {
		s := specOf(t)
		have := map[int]bool{}
		for _, d := range perType[t] {
			have[d.Start] = true
		}
		extra := 0
		for _, st := range starts {
			if extra+len(perType[t]) >= maxCandidates {
				break
			}
			if have[st] {
				continue
			}
			if st < 0 || st+s.samples() > len(samples) {
				continue
			}
			bestCFO := 0.0
			bestScore := -1.0
			for _, cfo := range cfoGrid(s.coarseCFOStep) {
				sc := scoreExact(samples, st, s, cfo)
				if sc > bestScore {
					bestScore = sc
					bestCFO = cfo
				}
			}
			p := peak{start: st, score: bestScore}
			d := refinePeakWindow(samples, s, p, bestCFO, 0, len(samples)-s.samples(), true, searchCFOMin, searchCFOMax)
			perType[t] = append(perType[t], d)
			have[st] = true
			extra++
		}
		perType[t] = capDetections(perType[t], maxCandidates)
	}
	var out []Result
	seen := map[string]bool{}
	for _, t := range types {
		for _, res := range decodeDetections(samples, perType[t], opt) {
			key := fmt.Sprintf("%d:%d", res.Type, res.Start)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, res)
		}
	}
	return out
}

func snrLevels(cfg sweepConfig, def []float64, step float64) []float64 {
	if !cfg.snrSet {
		return append([]float64(nil), def...)
	}
	var out []float64
	for v := cfg.snrMin; v <= cfg.snrMax+1e-9; v += step {
		out = append(out, v)
	}
	return out
}

func mixupLevels(cfg sweepConfig) []float64 {
	if !cfg.snrSet {
		return []float64{-10, -6, -2, 10}
	}
	var out []float64
	for v := cfg.snrMin; v <= cfg.snrMax+1e-9; v += 2 {
		out = append(out, v)
	}
	has10 := false
	for _, v := range out {
		if math.Abs(v-10) < 1e-9 {
			has10 = true
		}
	}
	if !has10 {
		out = append(out, 10)
	}
	return out
}

func defaultSNRGrid(ch string, awgnMin, awgnMax, fadeMin, fadeMax, step float64) []float64 {
	lo, hi := fadeMin, fadeMax
	if ch == "awgn" {
		lo, hi = awgnMin, awgnMax
	}
	var out []float64
	for v := lo; v <= hi+1e-9; v += step {
		out = append(out, v)
	}
	return out
}

type ratePoint struct {
	snr  float64
	rate float64
}

func uniqueSortedPoints(pts []ratePoint) []ratePoint {
	if len(pts) == 0 {
		return nil
	}
	cp := append([]ratePoint(nil), pts...)
	for i := 0; i < len(cp); i++ {
		for j := i + 1; j < len(cp); j++ {
			if cp[j].snr < cp[i].snr {
				cp[i], cp[j] = cp[j], cp[i]
			}
		}
	}
	out := []ratePoint{cp[0]}
	for _, p := range cp[1:] {
		if math.Abs(p.snr-out[len(out)-1].snr) < 1e-9 {
			out[len(out)-1] = p
			continue
		}
		out = append(out, p)
	}
	return out
}

func insertRatePoint(pts []ratePoint, p ratePoint) []ratePoint {
	return uniqueSortedPoints(append(pts, p))
}

func extensionDirs(types []Type, cross map[Type]map[string][]ratePoint, ch string, levels []float64) (down, up bool) {
	if len(levels) == 0 {
		return false, false
	}
	for _, typ := range types {
		_, note := crossingRate(uniqueSortedPoints(cross[typ][ch]), 0.90)
		if note == "below range" && levels[0] > -20 {
			down = true
		}
		if note == "above range" && levels[len(levels)-1] < 16 {
			up = true
		}
	}
	return down, up
}

func applyExtension(levels []float64, down, up bool) (next, run []float64) {
	next = append([]float64(nil), levels...)
	if down && len(next) > 0 && next[0] > -20 {
		v := next[0] - 2
		next = append([]float64{v}, next...)
		run = append(run, v)
	}
	if up && len(next) > 0 && next[len(next)-1] < 16 {
		v := next[len(next)-1] + 2
		next = append(next, v)
		run = append(run, v)
	}
	return next, run
}

func crossingRate(pts []ratePoint, target float64) (float64, string) {
	if len(pts) == 0 {
		return 0, "below range"
	}
	if pts[0].rate >= target {
		return 0, "below range"
	}
	for i := 1; i < len(pts); i++ {
		if pts[i].rate >= target {
			prev := pts[i-1]
			if pts[i].rate == prev.rate {
				return pts[i].snr, ""
			}
			f := (target - prev.rate) / (pts[i].rate - prev.rate)
			return prev.snr + f*(pts[i].snr-prev.snr), ""
		}
	}
	return 0, "above range"
}

func formatCross(pts []ratePoint, target float64) string {
	v, note := crossingRate(pts, target)
	if note != "" {
		return note
	}
	return fmt.Sprintf("%.2f", v)
}

func writeCSV(t *testing.T, cfg sweepConfig, name string, rows [][]string) {
	t.Helper()
	if cfg.csvPrefix == "" {
		return
	}
	path := cfg.csvPrefix + "_" + name + ".csv"
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := csv.NewWriter(f)
	_ = w.Write([]string{"sweep", "channel", "trial", "trace", "trace_offset", "sent_type", "snr", "decoded_type", "outcome", "start", "freq", "score", "iterative"})
	for _, row := range rows {
		_ = w.Write(row)
	}
	w.Flush()
}

func TestSweepFastThreshold(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, AllTypes, []string{"awgn", "good", "moderate", "poor"}, 100, -14, -2, false)
	t.Logf("threshold sweep: channel selection does not apply; IONLINK_FAST_CHANNELS was validated")
	_ = cfg
	const seconds = 60 * 60
	const chunkSec = 20
	nChunk := seconds / chunkSec
	for _, typ := range AllTypes {
		s := specOf(typ)
		var thresholds []float64
		lo, hi := 0.38, 0.56
		if typ == TypeF8 {
			lo, hi = 0.28, 0.46
		}
		for th := lo; th <= hi+1e-9; th += 0.02 {
			thresholds = append(thresholds, th)
		}
		type chunkOut struct {
			maxScore float64
			counts   []int
			falseCRC int
		}
		out := make([]chunkOut, nChunk)
		seed0 := int64(10_000 + int64(typ)*1_000)
		t.Logf("%s threshold sweep seed base %d provisional %.3f", typ, seed0, s.idleThreshold)
		runParallel(nChunk, func(i int) {
			rng := rand.New(rand.NewSource(seed0 + int64(i)))
			unique := chunkSec * sampleRate
			lead := 0
			if i > 0 {
				lead = s.samples() / 2
			}
			n := lead + unique + s.samples() + s.samples()/2
			audio := make([]float64, n)
			for k := range audio {
				audio[k] = rng.NormFloat64() * 0.2
			}
			maxStart := lead + unique
			if maxStart > len(audio)-s.samples() {
				maxStart = len(audio) - s.samples()
			}
			sp := buildSpectro(audio, s, cfoGrid(s.coarseCFOStep))
			var peaks []peak
			maxScore := 0.0
			searchLo := 0
			if lead > 0 {
				searchLo = lead - s.samples()/2
				if searchLo < 0 {
					searchLo = 0
				}
			}
			for start := searchLo; start <= maxStart; start += s.coarseHop {
				best := 0.0
				bestCFO := 0
				for ci := range sp.cfo {
					sc := syncScore(sp, s, ci, start)
					if sc > best {
						best = sc
						bestCFO = ci
					}
				}
				if best > maxScore {
					maxScore = best
				}
				left, right := 0.0, 0.0
				if start-s.coarseHop >= searchLo {
					left = syncScore(sp, s, bestCFO, start-s.coarseHop)
				}
				if start+s.coarseHop <= maxStart {
					right = syncScore(sp, s, bestCFO, start+s.coarseHop)
				}
				if best+1e-9 < left || best+1e-9 < right {
					continue
				}
				peaks = append(peaks, peak{start: start, cfoIdx: bestCFO, score: best})
			}
			counts := make([]int, len(thresholds))
			uniqueLo := lead
			uniqueHi := lead + unique
			kept := nmsPeaks(peaks, s.samples()/2)
			falseCRC := 0
			for _, p := range kept {
				if p.start < uniqueLo || p.start >= uniqueHi {
					continue
				}
				for ti, th := range thresholds {
					if p.score >= th {
						counts[ti]++
					}
				}
				if p.score >= thresholds[0] {
					d := refinePeakWindow(audio, s, p, sp.cfo[p.cfoIdx], 0, len(audio)-s.samples(), false, searchCFOMin, searchCFOMax)
					if _, err := DecodeAt(audio, d); err == nil {
						falseCRC++
					}
				}
			}
			out[i] = chunkOut{maxScore: maxScore, counts: counts, falseCRC: falseCRC}
		})
		totals := make([]int, len(thresholds))
		maxes := make([]float64, nChunk)
		falseCRC := 0
		for i, c := range out {
			maxes[i] = c.maxScore
			falseCRC += c.falseCRC
			for ti := range thresholds {
				totals[ti] += c.counts[ti]
			}
		}
		t.Logf("%s: 60 min noise-only, coarse local maxima per hour after half-frame suppression", typ)
		for ti, th := range thresholds {
			t.Logf("  thresh %.3f  candidates/hour %d", th, totals[ti])
		}
		t.Logf("%s distribution of 20 s chunk maxima: min %.4f p50 %.4f p90 %.4f p99 %.4f max %.4f",
			typ, minFloat(maxes), percentile(maxes, 0.50), percentile(maxes, 0.90), percentile(maxes, 0.99), maxFloat(maxes))
		t.Logf("%s noise-candidate CRC false accepts: %d", typ, falseCRC)
	}
}

func TestSweepFastSensitivity(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, AllTypes, []string{"awgn", "good", "moderate", "poor"}, 100, -14, -2, false)
	runRateSweep(t, "sensitivity", cfg, false, false)
}

func TestSweepFastTimed(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, AllTypes, []string{"awgn", "good", "moderate", "poor"}, 100, -14, -2, false)
	runRateSweep(t, "timed", cfg, true, false)
}

func TestSweepFastBlind(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, AllTypes, []string{"awgn", "good", "moderate", "poor"}, 100, -12, -4, false)
	runRateSweep(t, "blind", cfg, false, true)
}

func runRateSweep(t *testing.T, kind string, cfg sweepConfig, timed, blind bool) {
	t.Helper()
	t.Logf("%s: SNR levels within a channel reuse the same trials and unit noise, so levels are correlated. 100 trials give only rough 90%% points; reviewers can raise the trial count near crossings. SNR estimation error is successful decodes only; on fading channels it is measured against nominal SNR.", kind)
	sweepID := 1
	if timed {
		sweepID = 2
	}
	if blind {
		sweepID = 3
	}
	cross := map[Type]map[string][]ratePoint{}
	for _, typ := range cfg.types {
		cross[typ] = map[string][]ratePoint{}
	}
	for _, ch := range cfg.channels {
		var tr pairedTrace
		if ch != "awgn" {
			tr = buildPairedTraces(t, ch, sweepID, nFadingTraces, cfg)
		}
		levelsFor := func() []float64 {
			if cfg.snrSet {
				step := 1.0
				if blind {
					step = 2.0
				}
				return snrLevels(cfg, nil, step)
			}
			if blind {
				if ch == "awgn" {
					return defaultSNRGrid(ch, -12, -4, -12, 4, 2)
				}
				return defaultSNRGrid(ch, -12, -4, -12, 4, 2)
			}
			return defaultSNRGrid(ch, -14, -2, -14, 6, 2)
		}
		levels := levelsFor()
		for _, snr := range levels {
			runOneRatePoint(t, kind, cfg, ch, tr, snr, timed, blind, cross)
		}
		if !cfg.snrSet {
			for {
				for _, typ := range cfg.types {
					cross[typ][ch] = uniqueSortedPoints(cross[typ][ch])
				}
				down, up := extensionDirs(cfg.types, cross, ch, levels)
				if !down && !up {
					break
				}
				var run []float64
				levels, run = applyExtension(levels, down, up)
				for _, snr := range run {
					runOneRatePoint(t, kind, cfg, ch, tr, snr, timed, blind, cross)
				}
			}
		}
		for _, typ := range cfg.types {
			pts := cross[typ][ch]
			t.Logf("%s %s %s 50%% %s dB  90%% %s dB", kind, typ, ch, formatCross(pts, 0.50), formatCross(pts, 0.90))
		}
	}
	if containsType(cfg.types, TypeF4) && containsType(cfg.types, TypeF8) {
		var d50, d90 []float64
		for _, ch := range cfg.channels {
			c4_50, n4_50 := crossingRate(cross[TypeF4][ch], 0.50)
			c8_50, n8_50 := crossingRate(cross[TypeF8][ch], 0.50)
			c4_90, n4_90 := crossingRate(cross[TypeF4][ch], 0.90)
			c8_90, n8_90 := crossingRate(cross[TypeF8][ch], 0.90)
			if n4_50 == "" && n8_50 == "" {
				t.Logf("%s %s F4-F8 50%% difference %.2f dB", kind, ch, c4_50-c8_50)
				d50 = append(d50, c4_50-c8_50)
			}
			if n4_90 == "" && n8_90 == "" {
				t.Logf("%s %s F4-F8 90%% difference %.2f dB", kind, ch, c4_90-c8_90)
				d90 = append(d90, c4_90-c8_90)
			}
		}
		if len(d50) > 0 {
			t.Logf("%s mean F4-F8 50%% difference %.2f dB over %d channels", kind, meanFloat(d50), len(d50))
		}
		if len(d90) > 0 {
			t.Logf("%s mean F4-F8 90%% difference %.2f dB over %d channels", kind, meanFloat(d90), len(d90))
		}
	}
}

func runOneRatePoint(t *testing.T, kind string, cfg sweepConfig, ch string, tr pairedTrace, snr float64, timed, blind bool, cross map[Type]map[string][]ratePoint) {
	t.Helper()
	n := cfg.trials
	type trialOut struct {
		ok     map[Type]bool
		wrong  map[Type]bool
		iter   map[Type]bool
		sync   map[Type]bool
		capHit map[Type]bool
		dt, df map[Type]float64
		snrErr map[Type]float64
		snrOK  map[Type]bool
		start  map[Type]int
		freq   map[Type]float64
		score  map[Type]float64
		have   map[Type]bool
		err    error
	}
	res := make([]trialOut, n)
	runParallel(n, func(trial int) {
		out := trialOut{
			ok: map[Type]bool{}, wrong: map[Type]bool{}, iter: map[Type]bool{},
			sync: map[Type]bool{}, capHit: map[Type]bool{}, dt: map[Type]float64{},
			df: map[Type]float64{}, snrErr: map[Type]float64{}, snrOK: map[Type]bool{},
			start: map[Type]int{}, freq: map[Type]float64{}, score: map[Type]float64{},
			have: map[Type]bool{},
		}
		for _, typ := range cfg.types {
			var clip []float64
			var start int
			var cfo float64
			var pay []byte
			var expect int
			var err error
			if timed {
				clip, start, cfo, pay, expect, err = impairTimed(typ, ch, tr, snr, trial, cfg)
			} else if blind {
				clip, start, cfo, pay, err = impairBlind(typ, ch, tr, snr, trial, cfg)
			} else {
				clip, start, cfo, pay, _, err = impairSensitivity(typ, ch, tr, snr, trial, cfg)
			}
			if err != nil {
				out.err = err
				res[trial] = out
				return
			}
			if timed {
				got, ferr := SearchTimed(clip, typ, expect)
				out.ok[typ] = ferr == nil && bitsEqual(got.Payload, pay)
				if ferr == nil && !bitsEqual(got.Payload, pay) {
					out.wrong[typ] = true
				}
				if ferr == nil || got.Start != 0 || got.Score != 0 {
					out.start[typ] = got.Start
					out.freq[typ] = got.FreqHz
					out.score[typ] = got.Score
					out.have[typ] = true
				}
				if out.ok[typ] {
					out.dt[typ] = math.Abs(float64(got.Start - start))
					out.df[typ] = math.Abs(got.FreqHz - cfo)
					out.iter[typ] = got.Iterative
					if got.SNRValid {
						out.snrErr[typ] = got.SNRDB - snr
						out.snrOK[typ] = true
					}
				}
			} else if blind {
				dets := DetectType(clip, typ)
				out.capHit[typ] = len(dets) >= maxCandidates
				if len(dets) > 0 {
					best := dets[0]
					for _, d := range dets[1:] {
						if d.Score > best.Score {
							best = d
						}
					}
					out.start[typ] = best.Start
					out.freq[typ] = best.FreqHz
					out.score[typ] = best.Score
					out.have[typ] = true
				}
				for _, d := range dets {
					if absInt(d.Start-start) <= specOf(typ).symSamp {
						out.sync[typ] = true
						break
					}
				}
				for _, r := range decodeDetections(clip, dets, Options{}) {
					if r.Type == typ && bitsEqual(r.Payload, pay) {
						out.ok[typ] = true
						out.iter[typ] = r.Iterative
						if r.SNRValid {
							out.snrErr[typ] = r.SNRDB - snr
							out.snrOK[typ] = true
						}
					} else if r.Type == typ {
						out.wrong[typ] = true
					}
				}
			} else {
				d := Detection{Type: typ, Start: start, FreqHz: cfo}
				got, ferr := DecodeAt(clip, d)
				out.start[typ] = start
				out.freq[typ] = cfo
				out.have[typ] = true
				out.ok[typ] = ferr == nil && bitsEqual(got.Payload, pay)
				if ferr == nil && !bitsEqual(got.Payload, pay) {
					out.wrong[typ] = true
				}
				if out.ok[typ] {
					out.iter[typ] = got.Iterative
					if got.SNRValid {
						out.snrErr[typ] = got.SNRDB - snr
						out.snrOK[typ] = true
					}
				}
			}
		}
		res[trial] = out
	})
	okN := map[Type]int{}
	wrongN := map[Type]int{}
	iterN := map[Type]int{}
	syncN := map[Type]int{}
	capN := map[Type]int{}
	var dts = map[Type][]float64{}
	var dfs = map[Type][]float64{}
	var absErr = map[Type][]float64{}
	var signed = map[Type][]float64{}
	invalid := map[Type]int{}
	both, only4, only8, neither := 0, 0, 0, 0
	perTrace := map[Type][]int{}
	for _, typ := range cfg.types {
		perTrace[typ] = make([]int, nFadingTraces)
	}
	var csvRows [][]string
	for trial, r := range res {
		if r.err != nil {
			t.Fatal(r.err)
		}
		for _, typ := range cfg.types {
			if r.ok[typ] {
				okN[typ]++
				if ch != "awgn" && trial < len(tr.traceOf) {
					perTrace[typ][tr.traceOf[trial]]++
				}
			}
			if r.wrong[typ] {
				wrongN[typ]++
			}
			if r.iter[typ] {
				iterN[typ]++
			}
			if r.sync[typ] {
				syncN[typ]++
			}
			if r.capHit[typ] {
				capN[typ]++
			}
			if r.ok[typ] && timed {
				dts[typ] = append(dts[typ], r.dt[typ])
				dfs[typ] = append(dfs[typ], r.df[typ])
			}
			if r.snrOK[typ] {
				absErr[typ] = append(absErr[typ], math.Abs(r.snrErr[typ]))
				signed[typ] = append(signed[typ], r.snrErr[typ])
			} else if r.ok[typ] {
				invalid[typ]++
			}
			outcome := "lost"
			if r.ok[typ] {
				outcome = "ok"
			} else if r.wrong[typ] {
				outcome = "wrong"
			}
			traceIdx, traceOff := "0", "0"
			if ch != "awgn" && trial < len(tr.traceOf) {
				traceIdx = strconv.Itoa(tr.traceOf[trial])
				traceOff = strconv.Itoa(tr.start[trial])
			}
			startStr, freqStr, scoreStr := "", "", ""
			if r.have[typ] {
				startStr = strconv.Itoa(r.start[typ])
				freqStr = fmt.Sprintf("%.2f", r.freq[typ])
				if r.score[typ] != 0 || timed || blind {
					scoreStr = fmt.Sprintf("%.4f", r.score[typ])
				}
			}
			csvRows = append(csvRows, []string{kind, ch, strconv.Itoa(trial), traceIdx, traceOff, typ.String(), fmt.Sprintf("%.1f", snr), typ.String(), outcome, startStr, freqStr, scoreStr, strconv.FormatBool(r.iter[typ])})
		}
		if containsType(cfg.types, TypeF4) && containsType(cfg.types, TypeF8) {
			switch {
			case r.ok[TypeF4] && r.ok[TypeF8]:
				both++
			case r.ok[TypeF4]:
				only4++
			case r.ok[TypeF8]:
				only8++
			default:
				neither++
			}
		}
	}
	writeCSV(t, cfg, fmt.Sprintf("%s_%s_%.0f", kind, ch, snr), csvRows)
	for _, typ := range cfg.types {
		rate := float64(okN[typ]) / float64(n)
		cross[typ][ch] = insertRatePoint(cross[typ][ch], ratePoint{snr, rate})
		label := ""
		if blind {
			label = " single-type detection"
		}
		t.Logf("%s %s %s snr %.1f success %.3f fallback %.3f wrong %d n %d%s",
			kind, typ, ch, snr, rate, float64(iterN[typ])/float64(n), wrongN[typ], n, label)
		if blind {
			t.Logf("  sync %.3f cap hits %d", float64(syncN[typ])/float64(n), capN[typ])
		}
		if timed {
			t.Logf("  median |dt| %.1f samples  median |df| %.2f Hz (successful decodes only)", medianFloat(dts[typ]), medianFloat(dfs[typ]))
		}
		t.Logf("  SNR error successful decodes only: MAE %.2f signed %.2f invalid %d", meanFloat(absErr[typ]), meanFloat(signed[typ]), invalid[typ])
		if ch != "awgn" {
			t.Logf("  per-trace success %v", perTrace[typ])
		}
	}
	if containsType(cfg.types, TypeF4) && containsType(cfg.types, TypeF8) {
		t.Logf("%s %s snr %.1f paired both %d only F4 %d only F8 %d neither %d wrong F4 %d wrong F8 %d",
			kind, ch, snr, both, only4, only8, neither, wrongN[TypeF4], wrongN[TypeF8])
	}
}

func TestSweepFastMixup(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, AllTypes, []string{"awgn", "good", "poor"}, 50, -10, 10, true)
	sentAll := []string{"F4", "F8", "M-A", "ML-B", "slow-short", "slow-long", "gear-L"}
	recvAll := []string{"F4", "F8", "M-A", "ML-B", "slow-short", "slow-long", "gear-L"}
	var sent []string
	if s, ok := lookupEnv("IONLINK_FAST_TYPES"); ok {
		parsed, err := parseMixupSentList(s)
		if err != nil {
			t.Fatal(err)
		}
		sent = parsed
	} else {
		sent = sentAll
	}
	levels := mixupLevels(cfg)
	t.Logf("mix-up: IONLINK_FAST_TYPES selects the sent types; every receiver still listens. 10 gear L trials per point is only a screen. Wrong timed decodes at +10 dB are reported separately.")
	traces := map[string][]*channel.LongTrace{}
	for _, ch := range cfg.channels {
		if ch == "awgn" {
			continue
		}
		traces[ch] = buildLongTraces(t, ch, 5)
	}
	for _, ch := range cfg.channels {
		for _, snr := range levels {
			for _, snt := range sent {
				n := 50
				if snt == "gear-L" {
					n = 10
				} else if snt != "F4" && snt != "F8" {
					n = 20
				}
				if cfg.trials != 50 && snt != "gear-L" {
					n = cfg.trials
				}
				wrong := map[string]int{}
				lost := 0
				sessionWrong := 0
				capHit := map[string]int{}
				timedWrong := 0
				type trialOut struct {
					wrong, lost, sessWrong bool
					caps                   map[string]bool
					timedWrong             bool
					err                    error
					cells                  map[string]string
				}
				res := make([]trialOut, n)
				runParallel(n, func(trial int) {
					clip, trueStart, pay, session, err := impairMixup(snt, ch, traces[ch], snr, trial, cfg)
					out := trialOut{caps: map[string]bool{}, cells: map[string]string{}}
					if err != nil {
						out.err = err
						res[trial] = out
						return
					}
					fastDet := detectFastTypes(clip)
					fastGot := decodeTypesFromDetected(clip, AllTypes, fastDet, Options{})
					medMA := fskmedium.DetectType(clip, fskmedium.TypeMA)
					medMLB := fskmedium.DetectType(clip, fskmedium.TypeMLB)
					medGot := fskmedium.DecodeTypes(clip, []fskmedium.Type{fskmedium.TypeMA, fskmedium.TypeMLB}, fskmedium.Options{})
					slowGot := phy.DecodeFSKCtrl(clip)
					var gearGot []phy.GearLResult
					skipGear := snt == "F4" || snt == "F8"
					if !skipGear {
						gearGot = phy.DecodeGearL(clip)
					}
					out.caps["F4"] = len(fastDet[TypeF4]) >= maxCandidates
					out.caps["F8"] = len(fastDet[TypeF8]) >= maxCandidates
					out.caps["M-A"] = len(medMA) >= 8
					out.caps["ML-B"] = len(medMLB) >= 8
					heard := false
					markWrong := func(recv string) {
						out.wrong = true
						out.cells[recv] = "wrong"
					}
					for _, r := range fastGot {
						name := r.Type.String()
						if snt == name && bitsEqual(r.Payload, pay) {
							heard = true
							out.cells[name] = "ok"
						} else {
							markWrong(name)
							if payloadSession(r.Payload) == session {
								out.sessWrong = true
							}
						}
					}
					for _, r := range medGot {
						name := r.Type.String()
						okPay := (snt == "M-A" && r.Type == fskmedium.TypeMA) || (snt == "ML-B" && r.Type == fskmedium.TypeMLB)
						if okPay && bitsEqual(r.Payload, pay) {
							heard = true
							out.cells[name] = "ok"
						} else {
							markWrong(name)
							if r.Type == fskmedium.TypeMA && payloadSession(r.Payload) == session {
								out.sessWrong = true
							}
							if r.Type == fskmedium.TypeMLB && len(r.Payload) >= 14 && getBits(r.Payload, 6, 8) == session {
								out.sessWrong = true
							}
						}
					}
					for _, r := range slowGot {
						name := "slow-short"
						if r.Length == phy.FSKCtrlLengthLong {
							name = "slow-long"
						}
						if snt == name && bitsEqual(r.Payload, pay) {
							heard = true
							out.cells[name] = "ok"
						} else {
							markWrong(name)
							if r.Length == phy.FSKCtrlLengthShort && len(r.Payload) >= 12 && getBits(r.Payload, 4, 8) == session {
								out.sessWrong = true
							}
							if r.Length == phy.FSKCtrlLengthLong && len(r.Payload) >= 14 && getBits(r.Payload, 6, 8) == session {
								out.sessWrong = true
							}
						}
					}
					if skipGear {
						out.cells["gear-L"] = "not run"
					} else {
						for _, r := range gearGot {
							if snt == "gear-L" && phyBytesEqual(r.Payload, pay) {
								heard = true
								out.cells["gear-L"] = "ok"
							} else {
								markWrong("gear-L")
								out.sessWrong = true
							}
						}
					}
					out.lost = !heard
					if math.Abs(snr-10) < 1e-9 {
						for _, typ := range AllTypes {
							got := SearchTimedTypes(clip, []Type{typ}, trueStart, Options{})
							for _, r := range got {
								if !(snt == typ.String() && bitsEqual(r.Payload, pay)) {
									out.timedWrong = true
								}
							}
						}
					}
					res[trial] = out
				})
				for _, r := range res {
					if r.err != nil {
						t.Fatal(r.err)
					}
					if r.lost {
						lost++
					}
					if r.sessWrong {
						sessionWrong++
					}
					if r.timedWrong {
						timedWrong++
					}
					for _, recv := range recvAll {
						if r.cells[recv] == "wrong" {
							wrong[recv]++
						}
						if r.caps[recv] {
							capHit[recv]++
						}
					}
				}
				t.Logf("mixup sent %s ch %s snr %.1f n %d lost %d session-surviving wrong %d timed-wrong %d", snt, ch, snr, n, lost, sessionWrong, timedWrong)
				for _, recv := range recvAll {
					cell := fmt.Sprintf("%d", wrong[recv])
					if (snt == "F4" || snt == "F8") && recv == "gear-L" {
						cell = "not run"
					}
					t.Logf("  recv %s wrong %s cap %d", recv, cell, capHit[recv])
				}
			}
		}
	}
}

func TestSweepFastRamp(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, AllTypes, []string{"awgn", "poor"}, 100, -14, 6, false)
	t.Logf("ramp sweep compares the public 4 ms ramp with a 2 ms test-only ramp")
	for _, typ := range cfg.types {
		for _, ch := range cfg.channels {
			if ch != "awgn" && ch != "poor" {
				continue
			}
			var lts []*channel.LongTrace
			if ch != "awgn" {
				lts = buildLongTraces(t, ch, 6)
			}
			var levels []float64
			if cfg.snrSet {
				levels = snrLevels(cfg, nil, 2)
			} else if ch == "awgn" {
				levels = defaultSNRGrid(ch, -14, 4, -14, 6, 2)
			} else {
				levels = defaultSNRGrid(ch, -14, 4, -14, 6, 2)
			}
			for _, snr := range levels {
				n := cfg.trials
				ok4, ok2 := 0, 0
				var frac4, frac2 []float64
				type trialOut struct {
					ok4, ok2     bool
					frac4, frac2 float64
					err          error
				}
				res := make([]trialOut, n)
				runParallel(n, func(trial int) {
					pay := distinctPayload(6, trial, -1)
					cfo := distinctCFO(6, trial)
					a4, err := modulateRamp(typ, pay, cfo, rampSamp)
					if err != nil {
						res[trial] = trialOut{err: err}
						return
					}
					a2, err := modulateRamp(typ, pay, cfo, rampSamp2ms)
					if err != nil {
						res[trial] = trialOut{err: err}
						return
					}
					clip4 := append([]float64(nil), a4...)
					clip2 := append([]float64(nil), a2...)
					if ch != "awgn" {
						if len(lts) != nFadingTraces {
							res[trial] = trialOut{err: fmt.Errorf("missing ramp fading traces")}
							return
						}
						ti, slot := traceSlot(trial)
						lt := lts[ti]
						section := Samples(typ) + lt.DelaySamples() + sampleRate
						off := slot * section
						var ferr error
						clip4, ferr = fadePrefix(lt, a4, off)
						if ferr != nil {
							res[trial] = trialOut{err: ferr}
							return
						}
						clip2, ferr = fadePrefix(lt, a2, off)
						if ferr != nil {
							res[trial] = trialOut{err: ferr}
							return
						}
					}
					unit := unitNoise(rand.New(rand.NewSource(noiseSeed(6, ch, trial))), len(clip4))
					addUnitNoise(clip4, unit, snr)
					addUnitNoise(clip2, unit, snr)
					r4, e4 := DecodeAt(clip4, Detection{Type: typ, Start: 0, FreqHz: cfo})
					r2, e2 := DecodeAt(clip2, Detection{Type: typ, Start: 0, FreqHz: cfo})
					res[trial] = trialOut{
						ok4:   e4 == nil && bitsEqual(r4.Payload, pay),
						ok2:   e2 == nil && bitsEqual(r2.Payload, pay),
						frac4: outOfBandFraction(a4),
						frac2: outOfBandFraction(a2),
					}
				})
				for _, r := range res {
					if r.err != nil {
						t.Fatal(r.err)
					}
					if r.ok4 {
						ok4++
					}
					if r.ok2 {
						ok2++
					}
					frac4 = append(frac4, r.frac4)
					frac2 = append(frac2, r.frac2)
				}
				t.Logf("ramp %s %s snr %.1f 4ms %.3f 2ms %.3f oob 4ms %.4f 2ms %.4f n %d",
					typ, ch, snr, float64(ok4)/float64(n), float64(ok2)/float64(n), meanFloat(frac4), meanFloat(frac2), n)
			}
		}
	}
}

func outOfBandFraction(audio []float64) float64 {
	n := dsp.NextPow2(len(audio))
	buf := make([]float64, n)
	copy(buf, audio)
	spec := dsp.FFTReal(buf)
	var in, all float64
	for k := 0; k <= n/2; k++ {
		f := float64(k) * float64(sampleRate) / float64(n)
		p := real(spec[k])*real(spec[k]) + imag(spec[k])*imag(spec[k])
		all += p
		if f >= 1250 && f <= 1750 {
			in += p
		}
	}
	if all <= 0 {
		return 0
	}
	return (all - in) / all
}

func TestSweepFastCPU(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, AllTypes, []string{"awgn", "good", "moderate", "poor"}, 100, -14, -2, false)
	t.Logf("CPU sweep: channel selection does not apply; IONLINK_FAST_CHANNELS was validated")
	_ = cfg
	old := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(old)
	_, qty := processCPUTime()
	t.Logf("CPU measurement uses %s; 1 warm-up and 15 repetitions; no pass/fail limit", qty)

	measure := func(name string, fn func()) {
		fn()
		vals := make([]float64, 15)
		for i := 0; i < 15; i++ {
			t0, _ := processCPUTime()
			fn()
			t1, _ := processCPUTime()
			vals[i] = (t1 - t0).Seconds()
		}
		t.Logf("%s: median %.6f s mean %.6f s min %.6f s max %.6f s (%s)",
			name, medianFloat(vals), meanFloat(vals), minFloat(vals), maxFloat(vals), qty)
	}

	pay := goldenShort()
	for _, typ := range AllTypes {
		audio, err := ModulateCFO(typ, pay, 17.3)
		if err != nil {
			t.Fatal(err)
		}
		trueStart := int(0.2 * float64(sampleRate))
		hit := concatLead(make([]float64, trueStart), audio)
		addAWGN2500(hit, 0, rand.New(rand.NewSource(1)))
		miss := make([]float64, len(hit))
		rng := rand.New(rand.NewSource(2))
		for i := range miss {
			miss[i] = rng.NormFloat64() * 0.2
		}
		measure(typ.String()+" timed hit", func() { _, _ = SearchTimed(hit, typ, trueStart+int(0.2*float64(sampleRate))) })
		measure(typ.String()+" timed miss", func() { _, _ = SearchTimed(miss, typ, trueStart) })
		measure(typ.String()+" timed hit ±10 Hz", func() {
			_, _ = SearchTimedWithOptions(hit, typ, trueStart+int(0.2*float64(sampleRate)), Options{FreqWindow: true, FreqCenterHz: 17.3, FreqHalfWidthHz: 10})
		})
		measure(typ.String()+" timed miss ±10 Hz", func() {
			_, _ = SearchTimedWithOptions(miss, typ, trueStart, Options{FreqWindow: true, FreqCenterHz: 0, FreqHalfWidthHz: 10})
		})
		measure(typ.String()+" blind one clip", func() { _ = DetectType(hit, typ) })
		noise20 := make([]float64, 20*sampleRate)
		for i := range noise20 {
			noise20[i] = rng.NormFloat64() * 0.2
		}
		measure(typ.String()+" blind 20 s noise", func() { _ = DetectType(noise20, typ) })
		t0, _ := processCPUTime()
		_ = DetectType(noise20, typ)
		t1, _ := processCPUTime()
		t.Logf("%s blind 20 s noise CPU %.1f%% of real time", typ, 100*(t1-t0).Seconds()/20)
		measure(typ.String()+" true-start plain decode", func() {
			_, _ = DecodeAtWithOptions(audio, Detection{Type: typ, Start: 0, FreqHz: 17.3}, Options{DisableIterative: true})
		})
		fail := make([]float64, Samples(typ))
		for i := range fail {
			fail[i] = rng.NormFloat64() * 0.2
		}
		measure(typ.String()+" 6-pass fallback failure", func() {
			_, _, _ = decodeAt(fail, Detection{Type: typ, Start: 0}, Options{})
		})
		measure(typ.String()+" modulation", func() { _, _ = Modulate(typ, pay) })
	}

	ma, err := fskmedium.Modulate(fskmedium.TypeMA, pay)
	if err != nil {
		t.Fatal(err)
	}
	maClip := concatLead(make([]float64, int(0.2*float64(sampleRate))), ma)
	addAWGN2500(maClip, 0, rand.New(rand.NewSource(3)))
	measure("M-A timed hit", func() { _, _ = fskmedium.SearchTimed(maClip, fskmedium.TypeMA, int(0.4*float64(sampleRate))) })
	measure("M-A modulation", func() { _, _ = fskmedium.Modulate(fskmedium.TypeMA, pay) })
}

func containsType(types []Type, want Type) bool {
	for _, t := range types {
		if t == want {
			return true
		}
	}
	return false
}

func phyBytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func percentile(v []float64, p float64) float64 {
	if len(v) == 0 {
		return 0
	}
	cp := append([]float64(nil), v...)
	for i := 1; i < len(cp); i++ {
		x := cp[i]
		j := i
		for j > 0 && cp[j-1] > x {
			cp[j] = cp[j-1]
			j--
		}
		cp[j] = x
	}
	idx := int(math.Round(p * float64(len(cp)-1)))
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

func minFloat(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	m := v[0]
	for _, x := range v[1:] {
		if x < m {
			m = x
		}
	}
	return m
}

func maxFloat(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	m := v[0]
	for _, x := range v[1:] {
		if x > m {
			m = x
		}
	}
	return m
}

func meanFloat(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	var s float64
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}
