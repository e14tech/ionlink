package fskctrl

const (
	coarseHop              = 32
	coarseCFOStep          = 5.0
	detectMinScoreShort    = 0.1202
	detectMinScoreLong     = 0.1138
	refineTimeSpan         = 32
	maxCandidatesPerLength = 8
	detectCapWindow        = 30 * SampleRate // cap applies per 30 s of audio
	timedSearchHalfWindow  = SampleRate / 2  // 0.5 s
)

// Detection is a candidate slow-control frame.
type Detection struct {
	Length Length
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
	return refinePeakWindow(samples, p, coarseCFO, length, 0, len(samples)-length.Samples())
}

func refinePeakWindow(samples []float64, p peak, coarseCFO float64, length Length, startLo, startHi int) Detection {
	need := length.Samples()
	if startLo < 0 {
		startLo = 0
	}
	maxStart := len(samples) - need
	if startHi > maxStart {
		startHi = maxStart
	}
	scoreFn := func(start int, tab *toneTables) float64 {
		return scoreExact(samples, start, 0, length, tab)
	}
	bestStart, bestCFO, bestScore := refineGeneric(samples, p.start, coarseCFO, p.score, need, startLo, startHi, scoreFn)
	raw := DemodSymbolEnergiesSNR(samples, bestStart, length.TotalSyms(), bestCFO)
	snr, valid := estimateSNR(length, raw, nil)
	return Detection{
		Length:   length,
		Start:    bestStart,
		FreqHz:   bestCFO,
		Score:    bestScore,
		SNRDB:    snr,
		SNRValid: valid,
	}
}

func refineGeneric(samples []float64, start0 int, coarseCFO, score0 float64, need, startLo, startHi int, scoreFn func(start int, tab *toneTables) float64) (int, float64, float64) {
	bestStart := start0
	bestCFO := coarseCFO
	bestScore := score0

	inWindow := func(start int) bool {
		return start >= startLo && start <= startHi && start >= 0 && start+need <= len(samples)
	}
	try := func(start int, cfo float64, tab *toneTables) {
		if !inWindow(start) {
			return
		}
		sc := scoreFn(start, tab)
		if sc > bestScore {
			bestScore = sc
			bestStart = start
			bestCFO = cfo
		}
	}

	tab := makeTables(coarseCFO)
	for ds := -refineTimeSpan; ds <= refineTimeSpan; ds++ {
		try(start0+ds, coarseCFO, tab)
	}
	for df := -coarseCFOStep; df <= coarseCFOStep; df++ {
		cfo := coarseCFO + df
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
		if !inWindow(s) {
			continue
		}
		sc := scoreFn(s, tab)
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
	bestScore = scoreFn(bestStart, tab)
	return bestStart, bestCFO, bestScore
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
// At most 8 candidates per length are kept in each 30 s of audio, so a long
// recording does not lose later frames to a whole-buffer cap.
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
		var refined []Detection
		for _, p := range findPeaks(sp, samples, length) {
			d := refinePeak(samples, p, sp.cfo[p.cfoIdx], length)
			if d.Score >= minScore {
				refined = append(refined, d)
			}
		}
		out = append(out, capDetectionsPerWindow(refined)...)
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
	d := refinePeakWindow(samples, p, cfos[p.cfoIdx], length, lo, hi)
	return DecodeAt(samples, d)
}

func capDetectionsPerWindow(dets []Detection) []Detection {
	if len(dets) <= maxCandidatesPerLength {
		return dets
	}
	type item struct {
		d Detection
		i int
	}
	bins := map[int][]item{}
	order := make([]int, 0)
	for i, d := range dets {
		bin := 0
		if d.Start > 0 {
			bin = d.Start / detectCapWindow
		}
		if _, ok := bins[bin]; !ok {
			order = append(order, bin)
		}
		bins[bin] = append(bins[bin], item{d: d, i: i})
	}
	keep := make([]bool, len(dets))
	for _, bin := range order {
		items := bins[bin]
		for i := 0; i < len(items); i++ {
			for j := i + 1; j < len(items); j++ {
				if items[j].d.Score > items[i].d.Score {
					items[i], items[j] = items[j], items[i]
				}
			}
		}
		n := maxCandidatesPerLength
		if n > len(items) {
			n = len(items)
		}
		for k := 0; k < n; k++ {
			keep[items[k].i] = true
		}
	}
	out := make([]Detection, 0, len(dets))
	for i, d := range dets {
		if keep[i] {
			out = append(out, d)
		}
	}
	return out
}
