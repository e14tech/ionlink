package phy

import (
	"errors"
	"fmt"
	"math"
)

func fskCtrlRaisedCosine(u float64) float64 { return mfskRaisedCosine(u) }

func fskCtrlFadeGain(n, total int) float64 { return mfskFadeGain(n, total) }

func fskCtrlInstFreq(tones []int, n int, cfoHz float64) float64 {
	return mfskInstFreq(mfskCtrl, tones, n, cfoHz)
}

// ModulateTones generates CPFSK audio for a tone sequence. cfoHz shifts every tone.
func fskCtrlModulateTones(tones []int, cfoHz float64) []float64 {
	return mfskModulateTones(mfskCtrl, tones, cfoHz)
}

// Modulate encodes payload bits and returns CPFSK samples.
func ModulateFSKCtrl(length FSKCtrlLength, payload []byte) ([]float64, error) {
	ch, err := fskCtrlEncodeChain(length, payload)
	if err != nil {
		return nil, err
	}
	return fskCtrlModulateTones(ch.Tones, 0), nil
}

type fskCtrlToneTables = mfskToneTables

// hannWin is the periodic Hann window used by the SNR estimator.
// It is filled once at init and never mutated afterwards.
var fskCtrlHannWin []float64

// cachedToneTables holds correlator tables for integer CFOs in [-65, 65].
// Index i stores CFO i-65. Filled once at init and never mutated afterwards.
var fskCtrlCachedToneTables [131]*fskCtrlToneTables

func init() {
	if mfskCtrl.hann == nil {
		mfskCtrl.hann = mfskHannWindow(mfskCtrl.symSamp)
	}
	fskCtrlHannWin = mfskCtrl.hann
	for cfo := -65; cfo <= 65; cfo++ {
		fskCtrlCachedToneTables[cfo+65] = fskCtrlBuildTables(float64(cfo))
	}
}

func fskCtrlMakeTables(cfoHz float64) *fskCtrlToneTables {
	if cfoHz == math.Trunc(cfoHz) {
		i := int(cfoHz)
		if i >= -65 && i <= 65 {
			return fskCtrlCachedToneTables[i+65]
		}
	}
	return fskCtrlBuildTables(cfoHz)
}

func fskCtrlBuildTables(cfoHz float64) *fskCtrlToneTables { return mfskBuildTables(mfskCtrl, cfoHz) }

func fskCtrlHannPeriodic(n int) float64 {
	return fskCtrlHannWin[n]
}

func fskCtrlToneEnergiesHann(seg []float64, tab *fskCtrlToneTables, out *[fskCtrlNTones]float64) {
	mfskToneEnergiesHann(seg, tab, fskCtrlHannWin, out[:])
}

func fskCtrlToneEnergies(seg []float64, tab *fskCtrlToneTables, out *[fskCtrlNTones]float64) {
	mfskToneEnergies(seg, tab, fskCtrlSymSamp, out[:])
}

func fskCtrlNormalizeEnergies(e *[fskCtrlNTones]float64) { mfskNormalizeEnergies(e[:]) }

func fskCtrlSymbolSoftBits(norm *[fskCtrlNTones]float64) [4]float64 {
	var llr [4]float64
	mfskSymbolSoftBits(norm[:], 4, llr[:])
	return llr
}

func fskCtrlHardTone(norm *[fskCtrlNTones]float64) int { return mfskHardTone(norm[:]) }

// DemodSymbolEnergies returns per-symbol normalized 16-tone energies.
func fskCtrlDemodSymbolEnergies(samples []float64, start int, nsym int, cfoHz float64) [][fskCtrlNTones]float64 {
	raw := fskCtrlDemodSymbolEnergiesRaw(samples, start, nsym, cfoHz)
	for s := range raw {
		fskCtrlNormalizeEnergies(&raw[s])
	}
	return raw
}

// DemodSymbolEnergiesRaw returns per-symbol un-normalized 16-tone energies.
func fskCtrlDemodSymbolEnergiesRaw(samples []float64, start int, nsym int, cfoHz float64) [][fskCtrlNTones]float64 {
	return fskCtrlDemodEnergies(samples, start, nsym, cfoHz, false)
}

// DemodSymbolEnergiesSNR returns un-normalized tone energies with a periodic
// Hann window. Used only by the SNR estimate.
func fskCtrlDemodSymbolEnergiesSNR(samples []float64, start int, nsym int, cfoHz float64) [][fskCtrlNTones]float64 {
	return fskCtrlDemodEnergies(samples, start, nsym, cfoHz, true)
}

func fskCtrlDemodEnergies(samples []float64, start int, nsym int, cfoHz float64, hann bool) [][fskCtrlNTones]float64 {
	tab := fskCtrlMakeTables(cfoHz)
	out := make([][fskCtrlNTones]float64, nsym)
	for s := 0; s < nsym; s++ {
		off := start + s*fskCtrlSymSamp
		if off < 0 || off+fskCtrlSymSamp > len(samples) {
			break
		}
		var e [fskCtrlNTones]float64
		if hann {
			fskCtrlToneEnergiesHann(samples[off:off+fskCtrlSymSamp], tab, &e)
		} else {
			fskCtrlToneEnergies(samples[off:off+fskCtrlSymSamp], tab, &e)
		}
		out[s] = e
	}
	return out
}

func fskCtrlDataSoftFromEnergies(length FSKCtrlLength, energies [][fskCtrlNTones]float64) []float64 {
	pos := fskCtrlDataPositions(length)
	soft := make([]float64, length.CodedBits())
	for i, p := range pos {
		llr := fskCtrlSymbolSoftBits(&energies[p])
		copy(soft[i*4:], llr[:])
	}
	return soft
}

// Incremental spectrogram: one CZT per 384-sample window on the 32-sample
// grid, covering every coarse tone+CFO bin. Energies match the correlator
// used by the batch detector, then stored as float32 after per-symbol
// normalization.

const (
	fskCtrlCztDFHz = 1.25
)

type fskCtrlSpecBank struct{ mfskSpecBank }

func fskCtrlNewSpecBank() *fskCtrlSpecBank {
	return &fskCtrlSpecBank{*mfskNewSpecBank(mfskCtrl, fskCtrlCoarseCFOStep)}
}

func (b *fskCtrlSpecBank) windowNorm(seg []float64, dst [][fskCtrlNTones]float32) {
	b.fillNorm(seg)
	for ci := 0; ci < b.nCFO; ci++ {
		base := ci * fskCtrlNTones
		for k := 0; k < fskCtrlNTones; k++ {
			dst[ci][k] = b.normed[base+k]
		}
	}
}

const (
	fskCtrlStartGroupSyms       = 24
	fskCtrlStartGroupSamples    = fskCtrlStartGroupSyms * fskCtrlSymSamp
	fskCtrlStartMinScoreShort   = 0.1553
	fskCtrlStartMinScoreLong    = 0.1477
	fskCtrlSameFrameSamples     = 192
	fskCtrlMiddleCheckSymbolEnd = 148 // symbols 124-147 received
	fskCtrlMiddleRecenterTime   = 64
	fskCtrlMiddleRecenterCFO    = 5.0
	fskCtrlArrivingLookahead    = 1184 // 0.1 s, used to confirm a start-group local max
)

func fskCtrlStartMinScore(length FSKCtrlLength) float64 {
	if length == FSKCtrlLengthLong {
		return fskCtrlStartMinScoreLong
	}
	return fskCtrlStartMinScoreShort
}

func fskCtrlStartGroupScoreExact(samples []float64, start int, length FSKCtrlLength, tab *fskCtrlToneTables) float64 {
	return fskCtrlGroupsScoreExact(samples, start, tab, []fskCtrlSyncGroup{fskCtrlSyncGroups(length)[0]})
}

func fskCtrlStartMiddleScoreExact(samples []float64, start int, tab *fskCtrlToneTables) float64 {
	g := fskCtrlSyncGroups(FSKCtrlLengthLong)
	return fskCtrlGroupsScoreExact(samples, start, tab, g[:2])
}

func fskCtrlGroupsScoreExact(samples []float64, start int, tab *fskCtrlToneTables, groups []fskCtrlSyncGroup) float64 {
	var sum float64
	n := 0
	for _, g := range groups {
		for i, tone := range g.tones {
			off := start + (g.pos+i)*fskCtrlSymSamp
			if off < 0 || off+fskCtrlSymSamp > len(samples) {
				return 0
			}
			var e [fskCtrlNTones]float64
			fskCtrlToneEnergies(samples[off:off+fskCtrlSymSamp], tab, &e)
			sum += fskCtrlExpectedToneShare(&e, tone)
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

// expectedToneShare returns the expected-tone energy divided by the total
// energy of all 16 tones, matching normalizeEnergies followed by e[tone].
func fskCtrlExpectedToneShare(e *[fskCtrlNTones]float64, tone int) float64 {
	var tot float64
	for k := 0; k < fskCtrlNTones; k++ {
		tot += e[k]
	}
	if tot < 1e-30 {
		return 1.0 / float64(fskCtrlNTones)
	}
	return e[tone] / tot
}

func fskCtrlLongMiddleReadySamples() int {
	return fskCtrlMiddleCheckSymbolEnd * fskCtrlSymSamp
}

const (
	fskCtrlCoarseHop              = 32
	fskCtrlCoarseCFOStep          = 5.0
	fskCtrlDetectMinScoreShort    = 0.1202
	fskCtrlDetectMinScoreLong     = 0.1138
	fskCtrlRefineTimeSpan         = 32
	fskCtrlMaxCandidatesPerLength = 8
	fskCtrlDetectCapWindow        = 30 * fskCtrlSampleRate // cap applies per 30 s of audio
	fskCtrlTimedSearchHalfWindow  = fskCtrlSampleRate / 2  // 0.5 s
)

// Detection is a candidate slow-control frame.
type FSKCtrlDetection struct {
	Length FSKCtrlLength
	Start  int
	FreqHz float64
	Score  float64
	// SNRDB is a calibrated estimate referenced to a 2500 Hz noise bandwidth.
	// Before decode it uses the sync symbols only. SNRValid is false when the
	// estimate was not computed.
	SNRDB    float64
	SNRValid bool
}

type fskCtrlSpectro struct {
	hop  int
	nwin int
	cfo  []float64
	e    [][][fskCtrlNTones]float32
}

func fskCtrlDetectMinScore(length FSKCtrlLength) float64 {
	if length == FSKCtrlLengthLong {
		return fskCtrlDetectMinScoreLong
	}
	return fskCtrlDetectMinScoreShort
}

func fskCtrlCfoGrid(step float64) []float64 { return mfskCFOGrid(step) }

func fskCtrlBuildSpectro(samples []float64, hop int, cfos []float64) fskCtrlSpectro {
	nwin := 0
	if len(samples) >= fskCtrlSymSamp {
		nwin = (len(samples)-fskCtrlSymSamp)/hop + 1
	}
	sp := fskCtrlSpectro{hop: hop, nwin: nwin, cfo: cfos, e: make([][][fskCtrlNTones]float32, len(cfos))}
	if nwin == 0 {
		return sp
	}
	for ci, cfo := range cfos {
		tab := fskCtrlMakeTables(cfo)
		row := make([][fskCtrlNTones]float32, nwin)
		for w := 0; w < nwin; w++ {
			off := w * hop
			var e [fskCtrlNTones]float64
			fskCtrlToneEnergies(samples[off:off+fskCtrlSymSamp], tab, &e)
			fskCtrlNormalizeEnergies(&e)
			for k := 0; k < fskCtrlNTones; k++ {
				row[w][k] = float32(e[k])
			}
		}
		sp.e[ci] = row
	}
	return sp
}

func fskCtrlSyncScore(sp fskCtrlSpectro, cfoIdx, start int, length FSKCtrlLength) float64 {
	if start < 0 || sp.hop <= 0 {
		return 0
	}
	var sum float64
	n := 0
	for _, g := range fskCtrlSyncGroups(length) {
		for i, tone := range g.tones {
			winStart := start + (g.pos+i)*fskCtrlSymSamp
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

func fskCtrlScoreExact(samples []float64, start int, cfoHz float64, length FSKCtrlLength, tab *fskCtrlToneTables) float64 {
	return fskCtrlGroupsScoreExact(samples, start, tab, fskCtrlSyncGroups(length))
}

type fskCtrlPeak struct {
	start  int
	cfoIdx int
	score  float64
}

func fskCtrlFindPeaks(sp fskCtrlSpectro, samples []float64, length FSKCtrlLength) []fskCtrlPeak {
	need := length.Samples()
	if len(samples) < need || sp.nwin == 0 {
		return nil
	}
	minScore := fskCtrlDetectMinScore(length)
	maxStart := len(samples) - need
	var peaks []fskCtrlPeak
	for start := 0; start <= maxStart; start += sp.hop {
		bestScore := 0.0
		bestCFO := 0
		for ci := range sp.cfo {
			sc := fskCtrlSyncScore(sp, ci, start, length)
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
			left = fskCtrlSyncScore(sp, bestCFO, start-sp.hop, length)
		}
		if start+sp.hop <= maxStart {
			right = fskCtrlSyncScore(sp, bestCFO, start+sp.hop, length)
		}
		if bestScore+1e-9 < left || bestScore+1e-9 < right {
			continue
		}
		peaks = append(peaks, fskCtrlPeak{start: start, cfoIdx: bestCFO, score: bestScore})
	}
	peaks = fskCtrlNmsPeaks(peaks, length.Samples()/2)
	return peaks
}

func fskCtrlNmsPeaks(peaks []fskCtrlPeak, minDist int) []fskCtrlPeak {
	if len(peaks) == 0 {
		return nil
	}
	used := make([]bool, len(peaks))
	var out []fskCtrlPeak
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

func fskCtrlRefinePeak(samples []float64, p fskCtrlPeak, coarseCFO float64, length FSKCtrlLength) FSKCtrlDetection {
	return fskCtrlRefinePeakWindow(samples, p, coarseCFO, length, 0, len(samples)-length.Samples())
}

func fskCtrlRefinePeakWindow(samples []float64, p fskCtrlPeak, coarseCFO float64, length FSKCtrlLength, startLo, startHi int) FSKCtrlDetection {
	return fskCtrlRefinePeakWindowSNR(samples, p, coarseCFO, length, startLo, startHi, true)
}

func fskCtrlRefinePeakWindowSNR(samples []float64, p fskCtrlPeak, coarseCFO float64, length FSKCtrlLength, startLo, startHi int, withSNR bool) FSKCtrlDetection {
	need := length.Samples()
	if startLo < 0 {
		startLo = 0
	}
	maxStart := len(samples) - need
	if startHi > maxStart {
		startHi = maxStart
	}
	bestStart, bestCFO, bestScore := fskCtrlRefineGroups(samples, p.start, coarseCFO, p.score, need, startLo, startHi, fskCtrlSyncGroups(length))
	d := FSKCtrlDetection{
		Length: length,
		Start:  bestStart,
		FreqHz: bestCFO,
		Score:  bestScore,
	}
	if withSNR {
		raw := fskCtrlDemodSymbolEnergiesSNR(samples, bestStart, length.TotalSyms(), bestCFO)
		d.SNRDB, d.SNRValid = fskCtrlEstimateSNR(length, raw, nil)
	}
	return d
}

func fskCtrlBestPeakInWindow(samples []float64, length FSKCtrlLength, lo, hi int) (fskCtrlPeak, []float64, bool) {
	need := length.Samples()
	if lo < 0 {
		lo = 0
	}
	maxStart := len(samples) - need
	if hi > maxStart {
		hi = maxStart
	}
	if lo > hi || maxStart < 0 {
		return fskCtrlPeak{}, nil, false
	}
	end := hi + need
	if end > len(samples) {
		end = len(samples)
	}
	slice := samples[lo:end]
	cfos := fskCtrlCfoGrid(fskCtrlCoarseCFOStep)
	sp := fskCtrlBuildSpectro(slice, fskCtrlCoarseHop, cfos)
	best := fskCtrlPeak{score: -1}
	relHi := hi - lo
	for rel := 0; rel <= relHi; rel += fskCtrlCoarseHop {
		for ci := range cfos {
			sc := fskCtrlSyncScore(sp, ci, rel, length)
			if sc > best.score {
				best = fskCtrlPeak{start: lo + rel, cfoIdx: ci, score: sc}
			}
		}
	}
	if best.score < 0 {
		return fskCtrlPeak{}, nil, false
	}
	return best, cfos, true
}

// Detect searches for short and long slow-control frames independently.
// At most 8 candidates per length are kept in each 30 s of audio, so a long
// recording does not lose later frames to a whole-buffer cap.
func DetectFSKCtrl(samples []float64) []FSKCtrlDetection {
	if len(samples) < FSKCtrlShortSamples {
		return nil
	}
	cfos := fskCtrlCfoGrid(fskCtrlCoarseCFOStep)
	sp := fskCtrlBuildSpectro(samples, fskCtrlCoarseHop, cfos)
	var out []FSKCtrlDetection
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		if len(samples) < length.Samples() {
			continue
		}
		minScore := fskCtrlDetectMinScore(length)
		var refined []FSKCtrlDetection
		for _, p := range fskCtrlFindPeaks(sp, samples, length) {
			d := fskCtrlRefinePeak(samples, p, sp.cfo[p.cfoIdx], length)
			if d.Score >= minScore {
				refined = append(refined, d)
			}
		}
		out = append(out, fskCtrlCapDetectionsPerWindow(refined)...)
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
func SearchTimedFSKCtrl(samples []float64, length FSKCtrlLength, expectedStart int) (FSKCtrlResult, error) {
	if !length.Valid() {
		return FSKCtrlResult{}, fskCtrlErrInvalidLength
	}
	need := length.Samples()
	if len(samples) < need {
		return FSKCtrlResult{}, fskCtrlErrTimedWindow
	}
	lo := expectedStart - fskCtrlTimedSearchHalfWindow
	hi := expectedStart + fskCtrlTimedSearchHalfWindow
	if lo < 0 {
		lo = 0
	}
	maxStart := len(samples) - need
	if hi > maxStart {
		hi = maxStart
	}
	if lo > hi {
		return FSKCtrlResult{}, fskCtrlErrTimedWindow
	}
	p, cfos, ok := fskCtrlBestPeakInWindow(samples, length, lo, hi)
	if !ok {
		return FSKCtrlResult{}, fskCtrlErrTimedWindow
	}
	d := fskCtrlRefinePeakWindow(samples, p, cfos[p.cfoIdx], length, lo, hi)
	if d.Start < lo {
		d.Start = lo
	}
	if d.Start > hi {
		d.Start = hi
	}
	return DecodeAtFSKCtrl(samples, d)
}

// fskCtrlSearchTimedDetection returns the timed-search detection without decoding.
func fskCtrlSearchTimedDetection(samples []float64, length FSKCtrlLength, expectedStart int) (FSKCtrlDetection, int, int, error) {
	need := length.Samples()
	if !length.Valid() || len(samples) < need {
		return FSKCtrlDetection{}, 0, 0, fskCtrlErrTimedWindow
	}
	lo := expectedStart - fskCtrlTimedSearchHalfWindow
	hi := expectedStart + fskCtrlTimedSearchHalfWindow
	if lo < 0 {
		lo = 0
	}
	maxStart := len(samples) - need
	if hi > maxStart {
		hi = maxStart
	}
	if lo > hi {
		return FSKCtrlDetection{}, lo, hi, fskCtrlErrTimedWindow
	}
	p, cfos, ok := fskCtrlBestPeakInWindow(samples, length, lo, hi)
	if !ok {
		return FSKCtrlDetection{}, lo, hi, fskCtrlErrTimedWindow
	}
	d := fskCtrlRefinePeakWindow(samples, p, cfos[p.cfoIdx], length, lo, hi)
	if d.Start < lo {
		d.Start = lo
	}
	if d.Start > hi {
		d.Start = hi
	}
	return d, lo, hi, nil
}

func fskCtrlCapDetectionsPerWindow(dets []FSKCtrlDetection) []FSKCtrlDetection {
	if len(dets) <= fskCtrlMaxCandidatesPerLength {
		return dets
	}
	type item struct {
		d FSKCtrlDetection
		i int
	}
	bins := map[int][]item{}
	order := make([]int, 0)
	for i, d := range dets {
		bin := 0
		if d.Start > 0 {
			bin = d.Start / fskCtrlDetectCapWindow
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
		n := fskCtrlMaxCandidatesPerLength
		if n > len(items) {
			n = len(items)
		}
		for k := 0; k < n; k++ {
			keep[items[k].i] = true
		}
	}
	out := make([]FSKCtrlDetection, 0, len(dets))
	for i, d := range dets {
		if keep[i] {
			out = append(out, d)
		}
	}
	return out
}

// Sliding correlators for exhaustive time refinement. Each 384-sample
// window is initialised once, then advanced one sample at a time. The
// recurrence matches a fresh correlator to floating-point noise, so the
// search still visits every start the previous exhaustive loop visited.

type fskCtrlSlideCorr struct {
	re, im [fskCtrlNTones]float64
}

type fskCtrlSlideBank struct {
	rotR, rotI [fskCtrlNTones]float64 // exp(-j w)
	inR, inI   [fskCtrlNTones]float64 // exp(+j w (N-1))
}

func fskCtrlNewSlideBank(cfoHz float64) fskCtrlSlideBank {
	var b fskCtrlSlideBank
	for k := 0; k < fskCtrlNTones; k++ {
		w := 2 * math.Pi * fskCtrlToneHz(k, cfoHz) / float64(fskCtrlSampleRate)
		b.rotR[k] = math.Cos(w)
		b.rotI[k] = -math.Sin(w)
		ang := w * float64(fskCtrlSymSamp-1)
		b.inR[k] = math.Cos(ang)
		b.inI[k] = math.Sin(ang)
	}
	return b
}

func fskCtrlInitSlideCorr(seg []float64, tab *fskCtrlToneTables) fskCtrlSlideCorr {
	var w fskCtrlSlideCorr
	for k := 0; k < fskCtrlNTones; k++ {
		var re, im float64
		c := tab.cos[k][:]
		s := tab.sin[k][:]
		for n := 0; n < fskCtrlSymSamp; n++ {
			x := seg[n]
			re += x * c[n]
			im += x * s[n]
		}
		w.re[k] = re
		w.im[k] = im
	}
	return w
}

func (b fskCtrlSlideBank) step(w *fskCtrlSlideCorr, xOut, xIn float64) {
	for k := 0; k < fskCtrlNTones; k++ {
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

func fskCtrlScoreSlideCorr(wins []fskCtrlSlideCorr, tones []int) float64 {
	var sum float64
	for i := range wins {
		var e [fskCtrlNTones]float64
		for k := 0; k < fskCtrlNTones; k++ {
			e[k] = wins[i].re[k]*wins[i].re[k] + wins[i].im[k]*wins[i].im[k]
		}
		sum += fskCtrlExpectedToneShare(&e, tones[i])
	}
	if len(wins) == 0 {
		return 0
	}
	return sum / float64(len(wins))
}

func fskCtrlGroupWindows(groups []fskCtrlSyncGroup) (offs []int, tones []int) {
	for _, g := range groups {
		for i, tone := range g.tones {
			offs = append(offs, (g.pos+i)*fskCtrlSymSamp)
			tones = append(tones, tone)
		}
	}
	return offs, tones
}

func fskCtrlSlideTimeScores(samples []float64, first, last int, cfo float64, groups []fskCtrlSyncGroup, dst []float64) bool {
	if first < 0 || last < first {
		return false
	}
	offs, tones := fskCtrlGroupWindows(groups)
	if len(offs) == 0 {
		return false
	}
	needEnd := last + offs[len(offs)-1] + fskCtrlSymSamp
	if needEnd > len(samples) {
		return false
	}
	tab := fskCtrlMakeTables(cfo)
	bank := fskCtrlNewSlideBank(cfo)
	wins := make([]fskCtrlSlideCorr, len(offs))
	for i, off := range offs {
		st := first + off
		wins[i] = fskCtrlInitSlideCorr(samples[st:st+fskCtrlSymSamp], tab)
	}
	for start := first; start <= last; start++ {
		dst[start-first] = fskCtrlScoreSlideCorr(wins, tones)
		if start == last {
			break
		}
		for i, off := range offs {
			st := start + off
			bank.step(&wins[i], samples[st], samples[st+fskCtrlSymSamp])
		}
	}
	return true
}

// refineGroups searches time and frequency around a coarse peak.
// Time stays exhaustive over ±refineTimeSpan so every start the previous
// search visited is still scored; sliding correlators make that cheap.
// Frequency is searched coarsely at 2 Hz, then finely at 1 Hz.
func fskCtrlRefineGroups(samples []float64, start0 int, coarseCFO, score0 float64, need, startLo, startHi int, groups []fskCtrlSyncGroup) (int, float64, float64) {
	bestStart := start0
	bestCFO := coarseCFO
	bestScore := score0

	inWindow := func(start int) bool {
		return start >= startLo && start <= startHi && start >= 0 && start+need <= len(samples)
	}

	tryExact := func(start int, cfo float64, tab *fskCtrlToneTables) {
		if !inWindow(start) {
			return
		}
		sc := fskCtrlGroupsScoreExact(samples, start, tab, groups)
		if sc > bestScore {
			bestScore = sc
			bestStart = start
			bestCFO = cfo
		}
	}

	timeLo := start0 - fskCtrlRefineTimeSpan
	timeHi := start0 + fskCtrlRefineTimeSpan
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
		if fskCtrlSlideTimeScores(samples, timeLo, timeHi, coarseCFO, groups, scores) {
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
		tab := fskCtrlMakeTables(coarseCFO)
		for ds := -fskCtrlRefineTimeSpan; ds <= fskCtrlRefineTimeSpan; ds++ {
			tryExact(start0+ds, coarseCFO, tab)
		}
	}

	tryCFO := func(cfo float64) {
		if cfo < fskCtrlSearchCFOMin-5 || cfo > fskCtrlSearchCFOMax+5 {
			return
		}
		tryExact(bestStart, cfo, fskCtrlMakeTables(cfo))
	}
	for df := -fskCtrlCoarseCFOStep; df <= fskCtrlCoarseCFOStep; df += 2 {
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
		usedFineSlide = fskCtrlSlideTimeScores(samples, fineLo, fineHi, bestCFO, groups, fineScores)
	}
	scoreFine := func(s int) (float64, bool) {
		if !inWindow(s) {
			return 0, false
		}
		if usedFineSlide && s >= fineLo && s <= fineHi {
			return fineScores[s-fineLo], true
		}
		return fskCtrlGroupsScoreExact(samples, s, fskCtrlMakeTables(bestCFO), groups), true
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
		bestScore = fskCtrlGroupsScoreExact(samples, bestStart, fskCtrlMakeTables(bestCFO), groups)
	}
	return bestStart, bestCFO, bestScore
}

// snrFloorDB is reported when the tone-bin signal estimate is not positive.
const fskCtrlSnrFloorDB = -30.0

// snrBinHz is the equivalent noise bandwidth of one Hann-windowed 384-sample
// tone bin. A periodic Hann window has ENBW 1.5 bins, so 1.5*31.25 = 46.875 Hz.
const fskCtrlSnrBinHz = 1.5 * fskCtrlToneSpace

// snrRefHz is the noise-bandwidth reference for reported SNR.
const fskCtrlSnrRefHz = 2500.0

// snrBiasDB is a constant AWGN correction applied to both frame lengths.
// It is fitted from fixed-seed AWGN trials between -12 and +10 dB.
// Known limitation: a steady carrier inside the 500 Hz tone band is counted as noise.
const fskCtrlSnrBiasDB = 0.0

// estimateSNR returns a calibrated SNR in dB referenced to 2500 Hz.
// energies are un-normalized Hann-windowed tone energies. If tones is nil,
// only the sync symbols of the detected length are used; otherwise tones[s]
// is the known tone of every symbol. Sync scoring and LLR demodulation keep
// the rectangular window.
func fskCtrlEstimateSNR(length FSKCtrlLength, energies [][fskCtrlNTones]float64, tones []int) (float64, bool) {
	if len(energies) == 0 {
		return 0, false
	}
	var ssum, nsum float64
	m := 0
	use := func(sym, tone int) {
		if sym < 0 || sym >= len(energies) {
			return
		}
		e := energies[sym]
		ssum += e[tone]
		nsum += fskCtrlNoiseBinMean(e, tone)
		m++
	}
	if len(tones) == length.TotalSyms() {
		for s, tone := range tones {
			use(s, tone)
		}
	} else {
		for _, g := range fskCtrlSyncGroups(length) {
			for i, tone := range g.tones {
				use(g.pos+i, tone)
			}
		}
	}
	return mfskSNRFromSums(ssum, nsum, m, fskCtrlSnrBinHz, fskCtrlSnrBiasDB)
}

func fskCtrlNoiseBinMean(e [fskCtrlNTones]float64, tone int) float64 {
	return mfskNoiseBinMean(e[:], tone)
}

func fskCtrlTonesFromPayload(length FSKCtrlLength, payload []byte) []int {
	ch, err := fskCtrlEncodeChain(length, payload)
	if err != nil {
		return nil
	}
	return ch.Tones
}

var (
	fskCtrlErrInvalidLength = errors.New("length must be short or long")
	fskCtrlErrTimedWindow   = errors.New("timed search window is empty")
)

// Result is a successfully CRC-checked slow-control frame.
//
// Callers must not act on the contents of a result with Reserved set, and
// must check that Long (or Short) is non-nil before using it. Long can be
// nil for a reserved or invalid-callsign frame even though CRC passed.
// An ID whose ACK_ID inner type is reserved is still a CRC-good ID and
// should count as an ID heard.
type FSKCtrlResult struct {
	FSKCtrlDetection
	Payload []byte
	Short   *FSKCtrlShortFrame
	Long    *FSKCtrlLongFrame
	// Reserved is set when a CRC-good frame carries a reserved type,
	// reserved ACK_ID inner type, or an invalid callsign value.
	Reserved bool
	// Iterative is true when the frame was recovered by the BICM-ID fallback
	// after plain Viterbi failed CRC. Each extra pass gives noise another
	// chance to pass CRC-16, so callers using timed search must require the
	// expected session ID.
	Iterative bool
}

// DecodeAt demodulates and FEC-decodes one detection.
func DecodeAtFSKCtrl(samples []float64, d FSKCtrlDetection) (FSKCtrlResult, error) {
	res, _, err := fskCtrlDecodeAt(samples, d, fskCtrlDecodeDefault)
	return res, err
}

func fskCtrlDecodeAtWeighting(samples []float64, d FSKCtrlDetection, weighting fskCtrlLlrWeighting) (FSKCtrlResult, error) {
	res, _, err := fskCtrlDecodeAtWeight(samples, d, fskCtrlDecodeDefault, weighting)
	return res, err
}

func fskCtrlDecodeAt(samples []float64, d FSKCtrlDetection, path fskCtrlDecodePath) (FSKCtrlResult, fskCtrlDecodeTrace, error) {
	return fskCtrlDecodeAtWeight(samples, d, path, fskCtrlLlrOld)
}

func fskCtrlDecodeAtWeight(samples []float64, d FSKCtrlDetection, path fskCtrlDecodePath, weighting fskCtrlLlrWeighting) (FSKCtrlResult, fskCtrlDecodeTrace, error) {
	var tr fskCtrlDecodeTrace
	if !d.Length.Valid() {
		return FSKCtrlResult{}, tr, fskCtrlErrInvalidLength
	}
	need := d.Length.Samples()
	if d.Start < 0 || d.Start+need > len(samples) {
		return FSKCtrlResult{}, tr, fmt.Errorf("detection out of range")
	}
	raw := fskCtrlDemodSymbolEnergiesRaw(samples, d.Start, d.Length.TotalSyms(), d.FreqHz)
	var payload []byte
	if path != fskCtrlDecodeIterativeOnly {
		soft := fskCtrlDataSoftFromRawWeight(d.Length, raw, weighting)
		info := fskCtrlViterbiInfo(d.Length, soft)
		tr.plainInfo = fskCtrlCloneBits(info)
		tr.crcWords = append(tr.crcWords, fskCtrlCloneBits(info))
		if fskCtrlCrcOK(d.Length, info) {
			tr.plainCRC = true
			payload = fskCtrlPayloadFromInfo(d.Length, info)
		} else if path == fskCtrlDecodePlainOnly {
			return FSKCtrlResult{}, tr, fskCtrlCrcError(d.Length)
		}
	}
	if payload == nil {
		var ok bool
		var words [][]byte
		payload, tr.passes, words, ok = fskCtrlDecodeIterative(d.Length, raw)
		tr.iterInfos = words
		tr.crcWords = append(tr.crcWords, words...)
		if !ok {
			return FSKCtrlResult{}, tr, fskCtrlCrcError(d.Length)
		}
		tr.iterative = true
	}
	res, err := fskCtrlFinishResult(samples, d, payload, tr.iterative)
	return res, tr, err
}

func fskCtrlCrcError(length FSKCtrlLength) error {
	if length == FSKCtrlLengthLong {
		return fmt.Errorf("CRC-24 mismatch")
	}
	return fmt.Errorf("CRC-16 mismatch")
}

func fskCtrlFinishResult(samples []float64, d FSKCtrlDetection, payload []byte, iterative bool) (FSKCtrlResult, error) {
	res := FSKCtrlResult{FSKCtrlDetection: d, Payload: payload, Iterative: iterative}
	snrRaw := fskCtrlDemodSymbolEnergiesSNR(samples, d.Start, d.Length.TotalSyms(), d.FreqHz)
	if tones := fskCtrlTonesFromPayload(d.Length, payload); tones != nil {
		res.SNRDB, res.SNRValid = fskCtrlEstimateSNR(d.Length, snrRaw, tones)
	} else if !d.SNRValid {
		res.SNRDB, res.SNRValid = fskCtrlEstimateSNR(d.Length, snrRaw, nil)
	}
	if d.Length == FSKCtrlLengthLong {
		fr, err := UnpackFSKCtrlLong(payload)
		if err != nil {
			// CRC already passed. Keep the raw payload and flag reserved or
			// invalid callsign content instead of dropping the frame.
			res.Reserved = true
			res.Long = nil
			return res, nil
		}
		res.Long = &fr
		res.Reserved = fr.Reserved || fr.Inner.Reserved
		return res, nil
	}
	fr, err := UnpackFSKCtrlShort(payload)
	if err != nil {
		return FSKCtrlResult{}, err
	}
	res.Short = &fr
	res.Reserved = fr.Reserved
	return res, nil
}

// Decode finds short and long frames and returns those that pass CRC.
func DecodeFSKCtrl(samples []float64) []FSKCtrlResult {
	var out []FSKCtrlResult
	for _, d := range DetectFSKCtrl(samples) {
		res, err := DecodeAtFSKCtrl(samples, d)
		if err != nil {
			continue
		}
		out = append(out, res)
	}
	return out
}

// HardTones returns the maximum-energy tone index of each symbol.
func fskCtrlHardTones(energies [][fskCtrlNTones]float64) []int {
	out := make([]int, len(energies))
	for i := range energies {
		out[i] = fskCtrlHardTone(&energies[i])
	}
	return out
}
