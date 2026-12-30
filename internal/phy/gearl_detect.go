package phy

func gearLExpectedToneShare(e *[gearLNTones]float64, tone int) float64 {
	var tot float64
	for k := 0; k < gearLNTones; k++ {
		tot += e[k]
	}
	if tot < 1e-30 {
		return 0
	}
	return e[tone] / tot
}

func gearLScoreExact(samples []float64, start int, tab *gearLToneTables) float64 {
	var sum float64
	n := 0
	i := 0
	for g := 0; g < 5; g++ {
		for k := 0; k < gearLSyncGroupLen[g]; k++ {
			off := start + (gearLSyncGroupPos[g]+k)*gearLSymSamp
			if off < 0 || off+gearLSymSamp > len(samples) {
				return 0
			}
			var e [gearLNTones]float64
			gearLToneEnergies(samples[off:off+gearLSymSamp], tab, &e)
			sum += gearLExpectedToneShare(&e, gearLSyncToneTable[i])
			n++
			i++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func gearLScoreExactCFO(samples []float64, start int, cfoHz float64) float64 {
	return gearLScoreExact(samples, start, gearLMakeTables(cfoHz))
}

// Coarse spectrogram: one CZT per 768-sample window. The CZT grid is 0.625 Hz
// so every coarse tone+CFO bin lands on an exact bin: 15.625 / 0.625 = 25 and
// 2.5 / 0.625 = 4, while m drops from 4836 to 968 and FFT size l drops from
// 8192 to 2048 (4× smaller). The lowest tone at -60 Hz is 1,197.8125 Hz.

const (
	gearLCztDFHz = 0.625
)

type gearLSpecBank struct{ mfskSpecBank }

func gearLNewSpecBank() *gearLSpecBank {
	return &gearLSpecBank{*mfskNewSpecBank(mfskGearL, gearLCoarseCFOStep)}
}

func (b *gearLSpecBank) windowNorm(seg []float64, dst [][gearLNTones]float32) {
	b.fillNorm(seg)
	for ci := 0; ci < b.nCFO; ci++ {
		base := ci * gearLNTones
		for k := 0; k < gearLNTones; k++ {
			dst[ci][k] = b.normed[base+k]
		}
	}
}

const (
	gearLCoarseHop             = 64
	gearLCoarseCFOStep         = 2.5
	gearLRefineTimeSpan        = 32
	gearLRefineTimeStep        = 8
	gearLRefineCFOSpan         = 1.25
	gearLRefineCFOStep         = 0.25
	gearLRefineFineSpan        = 7
	gearLMaxCandidates         = 8
	gearLNmsSymbols            = 144
	gearLTimedSearchHalfWindow = gearLSampleRate / 2 // 0.5 s
	gearLDetectChunkSeconds    = 20
)

// Detection is a candidate gear L frame.
type GearLDetection struct {
	Start  int
	FreqHz float64
	Score  float64
	// SNRDB is a calibrated estimate referenced to a 2500 Hz noise bandwidth.
	// Before decode it uses the sync symbols only. SNRValid is false when the
	// estimate was not computed.
	SNRDB    float64
	SNRValid bool
}

type gearLSpectro struct {
	hop  int
	nwin int
	cfo  []float64
	e    [][][gearLNTones]float32
}

func gearLCfoGrid(step float64) []float64 { return mfskCFOGrid(step) }

func gearLBuildSpectro(samples []float64, hop int, cfos []float64) gearLSpectro {
	nwin := 0
	if len(samples) >= gearLSymSamp {
		nwin = (len(samples)-gearLSymSamp)/hop + 1
	}
	sp := gearLSpectro{hop: hop, nwin: nwin, cfo: cfos, e: make([][][gearLNTones]float32, len(cfos))}
	if nwin == 0 {
		return sp
	}
	for ci := range cfos {
		sp.e[ci] = make([][gearLNTones]float32, nwin)
	}
	bank := gearLNewSpecBank()
	row := make([][gearLNTones]float32, len(cfos))
	for w := 0; w < nwin; w++ {
		off := w * hop
		bank.windowNorm(samples[off:off+gearLSymSamp], row)
		for ci := range cfos {
			sp.e[ci][w] = row[ci]
		}
	}
	return sp
}

func gearLSyncScore(sp gearLSpectro, cfoIdx, start int) float64 {
	if start < 0 || sp.hop <= 0 {
		return 0
	}
	var sum float64
	n := 0
	i := 0
	for g := 0; g < 5; g++ {
		for k := 0; k < gearLSyncGroupLen[g]; k++ {
			winStart := start + (gearLSyncGroupPos[g]+k)*gearLSymSamp
			if winStart%sp.hop != 0 {
				return 0
			}
			w := winStart / sp.hop
			if w < 0 || w >= sp.nwin {
				return 0
			}
			sum += float64(sp.e[cfoIdx][w][gearLSyncToneTable[i]])
			n++
			i++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

type gearLPeak struct {
	start  int
	cfoIdx int
	score  float64
}

func gearLFindPeaks(sp gearLSpectro, samples []float64, minScore float64, startLo, startHi int) []gearLPeak {
	need := GearLSamples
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
	var peaks []gearLPeak
	first := startLo
	if rem := first % sp.hop; rem != 0 {
		first += sp.hop - rem
	}
	for start := first; start <= startHi; start += sp.hop {
		bestScore := 0.0
		bestCFO := 0
		for ci := range sp.cfo {
			sc := gearLSyncScore(sp, ci, start)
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
			left = gearLSyncScore(sp, bestCFO, start-sp.hop)
		}
		if start+sp.hop <= startHi {
			right = gearLSyncScore(sp, bestCFO, start+sp.hop)
		}
		if bestScore+1e-9 < left || bestScore+1e-9 < right {
			continue
		}
		peaks = append(peaks, gearLPeak{start: start, cfoIdx: bestCFO, score: bestScore})
	}
	if startHi%sp.hop != 0 && startHi >= startLo {
		bestScore := 0.0
		bestCFO := 0
		for ci, cfo := range sp.cfo {
			sc := gearLScoreExactCFO(samples, startHi, cfo)
			if sc > bestScore {
				bestScore = sc
				bestCFO = ci
			}
		}
		if bestScore >= minScore {
			peaks = append(peaks, gearLPeak{start: startHi, cfoIdx: bestCFO, score: bestScore})
		}
	}
	return peaks
}

func gearLNmsPeaks(peaks []gearLPeak, minDist int) []gearLPeak {
	if len(peaks) == 0 {
		return nil
	}
	used := make([]bool, len(peaks))
	var out []gearLPeak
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

func gearLInStartWindow(start, startLo, startHi, need, nSamp int) bool {
	return start >= startLo && start <= startHi && start >= 0 && start+need <= nSamp
}

func gearLRefinePeakWindow(samples []float64, p gearLPeak, coarseCFO float64, startLo, startHi int) GearLDetection {
	need := GearLSamples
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
		if !gearLInStartWindow(start, startLo, startHi, need, len(samples)) {
			return
		}
		sc := gearLScoreExactCFO(samples, start, cfo)
		if sc > bestScore {
			bestScore = sc
			bestStart = start
			bestCFO = cfo
		}
	}

	for ds := -gearLRefineTimeSpan; ds <= gearLRefineTimeSpan; ds += gearLRefineTimeStep {
		try(p.start+ds, coarseCFO)
	}
	cfoAfterTime := bestCFO
	for df := -gearLRefineCFOSpan; df <= gearLRefineCFOSpan+1e-12; df += gearLRefineCFOStep {
		cfo := cfoAfterTime + df
		if cfo < gearLSearchCFOMin-gearLRefineCFOSpan || cfo > gearLSearchCFOMax+gearLRefineCFOSpan {
			continue
		}
		try(bestStart, cfo)
	}
	startAfterCFO := bestStart
	for ds := -gearLRefineFineSpan; ds <= gearLRefineFineSpan; ds++ {
		try(startAfterCFO+ds, bestCFO)
	}

	d := GearLDetection{
		Start:  bestStart,
		FreqHz: bestCFO,
		Score:  bestScore,
	}
	if gearLInStartWindow(bestStart, 0, len(samples)-need, need, len(samples)) {
		raw := gearLDemodSymbolEnergies(samples, bestStart, gearLTotalSyms, bestCFO, true)
		d.SNRDB, d.SNRValid = gearLEstimateSNR(raw, nil)
	}
	return d
}

func gearLBestPeakInWindow(samples []float64, lo, hi int) (gearLPeak, []float64, bool) {
	need := GearLSamples
	if lo < 0 {
		lo = 0
	}
	maxStart := len(samples) - need
	if hi > maxStart {
		hi = maxStart
	}
	if lo > hi || maxStart < 0 {
		return gearLPeak{}, nil, false
	}
	end := hi + need
	if end > len(samples) {
		end = len(samples)
	}
	slice := samples[lo:end]
	cfos := gearLCfoGrid(gearLCoarseCFOStep)
	sp := gearLBuildSpectro(slice, gearLCoarseHop, cfos)
	best := gearLPeak{score: -1}
	relHi := hi - lo
	consider := func(rel int, sc float64, ci int) {
		if sc > best.score {
			best = gearLPeak{start: lo + rel, cfoIdx: ci, score: sc}
		}
	}
	for rel := 0; rel <= relHi; rel += gearLCoarseHop {
		for ci := range cfos {
			consider(rel, gearLSyncScore(sp, ci, rel), ci)
		}
	}
	if relHi%gearLCoarseHop != 0 {
		// Window edges may sit more than 32 samples past the last hop
		// point. Score the last admissible start with the correlator so
		// refinement can still reach it.
		for ci, cfo := range cfos {
			consider(relHi, gearLScoreExactCFO(samples, lo+relHi, cfo), ci)
		}
	}
	if best.score < 0 {
		return gearLPeak{}, nil, false
	}
	return best, cfos, true
}

func gearLDetectRange(samples []float64, startLo, startHi int, minScore float64) []GearLDetection {
	return gearLDetectRangeRefine(samples, startLo, startHi, startLo, startHi, minScore)
}

func gearLDetectRangeRefine(samples []float64, startLo, startHi, refineLo, refineHi int, minScore float64) []GearLDetection {
	need := GearLSamples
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
	if refineLo < 0 {
		refineLo = 0
	}
	if refineHi > maxStart {
		refineHi = maxStart
	}
	from := startLo
	to := startHi + need
	if to > len(samples) {
		to = len(samples)
	}
	slice := samples[from:to]
	cfos := gearLCfoGrid(gearLCoarseCFOStep)
	sp := gearLBuildSpectro(slice, gearLCoarseHop, cfos)
	relLo, relHi := 0, startHi-from
	peaks := gearLFindPeaks(sp, slice, minScore, relLo, relHi)
	for i := range peaks {
		peaks[i].start += from
	}
	peaks = gearLNmsPeaks(peaks, gearLNmsSymbols*gearLSymSamp)
	var refined []GearLDetection
	for _, p := range peaks {
		d := gearLRefinePeakWindow(samples, p, cfos[p.cfoIdx], refineLo, refineHi)
		if d.Score >= minScore {
			refined = append(refined, d)
		}
	}
	refined = gearLCapDetections(refined, gearLMaxCandidates)
	return refined
}

func gearLCapDetections(dets []GearLDetection, n int) []GearLDetection {
	if len(dets) <= n {
		return dets
	}
	cp := append([]GearLDetection(nil), dets...)
	for i := 0; i < len(cp); i++ {
		for j := i + 1; j < len(cp); j++ {
			if cp[j].Score > cp[i].Score {
				cp[i], cp[j] = cp[j], cp[i]
			}
		}
	}
	cp = gearLNmsDetection(cp, gearLNmsSymbols*gearLSymSamp)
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

func gearLNmsDetection(dets []GearLDetection, minDist int) []GearLDetection {
	if len(dets) == 0 {
		return nil
	}
	used := make([]bool, len(dets))
	var out []GearLDetection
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
func DetectGearL(samples []float64) []GearLDetection {
	if len(samples) < GearLSamples {
		return nil
	}
	maxStart := len(samples) - GearLSamples
	chunk := gearLDetectChunkSeconds * gearLSampleRate
	if maxStart <= chunk {
		return gearLDetectRange(samples, 0, maxStart, GearLIdleThreshold)
	}
	// Overlap consecutive chunks by at least 1 s so a start on a 20 s
	// boundary is interior to at least one chunk. Refinement is allowed
	// to walk past the chunk's own start range.
	overlap := gearLSampleRate
	if nms := gearLNmsSymbols * gearLSymSamp; nms > overlap {
		overlap = nms
	}
	refinePad := gearLRefineTimeSpan + 2*gearLCoarseHop
	step := chunk - overlap
	if step < 1 {
		step = chunk
	}
	var all []GearLDetection
	for lo := 0; lo <= maxStart; lo += step {
		hi := lo + chunk - 1
		if hi > maxStart {
			hi = maxStart
		}
		refineLo := lo - refinePad
		refineHi := hi + refinePad
		all = append(all, gearLDetectRangeRefine(samples, lo, hi, refineLo, refineHi, GearLIdleThreshold)...)
		if hi >= maxStart {
			break
		}
	}
	all = gearLNmsDetection(all, gearLNmsSymbols*gearLSymSamp)
	return gearLCapDetections(all, gearLMaxCandidates)
}

// SearchTimed looks for one gear L frame near expectedStart.
// The search window is ±0.5 s, clamped to starts whose frame is fully
// received. No sync-score threshold is applied; CRC is the only
// accept/reject decision. The returned Result always carries the chosen
// start and frequency offset, even when the CRC fails.
func SearchTimedGearL(samples []float64, expectedStart int) (GearLResult, error) {
	return SearchTimedGearLWithOptions(samples, expectedStart, GearLOptions{})
}

// SearchTimedDetection returns the timed-search start and frequency offset
// without decoding. Tests use this when the CRC may fail.
func gearLSearchTimedDetection(samples []float64, expectedStart int) (GearLDetection, error) {
	need := GearLSamples
	if len(samples) < need {
		return GearLDetection{}, gearLErrTimedWindow
	}
	lo := expectedStart - gearLTimedSearchHalfWindow
	hi := expectedStart + gearLTimedSearchHalfWindow
	p, cfos, ok := gearLBestPeakInWindow(samples, lo, hi)
	if !ok {
		return GearLDetection{}, gearLErrTimedWindow
	}
	if lo < 0 {
		lo = 0
	}
	maxStart := len(samples) - need
	if hi > maxStart {
		hi = maxStart
	}
	return gearLRefinePeakWindow(samples, p, cfos[p.cfoIdx], lo, hi), nil
}
