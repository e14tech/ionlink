package fastofdm

import (
	"fmt"

	"github.com/e14tech/ionlink/internal/dsp"
)

// Detection is a candidate fast OFDM reply.
type Detection struct {
	Type     Type
	Start    int
	FreqHz   float64
	Score    float64
	SNRDB    float64
	SNRValid bool
}

type peak struct {
	start int
	cfo   float64
	score float64
}

func findPeaks(samples []float64, startLo, startHi int, minScore float64, cfos []float64) []peak {
	need := preambleSamples
	if len(samples) < need || startLo > startHi {
		return nil
	}
	if startLo < 0 {
		startLo = 0
	}
	maxPreamble := len(samples) - need
	if startHi > maxPreamble {
		startHi = maxPreamble
	}
	if startLo > startHi {
		return nil
	}
	bestScore := make([]float64, startHi-startLo+1)
	bestCFO := make([]float64, startHi-startLo+1)
	for i := range bestScore {
		bestScore[i] = -1
	}
	analytic := dsp.Hilbert(samples)
	for _, cfo := range cfos {
		sc := coarseCorrScores(analytic, cfo)
		if sc == nil {
			continue
		}
		for i, v := range sc {
			start := i * coarseDecim
			if start < startLo || start > startHi {
				continue
			}
			if v > bestScore[start-startLo] {
				bestScore[start-startLo] = v
				bestCFO[start-startLo] = cfo
			}
		}
	}
	var peaks []peak
	first := startLo
	if rem := first % coarseDecim; rem != 0 {
		first += coarseDecim - rem
	}
	for start := first; start <= startHi; start += coarseDecim {
		sc := bestScore[start-startLo]
		if sc < minScore {
			continue
		}
		left, right := -1.0, -1.0
		if start-coarseDecim >= startLo {
			left = bestScore[start-coarseDecim-startLo]
		}
		if start+coarseDecim <= startHi {
			right = bestScore[start+coarseDecim-startLo]
		}
		if sc+1e-12 < left || sc+1e-12 < right {
			continue
		}
		peaks = append(peaks, peak{start: start, cfo: bestCFO[start-startLo], score: sc})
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

func resolveIntegerCFO(samples []float64, start int, cfo float64, cfoLo, cfoHi float64) float64 {
	best := clampCFO(cfo, cfoLo, cfoHi)
	bestScore := scoreExact(samples, start, best)
	for _, df := range []float64{-phaseWrapHz, phaseWrapHz, -binHz, binHz} {
		cand := cfo + df
		if cand < cfoLo-1e-12 || cand > cfoHi+1e-12 {
			continue
		}
		sc := scoreExact(samples, start, cand)
		if sc > bestScore {
			bestScore = sc
			best = cand
		}
	}
	return best
}

func refinePeak(samples []float64, s *spec, p peak, startLo, startHi int, withSNR bool, cfoLo, cfoHi float64) Detection {
	need := s.samples()
	if startLo < 0 {
		startLo = 0
	}
	maxStart := len(samples) - need
	if startHi > maxStart {
		startHi = maxStart
	}
	bestStart := p.start
	bestCFO := resolveIntegerCFO(samples, p.start, p.cfo, cfoLo, cfoHi)
	bestScore := scoreExact(samples, bestStart, bestCFO)

	try := func(start int, cfo float64) {
		if !inStartWindow(start, startLo, startHi, need, len(samples)) {
			return
		}
		if cfo < cfoLo-1e-12 || cfo > cfoHi+1e-12 {
			return
		}
		sc := scoreExact(samples, start, cfo)
		if sc > bestScore {
			bestScore = sc
			bestStart = start
			bestCFO = cfo
		}
	}

	for ds := -coarseDecim; ds <= coarseDecim; ds++ {
		try(p.start+ds, bestCFO)
	}
	cfo0 := bestCFO
	for df := -coarseCFOStep; df <= coarseCFOStep+1e-12; df += refineCFOStep {
		try(bestStart, cfo0+df)
	}
	start0 := bestStart
	for ds := -2; ds <= 2; ds++ {
		try(start0+ds, bestCFO)
	}

	d := Detection{
		Type:   s.typ,
		Start:  bestStart,
		FreqHz: bestCFO,
		Score:  bestScore,
	}
	if withSNR && inStartWindow(bestStart, 0, len(samples)-need, need, len(samples)) {
		d.SNRDB, d.SNRValid = estimateSNR(samples, d)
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
	cp = cp[:n]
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
	thresh := minScore
	if !applyThreshold {
		thresh = -1
	}
	cfos := cfoGrid(coarseCFOStep)
	peaks := findPeaks(samples, startLo, startHi, thresh, cfos)
	if applyThreshold {
		peaks = nmsPeaks(peaks, need/2)
	}
	var refined []Detection
	for _, p := range peaks {
		d := refinePeak(samples, s, p, startLo, startHi, true, searchCFOMin, searchCFOMax)
		if !applyThreshold || d.Score >= minScore {
			refined = append(refined, d)
		}
	}
	if applyThreshold {
		refined = capDetections(refined, maxCandidates)
	}
	return refined
}

// DetectType searches for one OFDM reply type. At most 8 candidates are kept.
func DetectType(samples []float64, t Type) []Detection {
	s := specOf(t)
	if s == nil {
		return nil
	}
	return detectTypeRange(samples, t, 0, len(samples)-s.samples(), IdleThreshold(t), true)
}

// Detect searches independently for every OFDM reply type.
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

func bestPeakInWindow(samples []float64, s *spec, lo, hi int, cfos []float64) (peak, bool) {
	need := s.samples()
	if lo < 0 {
		lo = 0
	}
	maxStart := len(samples) - need
	if hi > maxStart {
		hi = maxStart
	}
	if lo > hi || maxStart < 0 {
		return peak{}, false
	}
	best := peak{score: -1}
	analytic := dsp.Hilbert(samples)
	for _, cfo := range cfos {
		sc := coarseCorrScores(analytic, cfo)
		if sc == nil {
			continue
		}
		for i, v := range sc {
			start := i * coarseDecim
			if start < lo || start > hi {
				continue
			}
			if v > best.score {
				best = peak{start: start, cfo: cfo, score: v}
			}
		}
	}
	if best.score < 0 {
		return peak{}, false
	}
	return best, true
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
		cfos = cfoGridRange(cfoLo, cfoHi, coarseCFOStep, center, true)
	} else {
		cfos = cfoGrid(coarseCFOStep)
	}
	if len(cfos) == 0 {
		return Detection{}, fmt.Errorf("invalid frequency window")
	}
	p, ok := bestPeakInWindow(samples, s, lo, hi, cfos)
	if !ok {
		return Detection{}, fmt.Errorf("timed search window is empty")
	}
	d := refinePeak(samples, s, p, lo, hi, true, cfoLo, cfoHi)
	return d, nil
}

func sessionAllowed(opt Options, payload []byte) bool {
	if !opt.FilterSession {
		return true
	}
	return payloadSession(payload) == opt.Session
}
