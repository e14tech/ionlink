package fskfast

import "fmt"

// Detection is a candidate fast control frame.
type Detection struct {
	Type   Type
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
	e    [][][]float32 // [cfo][window][tone]
}

func buildSpectro(samples []float64, s *spec, cfos []float64) spectro {
	hop := s.coarseHop
	nwin := 0
	if len(samples) >= s.symSamp {
		nwin = (len(samples)-s.symSamp)/hop + 1
	}
	sp := spectro{hop: hop, nwin: nwin, cfo: cfos, e: make([][][]float32, len(cfos))}
	if nwin == 0 {
		return sp
	}
	for ci := range cfos {
		sp.e[ci] = make([][]float32, nwin)
		for w := 0; w < nwin; w++ {
			sp.e[ci][w] = make([]float32, s.nTones)
		}
	}
	bank := newSpecBank(s, cfos)
	for w := 0; w < nwin; w++ {
		off := w * hop
		bank.fillNorm(samples[off : off+s.symSamp])
		for ci := range cfos {
			base := ci * s.nTones
			copy(sp.e[ci][w], bank.normed[base:base+s.nTones])
		}
	}
	return sp
}

func syncScore(sp spectro, s *spec, cfoIdx, start int) float64 {
	if start < 0 || sp.hop <= 0 {
		return 0
	}
	var sum float64
	n := 0
	for _, g := range s.syncGroups {
		for i, tone := range g.tones {
			winStart := start + (g.pos+i)*s.symSamp
			if winStart%sp.hop != 0 {
				return 0
			}
			w := winStart / sp.hop
			if w < 0 || w >= sp.nwin {
				return 0
			}
			sum += float64(sp.e[cfoIdx][w][tone])
			n++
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

func findPeaks(sp spectro, samples []float64, s *spec, minScore float64, startLo, startHi int) []peak {
	need := s.samples()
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
	var peaks []peak
	first := startLo
	if rem := first % sp.hop; rem != 0 {
		first += sp.hop - rem
	}
	for start := first; start <= startHi; start += sp.hop {
		bestScore := 0.0
		bestCFO := 0
		for ci := range sp.cfo {
			sc := syncScore(sp, s, ci, start)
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
			left = syncScore(sp, s, bestCFO, start-sp.hop)
		}
		if start+sp.hop <= startHi {
			right = syncScore(sp, s, bestCFO, start+sp.hop)
		}
		if bestScore+1e-9 < left || bestScore+1e-9 < right {
			continue
		}
		peaks = append(peaks, peak{start: start, cfoIdx: bestCFO, score: bestScore})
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
			if d < minDist {
				used[i] = true
			}
		}
	}
	return out
}

func inStartWindow(start, startLo, startHi, need, nSamp int) bool {
	return start >= startLo && start <= startHi && start >= 0 && start+need <= nSamp
}

func clampCFO(cfo, lo, hi float64) float64 {
	if cfo < lo {
		return lo
	}
	if cfo > hi {
		return hi
	}
	return cfo
}

func refinePeakWindow(samples []float64, s *spec, p peak, coarseCFO float64, startLo, startHi int, withSNR bool, cfoLo, cfoHi float64) Detection {
	need := s.samples()
	if startLo < 0 {
		startLo = 0
	}
	maxStart := len(samples) - need
	if startHi > maxStart {
		startHi = maxStart
	}
	bestStart := p.start
	bestCFO := clampCFO(coarseCFO, cfoLo, cfoHi)
	bestScore := p.score

	try := func(start int, cfo float64) {
		if !inStartWindow(start, startLo, startHi, need, len(samples)) {
			return
		}
		if cfo < cfoLo-1e-12 || cfo > cfoHi+1e-12 {
			return
		}
		sc := scoreExact(samples, start, s, cfo)
		if sc > bestScore {
			bestScore = sc
			bestStart = start
			bestCFO = cfo
		}
	}

	for ds := -s.refineTimeSpan; ds <= s.refineTimeSpan; ds += s.refineTimeStep {
		try(p.start+ds, bestCFO)
	}
	cfoAfterTime := bestCFO
	for df := -s.refineCFOSpan; df <= s.refineCFOSpan+1e-12; df += refineCFOStep {
		cfo := cfoAfterTime + df
		if cfo < searchCFOMin-s.refineCFOSpan || cfo > searchCFOMax+s.refineCFOSpan {
			continue
		}
		try(bestStart, cfo)
	}
	startAfterCFO := bestStart
	for ds := -s.refineFineSpan; ds <= s.refineFineSpan; ds++ {
		try(startAfterCFO+ds, bestCFO)
	}

	d := Detection{
		Type:   s.typ,
		Start:  bestStart,
		FreqHz: bestCFO,
		Score:  bestScore,
	}
	if withSNR && inStartWindow(bestStart, 0, len(samples)-need, need, len(samples)) {
		raw := demodEnergies(samples, bestStart, s, bestCFO, true)
		d.SNRDB, d.SNRValid = estimateSNR(s, raw, nil)
	}
	return d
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

func detectTypeRange(samples []float64, t Type, startLo, startHi int, minScore float64, applyThreshold bool) []Detection {
	s := specOf(t)
	if s == nil || !samplesUsable(samples) {
		return nil
	}
	need := s.samples()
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
	cfos := cfoGrid(s.coarseCFOStep)
	sp := buildSpectro(slice, s, cfos)
	relLo, relHi := 0, startHi-from
	thresh := minScore
	if !applyThreshold {
		thresh = -1
	}
	peaks := findPeaks(sp, slice, s, thresh, relLo, relHi)
	for i := range peaks {
		peaks[i].start += from
	}
	if applyThreshold {
		peaks = nmsPeaks(peaks, need/2)
	}
	var refined []Detection
	for _, p := range peaks {
		d := refinePeakWindow(samples, s, p, sp.cfo[p.cfoIdx], startLo, startHi, true, searchCFOMin, searchCFOMax)
		if !applyThreshold || d.Score >= minScore {
			refined = append(refined, d)
		}
	}
	if applyThreshold {
		refined = capDetections(refined, maxCandidates)
	}
	return refined
}

// DetectType searches for one fast frame type. At most 8 candidates are kept.
func DetectType(samples []float64, t Type) []Detection {
	s := specOf(t)
	if s == nil {
		return nil
	}
	return detectTypeRange(samples, t, 0, len(samples)-s.samples(), s.idleThreshold, true)
}

// Detect searches independently for every fast frame type.
func Detect(samples []float64) []Detection {
	var out []Detection
	for _, t := range AllTypes {
		out = append(out, DetectType(samples, t)...)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].Start < out[i].Start || (out[j].Start == out[i].Start && out[j].Type < out[i].Type) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func freqWindowBounds(opt Options) (lo, hi, center float64, err error) {
	lo, hi, center = searchCFOMin, searchCFOMax, 0
	if !opt.FreqWindow {
		return lo, hi, center, nil
	}
	if !finite(opt.FreqCenterHz) || !finite(opt.FreqHalfWidthHz) {
		return 0, 0, 0, fmt.Errorf("invalid frequency window")
	}
	if opt.FreqHalfWidthHz < 0 {
		return 0, 0, 0, fmt.Errorf("invalid frequency window")
	}
	lo = opt.FreqCenterHz - opt.FreqHalfWidthHz
	hi = opt.FreqCenterHz + opt.FreqHalfWidthHz
	if lo < searchCFOMin {
		lo = searchCFOMin
	}
	if hi > searchCFOMax {
		hi = searchCFOMax
	}
	if lo > hi {
		return 0, 0, 0, fmt.Errorf("invalid frequency window")
	}
	center = clampCFO(opt.FreqCenterHz, lo, hi)
	return lo, hi, center, nil
}

func bestPeakInWindow(samples []float64, s *spec, lo, hi int, cfos []float64) (peak, []float64, bool) {
	need := s.samples()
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
	sp := buildSpectro(slice, s, cfos)
	best := peak{score: -1}
	relHi := hi - lo
	consider := func(rel int, sc float64, ci int) {
		if sc > best.score {
			best = peak{start: lo + rel, cfoIdx: ci, score: sc}
		}
	}
	for rel := 0; rel <= relHi; rel += s.coarseHop {
		for ci := range sp.cfo {
			consider(rel, syncScore(sp, s, ci, rel), ci)
		}
	}
	if relHi%s.coarseHop != 0 {
		for ci, cfo := range sp.cfo {
			consider(relHi, scoreExact(samples, lo+relHi, s, cfo), ci)
		}
	}
	if best.score < 0 {
		return peak{}, nil, false
	}
	return best, sp.cfo, true
}

func searchTimedDetection(samples []float64, t Type, expectedStart int, opt Options) (Detection, error) {
	s := specOf(t)
	if s == nil {
		return Detection{}, errInvalidType(t)
	}
	if opt.FilterSession && (opt.Session < 0 || opt.Session > 255) {
		return Detection{}, fmt.Errorf("invalid session filter")
	}
	cfoLo, cfoHi, center, err := freqWindowBounds(opt)
	if err != nil {
		return Detection{}, err
	}
	need := s.samples()
	if !samplesUsable(samples) || len(samples) < need {
		return Detection{}, fmt.Errorf("timed search window is empty")
	}
	lo := expectedStart - timedHalfWindow
	hi := expectedStart + timedHalfWindow
	var cfos []float64
	if opt.FreqWindow {
		cfos = cfoGridRange(cfoLo, cfoHi, s.coarseCFOStep, center, true)
	} else {
		cfos = cfoGrid(s.coarseCFOStep)
	}
	if len(cfos) == 0 {
		return Detection{}, fmt.Errorf("invalid frequency window")
	}
	p, used, ok := bestPeakInWindow(samples, s, lo, hi, cfos)
	if !ok {
		return Detection{}, fmt.Errorf("timed search window is empty")
	}
	d := refinePeakWindow(samples, s, p, used[p.cfoIdx], lo, hi, true, cfoLo, cfoHi)
	return d, nil
}

func sessionAllowed(opt Options, t Type, payload []byte) bool {
	if !opt.FilterSession {
		return true
	}
	return payloadSessionFor(t, payload) == opt.Session
}
