package fskctrl

const (
	coarseHop              = 32
	coarseCFOStep          = 5.0
	detectMinScoreShort    = 0.1202
	detectMinScoreLong     = 0.1138
	refineTimeSpan         = 32
	maxCandidatesPerLength = 8
	timedSearchHalfWindow  = SampleRate / 2 // 0.5 s
)

// Detection is a candidate slow-control frame.
type Detection struct {
	Length Length
	Start  int
	FreqHz float64
	Score  float64
	// SNRDB is an informational estimate from sync-tone energies.
	// It is not yet calibrated.
	SNRDB float64
}

type spectro struct {
	hop  int
	nwin int
	cfo  []float64
	e    [][][NTones]float32
}

func detectMinScore(length Length) float64 {
	if length == LengthLong {
		return detectMinScoreLong
	}
	return detectMinScoreShort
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
	for ci, cfo := range cfos {
		tab := makeTables(cfo)
		row := make([][NTones]float32, nwin)
		for w := 0; w < nwin; w++ {
			off := w * hop
			var e [NTones]float64
			toneEnergies(samples[off:off+SymSamp], tab, &e)
			normalizeEnergies(&e)
			for k := 0; k < NTones; k++ {
				row[w][k] = float32(e[k])
			}
		}
		sp.e[ci] = row
	}
	return sp
}

func syncScore(sp spectro, cfoIdx, start int, length Length) float64 {
	if start < 0 || sp.hop <= 0 {
		return 0
	}
	var sum float64
	n := 0
	for _, g := range syncGroups(length) {
		for i, tone := range g.tones {
			winStart := start + (g.pos+i)*SymSamp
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

func scoreExact(samples []float64, start int, cfoHz float64, length Length, tab *toneTables) float64 {
	var sum float64
	n := 0
	for _, g := range syncGroups(length) {
		for i, tone := range g.tones {
			off := start + (g.pos+i)*SymSamp
			if off < 0 || off+SymSamp > len(samples) {
				return 0
			}
			var e [NTones]float64
			toneEnergies(samples[off:off+SymSamp], tab, &e)
			normalizeEnergies(&e)
			sum += e[tone]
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

func findPeaks(sp spectro, samples []float64, length Length) []peak {
	need := length.Samples()
	if len(samples) < need || sp.nwin == 0 {
		return nil
	}
	minScore := detectMinScore(length)
	maxStart := len(samples) - need
	var peaks []peak
	for start := 0; start <= maxStart; start += sp.hop {
		bestScore := 0.0
		bestCFO := 0
		for ci := range sp.cfo {
			sc := syncScore(sp, ci, start, length)
			if sc > bestScore {
				bestScore = sc
				bestCFO = ci
			}
		}
		if bestScore < minScore {
			continue
		}
		left, right := 0.0, 0.0
		if start-sp.hop >= 0 {
			left = syncScore(sp, bestCFO, start-sp.hop, length)
		}
		if start+sp.hop <= maxStart {
			right = syncScore(sp, bestCFO, start+sp.hop, length)
		}
		if bestScore+1e-9 < left || bestScore+1e-9 < right {
			continue
		}
		peaks = append(peaks, peak{start: start, cfoIdx: bestCFO, score: bestScore})
	}
	peaks = nmsPeaks(peaks, length.Samples()/2)
	if len(peaks) > maxCandidatesPerLength {
		peaks = peaks[:maxCandidatesPerLength]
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

func refinePeak(samples []float64, p peak, coarseCFO float64, length Length) Detection {
	bestStart := p.start
	bestCFO := coarseCFO
	bestScore := p.score
	need := length.Samples()

	try := func(start int, cfo float64, tab *toneTables) {
		if start < 0 || start+need > len(samples) {
			return
		}
		sc := scoreExact(samples, start, cfo, length, tab)
		if sc > bestScore {
			bestScore = sc
			bestStart = start
			bestCFO = cfo
		}
	}

	tab := makeTables(coarseCFO)
	for ds := -refineTimeSpan; ds <= refineTimeSpan; ds++ {
		try(p.start+ds, coarseCFO, tab)
	}
	for df := -coarseCFOStep; df <= coarseCFOStep; df++ {
		cfo := bestCFO + df
		if cfo < SearchCFOMin-5 || cfo > SearchCFOMax+5 {
			continue
		}
		tab = makeTables(cfo)
		try(bestStart, cfo, tab)
	}
	tab = makeTables(bestCFO)
	for ds := -2; ds <= 2; ds++ {
		try(bestStart+ds, bestCFO, tab)
	}
	const plateau = 1e-4
	lo, hi := bestStart, bestStart
	for s := bestStart - 3; s <= bestStart+3; s++ {
		if s < 0 || s+need > len(samples) {
			continue
		}
		sc := scoreExact(samples, s, bestCFO, length, tab)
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
	bestScore = scoreExact(samples, bestStart, bestCFO, length, tab)

	energies := DemodSymbolEnergies(samples, bestStart, length.TotalSyms(), bestCFO)
	return Detection{
		Length: length,
		Start:  bestStart,
		FreqHz: bestCFO,
		Score:  bestScore,
		SNRDB:  estimateSNR(length, energies),
	}
}

func bestPeakInWindow(samples []float64, length Length, lo, hi int) (peak, []float64, bool) {
	need := length.Samples()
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
	for rel := 0; rel <= relHi; rel += coarseHop {
		for ci := range cfos {
			sc := syncScore(sp, ci, rel, length)
			if sc > best.score {
				best = peak{start: lo + rel, cfoIdx: ci, score: sc}
			}
		}
	}
	if best.score < 0 {
		return peak{}, nil, false
	}
	return best, cfos, true
}

// Detect searches for short and long slow-control frames independently.
func Detect(samples []float64) []Detection {
	if len(samples) < ShortSamples {
		return nil
	}
	cfos := cfoGrid(coarseCFOStep)
	sp := buildSpectro(samples, coarseHop, cfos)
	var out []Detection
	for _, length := range []Length{LengthShort, LengthLong} {
		if len(samples) < length.Samples() {
			continue
		}
		minScore := detectMinScore(length)
		for _, p := range findPeaks(sp, samples, length) {
			d := refinePeak(samples, p, sp.cfo[p.cfoIdx], length)
			if d.Score >= minScore {
				out = append(out, d)
			}
		}
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].Start < out[i].Start || (out[j].Start == out[i].Start && out[j].Length < out[i].Length) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// SearchTimed looks for one frame of the given length near expectedStart.
// The search window is ±0.5 s, clamped to the available samples. No sync-score
// threshold is applied; CRC is the only accept/reject decision.
func SearchTimed(samples []float64, length Length, expectedStart int) (Result, error) {
	if !length.Valid() {
		return Result{}, errInvalidLength
	}
	need := length.Samples()
	if len(samples) < need {
		return Result{}, errTimedWindow
	}
	lo := expectedStart - timedSearchHalfWindow
	hi := expectedStart + timedSearchHalfWindow
	p, cfos, ok := bestPeakInWindow(samples, length, lo, hi)
	if !ok {
		return Result{}, errTimedWindow
	}
	d := refinePeak(samples, p, cfos[p.cfoIdx], length)
	return DecodeAt(samples, d)
}
