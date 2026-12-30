package fskmedium

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"strconv"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/phy"
)

// Sweep command:
//
//	IONLINK_FSK_SWEEP=1 go test ./internal/fskmedium/ -run TestSweepMedium -v -timeout 60m
//
// Blind trials and SNR range can be overridden:
//
//	IONLINK_MEDIUM_BLIND_TRIALS=200
//	IONLINK_MEDIUM_SNR_MIN=-16
//	IONLINK_MEDIUM_SNR_MAX=-8

func TestSweepMediumThreshold(t *testing.T) {
	sweepEnabled(t)
	const seconds = 60 * 60
	const chunkSec = 20
	nChunk := seconds / chunkSec
	for _, typ := range AllTypes {
		s := specOf(typ)
		base := s.idleThreshold
		thresholds := []float64{base - 0.030, base - 0.020, base - 0.010, base, base + 0.010, base + 0.020, base + 0.030}
		type chunkOut struct {
			maxScore float64
			counts   []int
		}
		out := make([]chunkOut, nChunk)
		overlap := s.samples() / 2
		seed0 := thresholdSeed(typ)
		t.Logf("%s threshold sweep seed base %d provisional %.3f", typ, seed0, base)
		runParallel(nChunk, func(i int) {
			rng := rand.New(rand.NewSource(seed0 + int64(i)))
			unique := chunkSec * sampleRate
			lead := 0
			if i > 0 {
				lead = overlap
			}
			n := lead + unique + s.samples() + overlap
			audio := make([]float64, n)
			for k := range audio {
				audio[k] = rng.NormFloat64() * 0.2
			}
			maxStart := lead + unique
			if maxStart > len(audio)-s.samples() {
				maxStart = len(audio) - s.samples()
			}
			sp := buildSpectro(audio, s)
			var peaks []peak
			maxScore := 0.0
			searchLo := 0
			if lead > 0 {
				searchLo = lead - overlap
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
			for _, p := range kept {
				if p.start < uniqueLo || p.start >= uniqueHi {
					continue
				}
				for ti, th := range thresholds {
					if p.score >= th {
						counts[ti]++
					}
				}
			}
			out[i] = chunkOut{maxScore: maxScore, counts: counts}
		})
		totals := make([]int, len(thresholds))
		maxes := make([]float64, nChunk)
		for i, c := range out {
			maxes[i] = c.maxScore
			for ti := range thresholds {
				totals[ti] += c.counts[ti]
			}
		}
		t.Logf("%s: 60 min noise-only, coarse local maxima per hour after half-frame suppression", typ)
		for ti, th := range thresholds {
			t.Logf("  thresh %.3f  candidates/hour %d", th, totals[ti])
		}
		t.Logf("%s chunk max-score distribution: min %.4f p50 %.4f p90 %.4f p99 %.4f max %.4f",
			typ, minFloat(maxes), percentile(maxes, 0.50), percentile(maxes, 0.90), percentile(maxes, 0.99), maxFloat(maxes))
	}
}

func TestSweepMediumSensitivity(t *testing.T) {
	sweepEnabled(t)
	need := 120
	for _, typ := range AllTypes {
		traces := map[string]fadingTrace{}
		for _, ch := range []string{"good", "moderate", "poor"} {
			seed := fadingSeed(typ, ch, 1)
			t.Logf("%s sensitivity %s fading seed %d", typ, ch, seed)
			traces[ch] = buildFadingFramesN(t, typ, ch, seed, need)
			if traces[ch].count() < need {
				t.Fatalf("%s %s fading traces have %d frames, want %d", typ, ch, traces[ch].count(), need)
			}
		}
		t.Logf("%s sensitivity (true start). Fading SNR estimate error is against nominal SNR. 100 trials give only rough 90%% points.", typ)
		t.Logf("%8s %6s %8s %8s %8s %10s", "ch", "snr", "plain", "fall", "n", "snrMAE")
		rates := map[string][]sweepRate{}
		snrs := map[string][]float64{}
		for _, chName := range []string{"awgn", "good", "moderate", "poor"} {
			for snr := -18.0; snr <= -4.0; snr++ {
				plainOK, fallOK := 0, 0
				n := 100
				type trialOut struct {
					plain, fall bool
					snrErr      float64
					snrOK       bool
					err         error
				}
				res := make([]trialOut, n)
				runParallel(n, func(trial int) {
					clip, start, cfo, pay, err := impairSensitivity(typ, chName, traces[chName], snr, trial)
					if err != nil {
						res[trial] = trialOut{err: err}
						return
					}
					d := Detection{Type: typ, Start: start, FreqHz: cfo}
					plain, perr := DecodeAtWithOptions(clip, d, Options{DisableIterative: true})
					fall, ferr := DecodeAt(clip, d)
					out := trialOut{
						plain: perr == nil && bitsEqual(plain.Payload, pay),
						fall:  ferr == nil && bitsEqual(fall.Payload, pay),
					}
					if ferr == nil && fall.SNRValid {
						out.snrErr = math.Abs(fall.SNRDB - snr)
						out.snrOK = true
					}
					res[trial] = out
				})
				var errs []float64
				for _, r := range res {
					if r.err != nil {
						t.Fatal(r.err)
					}
					if r.plain {
						plainOK++
					}
					if r.fall {
						fallOK++
					}
					if r.snrOK {
						errs = append(errs, r.snrErr)
					}
				}
				t.Logf("%8s %6.0f %8.3f %8.3f %8d %10.2f", chName, snr, float64(plainOK)/float64(n), float64(fallOK)/float64(n), n, medianFloat(errs))
				rates[chName] = append(rates[chName], sweepRate{float64(plainOK) / float64(n), float64(fallOK) / float64(n)})
				snrs[chName] = append(snrs[chName], snr)
			}
		}
		for _, ch := range []string{"awgn", "good", "moderate", "poor"} {
			t.Logf("%s %s 50%%/90%% plain %s/%s dB  plain+fallback %s/%s dB",
				typ, ch,
				formatCrossing(snrs[ch], rates[ch], true, 0.50),
				formatCrossing(snrs[ch], rates[ch], true, 0.90),
				formatCrossing(snrs[ch], rates[ch], false, 0.50),
				formatCrossing(snrs[ch], rates[ch], false, 0.90))
		}
	}
}

func TestSweepMediumBlind(t *testing.T) {
	sweepEnabled(t)
	n := envInt("IONLINK_MEDIUM_BLIND_TRIALS", 100)
	snrMin := envFloat("IONLINK_MEDIUM_SNR_MIN", -18)
	snrMax := envFloat("IONLINK_MEDIUM_SNR_MAX", -4)
	need := n + 20
	for _, typ := range AllTypes {
		s := specOf(typ)
		traces := map[string]fadingTrace{}
		for _, ch := range []string{"good", "moderate", "poor"} {
			seed := fadingSeed(typ, ch, 2)
			t.Logf("%s blind %s fading seed %d trials %d snr %.0f..%.0f", typ, ch, seed, n, snrMin, snrMax)
			traces[ch] = buildFadingFramesN(t, typ, ch, seed, need)
			if traces[ch].count() < need {
				t.Fatalf("%s %s fading traces have %d frames, want %d", typ, ch, traces[ch].count(), need)
			}
		}
		t.Logf("%s blind batch detection", typ)
		t.Logf("%8s %6s %8s %8s %8s", "ch", "snr", "sync", "decode", "n")
		for _, chName := range []string{"awgn", "good", "moderate", "poor"} {
			for snr := snrMin; snr <= snrMax+1e-9; snr++ {
				type trialOut struct {
					sync, dec bool
					err       error
				}
				res := make([]trialOut, n)
				runParallel(n, func(trial int) {
					clip, start, _, pay, err := impairBlind(typ, chName, traces[chName], snr, trial)
					if err != nil {
						res[trial] = trialOut{err: err}
						return
					}
					dets := DetectType(clip, typ)
					synced := false
					for _, d := range dets {
						if absInt(d.Start-start) <= s.symSamp {
							synced = true
							break
						}
					}
					decoded := false
					for _, r := range DecodeWithOptions(clip, Options{}) {
						if r.Type == typ && bitsEqual(r.Payload, pay) {
							decoded = true
							break
						}
					}
					res[trial] = trialOut{sync: synced, dec: decoded}
				})
				syncOK, decOK := 0, 0
				for _, r := range res {
					if r.err != nil {
						t.Fatal(r.err)
					}
					if r.sync {
						syncOK++
					}
					if r.dec {
						decOK++
					}
				}
				t.Logf("%8s %6.0f %8.3f %8.3f %8d", chName, snr, float64(syncOK)/float64(n), float64(decOK)/float64(n), n)
			}
		}
	}
}

func TestSweepMediumTimed(t *testing.T) {
	sweepEnabled(t)
	need := 80
	for _, typ := range AllTypes {
		traces := map[string]fadingTrace{}
		for _, ch := range []string{"good", "moderate", "poor"} {
			seed := fadingSeed(typ, ch, 3)
			t.Logf("%s timed %s fading seed %d", typ, ch, seed)
			traces[ch] = buildFadingFramesN(t, typ, ch, seed, need)
			if traces[ch].count() < need {
				t.Fatalf("%s %s fading traces have %d frames, want %d", typ, ch, traces[ch].count(), need)
			}
		}
		t.Logf("%s timed search", typ)
		t.Logf("%8s %6s %8s %10s %10s", "ch", "snr", "ok", "med|dt|", "med|df|")
		for _, chName := range []string{"awgn", "good", "moderate", "poor"} {
			levels := []float64{-16, -12, -8, -4}
			if chName == "awgn" {
				levels = append([]float64{-18}, levels...)
			}
			for _, snr := range levels {
				n := 50
				type trialOut struct {
					ok     bool
					dt, df float64
					err    error
				}
				res := make([]trialOut, n)
				runParallel(n, func(trial int) {
					clip, start, cfo, pay, expect, err := impairTimed(typ, chName, traces[chName], snr, trial)
					if err != nil {
						res[trial] = trialOut{err: err}
						return
					}
					got, ferr := SearchTimed(clip, typ, expect)
					out := trialOut{ok: ferr == nil && bitsEqual(got.Payload, pay)}
					if out.ok {
						out.dt = math.Abs(float64(got.Start - start))
						out.df = math.Abs(got.FreqHz - cfo)
					}
					res[trial] = out
				})
				ok := 0
				var dts, dfs []float64
				for _, r := range res {
					if r.err != nil {
						t.Fatal(r.err)
					}
					if r.ok {
						ok++
						dts = append(dts, r.dt)
						dfs = append(dfs, r.df)
					}
				}
				t.Logf("%8s %6.0f %8.3f %10.1f %10.2f", chName, snr, float64(ok)/float64(n), medianFloat(dts), medianFloat(dfs))
			}
		}
	}
}

func TestSweepMediumMixup(t *testing.T) {
	sweepEnabled(t)
	n := 100
	need := n + 20
	mediumTraces := map[string]map[Type]fadingTrace{}
	slowShortTraces := map[string]phyTrace{}
	slowLongTraces := map[string]phyTrace{}
	gearLTraces := map[string]phyTrace{}
	for _, ch := range []string{"good"} {
		mediumTraces[ch] = map[Type]fadingTrace{}
		for _, typ := range AllTypes {
			seed := fadingSeed(typ, ch, 4)
			t.Logf("mixup %s %s fading seed %d", typ, ch, seed)
			mediumTraces[ch][typ] = buildFadingFramesN(t, typ, ch, seed, need)
			if mediumTraces[ch][typ].count() < need {
				t.Fatalf("mixup %s %s traces have %d frames, want %d", typ, ch, mediumTraces[ch][typ].count(), need)
			}
		}
		ss := fadingSeed(TypeMB, ch, 5)
		sl := fadingSeed(TypeMA, ch, 5)
		gl := fadingSeed(TypeMLB, ch, 5)
		t.Logf("mixup slow-short %s fading seed %d", ch, ss)
		t.Logf("mixup slow-long %s fading seed %d", ch, sl)
		t.Logf("mixup gear-L %s fading seed %d", ch, gl)
		slowShortTraces[ch] = buildPhyFadingN(t, ch, ss, need, phyKindShort)
		slowLongTraces[ch] = buildPhyFadingN(t, ch, sl, need, phyKindLong)
		gearLTraces[ch] = buildPhyFadingN(t, ch, gl, need, phyKindGearL)
	}

	type sendKind int
	const (
		sendMB sendKind = iota
		sendMA
		sendMLB
		sendSlowShort
		sendSlowLong
		sendGearL
	)
	kinds := []sendKind{sendMB, sendMA, sendMLB, sendSlowShort, sendSlowLong, sendGearL}
	kindName := []string{"M-B", "M-A", "ML-B", "slow-short", "slow-long", "gear-L"}

	t.Logf("mix-up: wrong-type CRC passes, lost frames, and 8-candidate cap hits")
	t.Logf("%10s %8s %6s %8s %8s %8s %8s %8s %8s", "send", "ch", "snr", "wrong", "lost", "capMB", "capMA", "capMLB", "n")
	for _, chName := range []string{"awgn", "good"} {
		for snr := -16.0; snr <= -8.0; snr++ {
			for _, kind := range kinds {
				type trialOut struct {
					wrong, lost          bool
					capMB, capMA, capMLB bool
					err                  error
				}
				res := make([]trialOut, n)
				runParallel(n, func(trial int) {
					clip, start, payBits, mediumType, err := impairMixup(int(kind), chName, mediumTraces[chName], slowShortTraces[chName], slowLongTraces[chName], gearLTraces[chName], snr, trial)
					if err != nil {
						res[trial] = trialOut{err: err}
						return
					}
					dMB := DetectType(clip, TypeMB)
					dMA := DetectType(clip, TypeMA)
					dMLB := DetectType(clip, TypeMLB)
					got := DecodeTypes(clip, AllTypes, Options{})
					slow := phy.DecodeFSKCtrl(clip)
					gear := phy.DecodeGearL(clip)
					out := trialOut{
						capMB:  len(dMB) >= maxCandidates,
						capMA:  len(dMA) >= maxCandidates,
						capMLB: len(dMLB) >= maxCandidates,
					}
					heard := false
					switch kind {
					case sendMB, sendMA, sendMLB:
						for _, r := range got {
							if r.Type == mediumType && bitsEqual(r.Payload, payBits) {
								heard = true
							} else if r.Type != mediumType {
								out.wrong = true
							}
						}
						if len(slow) > 0 || len(gear) > 0 {
							out.wrong = true
						}
					case sendSlowShort:
						for _, r := range slow {
							if r.Length == phy.FSKCtrlLengthShort && bitsEqual(r.Payload, payBits) {
								heard = true
							} else {
								out.wrong = true
							}
						}
						if len(got) > 0 || len(gear) > 0 {
							out.wrong = true
						}
					case sendSlowLong:
						for _, r := range slow {
							if r.Length == phy.FSKCtrlLengthLong && bitsEqual(r.Payload, payBits) {
								heard = true
							} else {
								out.wrong = true
							}
						}
						if len(got) > 0 || len(gear) > 0 {
							out.wrong = true
						}
					case sendGearL:
						for _, r := range gear {
							if phyBytesEqual(r.Payload, payBits) {
								heard = true
							}
						}
						if len(got) > 0 || len(slow) > 0 {
							out.wrong = true
						}
					}
					_ = start
					out.lost = !heard
					res[trial] = out
				})
				wrong, lost, capMB, capMA, capMLB := 0, 0, 0, 0, 0
				for _, r := range res {
					if r.err != nil {
						t.Fatal(r.err)
					}
					if r.wrong {
						wrong++
					}
					if r.lost {
						lost++
					}
					if r.capMB {
						capMB++
					}
					if r.capMA {
						capMA++
					}
					if r.capMLB {
						capMLB++
					}
				}
				t.Logf("%10s %8s %6.0f %8d %8d %8d %8d %8d %8d", kindName[kind], chName, snr, wrong, lost, capMB, capMA, capMLB, n)
			}
		}
	}
}

type fadingTrace struct {
	parts []fadingPart
}

type fadingPart struct {
	samples  []float64
	starts   []int
	cfos     []float64
	payloads [][]byte
}

func (tr fadingTrace) count() int {
	n := 0
	for _, p := range tr.parts {
		n += len(p.starts)
	}
	return n
}

func (tr fadingTrace) frame(trial int) (samples []float64, start int, cfo float64, pay []byte, ok bool) {
	if trial < 0 {
		return nil, 0, 0, nil, false
	}
	for _, p := range tr.parts {
		if trial < len(p.starts) {
			return p.samples, p.starts[trial], p.cfos[trial], p.payloads[trial], true
		}
		trial -= len(p.starts)
	}
	return nil, 0, 0, nil, false
}

func buildFadingFramesN(t *testing.T, typ Type, itu string, seed int64, need int) fadingTrace {
	t.Helper()
	var tr fadingTrace
	part := 0
	for tr.count() < need {
		tr.parts = append(tr.parts, buildOneFadingTrace(t, typ, itu, seed+int64(part), part))
		part++
		if part > 16 {
			break
		}
	}
	if tr.count() < need {
		t.Fatalf("%s %s fading traces too short: %d frames, want %d", typ, itu, tr.count(), need)
	}
	return tr
}

func distinctPayload(typ Type, part, idx int) []byte {
	n := PayloadBits(typ)
	rng := rand.New(rand.NewSource(int64(0x51A7)<<20 | int64(typ)<<16 | int64(part)<<10 | int64(idx)))
	bits := make([]byte, n)
	for i := range bits {
		bits[i] = byte(rng.Intn(2))
	}
	return bits
}

func buildOneFadingTrace(t *testing.T, typ Type, itu string, seed int64, part int) fadingPart {
	t.Helper()
	s := specOf(typ)
	n := 300 * sampleRate
	rng := rand.New(rand.NewSource(seed))
	in := make([]float64, n)
	for i := range in {
		in[i] = rng.NormFloat64() * 0.02
	}
	var starts []int
	var cfos []float64
	var payloads [][]byte
	pos := sampleRate
	idx := 0
	for pos+s.samples()+sampleRate < n {
		cfo := -50 + rng.Float64()*100
		pay := distinctPayload(typ, part, idx)
		audio, err := ModulateCFO(typ, pay, cfo)
		if err != nil {
			t.Fatalf("%s modulation error: %v", typ, err)
		}
		copy(in[pos:], audio)
		starts = append(starts, pos)
		cfos = append(cfos, cfo)
		payloads = append(payloads, pay)
		gap := sampleRate + rng.Intn(2*sampleRate)
		pos += s.samples() + gap
		idx++
	}
	if len(starts) == 0 {
		t.Fatalf("%s %s trace holds no frames", typ, itu)
	}
	st := channel.NewStream(seed, itu, 0, n)
	out := st.Apply(in)
	var pIn, pOut float64
	for _, stt := range starts {
		for i := 0; i < s.samples(); i++ {
			pIn += in[stt+i] * in[stt+i]
			pOut += out[stt+i] * out[stt+i]
		}
	}
	if pOut > 0 {
		scale := math.Sqrt(pIn / pOut)
		for i := range out {
			out[i] *= scale
		}
	}
	return fadingPart{samples: out, starts: starts, cfos: cfos, payloads: payloads}
}

func impairSensitivity(typ Type, chName string, trace fadingTrace, snr float64, trial int) (clip []float64, start int, cfo float64, pay []byte, err error) {
	rng := rand.New(rand.NewSource(sweepSeed(typ, chName, snr, trial, 1)))
	s := specOf(typ)
	if chName != "awgn" {
		samples, st, fc, p, ok := trace.frame(trial)
		if !ok {
			return nil, 0, 0, nil, fmt.Errorf("%s %s trial %d: missing fading frame", typ, chName, trial)
		}
		if st < 0 || st+s.samples() > len(samples) {
			return nil, 0, 0, nil, fmt.Errorf("%s %s trial %d: frame exceeds trace", typ, chName, trial)
		}
		clip = append([]float64(nil), samples[st:st+s.samples()]...)
		addNoiseFromPower(clip, nominalFramePower, snr, rng)
		return clip, 0, fc, p, nil
	}
	pay = distinctPayload(typ, 99, trial)
	audio, merr := Modulate(typ, pay)
	if merr != nil {
		return nil, 0, 0, nil, fmt.Errorf("awgn trial %d: modulate: %w", trial, merr)
	}
	cfo = -50 + rng.Float64()*100
	if cfo != 0 {
		audio = shiftClipCFO(audio, cfo)
	}
	clip = audio
	addNoiseFromPower(clip, nominalFramePower, snr, rng)
	return clip, 0, cfo, pay, nil
}

func impairBlind(typ Type, chName string, trace fadingTrace, snr float64, trial int) (clip []float64, start int, cfo float64, pay []byte, err error) {
	rng := rand.New(rand.NewSource(sweepSeed(typ, chName, snr, trial, 2)))
	s := specOf(typ)
	margin := sampleRate
	if chName != "awgn" {
		samples, st, fc, p, ok := trace.frame(trial)
		if !ok {
			return nil, 0, 0, nil, fmt.Errorf("%s %s blind trial %d: missing fading frame", typ, chName, trial)
		}
		from := st - margin
		to := st + s.samples() + margin
		if from < 0 || to > len(samples) {
			return nil, 0, 0, nil, fmt.Errorf("%s %s blind trial %d: trace lacks 1 s margin around start %d", typ, chName, trial, st)
		}
		clip = append([]float64(nil), samples[from:to]...)
		addNoiseFromPower(clip, nominalFramePower, snr, rng)
		return clip, margin, fc, p, nil
	}
	pay = distinctPayload(typ, 98, trial)
	audio, merr := Modulate(typ, pay)
	if merr != nil {
		return nil, 0, 0, nil, fmt.Errorf("awgn blind trial %d: modulate: %w", trial, merr)
	}
	cfo = -50 + rng.Float64()*100
	if cfo != 0 {
		audio = shiftClipCFO(audio, cfo)
	}
	leadNoise := make([]float64, margin)
	tailNoise := make([]float64, margin)
	for i := 0; i < margin; i++ {
		leadNoise[i] = rng.NormFloat64() * 0.2
		tailNoise[i] = rng.NormFloat64() * 0.2
	}
	clip = make([]float64, margin+s.samples()+margin)
	copy(clip, leadNoise)
	copy(clip[margin:], audio)
	copy(clip[margin+s.samples():], tailNoise)
	addNoiseFromPower(clip, nominalFramePower, snr, rng)
	return clip, margin, cfo, pay, nil
}

func impairTimed(typ Type, chName string, trace fadingTrace, snr float64, trial int) (clip []float64, start int, cfo float64, pay []byte, expect int, err error) {
	rng := rand.New(rand.NewSource(sweepSeed(typ, chName, snr, trial, 3)))
	s := specOf(typ)
	margin := sampleRate
	idx := trial + 50 // different frames from the sensitivity trace
	if chName != "awgn" {
		samples, st, fc, p, ok := trace.frame(idx)
		if !ok {
			return nil, 0, 0, nil, 0, fmt.Errorf("%s %s timed trial %d: missing fading frame", typ, chName, trial)
		}
		from := st - margin
		to := st + s.samples() + margin
		if from < 0 || to > len(samples) {
			return nil, 0, 0, nil, 0, fmt.Errorf("%s %s timed trial %d: trace lacks 1 s margin around start %d", typ, chName, trial, st)
		}
		clip = append([]float64(nil), samples[from:to]...)
		start = margin
		cfo = fc
		pay = p
	} else {
		pay = distinctPayload(typ, 97, idx)
		audio, merr := Modulate(typ, pay)
		if merr != nil {
			return nil, 0, 0, nil, 0, fmt.Errorf("awgn timed trial %d: modulate: %w", trial, merr)
		}
		cfo = -50 + rng.Float64()*100
		if cfo != 0 {
			audio = shiftClipCFO(audio, cfo)
		}
		leadNoise := make([]float64, margin)
		tailNoise := make([]float64, margin)
		for i := 0; i < margin; i++ {
			leadNoise[i] = rng.NormFloat64() * 0.2
			tailNoise[i] = rng.NormFloat64() * 0.2
		}
		clip = make([]float64, margin+s.samples()+margin)
		copy(clip, leadNoise)
		copy(clip[margin:], audio)
		copy(clip[margin+s.samples():], tailNoise)
		start = margin
	}
	addNoiseFromPower(clip, nominalFramePower, snr, rng)
	maxOff := int(0.45 * float64(sampleRate))
	off := rng.Intn(2*maxOff+1) - maxOff
	expect = start + off
	return clip, start, cfo, pay, expect, nil
}

func impairMixup(kind int, chName string, traces map[Type]fadingTrace, slowShort, slowLong, gearL phyTrace, snr float64, trial int) (clip []float64, start int, pay []byte, medium Type, err error) {
	rng := rand.New(rand.NewSource(mixupSeed(kind, chName, snr, trial)))
	margin := sampleRate
	var audio []float64
	takePhy := func(tr phyTrace, name string) ([]float64, int, []byte, error) {
		samples, st, p, nSamp, ok := tr.frame(trial)
		if !ok {
			return nil, 0, nil, fmt.Errorf("mixup %s trial %d: missing fading frame", name, trial)
		}
		from := st - margin
		to := st + nSamp + margin
		if from < 0 || to > len(samples) {
			return nil, 0, nil, fmt.Errorf("mixup %s trial %d: trace lacks 1 s margin", name, trial)
		}
		out := append([]float64(nil), samples[from:to]...)
		addNoiseFromPower(out, nominalFramePower, snr, rng)
		return out, margin, p, nil
	}
	switch kind {
	case 0, 1, 2:
		medium = AllTypes[kind]
		if chName != "awgn" {
			samples, st, _, p, ok := traces[medium].frame(trial)
			if !ok {
				return nil, 0, nil, 0, fmt.Errorf("mixup %s trial %d: missing fading frame", medium, trial)
			}
			s := specOf(medium)
			from := st - margin
			to := st + s.samples() + margin
			if from < 0 || to > len(samples) {
				return nil, 0, nil, 0, fmt.Errorf("mixup %s trial %d: trace lacks 1 s margin", medium, trial)
			}
			clip = append([]float64(nil), samples[from:to]...)
			addNoiseFromPower(clip, nominalFramePower, snr, rng)
			return clip, margin, p, medium, nil
		}
		pay = distinctPayload(medium, 96, trial)
		audio, err = Modulate(medium, pay)
		if err != nil {
			return nil, 0, nil, 0, err
		}
	case 3:
		if chName != "awgn" {
			clip, start, pay, err = takePhy(slowShort, "slow-short")
			return clip, start, pay, 0, err
		}
		pay = phyShortPayload(trial)
		audio, err = phy.ModulateFSKCtrl(phy.FSKCtrlLengthShort, pay)
		if err != nil {
			return nil, 0, nil, 0, err
		}
	case 4:
		if chName != "awgn" {
			clip, start, pay, err = takePhy(slowLong, "slow-long")
			return clip, start, pay, 0, err
		}
		pay = phyLongPayload(trial)
		audio, err = phy.ModulateFSKCtrl(phy.FSKCtrlLengthLong, pay)
		if err != nil {
			return nil, 0, nil, 0, err
		}
	case 5:
		if chName != "awgn" {
			clip, start, pay, err = takePhy(gearL, "gear-L")
			return clip, start, pay, 0, err
		}
		h, p := phyGearLPayload(trial)
		pay = p
		audio, err = phy.ModulateGearL(h, p)
		if err != nil {
			return nil, 0, nil, 0, err
		}
	}
	cfo := -50 + rng.Float64()*100
	if cfo != 0 {
		audio = shiftClipCFO(audio, cfo)
	}
	leadNoise := make([]float64, margin)
	tailNoise := make([]float64, margin)
	for i := 0; i < margin; i++ {
		leadNoise[i] = rng.NormFloat64() * 0.2
		tailNoise[i] = rng.NormFloat64() * 0.2
	}
	clip = make([]float64, margin+len(audio)+margin)
	copy(clip, leadNoise)
	copy(clip[margin:], audio)
	copy(clip[margin+len(audio):], tailNoise)
	addNoiseFromPower(clip, nominalFramePower, snr, rng)
	return clip, margin, pay, medium, nil
}

const (
	phyKindShort = 1
	phyKindLong  = 2
	phyKindGearL = 3
)

type phyTrace struct {
	parts []phyPart
}

type phyPart struct {
	samples  []float64
	starts   []int
	payloads [][]byte
	nSamp    int
}

func (tr phyTrace) count() int {
	n := 0
	for _, p := range tr.parts {
		n += len(p.starts)
	}
	return n
}

func (tr phyTrace) frame(trial int) (samples []float64, start int, pay []byte, nSamp int, ok bool) {
	if trial < 0 {
		return nil, 0, nil, 0, false
	}
	for _, p := range tr.parts {
		if trial < len(p.starts) {
			return p.samples, p.starts[trial], p.payloads[trial], p.nSamp, true
		}
		trial -= len(p.starts)
	}
	return nil, 0, nil, 0, false
}

func buildPhyFadingN(t *testing.T, itu string, seed int64, need, kind int) phyTrace {
	t.Helper()
	var tr phyTrace
	part := 0
	for tr.count() < need {
		tr.parts = append(tr.parts, buildOnePhyTrace(t, itu, seed+int64(part), part, kind))
		part++
		if part > 16 {
			break
		}
	}
	if tr.count() < need {
		t.Fatalf("phy kind %d %s fading traces too short: %d frames, want %d", kind, itu, tr.count(), need)
	}
	return tr
}

func buildOnePhyTrace(t *testing.T, itu string, seed int64, part, kind int) phyPart {
	t.Helper()
	n := 300 * sampleRate
	rng := rand.New(rand.NewSource(seed))
	in := make([]float64, n)
	for i := range in {
		in[i] = rng.NormFloat64() * 0.02
	}
	var starts []int
	var payloads [][]byte
	nSamp := 0
	pos := sampleRate
	idx := 0
	for {
		var audio []float64
		var pay []byte
		var err error
		cfo := -50 + rng.Float64()*100
		switch kind {
		case phyKindShort:
			pay = phyShortPayload(part*1000 + idx)
			audio, err = phy.ModulateFSKCtrl(phy.FSKCtrlLengthShort, pay)
			nSamp = phy.FSKCtrlShortSamples
		case phyKindLong:
			pay = phyLongPayload(part*1000 + idx)
			audio, err = phy.ModulateFSKCtrl(phy.FSKCtrlLengthLong, pay)
			nSamp = phy.FSKCtrlLongSamples
		default:
			h, p := phyGearLPayload(part*1000 + idx)
			pay = p
			audio, err = phy.ModulateGearL(h, p)
			nSamp = phy.GearLSamples
		}
		if err != nil {
			t.Fatalf("phy kind %d modulation error: %v", kind, err)
		}
		if cfo != 0 {
			audio = shiftClipCFO(audio, cfo)
		}
		if pos+nSamp+sampleRate >= n {
			break
		}
		copy(in[pos:], audio)
		starts = append(starts, pos)
		payloads = append(payloads, pay)
		gap := sampleRate + rng.Intn(2*sampleRate)
		pos += nSamp + gap
		idx++
	}
	if len(starts) == 0 {
		t.Fatalf("phy kind %d %s trace holds no frames", kind, itu)
	}
	st := channel.NewStream(seed, itu, 0, n)
	out := st.Apply(in)
	var pIn, pOut float64
	for _, stt := range starts {
		for i := 0; i < nSamp; i++ {
			pIn += in[stt+i] * in[stt+i]
			pOut += out[stt+i] * out[stt+i]
		}
	}
	if pOut > 0 {
		scale := math.Sqrt(pIn / pOut)
		for i := range out {
			out[i] *= scale
		}
	}
	return phyPart{samples: out, starts: starts, payloads: payloads, nSamp: nSamp}
}

func phyShortPayload(trial int) []byte {
	bits, err := phy.PackFSKCtrlShort(phy.FSKCtrlShortFrame{
		Type: phy.FSKCtrlShortACK, Session: 1 + trial%255, APP: trial%2 == 0,
		SACK: trial % 128, NextExp: trial % 256, Gear: trial % 16, Length: trial % 4,
	})
	if err != nil {
		panic(err)
	}
	return bits
}

func phyLongPayload(trial int) []byte {
	bits, err := phy.PackFSKCtrlLong(phy.FSKCtrlLongFrame{
		Purpose: phy.FSKCtrlPurposeCall, Session: 1 + trial%255,
		To: "CQ", From: "KE0CPH",
		Bandwidth: trial % 4, FeatureLevel: trial % 16, TestOnly: trial%2 == 0,
	})
	if err != nil {
		panic(err)
	}
	return bits
}

func phyGearLPayload(trial int) (phy.GearLHeader, []byte) {
	n := 12
	pay := make([]byte, n)
	rng := rand.New(rand.NewSource(int64(0x6EA7) + int64(trial)))
	for i := range pay {
		pay[i] = byte(rng.Intn(256))
	}
	h := phy.GearLHeader{Type: phy.GearLDataType, Session: byte(1 + trial%255), Seq: byte(trial), Length: n}
	return h, pay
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

func thresholdSeed(typ Type) int64 {
	return 10_000 + int64(typ)*1_000
}

func fadingSeed(typ Type, ch string, sweep int) int64 {
	chID := int64(1)
	switch ch {
	case "good":
		chID = 2
	case "moderate":
		chID = 3
	case "poor":
		chID = 4
	}
	return int64(sweep)*1_000_000 + int64(typ)*10_000 + chID*100
}

func sweepSeed(typ Type, chName string, snr float64, trial, kind int) int64 {
	chID := int64(1)
	switch chName {
	case "good":
		chID = 2
	case "moderate":
		chID = 3
	case "poor":
		chID = 4
	}
	return int64(typ)*1_000_000_000 + chID*10_000_000 + int64(kind)*1_000_000 + int64(math.Round(snr+40))*1_000 + int64(trial)
}

func mixupSeed(kind int, chName string, snr float64, trial int) int64 {
	chID := int64(1)
	if chName == "good" {
		chID = 2
	}
	return 7_000_000_000 + int64(kind)*10_000_000 + chID*1_000_000 + int64(math.Round(snr+40))*1_000 + int64(trial)
}

type sweepRate struct {
	plain, fall float64
}

func crossing(snrs []float64, rates []sweepRate, plain bool, target float64) (float64, bool) {
	for i := 0; i < len(snrs); i++ {
		r := rates[i].fall
		if plain {
			r = rates[i].plain
		}
		if r >= target {
			if i == 0 {
				return snrs[i], true
			}
			prev := rates[i-1].fall
			if plain {
				prev = rates[i-1].plain
			}
			if r == prev {
				return snrs[i], true
			}
			f := (target - prev) / (r - prev)
			return snrs[i-1] + f*(snrs[i]-snrs[i-1]), true
		}
	}
	return 0, false
}

func formatCrossing(snrs []float64, rates []sweepRate, plain bool, target float64) string {
	v, ok := crossing(snrs, rates, plain, target)
	if !ok {
		return "out of range"
	}
	return fmt.Sprintf("%.2f", v)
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

func envInt(name string, def int) int {
	s := os.Getenv(name)
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func envFloat(name string, def float64) float64 {
	s := os.Getenv(name)
	if s == "" {
		return def
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return def
	}
	return v
}
