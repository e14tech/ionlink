package fastofdm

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
	"github.com/e14tech/ionlink/internal/fskfast"
	"github.com/e14tech/ionlink/internal/fskmedium"
	"github.com/e14tech/ionlink/internal/phy"
)

// Reviewers run sweeps one at a time, anchored so one name does not start another:
//
//	IONLINK_OFDM_SWEEP=1 go test ./internal/fastofdm/ -run '^TestSweepOFDMTimed$' -v -timeout 120m
//
// Example selection:
//
//	IONLINK_OFDM_SWEEP=1 IONLINK_OFDM_TYPES=F8,OQ,OB IONLINK_OFDM_CHANNELS=poor IONLINK_OFDM_TRIALS=100 IONLINK_OFDM_SNR_MIN=-8 IONLINK_OFDM_SNR_MAX=-4 go test ./internal/fastofdm/ -run '^TestSweepOFDMTimed$' -v -timeout 120m
//
// Overrides for every sweep:
//
//	IONLINK_OFDM_TYPES, IONLINK_OFDM_CHANNELS, IONLINK_OFDM_TRIALS,
//	IONLINK_OFDM_SNR_MIN, IONLINK_OFDM_SNR_MAX, IONLINK_OFDM_CSV,
//	IONLINK_OFDM_THRESH
//
// Invalid overrides fail the test. Selecting a subset does not change the
// seeds or generated audio of the remaining types and channels.
// SNR levels within a channel reuse the same trials and unit noise.

const (
	nFadingTraces   = 10
	minTraceSeconds = 300
	clipMargin      = sampleRate
)

var compareTypes = []string{"F8", "OQ", "OB"}

type sweepConfig struct {
	types     []string
	channels  []string
	trials    int
	snrMin    float64
	snrMax    float64
	snrSet    bool
	csvPrefix string
	mixup     bool
	thresh    float64
	threshSet bool
}

func defaultSweep() sweepConfig {
	return sweepConfig{
		types:    append([]string(nil), compareTypes...),
		channels: []string{"awgn", "good", "moderate", "poor"},
		trials:   100,
		snrMin:   -14,
		snrMax:   10,
	}
}

func lookupEnv(name string) (string, bool) {
	return os.LookupEnv(name)
}

func parseSweepOverrides(defTypes []string, defChannels []string, defTrials int, defMin, defMax float64, mixup bool) (sweepConfig, error) {
	cfg := sweepConfig{
		types:    append([]string(nil), defTypes...),
		channels: append([]string(nil), defChannels...),
		trials:   defTrials,
		snrMin:   defMin,
		snrMax:   defMax,
		mixup:    mixup,
	}
	if s, ok := lookupEnv("IONLINK_OFDM_TYPES"); ok {
		if mixup {
			types, err := parseMixupSentList(s)
			if err != nil {
				return cfg, err
			}
			cfg.types = types
		} else {
			types, err := parseTypeList(s)
			if err != nil {
				return cfg, err
			}
			cfg.types = types
		}
	}
	if s, ok := lookupEnv("IONLINK_OFDM_CHANNELS"); ok {
		chs, err := parseChannelList(s)
		if err != nil {
			return cfg, err
		}
		cfg.channels = chs
	}
	if s, ok := lookupEnv("IONLINK_OFDM_TRIALS"); ok {
		n, err := parsePositiveInt("IONLINK_OFDM_TRIALS", s)
		if err != nil {
			return cfg, err
		}
		cfg.trials = n
	}
	minSet, maxSet := false, false
	if s, ok := lookupEnv("IONLINK_OFDM_SNR_MIN"); ok {
		v, err := parseFiniteFloat("IONLINK_OFDM_SNR_MIN", s)
		if err != nil {
			return cfg, err
		}
		cfg.snrMin = v
		minSet = true
	}
	if s, ok := lookupEnv("IONLINK_OFDM_SNR_MAX"); ok {
		v, err := parseFiniteFloat("IONLINK_OFDM_SNR_MAX", s)
		if err != nil {
			return cfg, err
		}
		cfg.snrMax = v
		maxSet = true
	}
	cfg.snrSet = minSet || maxSet
	if cfg.snrMin > cfg.snrMax {
		return cfg, fmt.Errorf("IONLINK_OFDM_SNR_MIN %.3f is above IONLINK_OFDM_SNR_MAX %.3f", cfg.snrMin, cfg.snrMax)
	}
	if s, ok := lookupEnv("IONLINK_OFDM_CSV"); ok {
		if strings.TrimSpace(s) == "" {
			return cfg, fmt.Errorf("IONLINK_OFDM_CSV is empty")
		}
		cfg.csvPrefix = s
	}
	if s, ok := lookupEnv("IONLINK_OFDM_THRESH"); ok {
		v, err := parseFiniteFloat("IONLINK_OFDM_THRESH", s)
		if err != nil {
			return cfg, err
		}
		if v <= 0 || v > 1 {
			return cfg, fmt.Errorf("IONLINK_OFDM_THRESH=%q is outside (0, 1]", s)
		}
		cfg.thresh = v
		cfg.threshSet = true
	}
	return cfg, nil
}

func parseTypeList(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, fmt.Errorf("IONLINK_OFDM_TYPES is empty")
	}
	parts, err := splitCSVStrict(s)
	if err != nil {
		return nil, fmt.Errorf("IONLINK_OFDM_TYPES: %w", err)
	}
	var out []string
	seen := map[string]bool{}
	for _, part := range parts {
		name, err := canonCompareType(part)
		if err != nil {
			return nil, err
		}
		if seen[name] {
			return nil, fmt.Errorf("IONLINK_OFDM_TYPES has duplicate %q", part)
		}
		seen[name] = true
		out = append(out, name)
	}
	return out, nil
}

func canonCompareType(part string) (string, error) {
	switch part {
	case "F8", "f8":
		return "F8", nil
	case "OQ", "O-Q", "oq", "o-q":
		return "OQ", nil
	case "OB", "O-B", "ob", "o-b":
		return "OB", nil
	default:
		return "", fmt.Errorf("IONLINK_OFDM_TYPES has invalid type %q", part)
	}
}

func parseMixupSentList(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, fmt.Errorf("IONLINK_OFDM_TYPES is empty")
	}
	parts, err := splitCSVStrict(s)
	if err != nil {
		return nil, fmt.Errorf("IONLINK_OFDM_TYPES: %w", err)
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
		case "OQ", "O-Q", "oq", "o-q":
			name = "OQ"
		case "OB", "O-B", "ob", "o-b":
			name = "OB"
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
			return nil, fmt.Errorf("IONLINK_OFDM_TYPES has invalid type %q", part)
		}
		if seen[name] {
			return nil, fmt.Errorf("IONLINK_OFDM_TYPES has duplicate %q", part)
		}
		seen[name] = true
		out = append(out, name)
	}
	return out, nil
}

func parseChannelList(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, fmt.Errorf("IONLINK_OFDM_CHANNELS is empty")
	}
	parts, err := splitCSVStrict(s)
	if err != nil {
		return nil, fmt.Errorf("IONLINK_OFDM_CHANNELS: %w", err)
	}
	var out []string
	seen := map[string]bool{}
	for _, part := range parts {
		switch part {
		case "awgn", "good", "moderate", "poor":
		default:
			return nil, fmt.Errorf("IONLINK_OFDM_CHANNELS has invalid channel %q", part)
		}
		if seen[part] {
			return nil, fmt.Errorf("IONLINK_OFDM_CHANNELS has duplicate %q", part)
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

func mustSweepConfig(t *testing.T, defTypes []string, defChannels []string, defTrials int, defMin, defMax float64, mixup bool) sweepConfig {
	t.Helper()
	cfg, err := parseSweepOverrides(defTypes, defChannels, defTrials, defMin, defMax, mixup)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("effective types %v channels %v trials %d snr %.1f..%.1f snrSet=%v csv %q threshSet=%v thresh=%.3f OQ=%.3f OB=%.3f",
		cfg.types, cfg.channels, cfg.trials, cfg.snrMin, cfg.snrMax, cfg.snrSet, cfg.csvPrefix, cfg.threshSet, cfg.thresh, IdleThreshold(TypeOQ), IdleThreshold(TypeOB))
	return cfg
}

func fadingSeed(ch string, sweep, trace int) int64 {
	return int64(sweep)*1_000_000 + channelID(ch)*10_000 + int64(trace)*19 + 1703
}

func payloadSeed(sweep, trial int) int64 {
	return 0x0FDA_0000 + int64(sweep)*100_000 + int64(trial)
}

func noiseSeed(sweep int, ch string, trial int) int64 {
	return 0x0FD11CE0 + int64(sweep)*1_000_000 + channelID(ch)*10_000 + int64(trial)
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
	sigma := math.Sqrt(expectedNoisePower(nominalPwr, snrDB))
	n := len(samples)
	if len(unit) < n {
		n = len(unit)
	}
	for i := 0; i < n; i++ {
		samples[i] += unit[i] * sigma
	}
}

func namedSamples(name string) int {
	switch name {
	case "F8":
		return fskfast.Samples(fskfast.TypeF8)
	case "OQ":
		return Samples(TypeOQ)
	case "OB":
		return Samples(TypeOB)
	case "F4":
		return fskfast.Samples(fskfast.TypeF4)
	default:
		return 0
	}
}

func modulateNamed(name string, pay []byte, cfo float64) ([]float64, error) {
	switch name {
	case "F8":
		return fskfast.ModulateCFO(fskfast.TypeF8, pay, cfo)
	case "OQ":
		return ModulateCFO(TypeOQ, pay, cfo)
	case "OB":
		return ModulateCFO(TypeOB, pay, cfo)
	case "F4":
		return fskfast.ModulateCFO(fskfast.TypeF4, pay, cfo)
	default:
		return nil, fmt.Errorf("unknown type %s", name)
	}
}

func maxCompareSamples() int {
	n := fskfast.Samples(fskfast.TypeF8)
	if Samples(TypeOB) > n {
		n = Samples(TypeOB)
	}
	if Samples(TypeOQ) > n {
		n = Samples(TypeOQ)
	}
	return n
}

type pairedTrace struct {
	ch      string
	sweep   int
	seconds int
	faded   map[string][]float64
	start   []int
	offset  []int
	cfo     []float64
	pay     [][]byte
	traceOf []int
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

func buildOnePairedTrace(t *testing.T, ch string, sweep, ti, trials int) (faded map[string][]float64, starts []int, cfos []float64, pays [][]byte, trialIDs []int, seconds int) {
	t.Helper()
	sec := traceSecondsFor(trials, maxCompareSamples())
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
	per := framesPerTrace(trials)
	raw := map[string][]float64{}
	for _, name := range compareTypes {
		raw[name] = make([]float64, n)
	}
	pos := clipMargin
	for k := 0; k < per; k++ {
		trial := ti*per + k
		if trial >= trials && trials >= nFadingTraces {
			break
		}
		pay := distinctPayload(sweep, trial, -1)
		cfo := distinctCFO(sweep, trial)
		if pos+maxCompareSamples()+clipMargin > n {
			t.Fatalf("%s trace %d cannot hold trial %d", ch, ti, trial)
		}
		for _, name := range compareTypes {
			audio, err := modulateNamed(name, pay, cfo)
			if err != nil {
				t.Fatalf("%s modulation error: %v", name, err)
			}
			copy(raw[name][pos:], audio)
		}
		starts = append(starts, pos)
		cfos = append(cfos, cfo)
		pays = append(pays, pay)
		trialIDs = append(trialIDs, trial)
		pos += maxCompareSamples() + 3*sampleRate
	}
	faded = map[string][]float64{}
	for _, name := range compareTypes {
		out, err := lt.FadeAt(raw[name], 0)
		if err != nil {
			t.Fatalf("FadeAt %s trace %d: %v", ch, ti, err)
		}
		if len(out) < n {
			t.Fatalf("FadeAt returned %d samples, want at least %d", len(out), n)
		}
		faded[name] = append([]float64(nil), out[:n]...)
	}
	return faded, starts, cfos, pays, trialIDs, sec
}

type pairAWGN struct {
	pay       []byte
	cfo       float64
	timing    int
	unitNoise []float64
	audio     []float64
}

func pairedTrialAWGN(sweep, trial int, cfg sweepConfig) map[string]pairAWGN {
	_ = cfg
	pay := distinctPayload(sweep, trial, -1)
	cfo := distinctCFO(sweep, trial)
	rng := rand.New(rand.NewSource(payloadSeed(sweep, trial) + 7))
	maxOff := int(0.45 * float64(sampleRate))
	timing := rng.Intn(2*maxOff+1) - maxOff
	maxLen := clipMargin + maxCompareSamples() + clipMargin
	noise := unitNoise(rand.New(rand.NewSource(noiseSeed(sweep, "awgn", trial))), maxLen)
	out := map[string]pairAWGN{}
	for _, name := range compareTypes {
		audio, err := modulateNamed(name, pay, cfo)
		if err != nil {
			panic(err)
		}
		out[name] = pairAWGN{pay: pay, cfo: cfo, timing: timing, unitNoise: noise, audio: audio}
	}
	return out
}

func fadeClipFromTrace(faded []float64, start, nSamp int) ([]float64, error) {
	from := start - clipMargin
	to := start + nSamp + clipMargin
	if from < 0 || to > len(faded) {
		return nil, fmt.Errorf("trace lacks margin around start %d", start)
	}
	return append([]float64(nil), faded[from:to]...), nil
}

func impairSensitivity(name, chName string, faded []float64, start int, cfo float64, pay []byte, snr float64, trial int) (clip []float64, outStart int, outCFO float64, outPay []byte, err error) {
	n := namedSamples(name)
	if chName != "awgn" {
		if start < 0 || start+n > len(faded) {
			return nil, 0, 0, nil, fmt.Errorf("%s %s trial %d: frame exceeds trace", name, chName, trial)
		}
		clip = append([]float64(nil), faded[start:start+n]...)
		unit := unitNoise(rand.New(rand.NewSource(noiseSeed(1, chName, trial))), len(clip))
		addUnitNoise(clip, unit, snr)
		return clip, 0, cfo, pay, nil
	}
	pair := pairedTrialAWGN(1, trial, defaultSweep())
	p := pair[name]
	clip = append([]float64(nil), p.audio...)
	addUnitNoise(clip, p.unitNoise, snr)
	return clip, 0, p.cfo, p.pay, nil
}

func impairBlind(name, chName string, tr pairedTrace, snr float64, trial int, cfg sweepConfig) (clip []float64, start int, cfo float64, pay []byte, err error) {
	_ = cfg
	n := namedSamples(name)
	if chName != "awgn" {
		ti, st, fc, p, ok := tr.trial(trial)
		if !ok {
			return nil, 0, 0, nil, fmt.Errorf("missing trial %d", trial)
		}
		_ = ti
		clip, err = fadeClipFromTrace(tr.faded[name], st, n)
		if err != nil {
			return nil, 0, 0, nil, err
		}
		unit := unitNoise(rand.New(rand.NewSource(noiseSeed(3, chName, trial))), len(clip))
		addUnitNoise(clip, unit, snr)
		return clip, clipMargin, fc, p, nil
	}
	pair := pairedTrialAWGN(3, trial, cfg)
	p := pair[name]
	clip = placeAWGNClip(p.audio, clipMargin)
	unit := unitNoise(rand.New(rand.NewSource(noiseSeed(3, "awgn", trial))), clipMargin+maxCompareSamples()+clipMargin)
	addUnitNoise(clip, unit, snr)
	return clip, clipMargin, p.cfo, p.pay, nil
}

func impairTimedClip(name, chName string, tr pairedTrace, snr float64, trial int, cfg sweepConfig) (clip []float64, start int, cfo float64, pay []byte, err error) {
	n := namedSamples(name)
	if chName != "awgn" {
		_, st, fc, p, ok := tr.trial(trial)
		if !ok {
			return nil, 0, 0, nil, fmt.Errorf("missing trial %d", trial)
		}
		clip, err = fadeClipFromTrace(tr.faded[name], st, n)
		if err != nil {
			return nil, 0, 0, nil, err
		}
		unit := unitNoise(rand.New(rand.NewSource(noiseSeed(2, chName, trial))), len(clip))
		addUnitNoise(clip, unit, snr)
		return clip, clipMargin, fc, p, nil
	}
	pair := pairedTrialAWGN(2, trial, cfg)
	p := pair[name]
	clip = placeAWGNClip(p.audio, clipMargin)
	unit := unitNoise(rand.New(rand.NewSource(noiseSeed(2, "awgn", trial))), clipMargin+maxCompareSamples()+clipMargin)
	addUnitNoise(clip, unit, snr)
	return clip, clipMargin, p.cfo, p.pay, nil
}

func impairTimed(name, chName string, tr pairedTrace, snr float64, trial int, cfg sweepConfig) (clip []float64, start int, cfo float64, pay []byte, expect int, err error) {
	clip, start, cfo, pay, err = impairTimedClip(name, chName, tr, snr, trial, cfg)
	if err != nil {
		return nil, 0, 0, nil, 0, err
	}
	rng := rand.New(rand.NewSource(payloadSeed(2, trial) + 7))
	maxOff := int(0.45 * float64(sampleRate))
	off := rng.Intn(2*maxOff+1) - maxOff
	return clip, start, cfo, pay, start + off, nil
}

func (tr pairedTrace) trial(trial int) (traceIdx, start int, cfo float64, pay []byte, ok bool) {
	if trial < 0 || trial >= len(tr.start) {
		return 0, 0, 0, nil, false
	}
	return tr.traceOf[trial], tr.start[trial], tr.cfo[trial], tr.pay[trial], true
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

func defaultSNRGrid(lo, hi, step float64) []float64 {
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

func extensionDirs(types []string, cross map[string]map[string][]ratePoint, ch string, levels []float64) (down, up bool) {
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
	_ = w.Write([]string{"sweep", "channel", "trial", "trace", "trace_offset", "sent_type", "snr", "decoded_type", "outcome", "start", "freq", "decision_directed"})
	for _, row := range rows {
		_ = w.Write(row)
	}
	w.Flush()
}

func decodeNamedTrueStart(name string, clip []float64, start int, cfo float64, pay []byte) (ok bool, wrong bool, dd bool, snr float64, snrOK bool, freq float64) {
	switch name {
	case "F8":
		got, err := fskfast.DecodeAt(clip, fskfast.Detection{Type: fskfast.TypeF8, Start: start, FreqHz: cfo})
		if err != nil {
			return false, false, false, 0, false, cfo
		}
		if !bitsEqual(got.Payload, pay) {
			return false, true, got.Iterative, got.SNRDB, got.SNRValid, got.FreqHz
		}
		return true, false, got.Iterative, got.SNRDB, got.SNRValid, got.FreqHz
	case "OQ", "OB":
		typ := TypeOQ
		if name == "OB" {
			typ = TypeOB
		}
		got, err := DecodeAt(clip, Detection{Type: typ, Start: start, FreqHz: cfo})
		if err != nil {
			return false, false, false, 0, false, cfo
		}
		if !bitsEqual(got.Payload, pay) {
			return false, true, got.DecisionDirected, got.SNRDB, got.SNRValid, got.FreqHz
		}
		return true, false, got.DecisionDirected, got.SNRDB, got.SNRValid, got.FreqHz
	}
	return false, false, false, 0, false, cfo
}

func searchNamed(name string, clip []float64, expect int) (ok bool, start int, freq float64, dd bool, snr float64, snrOK bool, payload []byte) {
	switch name {
	case "F8":
		got, err := fskfast.SearchTimed(clip, fskfast.TypeF8, expect)
		if err != nil {
			return false, got.Start, got.FreqHz, got.Iterative, got.SNRDB, got.SNRValid, got.Payload
		}
		return true, got.Start, got.FreqHz, got.Iterative, got.SNRDB, got.SNRValid, got.Payload
	case "OQ", "OB":
		typ := TypeOQ
		if name == "OB" {
			typ = TypeOB
		}
		got, err := SearchTimed(clip, typ, expect)
		if err != nil {
			return false, got.Start, got.FreqHz, got.DecisionDirected, got.SNRDB, got.SNRValid, got.Payload
		}
		return true, got.Start, got.FreqHz, got.DecisionDirected, got.SNRDB, got.SNRValid, got.Payload
	}
	return false, 0, 0, false, 0, false, nil
}

func detectNamed(name string, clip []float64) (dets int, capHit bool, sync bool, start int, bestStart int) {
	switch name {
	case "F8":
		ds := fskfast.DetectType(clip, fskfast.TypeF8)
		dets = len(ds)
		capHit = dets >= 8
		if dets > 0 {
			bestStart = ds[0].Start
			start = ds[0].Start
			for _, d := range ds[1:] {
				if d.Score > 0 && absInt(d.Start-start) < absInt(bestStart-start) {
					bestStart = d.Start
				}
			}
		}
		return dets, capHit, false, start, bestStart
	case "OQ", "OB":
		typ := TypeOQ
		if name == "OB" {
			typ = TypeOB
		}
		ds := DetectType(clip, typ)
		dets = len(ds)
		capHit = dets >= maxCandidates
		if dets > 0 {
			bestStart = ds[0].Start
		}
		return dets, capHit, false, 0, bestStart
	}
	return 0, false, false, 0, 0
}

func TestSweepOFDMSensitivity(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, compareTypes, []string{"awgn", "good", "moderate", "poor"}, 100, -14, 10, false)
	runRateSweep(t, "sensitivity", cfg, false, false)
}

func TestSweepOFDMTimed(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, compareTypes, []string{"awgn", "good", "moderate", "poor"}, 100, -14, 10, false)
	runRateSweep(t, "timed", cfg, true, false)
}

func TestSweepOFDMBlind(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, compareTypes, []string{"awgn", "good", "moderate", "poor"}, 100, -14, 10, false)
	runRateSweep(t, "blind", cfg, false, true)
}

const paprPayloads = 128

func paprPayload(i int) []byte {
	rng := rand.New(rand.NewSource(0x50415052 + int64(i)))
	bits := make([]byte, shortPayloadBits)
	for j := range bits {
		bits[j] = byte(rng.Intn(2))
	}
	return bits
}

func measuredPAPRStats() (median, p95 map[string]float64) {
	median = map[string]float64{}
	p95 = map[string]float64{}
	vals := map[string][]float64{"F8": {}, "OQ": {}, "OB": {}}
	for i := 0; i < paprPayloads; i++ {
		p := paprPayload(i)
		if a, err := fskfast.Modulate(fskfast.TypeF8, p); err == nil {
			vals["F8"] = append(vals["F8"], envelopePAPR(a))
		}
		if a, err := Modulate(TypeOQ, p); err == nil {
			vals["OQ"] = append(vals["OQ"], envelopePAPR(a))
		}
		if a, err := Modulate(TypeOB, p); err == nil {
			vals["OB"] = append(vals["OB"], envelopePAPR(a))
		}
	}
	for _, name := range compareTypes {
		median[name] = percentile(vals[name], 0.50)
		p95[name] = percentile(vals[name], 0.95)
	}
	return median, p95
}

func logPAPRSummary(t *testing.T) {
	t.Helper()
	med, p95 := measuredPAPRStats()
	t.Logf("whole-frame envelope PAPR over %d payloads: F8 median %.2f p95 %.2f; O-Q median %.2f p95 %.2f; O-B median %.2f p95 %.2f",
		paprPayloads, med["F8"], p95["F8"], med["OQ"], p95["OQ"], med["OB"], p95["OB"])
}

func runRateSweep(t *testing.T, kind string, cfg sweepConfig, timed, blind bool) {
	t.Helper()
	t.Logf("%s: equal average power 0.04 is the main comparison. SNR levels within a channel reuse the same trials and unit noise, so levels are correlated. 100 trials give only rough 90%% points. SNR estimation error is successful decodes only; on fading channels it is measured against nominal SNR.", kind)
	logPAPRSummary(t)
	sweepID := 1
	if timed {
		sweepID = 2
	}
	if blind {
		sweepID = 3
	}
	cross := map[string]map[string][]ratePoint{}
	for _, typ := range cfg.types {
		cross[typ] = map[string][]ratePoint{}
	}
	papr, _ := measuredPAPRStats()
	for _, ch := range cfg.channels {
		levels := defaultSNRGrid(-14, 10, 2)
		if cfg.snrSet {
			step := 1.0
			levels = snrLevels(cfg, nil, step)
		}
		if ch == "awgn" {
			for _, snr := range levels {
				runOneRatePoint(t, kind, cfg, ch, pairedTrace{}, snr, timed, blind, cross, sweepID)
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
						runOneRatePoint(t, kind, cfg, ch, pairedTrace{}, snr, timed, blind, cross, sweepID)
					}
				}
			}
		} else {
			// Process one fading trace at a time.
			acc := newRateAcc(cfg)
			runTrace := func(levels []float64) {
				for ti := 0; ti < nFadingTraces; ti++ {
					faded, starts, cfos, pays, trialIDs, sec := buildOnePairedTrace(t, ch, sweepID, ti, cfg.trials)
					tr := pairedTrace{ch: ch, sweep: sweepID, seconds: sec, faded: faded}
					for i, trial := range trialIDs {
						if trial >= cfg.trials {
							continue
						}
						tr.start = append(tr.start, starts[i])
						tr.offset = append(tr.offset, 0)
						tr.cfo = append(tr.cfo, cfos[i])
						tr.pay = append(tr.pay, pays[i])
						tr.traceOf = append(tr.traceOf, ti)
					}
					// Rebuild trial index alignment: trial() uses trial as index.
					tr = alignTraceTrials(tr, trialIDs, starts, cfos, pays, ti, cfg.trials)
					for _, snr := range levels {
						runOneRatePointAcc(t, kind, cfg, ch, tr, snr, timed, blind, acc, trialIDs)
					}
				}
			}
			runTrace(levels)
			if !cfg.snrSet {
				for {
					for _, typ := range cfg.types {
						cross[typ][ch] = uniqueSortedPoints(acc.points(typ, ch, cfg.trials))
					}
					down, up := extensionDirs(cfg.types, cross, ch, levels)
					if !down && !up {
						break
					}
					var run []float64
					levels, run = applyExtension(levels, down, up)
					runTrace(run)
				}
			}
			for _, snr := range uniqueSNRs(acc) {
				flushRatePoint(t, kind, cfg, ch, snr, timed, blind, acc, cross)
			}
		}
		for _, typ := range cfg.types {
			pts := uniqueSortedPoints(cross[typ][ch])
			t.Logf("%s %s %s 50%% %s dB  90%% %s dB", kind, typ, ch, formatCross(pts, 0.50), formatCross(pts, 0.90))
			if typ != "F8" {
				c50, n50 := crossingRate(pts, 0.50)
				c90, n90 := crossingRate(pts, 0.90)
				f50, fn50 := crossingRate(uniqueSortedPoints(cross["F8"][ch]), 0.50)
				f90, fn90 := crossingRate(uniqueSortedPoints(cross["F8"][ch]), 0.90)
				if n50 == "" && fn50 == "" {
					t.Logf("%s %s %s-F8 50%% difference %.2f dB", kind, ch, typ, c50-f50)
					t.Logf("%s %s %s equal-peak 50%% %.2f dB (crossing + PAPR_%s - PAPR_F8)", kind, ch, typ, c50+(papr[typ]-papr["F8"]), typ)
				}
				if n90 == "" && fn90 == "" {
					t.Logf("%s %s %s-F8 90%% difference %.2f dB", kind, ch, typ, c90-f90)
					t.Logf("%s %s %s equal-peak 90%% %.2f dB (crossing + PAPR_%s - PAPR_F8)", kind, ch, typ, c90+(papr[typ]-papr["F8"]), typ)
				}
			}
		}
	}
}

func alignTraceTrials(tr pairedTrace, trialIDs, starts []int, cfos []float64, pays [][]byte, ti, trials int) pairedTrace {
	tr.start = make([]int, trials)
	tr.offset = make([]int, trials)
	tr.cfo = make([]float64, trials)
	tr.pay = make([][]byte, trials)
	tr.traceOf = make([]int, trials)
	for i := range tr.traceOf {
		tr.traceOf[i] = -1
	}
	for i, trial := range trialIDs {
		if trial < 0 || trial >= trials {
			continue
		}
		tr.start[trial] = starts[i]
		tr.cfo[trial] = cfos[i]
		tr.pay[trial] = pays[i]
		tr.traceOf[trial] = ti
	}
	return tr
}

type rateAcc struct {
	ok, wrong, dd, sync, capHit map[string]map[float64]int
	snrErr                      map[string]map[float64][]float64
	perTrace                    map[string]map[float64][]int
	paired                      map[float64]map[string][]bool
	n                           map[float64]int
	rows                        map[float64][][]string
}

func newRateAcc(cfg sweepConfig) *rateAcc {
	_ = cfg
	return &rateAcc{
		ok: map[string]map[float64]int{}, wrong: map[string]map[float64]int{},
		dd: map[string]map[float64]int{}, sync: map[string]map[float64]int{},
		capHit: map[string]map[float64]int{}, snrErr: map[string]map[float64][]float64{},
		perTrace: map[string]map[float64][]int{}, paired: map[float64]map[string][]bool{},
		n: map[float64]int{}, rows: map[float64][][]string{},
	}
}

func (a *rateAcc) ensure(typ string, snr float64) {
	if a.ok[typ] == nil {
		a.ok[typ] = map[float64]int{}
		a.wrong[typ] = map[float64]int{}
		a.dd[typ] = map[float64]int{}
		a.sync[typ] = map[float64]int{}
		a.capHit[typ] = map[float64]int{}
		a.snrErr[typ] = map[float64][]float64{}
		a.perTrace[typ] = map[float64][]int{}
	}
	if a.perTrace[typ][snr] == nil {
		a.perTrace[typ][snr] = make([]int, nFadingTraces)
	}
}

func (a *rateAcc) points(typ, ch string, trials int) []ratePoint {
	_ = ch
	var pts []ratePoint
	for snr, n := range a.ok[typ] {
		den := a.n[snr]
		if den == 0 {
			den = trials
		}
		pts = append(pts, ratePoint{snr, float64(n) / float64(den)})
	}
	return uniqueSortedPoints(pts)
}

func uniqueSNRs(a *rateAcc) []float64 {
	seen := map[float64]bool{}
	var out []float64
	for snr := range a.n {
		if !seen[snr] {
			seen[snr] = true
			out = append(out, snr)
		}
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func runOneRatePoint(t *testing.T, kind string, cfg sweepConfig, ch string, tr pairedTrace, snr float64, timed, blind bool, cross map[string]map[string][]ratePoint, sweepID int) {
	t.Helper()
	_ = sweepID
	acc := newRateAcc(cfg)
	ids := make([]int, cfg.trials)
	for i := range ids {
		ids[i] = i
	}
	runOneRatePointAcc(t, kind, cfg, ch, tr, snr, timed, blind, acc, ids)
	flushRatePoint(t, kind, cfg, ch, snr, timed, blind, acc, cross)
}

func runOneRatePointAcc(t *testing.T, kind string, cfg sweepConfig, ch string, tr pairedTrace, snr float64, timed, blind bool, acc *rateAcc, trialIDs []int) {
	t.Helper()
	type trialOut struct {
		ok, wrong, dd, sync, capHit map[string]bool
		start                       map[string]int
		freq                        map[string]float64
		snrErr                      map[string]float64
		snrOK                       map[string]bool
		have                        map[string]bool
		trace                       int
		traceOff                    int
		trial                       int
		err                         error
	}
	res := make([]trialOut, len(trialIDs))
	runParallel(len(trialIDs), func(i int) {
		trial := trialIDs[i]
		out := trialOut{
			ok: map[string]bool{}, wrong: map[string]bool{}, dd: map[string]bool{},
			sync: map[string]bool{}, capHit: map[string]bool{}, start: map[string]int{},
			freq: map[string]float64{}, snrErr: map[string]float64{}, snrOK: map[string]bool{},
			have: map[string]bool{},
		}
		out.trial = trial
		if ch != "awgn" {
			_, st, _, _, ok := tr.trial(trial)
			if !ok || tr.traceOf[trial] < 0 {
				res[i] = out
				return
			}
			out.trace = tr.traceOf[trial]
			out.traceOff = st
		}
		for _, name := range cfg.types {
			var clip []float64
			var start int
			var cfo float64
			var pay []byte
			var expect int
			var err error
			if timed {
				clip, start, cfo, pay, expect, err = impairTimed(name, ch, tr, snr, trial, cfg)
			} else if blind {
				clip, start, cfo, pay, err = impairBlind(name, ch, tr, snr, trial, cfg)
			} else {
				var faded []float64
				st := 0
				fc := 0.0
				p := []byte(nil)
				if ch != "awgn" {
					_, st, fc, p, _ = tr.trial(trial)
					faded = tr.faded[name]
				}
				clip, start, cfo, pay, err = impairSensitivity(name, ch, faded, st, fc, p, snr, trial)
			}
			if err != nil {
				out.err = err
				res[i] = out
				return
			}
			if timed {
				good, st, freq, dd, est, estOK, gotPay := searchNamed(name, clip, expect)
				out.ok[name] = good && bitsEqual(gotPay, pay)
				if good && !bitsEqual(gotPay, pay) {
					out.wrong[name] = true
				}
				out.start[name] = st
				out.freq[name] = freq
				out.have[name] = true
				out.dd[name] = dd
				if out.ok[name] && estOK {
					out.snrErr[name] = est - snr
					out.snrOK[name] = true
				}
				_ = cfo
				_ = start
			} else if blind {
				switch name {
				case "F8":
					ds := fskfast.DetectType(clip, fskfast.TypeF8)
					out.capHit[name] = len(ds) >= 8
					if len(ds) > 0 {
						out.start[name] = ds[0].Start
						out.freq[name] = ds[0].FreqHz
						out.have[name] = true
					}
					for _, d := range ds {
						if absInt(d.Start-start) <= 192 {
							out.sync[name] = true
						}
						got, err := fskfast.DecodeAt(clip, d)
						if err != nil {
							continue
						}
						if bitsEqual(got.Payload, pay) {
							out.ok[name] = true
							out.dd[name] = got.Iterative
							out.start[name] = got.Start
							out.freq[name] = got.FreqHz
							out.have[name] = true
							if got.SNRValid {
								out.snrErr[name] = got.SNRDB - snr
								out.snrOK[name] = true
							}
						} else {
							out.wrong[name] = true
						}
					}
				case "OQ", "OB":
					typ := TypeOQ
					if name == "OB" {
						typ = TypeOB
					}
					ds := DetectType(clip, typ)
					out.capHit[name] = len(ds) >= maxCandidates
					if len(ds) > 0 {
						out.start[name] = ds[0].Start
						out.freq[name] = ds[0].FreqHz
						out.have[name] = true
					}
					for _, d := range ds {
						if absInt(d.Start-start) <= symbolLen {
							out.sync[name] = true
						}
						got, err := DecodeAt(clip, d)
						if err != nil {
							continue
						}
						if bitsEqual(got.Payload, pay) {
							out.ok[name] = true
							out.dd[name] = got.DecisionDirected
							out.start[name] = got.Start
							out.freq[name] = got.FreqHz
							out.have[name] = true
							if got.SNRValid {
								out.snrErr[name] = got.SNRDB - snr
								out.snrOK[name] = true
							}
						} else {
							out.wrong[name] = true
						}
					}
				}
			} else {
				good, wrong, dd, est, estOK, freq := decodeNamedTrueStart(name, clip, start, cfo, pay)
				out.ok[name] = good
				out.wrong[name] = wrong
				out.dd[name] = dd
				out.start[name] = start
				out.freq[name] = freq
				out.have[name] = true
				if good && estOK {
					out.snrErr[name] = est - snr
					out.snrOK[name] = true
				}
			}
		}
		res[i] = out
	})
	if acc.paired[snr] == nil {
		acc.paired[snr] = map[string][]bool{}
	}
	for i, r := range res {
		if r.err != nil {
			t.Fatal(r.err)
		}
		trial := trialIDs[i]
		if ch != "awgn" && (trial >= len(tr.traceOf) || tr.traceOf[trial] < 0) {
			continue
		}
		acc.n[snr]++
		for _, name := range cfg.types {
			acc.ensure(name, snr)
			if r.ok[name] {
				acc.ok[name][snr]++
				if ch != "awgn" {
					acc.perTrace[name][snr][r.trace]++
				}
			}
			if r.wrong[name] {
				acc.wrong[name][snr]++
			}
			if r.dd[name] {
				acc.dd[name][snr]++
			}
			if r.sync[name] {
				acc.sync[name][snr]++
			}
			if r.capHit[name] {
				acc.capHit[name][snr]++
			}
			if r.snrOK[name] {
				acc.snrErr[name][snr] = append(acc.snrErr[name][snr], r.snrErr[name])
			}
			acc.paired[snr][name] = append(acc.paired[snr][name], r.ok[name])
			outcome := "lost"
			if r.ok[name] {
				outcome = "ok"
			} else if r.wrong[name] {
				outcome = "wrong"
			}
			startStr, freqStr := "", ""
			if r.have[name] {
				startStr = strconv.Itoa(r.start[name])
				freqStr = fmt.Sprintf("%.2f", r.freq[name])
			}
			acc.rows[snr] = append(acc.rows[snr], []string{
				kind, ch, strconv.Itoa(r.trial), strconv.Itoa(r.trace), strconv.Itoa(r.traceOff),
				name, fmt.Sprintf("%.1f", snr), name, outcome, startStr, freqStr, strconv.FormatBool(r.dd[name]),
			})
		}
	}
}

func flushRatePoint(t *testing.T, kind string, cfg sweepConfig, ch string, snr float64, timed, blind bool, acc *rateAcc, cross map[string]map[string][]ratePoint) {
	t.Helper()
	n := acc.n[snr]
	if n == 0 {
		return
	}
	for _, name := range cfg.types {
		acc.ensure(name, snr)
		rate := float64(acc.ok[name][snr]) / float64(n)
		cross[name][ch] = insertRatePoint(cross[name][ch], ratePoint{snr, rate})
		label := ""
		if blind {
			label = " single-type detection"
		}
		t.Logf("%s %s %s snr %.1f success %.3f dd/iter %.3f wrong %d n %d%s",
			kind, name, ch, snr, rate, float64(acc.dd[name][snr])/float64(n), acc.wrong[name][snr], n, label)
		if blind {
			t.Logf("  sync %.3f cap hits %d", float64(acc.sync[name][snr])/float64(n), acc.capHit[name][snr])
		}
		var abs []float64
		for _, e := range acc.snrErr[name][snr] {
			abs = append(abs, math.Abs(e))
		}
		t.Logf("  SNR error successful decodes only: MAE %.2f signed %.2f", meanFloat(abs), meanFloat(acc.snrErr[name][snr]))
		if ch != "awgn" {
			t.Logf("  per-trace success %v", acc.perTrace[name][snr])
		}
		_ = timed
	}
	printPairedCounts(t, kind, ch, snr, cfg.types, acc)
	writeCSV(t, cfg, fmt.Sprintf("%s_%s_%.0f", kind, ch, snr), acc.rows[snr])
}

func printPairedCounts(t *testing.T, kind, ch string, snr float64, types []string, acc *rateAcc) {
	t.Helper()
	has := func(name string) bool {
		for _, t := range types {
			if t == name {
				return true
			}
		}
		return false
	}
	pairs := [][2]string{{"F8", "OQ"}, {"F8", "OB"}, {"OQ", "OB"}}
	for _, p := range pairs {
		if !has(p[0]) || !has(p[1]) {
			continue
		}
		a := acc.paired[snr][p[0]]
		b := acc.paired[snr][p[1]]
		n := len(a)
		if len(b) < n {
			n = len(b)
		}
		both, onlyA, onlyB, neither := 0, 0, 0, 0
		for i := 0; i < n; i++ {
			switch {
			case a[i] && b[i]:
				both++
			case a[i]:
				onlyA++
			case b[i]:
				onlyB++
			default:
				neither++
			}
		}
		t.Logf("%s %s snr %.1f paired %s/%s both %d only %s %d only %s %d neither %d wrong %s %d wrong %s %d",
			kind, ch, snr, p[0], p[1], both, p[0], onlyA, p[1], onlyB, neither, p[0], acc.wrong[p[0]][snr], p[1], acc.wrong[p[1]][snr])
	}
	all := 0
	n := acc.n[snr]
	for i := 0; i < n; i++ {
		ok := true
		for _, name := range types {
			if i >= len(acc.paired[snr][name]) || !acc.paired[snr][name][i] {
				ok = false
			}
		}
		if ok {
			all++
		}
	}
	t.Logf("%s %s snr %.1f all decoded %d / %d", kind, ch, snr, all, n)
}

func TestSweepOFDMNoise(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, compareTypes, []string{"awgn"}, 100, -14, 10, false)
	t.Logf("noise sweep: channel selection does not apply; IONLINK_OFDM_CHANNELS was validated")
	_ = cfg
	const seconds = 60 * 60
	const chunkSec = 20
	nChunk := seconds / chunkSec
	for _, name := range cfg.types {
		out := make([]int, nChunk)
		seed0 := int64(70_000 + int64(len(name))*1_000)
		t.Logf("%s noise sweep seed base %d", name, seed0)
		runParallel(nChunk, func(i int) {
			rng := rand.New(rand.NewSource(seed0 + int64(i)))
			n := chunkSec * sampleRate
			audio := make([]float64, n+maxCompareSamples())
			for k := range audio {
				audio[k] = rng.NormFloat64() * 0.2
			}
			falseCRC := 0
			switch name {
			case "F8":
				for _, r := range fskfast.DecodeTypes(audio, []fskfast.Type{fskfast.TypeF8}, fskfast.Options{}) {
					_ = r
					falseCRC++
				}
			case "OQ":
				falseCRC = len(DecodeTypes(audio, []Type{TypeOQ}, Options{}))
			case "OB":
				falseCRC = len(DecodeTypes(audio, []Type{TypeOB}, Options{}))
			}
			out[i] = falseCRC
		})
		total := 0
		for _, c := range out {
			total += c
		}
		t.Logf("%s: 60 min noise-only CRC-good false decodes %d", name, total)
	}
}

func mixupPadLen(sent string) int {
	switch sent {
	case "F4", "F8", "OQ", "OB":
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

func padClip(clip []float64, need int) []float64 {
	if len(clip) >= need {
		return clip
	}
	out := make([]float64, need)
	copy(out, clip)
	return out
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

func mixupLongPayload(trial, session int) []byte {
	bits := make([]byte, 104)
	rng := rand.New(rand.NewSource(payloadSeed(5, trial) + 3))
	for i := range bits {
		bits[i] = byte(rng.Intn(2))
	}
	putBits(bits, 6, session, 8)
	return bits
}

func mixupGearL(trial, session int) (phy.GearLHeader, []byte) {
	n := 12
	pay := make([]byte, n)
	rng := rand.New(rand.NewSource(int64(0x6EA7) + int64(trial) + 90))
	for i := range pay {
		pay[i] = byte(rng.Intn(256))
	}
	h := phy.GearLHeader{Type: phy.GearLDataType, Session: byte(session), Seq: byte(trial), Length: n}
	return h, pay
}

func impairMixup(sent, chName string, traces []*channel.LongTrace, snr float64, trial int) (clip []float64, start int, pay []byte, session int, err error) {
	session = 1 + trial%255
	margin := clipMargin
	need := mixupPadLen(sent)
	var audio []float64
	switch sent {
	case "F4", "F8", "OQ", "OB":
		pay = distinctPayload(5, trial, session)
		cfo := distinctCFO(5, trial)
		audio, err = modulateNamed(sent, pay, cfo)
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
	if sent != "F4" && sent != "F8" && sent != "OQ" && sent != "OB" {
		cfo := distinctCFO(5, trial)
		if cfo != 0 {
			audio = shiftClipCFO(audio, cfo)
		}
	}
	raw := placeAWGNClip(audio, margin)
	if chName != "awgn" {
		if len(traces) != nFadingTraces {
			return nil, 0, nil, 0, fmt.Errorf("mixup fading traces missing")
		}
		ti, slot := trial%nFadingTraces, trial/nFadingTraces
		lt := traces[ti]
		off := slot * (len(raw) + lt.DelaySamples() + sampleRate)
		raw, err = fadePrefix(lt, raw, off)
		if err != nil {
			return nil, 0, nil, 0, err
		}
	}
	frameAt := mixupFrameStarts(need, len(audio))[trial%3]
	if frameAt < margin || frameAt+len(audio)+margin > need {
		return nil, 0, nil, 0, fmt.Errorf("mixup placement %d lacks 1 s margins", frameAt)
	}
	padded := make([]float64, need)
	copy(padded[frameAt-margin:], raw)
	unit := unitNoise(rand.New(rand.NewSource(noiseSeed(5, chName, trial))), len(padded))
	addUnitNoise(padded, unit, snr)
	return padded, frameAt, pay, session, nil
}

func TestSweepOFDMMixup(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, compareTypes, []string{"awgn", "good", "poor"}, 50, -10, 10, true)
	sentAll := []string{"F8", "F4", "OQ", "OB", "M-A", "ML-B", "slow-short", "slow-long", "gear-L"}
	recvAll := []string{"F8", "OQ", "OB"}
	sent := sentAll
	if s, ok := lookupEnv("IONLINK_OFDM_TYPES"); ok {
		parsed, err := parseMixupSentList(s)
		if err != nil {
			t.Fatal(err)
		}
		sent = parsed
	}
	levels := []float64{-10, -6, -2, 10}
	if cfg.snrSet {
		levels = snrLevels(cfg, nil, 2)
	}
	t.Logf("mix-up: IONLINK_OFDM_TYPES selects the sent types; F8, O-Q and O-B receivers still listen.")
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
				n := 20
				switch snt {
				case "F8", "OQ", "OB":
					n = 50
				case "gear-L":
					n = 10
				}
				if cfg.trials != 50 && snt != "gear-L" {
					n = cfg.trials
				}
				wrong := map[string]int{}
				sessionWrong := 0
				capHit := map[string]int{}
				lost := 0
				type trialOut struct {
					wrong, lost, sessWrong bool
					caps                   map[string]bool
					cells                  map[string]string
					err                    error
				}
				res := make([]trialOut, n)
				runParallel(n, func(trial int) {
					clip, _, pay, session, err := impairMixup(snt, ch, traces[ch], snr, trial)
					out := trialOut{caps: map[string]bool{}, cells: map[string]string{}}
					if err != nil {
						out.err = err
						res[trial] = out
						return
					}
					f8d := fskfast.DetectType(clip, fskfast.TypeF8)
					oqd := DetectType(clip, TypeOQ)
					obd := DetectType(clip, TypeOB)
					out.caps["F8"] = len(f8d) >= 8
					out.caps["OQ"] = len(oqd) >= maxCandidates
					out.caps["OB"] = len(obd) >= maxCandidates
					heard := false
					markWrong := func(recv string) {
						out.wrong = true
						out.cells[recv] = "wrong"
					}
					for _, d := range f8d {
						r, err := fskfast.DecodeAt(clip, d)
						if err != nil {
							continue
						}
						if snt == "F8" && bitsEqual(r.Payload, pay) {
							heard = true
							out.cells["F8"] = "ok"
						} else {
							markWrong("F8")
							if payloadSession(r.Payload) == session {
								out.sessWrong = true
							}
						}
					}
					tryOFDM := func(ds []Detection, name string) {
						for _, d := range ds {
							r, err := DecodeAt(clip, d)
							if err != nil {
								continue
							}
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
					}
					// Shared preamble: try both OFDM types at each match.
					seen := map[int]bool{}
					var starts []Detection
					for _, d := range append(append([]Detection{}, oqd...), obd...) {
						if seen[d.Start] {
							continue
						}
						seen[d.Start] = true
						starts = append(starts, d)
					}
					for _, d := range starts {
						oq := d
						oq.Type = TypeOQ
						ob := d
						ob.Type = TypeOB
						tryOFDM([]Detection{oq}, "OQ")
						tryOFDM([]Detection{ob}, "OB")
					}
					out.lost = !heard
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
					for _, recv := range recvAll {
						if r.cells[recv] == "wrong" {
							wrong[recv]++
						}
						if r.caps[recv] {
							capHit[recv]++
						}
					}
				}
				t.Logf("mixup sent %s ch %s snr %.1f n %d lost %d session-surviving wrong %d", snt, ch, snr, n, lost, sessionWrong)
				for _, recv := range recvAll {
					t.Logf("  recv %s wrong %d cap %d", recv, wrong[recv], capHit[recv])
				}
			}
		}
	}
}

func TestSweepOFDMCPU(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, compareTypes, []string{"awgn", "good", "moderate", "poor"}, 100, -14, 10, false)
	t.Logf("CPU sweep: channel selection does not apply; IONLINK_OFDM_CHANNELS was validated")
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
	for _, name := range []string{"F8", "OQ", "OB"} {
		audio, err := modulateNamed(name, pay, 17.3)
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
		measure(name+" timed hit", func() { _, _, _, _, _, _, _ = searchNamed(name, hit, trueStart+int(0.2*float64(sampleRate))) })
		measure(name+" timed miss", func() { _, _, _, _, _, _, _ = searchNamed(name, miss, trueStart) })
		measure(name+" blind one clip", func() { detectNamed(name, hit) })
		noise20 := make([]float64, 20*sampleRate)
		for i := range noise20 {
			noise20[i] = rng.NormFloat64() * 0.2
		}
		measure(name+" blind 20 s noise", func() { detectNamed(name, noise20) })
		measure(name+" modulation", func() { _, _ = modulateNamed(name, pay, 0) })
	}
}

func TestSweepOFDMThroughput(t *testing.T) {
	sweepEnabled(t)
	bursts := []float64{0.6407, 1.3340, 2.4273, 5.1200}
	replies := []struct {
		name string
		sec  float64
	}{
		{"F8", 0.8000},
		{"O-Q", float64(Samples(TypeOQ)) / float64(sampleRate)},
		{"O-B", float64(Samples(TypeOB)) / float64(sampleRate)},
	}
	t.Logf("throughput: cycle share = burst / (burst + reply + 2 x 0.11 s). Reviewers add success-weighted throughput from the sweep results.")
	t.Logf("reply lengths: F8 0.8000 s, O-Q %.4f s, O-B %.4f s", replies[1].sec, replies[2].sec)
	share := func(burst, reply float64) float64 {
		return burst / (burst + reply + 2*0.11)
	}
	f8 := map[float64]float64{}
	for _, b := range bursts {
		f8[b] = share(b, 0.8000)
	}
	for _, b := range bursts {
		t.Logf("burst %.4f s", b)
		for _, r := range replies {
			s := share(b, r.sec)
			gain := 0.0
			if r.name != "F8" {
				gain = s/f8[b] - 1
			}
			t.Logf("  reply %s %.4f s cycle share %.4f relative gain vs F8 %.4f", r.name, r.sec, s, gain)
		}
	}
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

func containsName(types []string, want string) bool {
	for _, t := range types {
		if t == want {
			return true
		}
	}
	return false
}
