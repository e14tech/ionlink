// Package sync generates and detects the IonLink 80 ms up/down chirp preamble.
package sync

import (
	"math"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

// Result is a successful preamble detection.
type Result struct {
	Offset int     // sample index of chirp start (first copy for a double chirp)
	CFOHz  float64 // coarse carrier-frequency offset
	SNRDb  float64 // estimated SNR in dB (2.5 kHz reference, approximate)
	Peak   float64 // normalized correlation peak
	Found  bool
	Copy   int // 0 = first/only chirp, 1 = second copy of a control double-chirp
	Double bool
}

func chirpPhase(n, nSamp int, f0, f1 float64) float64 {
	// Linear chirp phase: integral of 2*pi*f(t).
	t := float64(n) / float64(proto.SampleRate)
	T := float64(nSamp) / float64(proto.SampleRate)
	k := (f1 - f0) / T
	return 2 * math.Pi * (f0*t + 0.5*k*t*t)
}

func genChirp(nSamp int, f0, f1, amp float64) []float64 {
	out := make([]float64, nSamp)
	for n := 0; n < nSamp; n++ {
		out[n] = amp * math.Sin(chirpPhase(n, nSamp, f0, f1))
	}
	return out
}

// UpChirp returns the 40 ms 1250→1750 Hz chirp.
func UpChirp(amp float64) []float64 {
	return genChirp(proto.ChirpHalfSamp, proto.ChirpHzLo, proto.ChirpHzHi, amp)
}

// DownChirp returns the 40 ms 1750→1250 Hz chirp.
func DownChirp(amp float64) []float64 {
	return genChirp(proto.ChirpHalfSamp, proto.ChirpHzHi, proto.ChirpHzLo, amp)
}

// Preamble returns the concatenated 80 ms up+down chirp, RMS-normalized to amp.
func Preamble(amp float64) []float64 {
	up := UpChirp(1)
	dn := DownChirp(1)
	out := make([]float64, 0, proto.ChirpSamples)
	out = append(out, up...)
	out = append(out, dn...)
	dsp.NormalizeRMS(out, amp)
	return out
}

// DoublePreamble returns two back-to-back 80 ms chirps (160 ms) for control frames.
func DoublePreamble(amp float64) []float64 {
	one := Preamble(amp)
	out := make([]float64, 0, proto.CtrlChirpSamples)
	out = append(out, one...)
	out = append(out, one...)
	return out
}

func basebandChirp(nSamp int, f0, f1 float64) []complex128 {
	out := make([]complex128, nSamp)
	for n := 0; n < nSamp; n++ {
		// Passband chirp is sin(); mix-down by 1500 Hz yields a complex tone.
		ph := chirpPhase(n, nSamp, f0, f1) - 2*math.Pi*proto.CenterHz*float64(n)/float64(proto.SampleRate)
		out[n] = complex(math.Sin(chirpPhase(n, nSamp, f0, f1)), 0) * dsp.Expj(-2*math.Pi*proto.CenterHz*float64(n)/float64(proto.SampleRate))
		_ = ph
	}
	return out
}

func magCorr(c []complex128) []float64 {
	out := make([]float64, len(c))
	for i, v := range c {
		out[i] = dsp.Mag(v)
	}
	return out
}

func localEnergyC(x []complex128, off, n int) float64 {
	if off < 0 || off+n > len(x) {
		return 1
	}
	var s float64
	for i := 0; i < n; i++ {
		s += dsp.Mag2(x[off+i])
	}
	if s == 0 {
		return 1
	}
	return s
}

func tmplEnergyC(t []complex128) float64 {
	var s float64
	for _, v := range t {
		s += dsp.Mag2(v)
	}
	return s
}

// downChirpWindow returns the inclusive corrDn index range searched for the
// down-chirp peak associated with up-chirp index i. ok is false when the
// window is empty after clamping to the correlation buffer.
func downChirpWindow(i, corrLen, maxShift int) (lo, hi int, ok bool) {
	if corrLen <= 0 {
		return 0, 0, false
	}
	expect := i + proto.ChirpHalfSamp
	lo = expect - maxShift
	hi = expect + maxShift
	if lo < 0 {
		lo = 0
	}
	if hi >= corrLen {
		hi = corrLen - 1
	}
	if lo > hi {
		return 0, 0, false
	}
	return lo, hi, true
}

func peakIndex(corr []float64, lo, hi int) (int, float64) {
	if len(corr) == 0 {
		return 0, 0
	}
	if lo < 0 {
		lo = 0
	}
	if hi >= len(corr) {
		hi = len(corr) - 1
	}
	if lo > hi {
		return 0, 0
	}
	idx := lo
	val := corr[lo]
	for j := lo + 1; j <= hi; j++ {
		if corr[j] > val {
			val = corr[j]
			idx = j
		}
	}
	return idx, val
}

// Detect slides complex baseband matched filters for the up and down chirps.
// Peak difference yields coarse CFO; peak average yields sample timing.
func Detect(samples []float64, minPeak float64) Result {
	need := proto.ChirpSamples
	if len(samples) < need {
		return Result{}
	}
	bb := dsp.MixDown(samples, float64(proto.SampleRate), proto.CenterHz)
	up := basebandChirp(proto.ChirpHalfSamp, proto.ChirpHzLo, proto.ChirpHzHi)
	dn := basebandChirp(proto.ChirpHalfSamp, proto.ChirpHzHi, proto.ChirpHzLo)
	corrUp := magCorr(dsp.CorrelateComplex(bb, up))
	corrDn := magCorr(dsp.CorrelateComplex(bb, dn))
	if len(corrUp) == 0 || len(corrDn) == 0 {
		return Result{}
	}
	upE := math.Sqrt(tmplEnergyC(up))
	dnE := math.Sqrt(tmplEnergyC(dn))

	const maxShift = 280
	bestScore := 0.0
	bestUp, bestDn := 0, 0
	bestNorm := 0.0

	// Coarse stride search, then local refine. CFO of ±250 Hz shifts each
	// chirp peak by up to ~240 samples, so the down-chirp window is wide.
	stride := 4
	scoreAt := func(i int) (score, norm float64, dnI int, ok bool) {
		lo, hi, windowOK := downChirpWindow(i, len(corrDn), maxShift)
		if !windowOK {
			return 0, 0, 0, false
		}
		dnI, dnA := peakIndex(corrDn, lo, hi)
		upN := 0.0
		dnN := 0.0
		if i+len(up) <= len(bb) {
			upN = corrUp[i] / (upE*math.Sqrt(localEnergyC(bb, i, len(up))) + 1e-12)
		}
		if dnI+len(dn) <= len(bb) {
			dnN = dnA / (dnE*math.Sqrt(localEnergyC(bb, dnI, len(dn))) + 1e-12)
		}
		return upN + dnN, 0.5 * (upN + dnN), dnI, true
	}
	for i := 0; i < len(corrUp); i += stride {
		score, norm, dnI, ok := scoreAt(i)
		if !ok {
			continue
		}
		if score > bestScore {
			bestScore = score
			bestUp = i
			bestDn = dnI
			bestNorm = norm
		}
	}
	// Local refine around the coarse up index. The same down-chirp window
	// clamp used above is required: near the tail, lo can exceed len(corrDn)-1.
	for i := bestUp - stride; i <= bestUp+stride; i++ {
		if i < 0 || i >= len(corrUp) {
			continue
		}
		score, norm, dnI, ok := scoreAt(i)
		if !ok {
			continue
		}
		if score > bestScore {
			bestScore = score
			bestUp = i
			bestDn = dnI
			bestNorm = norm
		}
	}

	peak := bestNorm
	// Boost a weak control preamble by non-coherently summing the other
	// 80 ms copy before the lock threshold. Search itself stays single-chirp
	// so a later unrelated preamble cannot steal an earlier lock.
	if startGuess := (bestUp + bestDn - proto.ChirpHalfSamp) / 2; startGuess >= 0 {
		peak = boostFromScores(scoreAt, bestUp, peak)
	}
	if peak < minPeak {
		return Result{Peak: peak}
	}
	// A sharp chirp can sit between stride-4 samples. If the coarse lock
	// is only moderate, rescan every sample before accepting it.
	if bestNorm < 0.75 {
		for i := 0; i < len(corrUp); i++ {
			score, norm, dnI, ok := scoreAt(i)
			if !ok {
				continue
			}
			if score > bestScore {
				bestScore = score
				bestUp = i
				bestDn = dnI
				bestNorm = norm
			}
		}
		peak = bestNorm
		if startGuess := (bestUp + bestDn - proto.ChirpHalfSamp) / 2; startGuess >= 0 {
			peak = boostFromScores(scoreAt, bestUp, peak)
		}
	}

	start := (bestUp + bestDn - proto.ChirpHalfSamp) / 2
	if start < 0 {
		start = 0
	}
	if start >= len(samples) {
		start = len(samples) - 1
	}

	// n_up = start + 0.96*cfo, n_dn = start + 480 - 0.96*cfo
	// n_dn - n_up = 480 - 1.92*cfo  => cfo = (delta - 480) / -1.92
	// Empirical check: positive receive CFO advances the up-chirp peak.
	delta := float64(bestDn - bestUp)
	cfo := (delta - float64(proto.ChirpHalfSamp)) / 1.92
	cfo = refineCFO(samples, start, cfo)

	// Large CFO (±150–250 Hz) weakens the uncompensated matched filter.
	// Re-search timing and CFO on a local grid around the coarse lock.
	if peak < 0.80 || math.Abs(cfo) > 120 {
		start, cfo, peak = searchTimingCFO(samples, start, cfo, peak)
	}

	// A weak lock on a long buffer is often a false peak inside FSK
	// payload. Re-scan the whole buffer for the true chirp pair. On
	// control-length captures a usable lock (peak ≥ 0.50) is kept so live
	// streaming does not pay a multi-second global search.
	if peak < 0.55 {
		long := len(samples) > 4*proto.ChirpSamples
		if !long || peak < 0.50 {
			if gs, gcfo, _, ok := globalSearch(samples); ok {
				// Compare both locks with the same analytic peak metric.
				// Replacing whenever peak < 0.50 let a 0.08 candidate
				// overwrite a valid 0.45 lock and then drop below minPeak.
				local := candidatePeak(samples, start, cfo)
				glob := candidatePeak(samples, gs, gcfo)
				replace := glob > local
				// A weak lock with an impossible CFO may yield to a global
				// candidate that is above threshold and inside the ±200 Hz
				// search window. Never replace a lock with a weaker peak
				// that would then fall below minPeak.
				if !replace && peak < 0.50 && glob >= 0.10 && math.Abs(cfo) > 180 && math.Abs(gcfo) <= 180 {
					replace = true
				}
				if replace && glob >= 0.10 {
					start, cfo, peak = gs, gcfo, glob
				}
			}
		}
	}

	if start < 0 {
		start = 0
	}
	if start >= len(samples) {
		start = len(samples) - 1
	}

	snr := estimateSNR(samples, start, cfo, peak)

	res := Result{
		Offset: start,
		CFOHz:  cfo,
		SNRDb:  snr,
		Peak:   peak,
		Found:  peak >= minPeak,
	}
	if res.Found {
		res = resolveDoubleChirp(samples, res)
	}
	return res
}

// DetectCandidates returns up to maxN local chirp peaks from a rolling
// correlation over the newest audio, using a local correlation-floor threshold.
func DetectCandidates(samples []float64, minPeak float64, maxN int) []Result {
	if maxN <= 0 {
		maxN = 4
	}
	need := proto.ChirpSamples
	if len(samples) < need {
		return nil
	}
	// Roll over the newest ~2 s so 30 ms streaming chunks stay cheap.
	// Whole-frame bulk RX uses Detect on the full buffer instead.
	win := samples
	base := 0
	maxWin := proto.SampleRate/2 + proto.CtrlChirpSamples
	if len(win) > maxWin {
		base = len(win) - maxWin
		win = win[base:]
	}
	bb := dsp.MixDown(win, float64(proto.SampleRate), proto.CenterHz)
	up := basebandChirp(proto.ChirpHalfSamp, proto.ChirpHzLo, proto.ChirpHzHi)
	dn := basebandChirp(proto.ChirpHalfSamp, proto.ChirpHzHi, proto.ChirpHzLo)
	corrUp := magCorr(dsp.CorrelateComplex(bb, up))
	corrDn := magCorr(dsp.CorrelateComplex(bb, dn))
	if len(corrUp) == 0 || len(corrDn) == 0 {
		return nil
	}
	upE := math.Sqrt(tmplEnergyC(up))
	dnE := math.Sqrt(tmplEnergyC(dn))
	const maxShift = 280
	scoreAt := func(i int) (norm float64, ok bool) {
		lo, hi, windowOK := downChirpWindow(i, len(corrDn), maxShift)
		if !windowOK {
			return 0, false
		}
		dnI, dnA := peakIndex(corrDn, lo, hi)
		upN, dnN := 0.0, 0.0
		if i+len(up) <= len(bb) {
			upN = corrUp[i] / (upE*math.Sqrt(localEnergyC(bb, i, len(up))) + 1e-12)
		}
		if dnI+len(dn) <= len(bb) {
			dnN = dnA / (dnE*math.Sqrt(localEnergyC(bb, dnI, len(dn))) + 1e-12)
		}
		return 0.5 * (upN + dnN), true
	}
	type peak struct {
		i    int
		norm float64
	}
	var peaks []peak
	stride := 4
	floor := minPeak
	// Local correlation floor: median-ish of strided scores, then raise to minPeak.
	var scores []float64
	for i := 0; i < len(corrUp); i += stride {
		n, ok := scoreAt(i)
		if ok {
			scores = append(scores, n)
		}
	}
	if len(scores) > 0 {
		sorted := append([]float64(nil), scores...)
		for i := 1; i < len(sorted); i++ {
			j := i
			for j > 0 && sorted[j] < sorted[j-1] {
				sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
				j--
			}
		}
		med := sorted[len(sorted)/2]
		if med+0.08 > floor {
			floor = med + 0.08
		}
	}
	for i := 0; i < len(corrUp); i += stride {
		n, ok := scoreAt(i)
		if !ok || n < floor {
			continue
		}
		// Local max in ±stride.
		local := true
		for _, d := range []int{-stride, stride} {
			j := i + d
			if j < 0 || j >= len(corrUp) {
				continue
			}
			m, ok2 := scoreAt(j)
			if ok2 && m > n {
				local = false
				break
			}
		}
		if local {
			peaks = append(peaks, peak{i: i, norm: n})
		}
	}
	// Strongest first.
	for i := 0; i < len(peaks); i++ {
		for j := i + 1; j < len(peaks); j++ {
			if peaks[j].norm > peaks[i].norm {
				peaks[i], peaks[j] = peaks[j], peaks[i]
			}
		}
	}
	var out []Result
	used := make([]int, 0, maxN)
	for _, p := range peaks {
		if len(out) >= maxN {
			break
		}
		off := p.i
		// Refine ±stride.
		bestI, bestN := off, p.norm
		for i := off - stride; i <= off+stride; i++ {
			if i < 0 || i >= len(corrUp) {
				continue
			}
			n, ok := scoreAt(i)
			if ok && n > bestN {
				bestI, bestN = i, n
			}
		}
		dup := false
		for _, u := range used {
			if absIntSync(bestI-u) < proto.ChirpHalfSamp {
				dup = true
				break
			}
		}
		boosted := boostFromScoreAt(scoreAt, bestI, bestN)
		if dup || boosted < minPeak {
			continue
		}
		bestN = boosted
		used = append(used, bestI)
		_, _, dnI, _ := func() (float64, float64, int, bool) {
			lo, hi, windowOK := downChirpWindow(bestI, len(corrDn), maxShift)
			if !windowOK {
				return 0, 0, bestI + proto.ChirpHalfSamp, false
			}
			dnI, _ := peakIndex(corrDn, lo, hi)
			return 0, 0, dnI, true
		}()
		start := (bestI + dnI - proto.ChirpHalfSamp) / 2
		if start < 0 {
			start = 0
		}
		delta := float64(dnI - bestI)
		cfo := (delta - float64(proto.ChirpHalfSamp)) / 1.92
		r := Result{
			Offset: start + base,
			CFOHz:  cfo,
			Peak:   bestN,
			Found:  bestN >= minPeak,
			SNRDb:  estimateSNR(samples, start+base, cfo, bestN),
		}
		if r.Found {
			r = resolveDoubleChirp(samples, r)
			out = append(out, r)
		}
	}
	return out
}

func boostFromScores(scoreAt func(int) (float64, float64, int, bool), up int, peak float64) float64 {
	best := 0.0
	for _, off := range []int{up - proto.ChirpSamples, up + proto.ChirpSamples} {
		if off < 0 {
			continue
		}
		_, n, _, ok := scoreAt(off)
		if ok && n > best {
			best = n
		}
	}
	return combinePair(peak, best)
}

func boostFromScoreAt(scoreAt func(int) (float64, bool), up int, peak float64) float64 {
	best := 0.0
	for _, off := range []int{up - proto.ChirpSamples, up + proto.ChirpSamples} {
		if off < 0 {
			continue
		}
		n, ok := scoreAt(off)
		if ok && n > best {
			best = n
		}
	}
	return combinePair(peak, best)
}

// combinePair non-coherently sums two control-chirp copy peaks. A data frame
// has only one chirp, so its peak is unchanged.
func combinePair(peak, other float64) float64 {
	if other < 0.12 || peak < 0.08 {
		return peak
	}
	if other < 0.45*peak || peak < 0.45*other {
		return peak
	}
	return math.Hypot(peak, other)
}

func resolveDoubleChirp(samples []float64, r Result) Result {
	if !r.Found {
		return r
	}
	start := r.Offset
	// If a matching chirp sits 80 ms earlier, this lock is copy #2.
	if start >= proto.ChirpSamples {
		prev := candidatePeak(samples, start-proto.ChirpSamples, r.CFOHz)
		if prev >= 0.35 && prev+0.05 >= r.Peak*0.55 {
			r.Copy = 1
			r.Double = true
			r.Offset = start - proto.ChirpSamples
			if r.Offset < 0 {
				r.Offset = 0
			}
			return r
		}
	}
	// If a matching chirp sits 80 ms later, this lock is copy #1.
	if start+proto.CtrlChirpSamples <= len(samples) {
		next := candidatePeak(samples, start+proto.ChirpSamples, r.CFOHz)
		if next >= 0.35 && next+0.05 >= r.Peak*0.55 {
			r.Copy = 0
			r.Double = true
		}
	}
	return r
}

func absIntSync(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func candidatePeak(samples []float64, start int, cfo float64) float64 {
	if start < 0 || start+proto.ChirpSamples > len(samples) {
		return 0
	}
	tmpl := analyticPreamble()
	analytic := dsp.Hilbert(samples)
	e, te := 0.0, 0.0
	for i := 0; i < proto.ChirpSamples; i++ {
		e += dsp.Mag2(analytic[start+i])
		te += dsp.Mag2(tmpl[i])
	}
	if e <= 0 || te <= 0 {
		return 0
	}
	return math.Sqrt(analyticMetric(analytic[start:start+proto.ChirpSamples], tmpl, cfo)) / math.Sqrt(e*te)
}

func pairMetric(analytic, tmpl []complex128, st int, cfo float64) float64 {
	half := proto.ChirpHalfSamp
	up := analyticMetric(analytic[st:st+half], tmpl[:half], cfo)
	dn := analyticMetric(analytic[st+half:st+2*half], tmpl[half:], cfo)
	// A true preamble lights up both chirps. Noise spikes usually hit only one.
	if up < dn {
		return up
	}
	return dn
}

func globalSearch(samples []float64) (int, float64, float64, bool) {
	if len(samples) < proto.ChirpSamples {
		return 0, 0, 0, false
	}
	tmpl := analyticPreamble()
	analytic := dsp.Hilbert(samples)
	bestStart := 0
	bestCFO := 0.0
	bestMet := -1.0
	last := len(analytic) - proto.ChirpSamples
	step := 8
	dfStep := 10.0
	if len(samples) > proto.SampleRate {
		step = 16
		dfStep = 20
	}
	for st := 0; st <= last; st += step {
		for df := -250.0; df <= 250.0; df += dfStep {
			m := pairMetric(analytic, tmpl, st, df)
			if m > bestMet {
				bestMet = m
				bestStart = st
				bestCFO = df
			}
		}
	}
	for st := bestStart - 16; st <= bestStart+16; st++ {
		if st < 0 || st+proto.ChirpSamples > len(analytic) {
			continue
		}
		for df := bestCFO - 25; df <= bestCFO+25; df += 1 {
			m := pairMetric(analytic, tmpl, st, df)
			if m > bestMet {
				bestMet = m
				bestStart = st
				bestCFO = df
			}
		}
	}
	e, te := 0.0, 0.0
	for i := 0; i < proto.ChirpSamples; i++ {
		e += dsp.Mag2(analytic[bestStart+i])
		te += dsp.Mag2(tmpl[i])
	}
	peak := 0.0
	if e > 0 && te > 0 {
		peak = math.Sqrt(analyticMetric(analytic[bestStart:bestStart+proto.ChirpSamples], tmpl, bestCFO)) / math.Sqrt(e*te)
	}
	if peak < 0.08 {
		return 0, 0, peak, false
	}
	return bestStart, refineCFO(samples, bestStart, bestCFO), peak, true
}

func searchTimingCFO(samples []float64, startGuess int, cfoGuess, peakGuess float64) (int, float64, float64) {
	tmpl := analyticPreamble()
	analytic := dsp.Hilbert(samples)
	bestStart := startGuess
	bestCFO := cfoGuess
	bestMet := -1.0
	lo := startGuess - 400
	hi := startGuess + 400
	if lo < 0 {
		lo = 0
	}
	if hi > len(samples)-proto.ChirpSamples {
		hi = len(samples) - proto.ChirpSamples
	}
	if hi < lo {
		return startGuess, cfoGuess, peakGuess
	}
	for st := lo; st <= hi; st += 4 {
		if st+proto.ChirpSamples > len(analytic) {
			break
		}
		seg := analytic[st : st+proto.ChirpSamples]
		for df := -250.0; df <= 250.0; df += 10 {
			m := analyticMetric(seg, tmpl, df)
			if m > bestMet {
				bestMet = m
				bestStart = st
				bestCFO = df
			}
		}
	}
	for st := bestStart - 4; st <= bestStart+4; st++ {
		if st < 0 || st+proto.ChirpSamples > len(analytic) {
			continue
		}
		seg := analytic[st : st+proto.ChirpSamples]
		for df := bestCFO - 10; df <= bestCFO+10; df += 0.5 {
			m := analyticMetric(seg, tmpl, df)
			if m > bestMet {
				bestMet = m
				bestStart = st
				bestCFO = df
			}
		}
	}
	e := 0.0
	te := 0.0
	if bestStart+proto.ChirpSamples <= len(analytic) {
		for i := 0; i < proto.ChirpSamples; i++ {
			e += dsp.Mag2(analytic[bestStart+i])
			te += dsp.Mag2(tmpl[i])
		}
	}
	peak := peakGuess
	if e > 0 && te > 0 {
		peak = math.Sqrt(bestMet) / math.Sqrt(e*te)
	}
	if peak < peakGuess && peakGuess > 0.8 {
		return startGuess, cfoGuess, peakGuess
	}
	return bestStart, bestCFO, peak
}

func analyticPreamble() []complex128 {
	return dsp.Hilbert(Preamble(1))
}

func analyticMetric(seg, tmpl []complex128, cfo float64) float64 {
	n := len(seg)
	if len(tmpl) < n {
		n = len(tmpl)
	}
	var acc complex128
	w := -2 * math.Pi * cfo / float64(proto.SampleRate)
	for i := 0; i < n; i++ {
		acc += seg[i] * dsp.Expj(w*float64(i)) * dsp.Conj(tmpl[i])
	}
	return dsp.Mag2(acc)
}

func refineCFO(samples []float64, start int, coarse float64) float64 {
	if start < 0 || start+proto.ChirpSamples > len(samples) {
		return coarse
	}
	seg := dsp.Hilbert(samples[start : start+proto.ChirpSamples])
	tmpl := analyticPreamble()
	best := coarse
	bestMet := -1.0
	for df := coarse - 4; df <= coarse+4; df += 0.25 {
		met := analyticMetric(seg, tmpl, df)
		if met > bestMet {
			bestMet = met
			best = df
		}
	}
	return best
}

func estimateSNR(samples []float64, start int, cfo, peak float64) float64 {
	// Fit the known preamble, treat the residual as noise, and quote SNR
	// in the 2.5 kHz reference bandwidth used by the gear table.
	if start >= 0 && start+proto.ChirpSamples <= len(samples) {
		seg := samples[start : start+proto.ChirpSamples]
		if math.Abs(cfo) > 0.05 {
			seg = ApplyCFOCorrection(seg, cfo)
		}
		tmpl := Preamble(1)
		var dot, tt float64
		for i := 0; i < proto.ChirpSamples; i++ {
			dot += seg[i] * tmpl[i]
			tt += tmpl[i] * tmpl[i]
		}
		if tt > 0 {
			gain := dot / tt
			var sig, noise float64
			for i := 0; i < proto.ChirpSamples; i++ {
				s := gain * tmpl[i]
				d := seg[i] - s
				sig += s * s
				noise += d * d
			}
			sig /= float64(proto.ChirpSamples)
			noise /= float64(proto.ChirpSamples)
			if noise < 1e-12 {
				noise = 1e-12
			}
			// Residual noise is measured across Fs/2 = 6 kHz. Scale to 2.5 kHz.
			noise2500 := noise * (2500.0 / 6000.0)
			db := 10 * math.Log10(sig/noise2500+1e-12)
			if db > 40 {
				db = 40
			}
			if db < -30 {
				db = -30
			}
			return db
		}
	}
	if peak <= 0 {
		return -30
	}
	if peak >= 0.999 {
		peak = 0.999
	}
	snrLin := peak * peak / (1 - peak*peak + 1e-9)
	db := 10 * math.Log10(snrLin+1e-12)
	if db > 40 {
		db = 40
	}
	if db < -30 {
		db = -30
	}
	return db
}

// ApplyCFOCorrection mixes a real passband buffer by -cfoHz around 0 Hz
// (i.e. a frequency shift of the whole spectrum). For small HF CFOs this is
// implemented as a time-domain heterodyne using a Hilbert analytic signal.
func ApplyCFOCorrection(samples []float64, cfoHz float64) []float64 {
	if cfoHz == 0 || len(samples) == 0 {
		out := make([]float64, len(samples))
		copy(out, samples)
		return out
	}
	analytic := dsp.Hilbert(samples)
	dsp.ApplyCFO(analytic, float64(proto.SampleRate), cfoHz)
	return dsp.RealPart(analytic)
}
