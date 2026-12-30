package fskctrl

import "math"

// Sliding correlators for exhaustive time refinement. Each 384-sample
// window is initialised once, then advanced one sample at a time. The
// recurrence matches a fresh correlator to floating-point noise, so the
// search still visits every start the previous exhaustive loop visited.

type slideCorr struct {
	re, im [NTones]float64
}

type slideBank struct {
	rotR, rotI [NTones]float64 // exp(-j w)
	inR, inI   [NTones]float64 // exp(+j w (N-1))
}

func newSlideBank(cfoHz float64) slideBank {
	var b slideBank
	for k := 0; k < NTones; k++ {
		w := 2 * math.Pi * ToneHz(k, cfoHz) / float64(SampleRate)
		b.rotR[k] = math.Cos(w)
		b.rotI[k] = -math.Sin(w)
		ang := w * float64(SymSamp-1)
		b.inR[k] = math.Cos(ang)
		b.inI[k] = math.Sin(ang)
	}
	return b
}

func initSlideCorr(seg []float64, tab *toneTables) slideCorr {
	var w slideCorr
	for k := 0; k < NTones; k++ {
		var re, im float64
		c := tab.cos[k][:]
		s := tab.sin[k][:]
		for n := 0; n < SymSamp; n++ {
			x := seg[n]
			re += x * c[n]
			im += x * s[n]
		}
		w.re[k] = re
		w.im[k] = im
	}
	return w
}

func (b slideBank) step(w *slideCorr, xOut, xIn float64) {
	for k := 0; k < NTones; k++ {
		re := w.re[k] - xOut
		im := w.im[k]
		nr := re*b.rotR[k] - im*b.rotI[k]
		ni := re*b.rotI[k] + im*b.rotR[k]
		nr += xIn * b.inR[k]
		ni += xIn * b.inI[k]
		w.re[k] = nr
		w.im[k] = ni
	}
}

func scoreSlideCorr(wins []slideCorr, tones []int) float64 {
	var sum float64
	for i := range wins {
		var e [NTones]float64
		for k := 0; k < NTones; k++ {
			e[k] = wins[i].re[k]*wins[i].re[k] + wins[i].im[k]*wins[i].im[k]
		}
		sum += expectedToneShare(&e, tones[i])
	}
	if len(wins) == 0 {
		return 0
	}
	return sum / float64(len(wins))
}

func groupWindows(groups []syncGroup) (offs []int, tones []int) {
	for _, g := range groups {
		for i, tone := range g.tones {
			offs = append(offs, (g.pos+i)*SymSamp)
			tones = append(tones, tone)
		}
	}
	return offs, tones
}

func slideTimeScores(samples []float64, first, last int, cfo float64, groups []syncGroup, dst []float64) bool {
	if first < 0 || last < first {
		return false
	}
	offs, tones := groupWindows(groups)
	if len(offs) == 0 {
		return false
	}
	needEnd := last + offs[len(offs)-1] + SymSamp
	if needEnd > len(samples) {
		return false
	}
	tab := makeTables(cfo)
	bank := newSlideBank(cfo)
	wins := make([]slideCorr, len(offs))
	for i, off := range offs {
		st := first + off
		wins[i] = initSlideCorr(samples[st:st+SymSamp], tab)
	}
	for start := first; start <= last; start++ {
		dst[start-first] = scoreSlideCorr(wins, tones)
		if start == last {
			break
		}
		for i, off := range offs {
			st := start + off
			bank.step(&wins[i], samples[st], samples[st+SymSamp])
		}
	}
	return true
}

// refineGroups searches time and frequency around a coarse peak.
// Time stays exhaustive over ±refineTimeSpan so every start the previous
// search visited is still scored; sliding correlators make that cheap.
// Frequency is searched coarsely at 2 Hz, then finely at 1 Hz.
func refineGroups(samples []float64, start0 int, coarseCFO, score0 float64, need, startLo, startHi int, groups []syncGroup) (int, float64, float64) {
	bestStart := start0
	bestCFO := coarseCFO
	bestScore := score0

	inWindow := func(start int) bool {
		return start >= startLo && start <= startHi && start >= 0 && start+need <= len(samples)
	}

	tryExact := func(start int, cfo float64, tab *toneTables) {
		if !inWindow(start) {
			return
		}
		sc := groupsScoreExact(samples, start, tab, groups)
		if sc > bestScore {
			bestScore = sc
			bestStart = start
			bestCFO = cfo
		}
	}

	timeLo := start0 - refineTimeSpan
	timeHi := start0 + refineTimeSpan
	if timeLo < startLo {
		timeLo = startLo
	}
	if timeHi > startHi {
		timeHi = startHi
	}
	if timeLo < 0 {
		timeLo = 0
	}
	maxStart := len(samples) - need
	if timeHi > maxStart {
		timeHi = maxStart
	}

	usedSlide := false
	if timeLo <= timeHi {
		scores := make([]float64, timeHi-timeLo+1)
		if slideTimeScores(samples, timeLo, timeHi, coarseCFO, groups, scores) {
			usedSlide = true
			for start := timeLo; start <= timeHi; start++ {
				if !inWindow(start) {
					continue
				}
				sc := scores[start-timeLo]
				if sc > bestScore {
					bestScore = sc
					bestStart = start
					bestCFO = coarseCFO
				}
			}
		}
	}
	if !usedSlide {
		tab := makeTables(coarseCFO)
		for ds := -refineTimeSpan; ds <= refineTimeSpan; ds++ {
			tryExact(start0+ds, coarseCFO, tab)
		}
	}

	tryCFO := func(cfo float64) {
		if cfo < SearchCFOMin-5 || cfo > SearchCFOMax+5 {
			return
		}
		tryExact(bestStart, cfo, makeTables(cfo))
	}
	for df := -coarseCFOStep; df <= coarseCFOStep; df += 2 {
		tryCFO(coarseCFO + df)
	}
	tryCFO(bestCFO - 1)
	tryCFO(bestCFO + 1)

	fineLo := bestStart - 3
	fineHi := bestStart + 3
	if fineLo < startLo {
		fineLo = startLo
	}
	if fineHi > startHi {
		fineHi = startHi
	}
	if fineLo < 0 {
		fineLo = 0
	}
	if fineHi > maxStart {
		fineHi = maxStart
	}
	fineScores := make([]float64, 0)
	usedFineSlide := false
	if fineLo <= fineHi {
		fineScores = make([]float64, fineHi-fineLo+1)
		usedFineSlide = slideTimeScores(samples, fineLo, fineHi, bestCFO, groups, fineScores)
	}
	scoreFine := func(s int) (float64, bool) {
		if !inWindow(s) {
			return 0, false
		}
		if usedFineSlide && s >= fineLo && s <= fineHi {
			return fineScores[s-fineLo], true
		}
		return groupsScoreExact(samples, s, makeTables(bestCFO), groups), true
	}
	for ds := -2; ds <= 2; ds++ {
		s := bestStart + ds
		sc, ok := scoreFine(s)
		if ok && sc > bestScore {
			bestScore = sc
			bestStart = s
		}
	}

	const plateau = 1e-4
	lo, hi := bestStart, bestStart
	for s := bestStart - 3; s <= bestStart+3; s++ {
		sc, ok := scoreFine(s)
		if !ok {
			continue
		}
		if sc+plateau >= bestScore {
			if s < lo {
				lo = s
			}
			if s > hi {
				hi = s
			}
		}
	}
	bestStart = (lo + hi) / 2
	if bestStart < startLo {
		bestStart = startLo
	}
	if bestStart > startHi {
		bestStart = startHi
	}
	if inWindow(bestStart) {
		bestScore = groupsScoreExact(samples, bestStart, makeTables(bestCFO), groups)
	}
	return bestStart, bestCFO, bestScore
}
