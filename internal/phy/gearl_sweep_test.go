package phy

import (
	"fmt"
	"math"
	"math/rand"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
)

// nominalFramePower is the mean power of a clean CPFSK frame:
// PeakAmp = 0.20*sqrt(2), so PeakAmp^2/2 = 0.04.
const gearLNominalFramePower = 0.04

func gearLSweepEnabled(t *testing.T) { mfskSweepEnabled(t) }

func TestGearLSweepGearLThreshold(t *testing.T) {
	gearLSweepEnabled(t)
	const seconds = 60 * 60
	const chunkSec = 20
	nChunk := seconds / chunkSec
	type chunkOut struct {
		maxScore   float64
		counts     []int
		suppressed []int
	}
	thresholds := make([]float64, 0, 9)
	for th := 0.050; th <= 0.066+1e-12; th += 0.002 {
		thresholds = append(thresholds, th)
	}
	out := make([]chunkOut, nChunk)
	overlap := gearLNmsSymbols * gearLSymSamp
	gearLRunParallel(nChunk, func(i int) {
		rng := rand.New(rand.NewSource(1000 + int64(i)))
		unique := chunkSec * gearLSampleRate
		lead := 0
		if i > 0 {
			lead = overlap
		}
		n := lead + unique + GearLSamples + overlap
		audio := make([]float64, n)
		for s := range audio {
			audio[s] = rng.NormFloat64() * 0.2
		}
		maxStart := lead + unique
		if maxStart > len(audio)-GearLSamples {
			maxStart = len(audio) - GearLSamples
		}
		cfos := gearLCfoGrid(gearLCoarseCFOStep)
		sp := gearLBuildSpectro(audio, gearLCoarseHop, cfos)
		var peaks []gearLPeak
		maxScore := 0.0
		searchLo := 0
		if lead > 0 {
			searchLo = lead - overlap
			if searchLo < 0 {
				searchLo = 0
			}
		}
		for start := searchLo; start <= maxStart; start += gearLCoarseHop {
			best := 0.0
			bestCFO := 0
			for ci := range cfos {
				sc := gearLSyncScore(sp, ci, start)
				if sc > best {
					best = sc
					bestCFO = ci
				}
			}
			if best > maxScore {
				maxScore = best
			}
			left, right := 0.0, 0.0
			if start-gearLCoarseHop >= searchLo {
				left = gearLSyncScore(sp, bestCFO, start-gearLCoarseHop)
			}
			if start+gearLCoarseHop <= maxStart {
				right = gearLSyncScore(sp, bestCFO, start+gearLCoarseHop)
			}
			if best+1e-9 < left || best+1e-9 < right {
				continue
			}
			peaks = append(peaks, gearLPeak{start: start, cfoIdx: bestCFO, score: best})
		}
		counts := make([]int, len(thresholds))
		suppressed := make([]int, len(thresholds))
		uniqueLo := lead
		uniqueHi := lead + unique
		for _, p := range peaks {
			if p.start < uniqueLo || p.start >= uniqueHi {
				continue
			}
			for ti, th := range thresholds {
				if p.score >= th {
					counts[ti]++
				}
			}
		}
		for ti, th := range thresholds {
			var kept []gearLPeak
			for _, p := range peaks {
				if p.score >= th {
					kept = append(kept, p)
				}
			}
			kept = gearLNmsPeaks(kept, gearLNmsSymbols*gearLSymSamp)
			for _, p := range kept {
				if p.start >= uniqueLo && p.start < uniqueHi {
					suppressed[ti]++
				}
			}
		}
		out[i] = chunkOut{maxScore: maxScore, counts: counts, suppressed: suppressed}
	})
	totals := make([]int, len(thresholds))
	nmsTotals := make([]int, len(thresholds))
	maxes := make([]float64, nChunk)
	for i, c := range out {
		maxes[i] = c.maxScore
		for ti := range thresholds {
			totals[ti] += c.counts[ti]
			nmsTotals[ti] += c.suppressed[ti]
		}
	}
	t.Logf("threshold sweep: 60 min noise-only, coarse local maxima per hour")
	for ti, th := range thresholds {
		t.Logf("  thresh %.3f  candidates/hour %d  after 144-symbol suppression %d", th, totals[ti], nmsTotals[ti])
	}
	t.Logf("chunk max-score distribution: min %.4f p50 %.4f p90 %.4f p99 %.4f max %.4f",
		gearLMinFloat(maxes), gearLPercentile(maxes, 0.50), gearLPercentile(maxes, 0.90), gearLPercentile(maxes, 0.99), gearLMaxFloat(maxes))
}

func TestGearLSweepGearLSensitivity(t *testing.T) {
	gearLSweepEnabled(t)
	type point struct {
		ch  string
		snr float64
	}
	var points []point
	for snr := -21.0; snr <= -12.0; snr++ {
		points = append(points, point{"awgn", snr})
	}
	for _, ch := range []string{"good", "moderate", "poor"} {
		for snr := -20.0; snr <= -8.0; snr++ {
			points = append(points, point{ch, snr})
		}
	}

	need := 120
	traces := map[string]gearLFadingTrace{}
	for _, ch := range []string{"good", "moderate", "poor"} {
		traces[ch] = gearLBuildFadingFramesN(t, ch, gearLFadingSeedBase(ch), need)
		if traces[ch].count() < need {
			t.Fatalf("%s fading traces have %d frames, want %d", ch, traces[ch].count(), need)
		}
	}

	t.Logf("%8s %6s %8s %8s %8s", "ch", "snr", "plain", "fall", "n")
	rates := map[string][]gearLSweepRate{}
	snrs := map[string][]float64{}
	for _, pt := range points {
		plainOK, fallOK := 0, 0
		n := 100
		type trialOut struct {
			plain, fall bool
			err         error
		}
		res := make([]trialOut, n)
		gearLRunParallel(n, func(trial int) {
			clip, start, cfo, pay, err := gearLImpairTrial(pt.ch, traces[pt.ch], pt.snr, trial)
			if err != nil {
				res[trial] = trialOut{err: err}
				return
			}
			d := GearLDetection{Start: start, FreqHz: cfo}
			plain, perr := DecodeAtGearLWithOptions(clip, d, GearLOptions{DisableIterative: true})
			fall, ferr := DecodeAtGearL(clip, d)
			res[trial] = trialOut{
				plain: perr == nil && gearLBytesEqual(plain.Payload, pay),
				fall:  ferr == nil && gearLBytesEqual(fall.Payload, pay),
			}
		})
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
		}
		t.Logf("%8s %6.0f %8.3f %8.3f %8d", pt.ch, pt.snr, float64(plainOK)/float64(n), float64(fallOK)/float64(n), n)
		rates[pt.ch] = append(rates[pt.ch], gearLSweepRate{float64(plainOK) / float64(n), float64(fallOK) / float64(n)})
		snrs[pt.ch] = append(snrs[pt.ch], pt.snr)
	}
	for _, ch := range []string{"awgn", "good", "moderate", "poor"} {
		t.Logf("%s 50%%/90%% plain %s/%s dB  plain+fallback %s/%s dB",
			ch,
			gearLFormatCrossing(snrs[ch], rates[ch], true, 0.50),
			gearLFormatCrossing(snrs[ch], rates[ch], true, 0.90),
			gearLFormatCrossing(snrs[ch], rates[ch], false, 0.50),
			gearLFormatCrossing(snrs[ch], rates[ch], false, 0.90))
	}

	t.Logf("timed search")
	t.Logf("%8s %6s %8s %8s %10s %10s %10s", "ch", "snr", "plain", "fall", "med|dt|", "med|df|", "medSNRerr")
	for _, chName := range []string{"awgn", "good", "moderate", "poor"} {
		for _, snr := range []float64{-18, -16, -14} {
			n := 20
			type trialOut struct {
				plain, fall    bool
				dt, df, snrErr float64
				snrOK          bool
				err            error
			}
			res := make([]trialOut, n)
			gearLRunParallel(n, func(trial int) {
				clip, start, cfo, pay, expect, actualSNR, err := gearLImpairTimedTrial(chName, traces[chName], snr, trial)
				if err != nil {
					res[trial] = trialOut{err: err}
					return
				}
				plain, perr := SearchTimedGearLWithOptions(clip, expect, GearLOptions{DisableIterative: true})
				fall, ferr := SearchTimedGearL(clip, expect)
				out := trialOut{
					plain: perr == nil && gearLBytesEqual(plain.Payload, pay),
					fall:  ferr == nil && gearLBytesEqual(fall.Payload, pay),
					dt:    math.Abs(float64(fall.Start - start)),
					df:    math.Abs(fall.FreqHz - cfo),
				}
				if ferr == nil && fall.SNRValid {
					out.snrErr = math.Abs(fall.SNRDB - actualSNR)
					out.snrOK = true
				} else if perr == nil && plain.SNRValid {
					out.snrErr = math.Abs(plain.SNRDB - actualSNR)
					out.snrOK = true
				}
				res[trial] = out
			})
			plainOK, fallOK := 0, 0
			var dts, dfs, snrErrs []float64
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
				dts = append(dts, r.dt)
				dfs = append(dfs, r.df)
				if r.snrOK {
					snrErrs = append(snrErrs, r.snrErr)
				}
			}
			t.Logf("%8s %6.0f %8.3f %8.3f %10.1f %10.2f %10.2f",
				chName, snr, float64(plainOK)/float64(n), float64(fallOK)/float64(n),
				gearLMedianFloat(dts), gearLMedianFloat(dfs), gearLMedianFloat(snrErrs))
		}
	}
}

type gearLFadingTrace struct {
	parts []gearLFadingPart
}

type gearLFadingPart struct {
	samples  []float64
	starts   []int
	cfos     []float64
	payloads [][]byte
	headers  []GearLHeader
}

func (tr gearLFadingTrace) count() int {
	n := 0
	for _, p := range tr.parts {
		n += len(p.starts)
	}
	return n
}

func (tr gearLFadingTrace) frame(trial int) (samples []float64, start int, cfo float64, pay []byte, h GearLHeader, ok bool) {
	if trial < 0 {
		return nil, 0, 0, nil, GearLHeader{}, false
	}
	for _, p := range tr.parts {
		if trial < len(p.starts) {
			return p.samples, p.starts[trial], p.cfos[trial], p.payloads[trial], p.headers[trial], true
		}
		trial -= len(p.starts)
	}
	return nil, 0, 0, nil, GearLHeader{}, false
}

func gearLFadingSeedBase(ch string) int64 {
	switch ch {
	case "good":
		return 1000
	case "moderate":
		return 2000
	case "poor":
		return 3000
	default:
		return 1000
	}
}

func gearLBuildFadingFramesN(t *testing.T, itu string, seed int64, need int) gearLFadingTrace {
	t.Helper()
	var tr gearLFadingTrace
	part := 0
	for tr.count() < need {
		tr.parts = append(tr.parts, gearLBuildOneFadingTrace(t, itu, seed+int64(part), part))
		part++
		if part > 16 {
			break
		}
	}
	return tr
}

func gearLDistinctPayload(part, idx int) (GearLHeader, []byte) {
	n := GearLMaxPayload
	seed := int64(0x51A7)<<20 | int64(part)<<10 | int64(idx)
	pay := gearLTestPayload(n, seed)
	h := GearLHeader{Type: GearLDataType, Session: byte(1 + (part+idx)%255), Seq: byte(idx), Length: n}
	return h, pay
}

func gearLBuildOneFadingTrace(t *testing.T, itu string, seed int64, part int) gearLFadingPart {
	t.Helper()
	n := 300 * gearLSampleRate
	rng := rand.New(rand.NewSource(seed))
	in := make([]float64, n)
	var starts []int
	var cfos []float64
	var payloads [][]byte
	var headers []GearLHeader
	pos := gearLSampleRate
	idx := 0
	for pos+GearLSamples+gearLSampleRate < n {
		cfo := -50 + rng.Float64()*100
		h, pay := gearLDistinctPayload(part, idx)
		ch, err := gearLEncodeChain(h, pay)
		if err != nil {
			t.Fatal(err)
		}
		audio := gearLModulateTones(ch.Tones, cfo)
		copy(in[pos:], audio)
		starts = append(starts, pos)
		cfos = append(cfos, cfo)
		payloads = append(payloads, pay)
		headers = append(headers, h)
		gap := gearLSampleRate + rng.Intn(2*gearLSampleRate)
		pos += GearLSamples + gap
		idx++
	}
	st := channel.NewStream(seed, itu, 0, n)
	out := st.Apply(in)
	var pIn, pOut float64
	for _, s := range starts {
		for i := 0; i < GearLSamples; i++ {
			pIn += in[s+i] * in[s+i]
			pOut += out[s+i] * out[s+i]
		}
	}
	if pOut > 0 {
		scale := math.Sqrt(pIn / pOut)
		for i := range out {
			out[i] *= scale
		}
	}
	return gearLFadingPart{samples: out, starts: starts, cfos: cfos, payloads: payloads, headers: headers}
}

func gearLFramePower(samples []float64, start int) float64 {
	var p float64
	for i := 0; i < GearLSamples && start+i < len(samples); i++ {
		p += samples[start+i] * samples[start+i]
	}
	return p / float64(GearLSamples)
}

func gearLReceivedSNR(frameP, setSNR float64) float64 {
	if frameP <= 0 {
		return setSNR
	}
	return setSNR + 10*math.Log10(frameP/gearLNominalFramePower)
}

func gearLImpairTrial(chName string, trace gearLFadingTrace, snr float64, trial int) (clip []float64, start int, cfo float64, pay []byte, err error) {
	rng := rand.New(rand.NewSource(gearLSweepSeed(chName, snr, trial, 0)))
	if chName != "awgn" {
		samples, st, fc, p, h, ok := trace.frame(trial)
		if !ok {
			return nil, 0, 0, nil, fmt.Errorf("%s trial %d: missing fading frame", chName, trial)
		}
		if len(p) != GearLMaxPayload || h.Length != GearLMaxPayload {
			return nil, 0, 0, nil, fmt.Errorf("%s trial %d: payload length %d, want %d", chName, trial, len(p), GearLMaxPayload)
		}
		lead := 800
		from := st - lead
		if from < 0 {
			return nil, 0, 0, nil, fmt.Errorf("%s trial %d: frame start %d has no %d-sample lead", chName, trial, st, lead)
		}
		to := st + GearLSamples + 64
		if to > len(samples) {
			return nil, 0, 0, nil, fmt.Errorf("%s trial %d: frame exceeds trace", chName, trial)
		}
		clip = append([]float64(nil), samples[from:to]...)
		gearLAddNoiseFromPower(clip, gearLNominalFramePower, snr, rng)
		return clip, lead, fc, p, nil
	}
	h, pay := gearLDistinctPayload(99, trial)
	audio, merr := ModulateGearL(h, pay)
	if merr != nil {
		return nil, 0, 0, nil, fmt.Errorf("awgn trial %d: modulate: %w", trial, merr)
	}
	lead := 800 + rng.Intn(400)
	cfo = -50 + rng.Float64()*100
	clip = gearLConcatLead(make([]float64, lead), audio)
	if cfo != 0 {
		shifted := gearLShiftClipCFO(audio, cfo)
		copy(clip[lead:], shifted)
	}
	gearLAddNoiseFromPower(clip, gearLNominalFramePower, snr, rng)
	return clip, lead, cfo, pay, nil
}

func gearLImpairTimedTrial(chName string, trace gearLFadingTrace, snr float64, trial int) (clip []float64, start int, cfo float64, pay []byte, expect int, actualSNR float64, err error) {
	rng := rand.New(rand.NewSource(gearLSweepSeed(chName, snr, trial, 1)))
	margin := gearLSampleRate
	idx := trial + 100
	if chName != "awgn" {
		samples, st, fc, p, h, ok := trace.frame(idx)
		if !ok {
			return nil, 0, 0, nil, 0, 0, fmt.Errorf("%s timed trial %d: missing fading frame", chName, trial)
		}
		if len(p) != GearLMaxPayload || h.Length != GearLMaxPayload {
			return nil, 0, 0, nil, 0, 0, fmt.Errorf("%s timed trial %d: payload length %d, want %d", chName, trial, len(p), GearLMaxPayload)
		}
		from := st - margin
		to := st + GearLSamples + margin
		if from < 0 || to > len(samples) {
			return nil, 0, 0, nil, 0, 0, fmt.Errorf("%s timed trial %d: trace lacks 1 s margin around start %d", chName, trial, st)
		}
		clip = append([]float64(nil), samples[from:to]...)
		start = margin
		cfo = fc
		pay = p
	} else {
		h, p := gearLDistinctPayload(99, idx)
		audio, merr := ModulateGearL(h, p)
		if merr != nil {
			return nil, 0, 0, nil, 0, 0, fmt.Errorf("awgn timed trial %d: modulate: %w", trial, merr)
		}
		cfo = -50 + rng.Float64()*100
		if cfo != 0 {
			audio = gearLShiftClipCFO(audio, cfo)
		}
		clip = make([]float64, margin+GearLSamples+margin)
		copy(clip[margin:], audio)
		start = margin
		pay = p
	}
	pFrame := gearLFramePower(clip, start)
	gearLAddNoiseFromPower(clip, gearLNominalFramePower, snr, rng)
	maxOff := int(0.45 * float64(gearLSampleRate))
	off := rng.Intn(2*maxOff+1) - maxOff
	expect = start + off
	return clip, start, cfo, pay, expect, gearLReceivedSNR(pFrame, snr), nil
}

func gearLSweepSeed(chName string, snr float64, trial, kind int) int64 {
	chID := int64(1)
	switch chName {
	case "good":
		chID = 2
	case "moderate":
		chID = 3
	case "poor":
		chID = 4
	}
	return chID*1_000_000_000 + int64(kind)*100_000_000 + int64(math.Round(snr+40))*10_000 + int64(trial)
}

func gearLAddNoiseFromPower(samples []float64, sigPower, snrDB float64, rng *rand.Rand) {
	mfskAddNoiseFromPower(samples, sigPower, snrDB, rng)
}

func gearLShiftClipCFO(x []float64, hz float64) []float64 { return mfskShiftClipCFO(x, hz) }

func gearLRunParallel(n int, fn func(trial int)) { mfskRunParallel(n, fn) }

type gearLSweepRate struct {
	plain, fall float64
}

func gearLCrossing(snrs []float64, rates []gearLSweepRate, plain bool, target float64) (float64, bool) {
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

func gearLFormatCrossing(snrs []float64, rates []gearLSweepRate, plain bool, target float64) string {
	v, ok := gearLCrossing(snrs, rates, plain, target)
	if !ok {
		return "out of range"
	}
	return fmt.Sprintf("%.2f", v)
}

func gearLPercentile(v []float64, p float64) float64 {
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

func gearLMinFloat(v []float64) float64 {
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

func gearLMaxFloat(v []float64) float64 {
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

// Sweep command:
//
//	IONLINK_FSK_SWEEP=1 go test ./internal/phy/ -run TestGearLSweep -v -timeout 60m
