package gearl

const (
	coarseHop             = 64
	coarseCFOStep         = 2.5
	refineTimeSpan        = 32
	refineTimeStep        = 8
	refineCFOSpan         = 1.25
	refineCFOStep         = 0.25
	refineFineSpan        = 7
	maxCandidates         = 8
	nmsSymbols            = 144
	timedSearchHalfWindow = SampleRate / 2 // 0.5 s
	detectChunkSeconds    = 20
)

// Detection is a candidate gear L frame.
type Detection struct {
	Start  int
	FreqHz float64
	Score  float64
	// SNRDB is a calibrated estimate referenced to a 2500 Hz noise bandwidth.
	// Before decode it uses the sync symbols only. SNRValid is false when the
	// estimate was not computed.
	SNRDB    float64
	SNRValid bool
}

type spectro struct {
	hop  int
	nwin int
	cfo  []float64
	e    [][][NTones]float32
}

func cfoGrid(step float64) []float64 {
	var out []float64
	for f := SearchCFOMin; f <= SearchCFOMax+1e-9; f += step {
		out = append(out, f)
	}
	return out
}

func buildSpectro(samples []float64, hop int, cfos []float64) spectro {
	nwin := 0
	if len(samples) >= SymSamp {
		nwin = (len(samples)-SymSamp)/hop + 1
	}
	sp := spectro{hop: hop, nwin: nwin, cfo: cfos, e: make([][][NTones]float32, len(cfos))}
	if nwin == 0 {
		return sp
	}
	for ci := range cfos {
		sp.e[ci] = make([][NTones]float32, nwin)
	}
	bank := newSpecBank()
	row := make([][NTones]float32, len(cfos))
	for w := 0; w < nwin; w++ {
		off := w * hop
		bank.windowNorm(samples[off:off+SymSamp], row)
		for ci := range cfos {
			sp.e[ci][w] = row[ci]
		}
	}
	return sp
}

func syncScore(sp spectro, cfoIdx, start int) float64 {
	if start < 0 || sp.hop <= 0 {
		return 0
	}
	var sum float64
	n := 0
	i := 0
	for g := 0; g < 5; g++ {
		for k := 0; k < syncGroupLen[g]; k++ {
			winStart := start + (syncGroupPos[g]+k)*SymSamp
			if winStart%sp.hop != 0 {
				return 0
			}
			w := winStart / sp.hop
			if w < 0 || w >= sp.nwin {
				return 0
			}
			sum += float64(sp.e[cfoIdx][w][syncTones[i]])
			n++
			i++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

type peak struct {
	start  int
	cfoIdx int
	score  float64
}

func findPeaks(sp spectro, samples []float64, minScore float64, startLo, startHi int) []peak {
	need := Samples
	if len(samples) < need || sp.nwin == 0 {
		return nil
	}
	maxStart := len(samples) - need
	if startLo < 0 {
		startLo = 0
	}
	if startHi > maxStart {
		startHi = maxStart
	}
	if startLo > startHi {
		return nil
	}
	// Align the coarse grid to startLo when the window is not sample 0 of
	// the spectrogram. Callers that pass a slice starting at startLo keep
	// hop alignment from 0 of that slice.
	var peaks []peak
	first := startLo
	if rem := first % sp.hop; rem != 0 {
		first += sp.hop - rem
	}
	for start := first; start <= startHi; start += sp.hop {
		bestScore := 0.0
		bestCFO := 0
		for ci := range sp.cfo {
			sc := syncScore(sp, ci, start)
			if sc > bestScore {
				bestScore = sc
				bestCFO = ci
			}
		}
		if bestScore < minScore {
			continue
		}
		left, right := 0.0, 0.0
		if start-sp.hop >= startLo {
			left = syncScore(sp, bestCFO, start-sp.hop)
		}
		if start+sp.hop <= startHi {
			right = syncScore(sp, bestCFO, start+sp.hop)
		}
		if bestScore+1e-9 < left || bestScore+1e-9 < right {
			continue
		}
		peaks = append(peaks, peak{start: start, cfoIdx: bestCFO, score: bestScore})
	}
	if startHi%sp.hop != 0 && startHi >= startLo {
		bestScore := 0.0
		bestCFO := 0
		for ci, cfo := range sp.cfo {
			sc := scoreExactCFO(samples, startHi, cfo)
			if sc > bestScore {
				bestScore = sc
				bestCFO = ci
			}
		}
		if bestScore >= minScore {
			peaks = append(peaks, peak{start: startHi, cfoIdx: bestCFO, score: bestScore})
		}
	}
	return peaks
}

func nmsPeaks(peaks []peak, minDist int) []peak {
	if len(peaks) == 0 {
		return nil
	}
	used := make([]bool, len(peaks))
	var out []peak
	for {
		best := -1
		for i, p := range peaks {
			if used[i] {
				continue
			}
			if best < 0 || p.score > peaks[best].score {
				best = i
			}
		}
		if best < 0 {
			break
		}
		used[best] = true
		keep := peaks[best]
		out = append(out, keep)
		for i, p := range peaks {
			d := p.start - keep.start
			if d < 0 {
				d = -d
			}
			if d <= minDist {
				used[i] = true
			}
		}
	}
	return out
}

func inStartWindow(start, startLo, startHi, need, nSamp int) bool {
	return start >= startLo && start <= startHi && start >= 0 && start+need <= nSamp
}

func refinePeakWindow(samples []float64, p peak, coarseCFO float64, startLo, startHi int) Detection {
	need := Samples
	if startLo < 0 {
		startLo = 0
	}
	maxStart := len(samples) - need
	if startHi > maxStart {
		startHi = maxStart
	}
	bestStart := p.start
	bestCFO := coarseCFO
	bestScore := p.score

	try := func(start int, cfo float64) {
		if !inStartWindow(start, startLo, startHi, need, len(samples)) {
			return
		}
		sc := scoreExactCFO(samples, start, cfo)
		if sc > bestScore {
			bestScore = sc
			bestStart = start
			bestCFO = cfo
		}
	}

	for ds := -refineTimeSpan; ds <= refineTimeSpan; ds += refineTimeStep {
		try(p.start+ds, coarseCFO)
	}
	cfoAfterTime := bestCFO
	for df := -refineCFOSpan; df <= refineCFOSpan+1e-12; df += refineCFOStep {
		cfo := cfoAfterTime + df
		if cfo < SearchCFOMin-refineCFOSpan || cfo > SearchCFOMax+refineCFOSpan {
			continue
		}
		try(bestStart, cfo)
	}
	startAfterCFO := bestStart
	for ds := -refineFineSpan; ds <= refineFineSpan; ds++ {
		try(startAfterCFO+ds, bestCFO)
	}

	d := Detection{
		Start:  bestStart,
		FreqHz: bestCFO,
		Score:  bestScore,
	}
	if inStartWindow(bestStart, 0, len(samples)-need, need, len(samples)) {
		raw := demodSymbolEnergies(samples, bestStart, TotalSyms, bestCFO, true)
		d.SNRDB, d.SNRValid = estimateSNR(raw, nil)
	}
	return d
}

func bestPeakInWindow(samples []float64, lo, hi int) (peak, []float64, bool) {
	need := Samples
	if lo < 0 {
		lo = 0
	}
	maxStart := len(samples) - need
	if hi > maxStart {
		hi = maxStart
	}
	if lo > hi || maxStart < 0 {
		return peak{}, nil, false
	}
	end := hi + need
	if end > len(samples) {
		end = len(samples)
	}
	slice := samples[lo:end]
	cfos := cfoGrid(coarseCFOStep)
	sp := buildSpectro(slice, coarseHop, cfos)
	best := peak{score: -1}
	relHi := hi - lo
	consider := func(rel int, sc float64, ci int) {
		if sc > best.score {
			best = peak{start: lo + rel, cfoIdx: ci, score: sc}
		}
	}
	for rel := 0; rel <= relHi; rel += coarseHop {
		for ci := range cfos {
			consider(rel, syncScore(sp, ci, rel), ci)
		}
	}
	if relHi%coarseHop != 0 {
		// Window edges may sit more than 32 samples past the last hop
		// point. Score the last admissible start with the correlator so
		// refinement can still reach it.
		for ci, cfo := range cfos {
			consider(relHi, scoreExactCFO(samples, lo+relHi, cfo), ci)
		}
	}
	if best.score < 0 {
		return peak{}, nil, false
	}
	return best, cfos, true
}

func detectRange(samples []float64, startLo, startHi int, minScore float64) []Detection {
	need := Samples
	if len(samples) < need {
		return nil
	}
	if startLo < 0 {
		startLo = 0
	}
	maxStart := len(samples) - need
	if startHi > maxStart {
		startHi = maxStart
	}
	if startLo > startHi {
		return nil
	}
	from := startLo
	to := startHi + need
	if to > len(samples) {
		to = len(samples)
	}
	slice := samples[from:to]
	cfos := cfoGrid(coarseCFOStep)
	sp := buildSpectro(slice, coarseHop, cfos)
	relLo, relHi := 0, startHi-from
	peaks := findPeaks(sp, slice, minScore, relLo, relHi)
	for i := range peaks {
		peaks[i].start += from
	}
	peaks = nmsPeaks(peaks, nmsSymbols*SymSamp)
	var refined []Detection
	for _, p := range peaks {
		d := refinePeakWindow(samples, p, cfos[p.cfoIdx], startLo, startHi)
		if d.Score >= minScore {
			refined = append(refined, d)
		}
	}
	refined = capDetections(refined, maxCandidates)
	return refined
}

func capDetections(dets []Detection, n int) []Detection {
	if len(dets) <= n {
		return dets
	}
	cp := append([]Detection(nil), dets...)
	for i := 0; i < len(cp); i++ {
		for j := i + 1; j < len(cp); j++ {
			if cp[j].Score > cp[i].Score {
				cp[i], cp[j] = cp[j], cp[i]
			}
		}
	}
	cp = nmsDetection(cp, nmsSymbols*SymSamp)
	if len(cp) > n {
		cp = cp[:n]
	}
	for i := 0; i < len(cp); i++ {
		for j := i + 1; j < len(cp); j++ {
			if cp[j].Start < cp[i].Start {
				cp[i], cp[j] = cp[j], cp[i]
			}
		}
	}
	return cp
}

func nmsDetection(dets []Detection, minDist int) []Detection {
	if len(dets) == 0 {
		return nil
	}
	used := make([]bool, len(dets))
	var out []Detection
	for {
		best := -1
		for i, d := range dets {
			if used[i] {
				continue
			}
			if best < 0 || d.Score > dets[best].Score {
				best = i
			}
		}
		if best < 0 {
			break
		}
		used[best] = true
		keep := dets[best]
		out = append(out, keep)
		for i, d := range dets {
			delta := d.Start - keep.Start
			if delta < 0 {
				delta = -delta
			}
			if delta <= minDist {
				used[i] = true
			}
		}
	}
	return out
}

// Detect searches for gear L frames. Coarse local maxima at or above
// IdleThreshold are refined, nearby weaker peaks are suppressed, and at
// most 8 candidates are returned.
func Detect(samples []float64) []Detection {
	if len(samples) < Samples {
		return nil
	}
	maxStart := len(samples) - Samples
	chunk := detectChunkSeconds * SampleRate
	if maxStart <= chunk {
		return detectRange(samples, 0, maxStart, IdleThreshold)
	}
	var all []Detection
	for lo := 0; lo <= maxStart; lo += chunk {
		hi := lo + chunk - 1
		if hi > maxStart {
			hi = maxStart
		}
		all = append(all, detectRange(samples, lo, hi, IdleThreshold)...)
	}
	all = nmsDetection(all, nmsSymbols*SymSamp)
	return capDetections(all, maxCandidates)
}

// SearchTimed looks for one gear L frame near expectedStart.
// The search window is ±0.5 s, clamped to starts whose frame is fully
// received. No sync-score threshold is applied; CRC is the only
// accept/reject decision. The returned Result always carries the chosen
// start and frequency offset, even when the CRC fails.
func SearchTimed(samples []float64, expectedStart int) (Result, error) {
	return SearchTimedWithOptions(samples, expectedStart, Options{})
}

// SearchTimedDetection returns the timed-search start and frequency offset
// without decoding. Tests use this when the CRC may fail.
func SearchTimedDetection(samples []float64, expectedStart int) (Detection, error) {
	need := Samples
	if len(samples) < need {
		return Detection{}, errTimedWindow
	}
	lo := expectedStart - timedSearchHalfWindow
	hi := expectedStart + timedSearchHalfWindow
	p, cfos, ok := bestPeakInWindow(samples, lo, hi)
	if !ok {
		return Detection{}, errTimedWindow
	}
	if lo < 0 {
		lo = 0
	}
	maxStart := len(samples) - need
	if hi > maxStart {
		hi = maxStart
	}
	return refinePeakWindow(samples, p, cfos[p.cfoIdx], lo, hi), nil
}
