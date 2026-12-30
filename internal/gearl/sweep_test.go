package gearl

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"runtime"
	"sync"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/dsp"
)

// nominalFramePower is the mean power of a clean CPFSK frame:
// PeakAmp = 0.20*sqrt(2), so PeakAmp^2/2 = 0.04.
const nominalFramePower = 0.04

func sweepEnabled(t *testing.T) {
	t.Helper()
	if os.Getenv("IONLINK_FSK_SWEEP") != "1" {
		t.Skip("set IONLINK_FSK_SWEEP=1 to run")
	}
}

func TestSweepGearLThreshold(t *testing.T) {
	sweepEnabled(t)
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
	overlap := nmsSymbols * SymSamp
	runParallel(nChunk, func(i int) {
		rng := rand.New(rand.NewSource(1000 + int64(i)))
		unique := chunkSec * SampleRate
		lead := 0
		if i > 0 {
			lead = overlap
		}
		n := lead + unique + Samples + overlap
		audio := make([]float64, n)
		for s := range audio {
			audio[s] = rng.NormFloat64() * 0.2
		}
		maxStart := lead + unique
		if maxStart > len(audio)-Samples {
			maxStart = len(audio) - Samples
		}
		cfos := cfoGrid(coarseCFOStep)
		sp := buildSpectro(audio, coarseHop, cfos)
		var peaks []peak
		maxScore := 0.0
		searchLo := 0
		if lead > 0 {
			searchLo = lead - overlap
			if searchLo < 0 {
				searchLo = 0
			}
		}
		for start := searchLo; start <= maxStart; start += coarseHop {
			best := 0.0
			bestCFO := 0
			for ci := range cfos {
				sc := syncScore(sp, ci, start)
				if sc > best {
					best = sc
					bestCFO = ci
				}
			}
			if best > maxScore {
				maxScore = best
			}
			left, right := 0.0, 0.0
			if start-coarseHop >= searchLo {
				left = syncScore(sp, bestCFO, start-coarseHop)
			}
			if start+coarseHop <= maxStart {
				right = syncScore(sp, bestCFO, start+coarseHop)
			}
			if best+1e-9 < left || best+1e-9 < right {
				continue
			}
			peaks = append(peaks, peak{start: start, cfoIdx: bestCFO, score: best})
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
			var kept []peak
			for _, p := range peaks {
				if p.score >= th {
					kept = append(kept, p)
				}
			}
			kept = nmsPeaks(kept, nmsSymbols*SymSamp)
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
		minFloat(maxes), percentile(maxes, 0.50), percentile(maxes, 0.90), percentile(maxes, 0.99), maxFloat(maxes))
}

func TestSweepGearLSensitivity(t *testing.T) {
	sweepEnabled(t)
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
	traces := map[string]fadingTrace{}
	for _, ch := range []string{"good", "moderate", "poor"} {
		traces[ch] = buildFadingFramesN(t, ch, fadingSeedBase(ch), need)
		if traces[ch].count() < need {
			t.Fatalf("%s fading traces have %d frames, want %d", ch, traces[ch].count(), need)
		}
	}

	t.Logf("%8s %6s %8s %8s %8s", "ch", "snr", "plain", "fall", "n")
	rates := map[string][]sweepRate{}
	snrs := map[string][]float64{}
	for _, pt := range points {
		plainOK, fallOK := 0, 0
		n := 100
		type trialOut struct {
			plain, fall bool
			err         error
		}
		res := make([]trialOut, n)
		runParallel(n, func(trial int) {
			clip, start, cfo, pay, err := impairTrial(pt.ch, traces[pt.ch], pt.snr, trial)
			if err != nil {
				res[trial] = trialOut{err: err}
				return
			}
			d := Detection{Start: start, FreqHz: cfo}
			plain, perr := DecodeAtWithOptions(clip, d, Options{DisableIterative: true})
			fall, ferr := DecodeAt(clip, d)
			res[trial] = trialOut{
				plain: perr == nil && bytesEqual(plain.Payload, pay),
				fall:  ferr == nil && bytesEqual(fall.Payload, pay),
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
		rates[pt.ch] = append(rates[pt.ch], sweepRate{float64(plainOK) / float64(n), float64(fallOK) / float64(n)})
		snrs[pt.ch] = append(snrs[pt.ch], pt.snr)
	}
	for _, ch := range []string{"awgn", "good", "moderate", "poor"} {
		t.Logf("%s 50%%/90%% plain %s/%s dB  plain+fallback %s/%s dB",
			ch,
			formatCrossing(snrs[ch], rates[ch], true, 0.50),
			formatCrossing(snrs[ch], rates[ch], true, 0.90),
			formatCrossing(snrs[ch], rates[ch], false, 0.50),
			formatCrossing(snrs[ch], rates[ch], false, 0.90))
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
			runParallel(n, func(trial int) {
				clip, start, cfo, pay, expect, actualSNR, err := impairTimedTrial(chName, traces[chName], snr, trial)
				if err != nil {
					res[trial] = trialOut{err: err}
					return
				}
				plain, perr := SearchTimedWithOptions(clip, expect, Options{DisableIterative: true})
				fall, ferr := SearchTimed(clip, expect)
				out := trialOut{
					plain: perr == nil && bytesEqual(plain.Payload, pay),
					fall:  ferr == nil && bytesEqual(fall.Payload, pay),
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
				medianFloat(dts), medianFloat(dfs), medianFloat(snrErrs))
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
	headers  []Header
}

func (tr fadingTrace) count() int {
	n := 0
	for _, p := range tr.parts {
		n += len(p.starts)
	}
	return n
}

func (tr fadingTrace) frame(trial int) (samples []float64, start int, cfo float64, pay []byte, h Header, ok bool) {
	if trial < 0 {
		return nil, 0, 0, nil, Header{}, false
	}
	for _, p := range tr.parts {
		if trial < len(p.starts) {
			return p.samples, p.starts[trial], p.cfos[trial], p.payloads[trial], p.headers[trial], true
		}
		trial -= len(p.starts)
	}
	return nil, 0, 0, nil, Header{}, false
}

func fadingSeedBase(ch string) int64 {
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

func buildFadingFramesN(t *testing.T, itu string, seed int64, need int) fadingTrace {
	t.Helper()
	var tr fadingTrace
	part := 0
	for tr.count() < need {
		tr.parts = append(tr.parts, buildOneFadingTrace(t, itu, seed+int64(part), part))
		part++
		if part > 16 {
			break
		}
	}
	return tr
}

func distinctPayload(part, idx int) (Header, []byte) {
	n := MaxPayload
	seed := int64(0x51A7)<<20 | int64(part)<<10 | int64(idx)
	pay := testPayload(n, seed)
	h := Header{Type: DataType, Session: byte(1 + (part+idx)%255), Seq: byte(idx), Length: n}
	return h, pay
}

func buildOneFadingTrace(t *testing.T, itu string, seed int64, part int) fadingPart {
	t.Helper()
	n := 300 * SampleRate
	rng := rand.New(rand.NewSource(seed))
	in := make([]float64, n)
	var starts []int
	var cfos []float64
	var payloads [][]byte
	var headers []Header
	pos := SampleRate
	idx := 0
	for pos+Samples+SampleRate < n {
		cfo := -50 + rng.Float64()*100
		h, pay := distinctPayload(part, idx)
		ch, err := EncodeChain(h, pay)
		if err != nil {
			t.Fatal(err)
		}
		audio := ModulateTones(ch.Tones, cfo)
		copy(in[pos:], audio)
		starts = append(starts, pos)
		cfos = append(cfos, cfo)
		payloads = append(payloads, pay)
		headers = append(headers, h)
		gap := SampleRate + rng.Intn(2*SampleRate)
		pos += Samples + gap
		idx++
	}
	st := channel.NewStream(seed, itu, 0, n)
	out := st.Apply(in)
	var pIn, pOut float64
	for _, s := range starts {
		for i := 0; i < Samples; i++ {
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
	return fadingPart{samples: out, starts: starts, cfos: cfos, payloads: payloads, headers: headers}
}

func framePower(samples []float64, start int) float64 {
	var p float64
	for i := 0; i < Samples && start+i < len(samples); i++ {
		p += samples[start+i] * samples[start+i]
	}
	return p / float64(Samples)
}

func receivedSNR(frameP, setSNR float64) float64 {
	if frameP <= 0 {
		return setSNR
	}
	return setSNR + 10*math.Log10(frameP/nominalFramePower)
}

func impairTrial(chName string, trace fadingTrace, snr float64, trial int) (clip []float64, start int, cfo float64, pay []byte, err error) {
	rng := rand.New(rand.NewSource(sweepSeed(chName, snr, trial, 0)))
	if chName != "awgn" {
		samples, st, fc, p, h, ok := trace.frame(trial)
		if !ok {
			return nil, 0, 0, nil, fmt.Errorf("%s trial %d: missing fading frame", chName, trial)
		}
		if len(p) != MaxPayload || h.Length != MaxPayload {
			return nil, 0, 0, nil, fmt.Errorf("%s trial %d: payload length %d, want %d", chName, trial, len(p), MaxPayload)
		}
		lead := 800
		from := st - lead
		if from < 0 {
			return nil, 0, 0, nil, fmt.Errorf("%s trial %d: frame start %d has no %d-sample lead", chName, trial, st, lead)
		}
		to := st + Samples + 64
		if to > len(samples) {
			return nil, 0, 0, nil, fmt.Errorf("%s trial %d: frame exceeds trace", chName, trial)
		}
		clip = append([]float64(nil), samples[from:to]...)
		addNoiseFromPower(clip, nominalFramePower, snr, rng)
		return clip, lead, fc, p, nil
	}
	h, pay := distinctPayload(99, trial)
	audio, merr := Modulate(h, pay)
	if merr != nil {
		return nil, 0, 0, nil, fmt.Errorf("awgn trial %d: modulate: %w", trial, merr)
	}
	lead := 800 + rng.Intn(400)
	cfo = -50 + rng.Float64()*100
	clip = concatLead(make([]float64, lead), audio)
	if cfo != 0 {
		shifted := shiftClipCFO(audio, cfo)
		copy(clip[lead:], shifted)
	}
	addNoiseFromPower(clip, nominalFramePower, snr, rng)
	return clip, lead, cfo, pay, nil
}

func impairTimedTrial(chName string, trace fadingTrace, snr float64, trial int) (clip []float64, start int, cfo float64, pay []byte, expect int, actualSNR float64, err error) {
	rng := rand.New(rand.NewSource(sweepSeed(chName, snr, trial, 1)))
	margin := SampleRate
	idx := trial + 100
	if chName != "awgn" {
		samples, st, fc, p, h, ok := trace.frame(idx)
		if !ok {
			return nil, 0, 0, nil, 0, 0, fmt.Errorf("%s timed trial %d: missing fading frame", chName, trial)
		}
		if len(p) != MaxPayload || h.Length != MaxPayload {
			return nil, 0, 0, nil, 0, 0, fmt.Errorf("%s timed trial %d: payload length %d, want %d", chName, trial, len(p), MaxPayload)
		}
		from := st - margin
		to := st + Samples + margin
		if from < 0 || to > len(samples) {
			return nil, 0, 0, nil, 0, 0, fmt.Errorf("%s timed trial %d: trace lacks 1 s margin around start %d", chName, trial, st)
		}
		clip = append([]float64(nil), samples[from:to]...)
		start = margin
		cfo = fc
		pay = p
	} else {
		h, p := distinctPayload(99, idx)
		audio, merr := Modulate(h, p)
		if merr != nil {
			return nil, 0, 0, nil, 0, 0, fmt.Errorf("awgn timed trial %d: modulate: %w", trial, merr)
		}
		cfo = -50 + rng.Float64()*100
		if cfo != 0 {
			audio = shiftClipCFO(audio, cfo)
		}
		clip = make([]float64, margin+Samples+margin)
		copy(clip[margin:], audio)
		start = margin
		pay = p
	}
	pFrame := framePower(clip, start)
	addNoiseFromPower(clip, nominalFramePower, snr, rng)
	maxOff := int(0.45 * float64(SampleRate))
	off := rng.Intn(2*maxOff+1) - maxOff
	expect = start + off
	return clip, start, cfo, pay, expect, receivedSNR(pFrame, snr), nil
}

func sweepSeed(chName string, snr float64, trial, kind int) int64 {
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

func addNoiseFromPower(samples []float64, sigPower, snrDB float64, rng *rand.Rand) {
	if sigPower < 1e-18 {
		sigPower = 1e-18
	}
	snr := math.Pow(10, snrDB/10)
	pNoise2500 := sigPower / snr
	sigma := math.Sqrt(pNoise2500 * 6000.0 / 2500.0)
	for i := range samples {
		samples[i] += rng.NormFloat64() * sigma
	}
}

func shiftClipCFO(x []float64, hz float64) []float64 {
	analytic := dsp.Hilbert(x)
	out := make([]float64, len(x))
	w := 2 * math.Pi * hz / float64(SampleRate)
	phase := 0.0
	for i, a := range analytic {
		out[i] = real(a * dsp.Expj(phase))
		phase += w
	}
	return out
}

func runParallel(n int, fn func(trial int)) {
	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > n {
		workers = n
	}
	var wg sync.WaitGroup
	ch := make(chan int, workers)
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for trial := range ch {
				fn(trial)
			}
		}()
	}
	for i := 0; i < n; i++ {
		ch <- i
	}
	close(ch)
	wg.Wait()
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

// Sweep command:
//
//	IONLINK_FSK_SWEEP=1 go test ./internal/gearl/ -run Sweep -v -timeout 60m
