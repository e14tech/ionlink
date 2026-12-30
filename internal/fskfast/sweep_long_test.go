package fskfast

import (
	"fmt"
	"math"
	"math/rand"
	"runtime"
	"strconv"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/fskmedium"
	"github.com/e14tech/ionlink/internal/phy"
)

// Reviewers run FL8 sweeps one at a time, anchored:
//
//	IONLINK_FSK_SWEEP=1 go test ./internal/fskfast/ -run '^TestSweepFastLongTimed$' -v -timeout 120m
//
// Existing TestSweepFast* defaults stay F4 and F8. These sweeps default to
// paired FL8 and F8. IONLINK_FAST_TYPES may select a subset without changing
// seeds or audio of the remaining types.

func defaultLongSweep() sweepConfig {
	return sweepConfig{
		types:    []Type{TypeFL8, TypeF8},
		channels: []string{"awgn", "good", "moderate", "poor"},
		trials:   100,
		snrMin:   -14,
		snrMax:   -2,
	}
}

func longSweepTypes() []Type {
	return []Type{TypeFL8, TypeF8}
}

func payloadForLongPair(sweep, trial, session int) (longPay, shortPay []byte) {
	longPay = distinctLongPayload(sweep, trial, session)
	shortPay = append([]byte(nil), longPay[:shortPayloadBits]...)
	return longPay, shortPay
}

func payloadForType(typ Type, longPay, shortPay []byte) []byte {
	if typ == TypeFL8 {
		return longPay
	}
	return shortPay
}

func longClipLen() int {
	return clipMargin + Samples(TypeFL8) + clipMargin
}

func addUnitNoiseChecked(samples, unit []float64, snrDB float64) error {
	if len(unit) < len(samples) {
		return fmt.Errorf("unit noise length %d shorter than clip %d", len(unit), len(samples))
	}
	addUnitNoise(samples, unit, snrDB)
	return nil
}

type pairedLongTrace struct {
	ch      string
	sweep   int
	nTraces int
	seconds int
	faded   map[Type][][]float64
	start   []int
	offset  []int
	cfo     []float64
	payLong [][]byte
	payF8   [][]byte
	traceOf []int
}

func (tr pairedLongTrace) trial(trial int) (traceIdx, start int, cfo float64, longPay, shortPay []byte, ok bool) {
	if trial < 0 || trial >= len(tr.start) {
		return 0, 0, 0, nil, nil, false
	}
	return tr.traceOf[trial], tr.start[trial], tr.cfo[trial], tr.payLong[trial], tr.payF8[trial], true
}

func buildPairedLongTraces(t *testing.T, ch string, sweep, nTraces int, cfg sweepConfig) pairedLongTrace {
	t.Helper()
	if nTraces < 1 {
		nTraces = nFadingTraces
	}
	trials := cfg.trials
	if trials < nTraces {
		trials = nTraces
	}
	sec := traceSecondsFor(trials, Samples(TypeFL8))
	tr := pairedLongTrace{
		ch: ch, sweep: sweep, nTraces: nTraces, seconds: sec,
		faded: map[Type][][]float64{TypeF8: nil, TypeFL8: nil},
	}
	per := framesPerTrace(trials)
	spacing := Samples(TypeFL8) + 3*sampleRate
	for ti := 0; ti < nTraces; ti++ {
		seed := fadingSeed(ch, sweep, ti)
		t.Logf("paired long fading %s sweep %d trace %d seed %d seconds %d spacing %d", ch, sweep, ti, seed, sec, spacing)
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
		raw := map[Type][]float64{
			TypeF8:  make([]float64, n),
			TypeFL8: make([]float64, n),
		}
		pos := clipMargin
		for k := 0; k < per; k++ {
			trial := ti*per + k
			longPay, shortPay := payloadForLongPair(sweep, trial, -1)
			cfo := distinctCFO(sweep, trial)
			if pos+Samples(TypeFL8)+clipMargin > n {
				t.Fatalf("%s trace %d cannot hold trial %d", ch, ti, trial)
			}
			for _, typ := range longSweepTypes() {
				pay := payloadForType(typ, longPay, shortPay)
				audio, err := ModulateCFO(typ, pay, cfo)
				if err != nil {
					t.Fatalf("%s modulation error: %v", typ, err)
				}
				copy(raw[typ][pos:], audio)
			}
			tr.start = append(tr.start, pos)
			tr.offset = append(tr.offset, 0)
			tr.cfo = append(tr.cfo, cfo)
			tr.payLong = append(tr.payLong, longPay)
			tr.payF8 = append(tr.payF8, shortPay)
			tr.traceOf = append(tr.traceOf, ti)
			pos += spacing
		}
		for _, typ := range longSweepTypes() {
			out, err := lt.FadeAt(raw[typ], 0)
			if err != nil {
				t.Fatalf("FadeAt %s %s trace %d: %v", typ, ch, ti, err)
			}
			if len(out) < n {
				t.Fatalf("FadeAt returned %d samples, want at least %d", len(out), n)
			}
			tr.faded[typ] = append(tr.faded[typ], append([]float64(nil), out[:n]...))
		}
		verifyPairedLongTrace(t, tr, ti)
	}
	return tr
}

func verifyPairedLongTrace(t *testing.T, tr pairedLongTrace, ti int) {
	t.Helper()
	if ti >= len(tr.faded[TypeF8]) || ti >= len(tr.faded[TypeFL8]) {
		t.Fatalf("missing faded long trace %d", ti)
	}
	if !tracesDiffer(tr.faded[TypeF8][ti], tr.faded[TypeFL8][ti]) {
		t.Fatalf("F8 and FL8 faded traces %d are identical; waveforms should differ", ti)
	}
	if ti > 0 && !tracesDiffer(tr.faded[TypeFL8][ti], tr.faded[TypeFL8][ti-1]) {
		t.Fatalf("FL8 fading traces %d and %d are identical", ti-1, ti)
	}
	for trial, idx := range tr.traceOf {
		if idx != ti {
			continue
		}
		st := tr.start[trial]
		if st < clipMargin || st+Samples(TypeFL8)+clipMargin > len(tr.faded[TypeFL8][ti]) {
			t.Fatalf("long trace %d trial %d start %d lacks margins", ti, trial, st)
		}
	}
}

func fadePairedLongClip(tr pairedLongTrace, typ Type, trial int) (fadedClip, error) {
	ti, st, _, _, _, ok := tr.trial(trial)
	if !ok {
		return fadedClip{}, fmt.Errorf("missing fading frame trial %d", trial)
	}
	bufs := tr.faded[typ]
	if ti < 0 || ti >= len(bufs) {
		return fadedClip{}, fmt.Errorf("missing faded %s trace %d", typ, ti)
	}
	buf := bufs[ti]
	n := Samples(typ)
	from := st - clipMargin
	to := st + n + clipMargin
	if from < 0 || to > len(buf) {
		return fadedClip{}, fmt.Errorf("trace lacks margin around start %d", st)
	}
	return fadedClip{samples: append([]float64(nil), buf[from:to]...), start: clipMargin, offset: tr.offset[trial]}, nil
}

func pairedTrialAWGNLong(sweep, trial int, cfg sweepConfig) map[Type]pairAWGN {
	_ = cfg
	longPay, shortPay := payloadForLongPair(sweep, trial, -1)
	cfo := distinctCFO(sweep, trial)
	rng := rand.New(rand.NewSource(payloadSeed(sweep, trial) + 7))
	maxOff := int(0.45 * float64(sampleRate))
	timing := rng.Intn(2*maxOff+1) - maxOff
	noise := unitNoise(rand.New(rand.NewSource(noiseSeed(sweep, "awgn", trial))), longClipLen())
	out := map[Type]pairAWGN{}
	for _, typ := range longSweepTypes() {
		pay := payloadForType(typ, longPay, shortPay)
		audio, err := ModulateCFO(typ, pay, cfo)
		if err != nil {
			panic(err)
		}
		out[typ] = pairAWGN{pay: pay, cfo: cfo, timing: timing, unitNoise: noise, audio: audio}
	}
	return out
}

func impairSensitivityLong(typ Type, chName string, tr pairedLongTrace, snr float64, trial int, cfg sweepConfig, sweepID int) (clip []float64, start int, cfo float64, pay []byte, err error) {
	s := specOf(typ)
	if s == nil {
		return nil, 0, 0, nil, errInvalidType(typ)
	}
	if chName != "awgn" {
		ti, st, fc, longPay, shortPay, ok := tr.trial(trial)
		if !ok {
			return nil, 0, 0, nil, fmt.Errorf("%s %s trial %d: missing fading frame", typ, chName, trial)
		}
		buf := tr.faded[typ][ti]
		if st < 0 || st+s.samples() > len(buf) {
			return nil, 0, 0, nil, fmt.Errorf("%s %s trial %d: frame exceeds trace", typ, chName, trial)
		}
		clip = append([]float64(nil), buf[st:st+s.samples()]...)
		unit := unitNoise(rand.New(rand.NewSource(noiseSeed(sweepID, chName, trial))), Samples(TypeFL8))
		if err := addUnitNoiseChecked(clip, unit, snr); err != nil {
			return nil, 0, 0, nil, err
		}
		return clip, 0, fc, payloadForType(typ, longPay, shortPay), nil
	}
	pair := pairedTrialAWGNLong(sweepID, trial, cfg)
	p := pair[typ]
	clip = append([]float64(nil), p.audio...)
	if err := addUnitNoiseChecked(clip, p.unitNoise, snr); err != nil {
		return nil, 0, 0, nil, err
	}
	return clip, 0, p.cfo, p.pay, nil
}

func impairBlindLong(typ Type, chName string, tr pairedLongTrace, snr float64, trial int, cfg sweepConfig) (clip []float64, start int, cfo float64, pay []byte, err error) {
	if chName != "awgn" {
		fc, err2 := fadePairedLongClip(tr, typ, trial)
		if err2 != nil {
			return nil, 0, 0, nil, err2
		}
		_, _, cfo, longPay, shortPay, ok := tr.trial(trial)
		if !ok {
			return nil, 0, 0, nil, fmt.Errorf("missing trial %d", trial)
		}
		clip = fc.samples
		unit := unitNoise(rand.New(rand.NewSource(noiseSeed(13, chName, trial))), longClipLen())
		if err := addUnitNoiseChecked(clip, unit, snr); err != nil {
			return nil, 0, 0, nil, err
		}
		return clip, fc.start, cfo, payloadForType(typ, longPay, shortPay), nil
	}
	pair := pairedTrialAWGNLong(13, trial, cfg)
	p := pair[typ]
	clip = placeAWGNClip(p.audio, clipMargin)
	if err := addUnitNoiseChecked(clip, p.unitNoise, snr); err != nil {
		return nil, 0, 0, nil, err
	}
	return clip, clipMargin, p.cfo, p.pay, nil
}

func impairTimedClipLong(typ Type, chName string, tr pairedLongTrace, snr float64, trial int, cfg sweepConfig) (clip []float64, start int, cfo float64, pay []byte, err error) {
	if chName != "awgn" {
		fc, err2 := fadePairedLongClip(tr, typ, trial)
		if err2 != nil {
			return nil, 0, 0, nil, err2
		}
		_, _, cfo, longPay, shortPay, ok := tr.trial(trial)
		if !ok {
			return nil, 0, 0, nil, fmt.Errorf("missing trial %d", trial)
		}
		clip = fc.samples
		unit := unitNoise(rand.New(rand.NewSource(noiseSeed(12, chName, trial))), longClipLen())
		if err := addUnitNoiseChecked(clip, unit, snr); err != nil {
			return nil, 0, 0, nil, err
		}
		return clip, fc.start, cfo, payloadForType(typ, longPay, shortPay), nil
	}
	pair := pairedTrialAWGNLong(12, trial, cfg)
	p := pair[typ]
	clip = placeAWGNClip(p.audio, clipMargin)
	if err := addUnitNoiseChecked(clip, p.unitNoise, snr); err != nil {
		return nil, 0, 0, nil, err
	}
	return clip, clipMargin, p.cfo, p.pay, nil
}

func impairTimedLong(typ Type, chName string, tr pairedLongTrace, snr float64, trial int, cfg sweepConfig) (clip []float64, start int, cfo float64, pay []byte, expect int, err error) {
	clip, start, cfo, pay, err = impairTimedClipLong(typ, chName, tr, snr, trial, cfg)
	if err != nil {
		return nil, 0, 0, nil, 0, err
	}
	rng := rand.New(rand.NewSource(payloadSeed(12, trial) + 7))
	maxOff := int(0.45 * float64(sampleRate))
	off := rng.Intn(2*maxOff+1) - maxOff
	return clip, start, cfo, pay, start + off, nil
}

func detectLongTypes(clip []float64) map[Type][]Detection {
	out := make(map[Type][]Detection, 3)
	for _, typ := range []Type{TypeF4, TypeF8, TypeFL8} {
		out[typ] = DetectType(clip, typ)
	}
	return out
}

func TestSweepFastLongThreshold(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, LongTypes, []string{"awgn", "good", "moderate", "poor"}, 100, -14, -2, false)
	t.Logf("FL8 threshold sweep: channel selection does not apply; IONLINK_FAST_CHANNELS was validated")
	_ = cfg
	const seconds = 60 * 60
	const chunkSec = 20
	nChunk := seconds / chunkSec
	typ := TypeFL8
	s := specOf(typ)
	var thresholds []float64
	for th := 0.28; th <= 0.40+1e-9; th += 0.02 {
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

func TestSweepFastLongSensitivity(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, longSweepTypes(), []string{"awgn", "good", "moderate", "poor"}, 100, -14, -2, false)
	runRateSweepLong(t, "sensitivity", cfg, false, false)
}

func TestSweepFastLongTimed(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, longSweepTypes(), []string{"awgn", "good", "moderate", "poor"}, 100, -14, -2, false)
	runRateSweepLong(t, "timed", cfg, true, false)
}

func TestSweepFastLongBlind(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, longSweepTypes(), []string{"awgn", "good", "moderate", "poor"}, 100, -12, -4, false)
	runRateSweepLong(t, "blind", cfg, false, true)
}

func runRateSweepLong(t *testing.T, kind string, cfg sweepConfig, timed, blind bool) {
	t.Helper()
	t.Logf("%s: SNR levels within a channel reuse the same trials and unit noise, so levels are correlated. 100 trials give only rough 90%% points; reviewers can raise the trial count near crossings. SNR estimation error is successful decodes only; on fading channels it is measured against nominal SNR.", kind)
	sweepID := 11
	if timed {
		sweepID = 12
	}
	if blind {
		sweepID = 13
	}
	cross := map[Type]map[string][]ratePoint{}
	for _, typ := range cfg.types {
		cross[typ] = map[string][]ratePoint{}
	}
	for _, ch := range cfg.channels {
		var tr pairedLongTrace
		if ch != "awgn" {
			tr = buildPairedLongTraces(t, ch, sweepID, nFadingTraces, cfg)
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
				return defaultSNRGrid(ch, -12, -4, -12, 4, 2)
			}
			return defaultSNRGrid(ch, -14, -2, -14, 6, 2)
		}
		levels := levelsFor()
		for _, snr := range levels {
			runOneRatePointLong(t, kind, cfg, ch, tr, snr, timed, blind, sweepID, cross)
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
					runOneRatePointLong(t, kind, cfg, ch, tr, snr, timed, blind, sweepID, cross)
				}
			}
		}
		for _, typ := range cfg.types {
			pts := cross[typ][ch]
			t.Logf("%s %s %s 50%% %s dB  90%% %s dB", kind, typ, ch, formatCross(pts, 0.50), formatCross(pts, 0.90))
		}
	}
	if containsType(cfg.types, TypeFL8) && containsType(cfg.types, TypeF8) {
		var d50, d90 []float64
		for _, ch := range cfg.channels {
			cL_50, nL_50 := crossingRate(cross[TypeFL8][ch], 0.50)
			c8_50, n8_50 := crossingRate(cross[TypeF8][ch], 0.50)
			cL_90, nL_90 := crossingRate(cross[TypeFL8][ch], 0.90)
			c8_90, n8_90 := crossingRate(cross[TypeF8][ch], 0.90)
			if nL_50 == "" && n8_50 == "" {
				t.Logf("%s %s FL8-F8 50%% difference %.2f dB", kind, ch, cL_50-c8_50)
				d50 = append(d50, cL_50-c8_50)
			}
			if nL_90 == "" && n8_90 == "" {
				t.Logf("%s %s FL8-F8 90%% difference %.2f dB", kind, ch, cL_90-c8_90)
				d90 = append(d90, cL_90-c8_90)
			}
		}
		if len(d50) > 0 {
			t.Logf("%s mean FL8-F8 50%% difference %.2f dB over %d channels", kind, meanFloat(d50), len(d50))
		}
		if len(d90) > 0 {
			t.Logf("%s mean FL8-F8 90%% difference %.2f dB over %d channels", kind, meanFloat(d90), len(d90))
		}
	}
}

func runOneRatePointLong(t *testing.T, kind string, cfg sweepConfig, ch string, tr pairedLongTrace, snr float64, timed, blind bool, sweepID int, cross map[Type]map[string][]ratePoint) {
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
	runTrials := func(trial int) {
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
				clip, start, cfo, pay, expect, err = impairTimedLong(typ, ch, tr, snr, trial, cfg)
			} else if blind {
				clip, start, cfo, pay, err = impairBlindLong(typ, ch, tr, snr, trial, cfg)
			} else {
				clip, start, cfo, pay, err = impairSensitivityLong(typ, ch, tr, snr, trial, cfg, sweepID)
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
	}
	if ch != "awgn" {
		for ti := 0; ti < tr.nTraces; ti++ {
			var ids []int
			for trial := 0; trial < n; trial++ {
				if trial < len(tr.traceOf) && tr.traceOf[trial] == ti {
					ids = append(ids, trial)
				}
			}
			runParallel(len(ids), func(i int) { runTrials(ids[i]) })
		}
		for trial := 0; trial < n; trial++ {
			if trial >= len(tr.traceOf) {
				res[trial] = trialOut{err: fmt.Errorf("missing fading assignment for trial %d", trial)}
			}
		}
	} else {
		runParallel(n, runTrials)
	}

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
	both, onlyL, only8, neither := 0, 0, 0, 0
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
		if containsType(cfg.types, TypeFL8) && containsType(cfg.types, TypeF8) {
			switch {
			case r.ok[TypeFL8] && r.ok[TypeF8]:
				both++
			case r.ok[TypeFL8]:
				onlyL++
			case r.ok[TypeF8]:
				only8++
			default:
				neither++
			}
		}
	}
	writeCSV(t, cfg, fmt.Sprintf("long_%s_%s_%.0f", kind, ch, snr), csvRows)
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
	if containsType(cfg.types, TypeFL8) && containsType(cfg.types, TypeF8) {
		t.Logf("%s %s snr %.1f paired both %d only FL8 %d only F8 %d neither %d wrong FL8 %d wrong F8 %d",
			kind, ch, snr, both, onlyL, only8, neither, wrongN[TypeFL8], wrongN[TypeF8])
	}
}

func TestSweepFastLongMixup(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, longSweepTypes(), []string{"awgn", "good", "poor"}, 50, -10, 10, true)
	sentAll := []string{"FL8", "F8", "F4", "M-A", "ML-B", "slow-short", "slow-long", "gear-L"}
	recvAll := []string{"FL8", "F8", "F4", "M-A", "ML-B", "slow-short", "slow-long", "gear-L"}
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
	t.Logf("FL8 mix-up: IONLINK_FAST_TYPES selects the sent types; every receiver still listens. 10 gear L trials per point is only a screen. Wrong timed decodes at +10 dB are reported separately.")
	traces := map[string][]*channel.LongTrace{}
	for _, ch := range cfg.channels {
		if ch == "awgn" {
			continue
		}
		traces[ch] = buildLongTraces(t, ch, 15)
	}
	for _, ch := range cfg.channels {
		for _, snr := range levels {
			for _, snt := range sent {
				n := 50
				if snt == "gear-L" {
					n = 10
				} else if snt != "F4" && snt != "F8" && snt != "FL8" {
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
					fastDet := detectLongTypes(clip)
					fastGot := decodeTypesFromDetected(clip, []Type{TypeF4, TypeF8, TypeFL8}, fastDet, Options{})
					medMA := fskmedium.DetectType(clip, fskmedium.TypeMA)
					medMLB := fskmedium.DetectType(clip, fskmedium.TypeMLB)
					medGot := fskmedium.DecodeTypes(clip, []fskmedium.Type{fskmedium.TypeMA, fskmedium.TypeMLB}, fskmedium.Options{})
					slowGot := phy.DecodeFSKCtrl(clip)
					var gearGot []phy.GearLResult
					skipGear := snt == "F4" || snt == "F8" || snt == "FL8"
					if !skipGear {
						gearGot = phy.DecodeGearL(clip)
					}
					out.caps["F4"] = len(fastDet[TypeF4]) >= maxCandidates
					out.caps["F8"] = len(fastDet[TypeF8]) >= maxCandidates
					out.caps["FL8"] = len(fastDet[TypeFL8]) >= maxCandidates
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
							if payloadSessionFor(r.Type, r.Payload) == session {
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
						for _, typ := range []Type{TypeF4, TypeF8, TypeFL8} {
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
					if (snt == "F4" || snt == "F8" || snt == "FL8") && recv == "gear-L" {
						cell = "not run"
					}
					t.Logf("  recv %s wrong %s cap %d", recv, cell, capHit[recv])
				}
			}
		}
	}
}

func TestSweepFastLongCPU(t *testing.T) {
	sweepEnabled(t)
	cfg := mustSweepConfig(t, longSweepTypes(), []string{"awgn", "good", "moderate", "poor"}, 100, -14, -2, false)
	t.Logf("FL8 CPU sweep: channel selection does not apply; IONLINK_FAST_CHANNELS was validated")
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

	for _, typ := range longSweepTypes() {
		pay := payloadFor(typ)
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
		measure(typ.String()+" blind one clip", func() { _ = DetectType(hit, typ) })
		noise20 := make([]float64, 20*sampleRate)
		for i := range noise20 {
			noise20[i] = rng.NormFloat64() * 0.2
		}
		measure(typ.String()+" blind 20 s noise", func() { _ = DetectType(noise20, typ) })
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
}
