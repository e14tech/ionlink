package sync

import (
	"math"
	"sort"
	"sync"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

// SNR is referenced to a 2500 Hz noise bandwidth. The estimator needs the
// 90 ms immediately before the chirp (10 ms guard + 80 ms gap). Callers
// should retain at least 120 ms of audio before the chirp so timing error
// still leaves a full gap.
const (
	snrRefHz          = 2500.0
	snrGuardSamples   = 120  // 10 ms
	snrGapSamples     = 960  // 80 ms
	snrNeedBefore     = 1080 // 90 ms
	snrFloorDB        = -30.0
	snrCeilDB         = 40.0
	snrFilterDrop     = 0.1
	snrCarrierRatio   = 8.0
	snrCarrierLeakHz  = 25.0
	snrSideBlockHz    = 100.0
	snrInbandBlockHz  = 150.0
	snrMaxBlocks      = 16
	snrMaxCarriers    = 32
	snrAmbiguousRatio = 10.0
)

const (
	snrMethodNone = iota
	snrMethodSideband
	snrMethodInBand
)

// PreBurstNoise is the saved in-band noise measurement from the audio
// before a burst. Later frames of the same burst pass it to
// DetectInsideBurst or DetectCandidatesInsideBurst. The value is opaque
// and comparable.
type PreBurstNoise struct {
	valid     bool
	density   float64
	bw        int
	nBlocks   int
	blocks    [snrMaxBlocks]snrHzRange
	nCarriers int
	carriers  [snrMaxCarriers]snrHzRange
}

// Valid reports whether this saved measurement can be reused.
func (p PreBurstNoise) Valid() bool { return p.valid }

type snrHzRange struct {
	lo, hi float64
}

type snrOpts struct {
	insideBurst bool
	saved       PreBurstNoise
}

type snrEstimate struct {
	db            float64
	valid         bool
	saved         PreBurstNoise
	method        int
	preBurstRatio float64
	ambiguous     bool
	filtered      bool
	droppedBlocks int
}

type snrSpectrum struct {
	density []float64
	binHz   float64
	n       int
}

type snrBlock struct {
	lo, hi float64
	median float64
	bins   []int
}

func snrSignalBand(bw int) (lo, hi float64) {
	if bw == 500 {
		return 1200, 1800
	}
	return 900, 2100
}

func snrHann(n int) []float64 {
	w := make([]float64, n)
	if n <= 1 {
		if n == 1 {
			w[0] = 1
		}
		return w
	}
	den := float64(n - 1)
	for i := 0; i < n; i++ {
		w[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/den)
	}
	return w
}

func snrOneSidedDensity(samples []float64) snrSpectrum {
	nSamp := len(samples)
	if nSamp < 2 {
		return snrSpectrum{}
	}
	w := snrHann(nSamp)
	var W float64
	n := dsp.NextPow2(nSamp)
	spec := make([]complex128, n)
	for i := 0; i < nSamp; i++ {
		W += w[i] * w[i]
		spec[i] = complex(samples[i]*w[i], 0)
	}
	if W <= 0 {
		return snrSpectrum{}
	}
	dsp.FFT(spec)
	binHz := float64(proto.SampleRate) / float64(n)
	dens := make([]float64, n/2+1)
	scale := 2.0 / (float64(n) * W * binHz)
	for k := 1; k < n/2; k++ {
		re, im := real(spec[k]), imag(spec[k])
		dens[k] = scale * (re*re + im*im)
	}
	if n/2 < len(dens) {
		re, im := real(spec[n/2]), imag(spec[n/2])
		dens[n/2] = (re*re + im*im) / (float64(n) * W * binHz)
	}
	return snrSpectrum{density: dens, binHz: binHz, n: n}
}

func snrBinsIn(sp snrSpectrum, lo, hi float64) []int {
	if sp.n <= 0 || sp.binHz <= 0 {
		return nil
	}
	var out []int
	last := sp.n / 2
	for k := 1; k <= last && k < len(sp.density); k++ {
		f := float64(k) * sp.binHz
		if f+1e-9 >= lo && f-1e-9 <= hi {
			out = append(out, k)
		}
	}
	return out
}

func snrMedian(v []float64) float64 {
	return dsp.Median(v)
}

func snrPercentile75(v []float64) float64 {
	n := len(v)
	if n == 0 {
		return 0
	}
	cp := append([]float64(nil), v...)
	sort.Float64s(cp)
	idx := int(math.Ceil(0.75*float64(n))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	return cp[idx]
}

func snrSplitBlocks(lo, hi, width float64) [][2]float64 {
	if hi <= lo || width <= 0 {
		return nil
	}
	var blocks [][2]float64
	for f := lo; f < hi-1e-9; f += width {
		end := f + width
		if end > hi {
			end = hi
		}
		blocks = append(blocks, [2]float64{f, end})
	}
	if len(blocks) >= 2 {
		last := blocks[len(blocks)-1]
		if last[1]-last[0] < width-1e-6 {
			blocks[len(blocks)-2][1] = last[1]
			blocks = blocks[:len(blocks)-1]
		}
	}
	return blocks
}

func snrBlockMedians(sp snrSpectrum, lo, hi, width float64) []snrBlock {
	ranges := snrSplitBlocks(lo, hi, width)
	out := make([]snrBlock, 0, len(ranges))
	for _, r := range ranges {
		bins := snrBinsIn(sp, r[0], r[1])
		vals := make([]float64, 0, len(bins))
		for _, k := range bins {
			vals = append(vals, sp.density[k])
		}
		med := 0.0
		if len(vals) > 0 {
			med = snrMedian(vals)
		}
		out = append(out, snrBlock{lo: r[0], hi: r[1], median: med, bins: bins})
	}
	return out
}

func snrGapSlice(samples, raw []float64, start, span int) ([]float64, bool) {
	if start < snrNeedBefore || start > len(samples) {
		return nil, false
	}
	gap := samples[start-snrNeedBefore : start-snrGuardSamples]
	if len(gap) != snrGapSamples {
		return nil, false
	}
	// Digital silence is identified on the unfiltered input when it is
	// available. RXBandpass leakage can lift a zero gap slightly, but the
	// original samples stay exactly zero.
	if len(raw) >= start {
		rawGap := raw[start-snrNeedBefore : start-snrGuardSamples]
		silent := true
		for _, v := range rawGap {
			if v != 0 {
				silent = false
				break
			}
		}
		if silent {
			return nil, false
		}
	}
	var e float64
	for _, v := range gap {
		e += v * v
	}
	if e <= 0 {
		return nil, false
	}
	gapRMS := math.Sqrt(e / float64(len(gap)))
	if span <= 0 {
		span = proto.ChirpSamples
	}
	if start+span <= len(samples) {
		var chirpE float64
		for _, v := range samples[start : start+span] {
			chirpE += v * v
		}
		chirpRMS := math.Sqrt(chirpE / float64(span))
		// About 70 dB below the chirp is digital silence plus filter leakage,
		// independent of sound-card gain.
		if chirpRMS > 0 && gapRMS < chirpRMS*3.1622776601683795e-4 {
			return nil, false
		}
	}
	return gap, true
}

func snrInBandMedian(gap []float64, bw int) (float64, bool) {
	if len(gap) < 2 {
		return 0, false
	}
	sp := snrOneSidedDensity(gap)
	lo, hi := snrSignalBand(bw)
	bins := snrBinsIn(sp, lo, hi)
	if len(bins) == 0 {
		return 0, false
	}
	vals := make([]float64, len(bins))
	for i, k := range bins {
		vals[i] = sp.density[k]
	}
	return snrMedian(vals), true
}

func snrSidebandBlocks(sp snrSpectrum) []snrBlock {
	left := snrBlockMedians(sp, 300, 900, snrSideBlockHz)
	right := snrBlockMedians(sp, 2100, 2800, snrSideBlockHz)
	return append(left, right...)
}

func snrSidebandsFlat(blocks []snrBlock) bool {
	if len(blocks) == 0 {
		return false
	}
	meds := make([]float64, len(blocks))
	for i, b := range blocks {
		meds[i] = b.median
	}
	mid := snrMedian(meds)
	if mid <= 0 {
		return false
	}
	for _, m := range meds {
		if m < 0.1*mid || m > 10*mid {
			return false
		}
	}
	return true
}

func snrDropFiltered(blocks []snrBlock, ref float64) (kept []snrBlock, dropped int) {
	if ref <= 0 {
		return blocks, 0
	}
	for _, b := range blocks {
		if b.median < snrFilterDrop*ref {
			dropped++
			continue
		}
		kept = append(kept, b)
	}
	return kept, dropped
}

func snrBinsOf(blocks []snrBlock) []int {
	var bins []int
	for _, b := range blocks {
		bins = append(bins, b.bins...)
	}
	return bins
}

func snrCarrierGuard(sp snrSpectrum, bins []int) (noise float64, carriers []snrHzRange, kept []int) {
	if len(bins) == 0 || sp.binHz <= 0 {
		return 0, nil, nil
	}
	vals := make([]float64, len(bins))
	alive := make(map[int]bool, len(bins))
	for i, k := range bins {
		vals[i] = sp.density[k]
		alive[k] = true
	}
	M := snrMedian(vals)
	marked := make(map[int]bool, len(bins))
	if M > 0 {
		for _, k := range bins {
			if sp.density[k] > snrCarrierRatio*M {
				marked[k] = true
			}
		}
	}
	leak := int(math.Ceil(snrCarrierLeakHz / sp.binHz))
	if leak < 1 {
		leak = 1
	}
	// Widen only from the original peaks. Inserting neighbors into the
	// same map while ranging over it can spread the exclusion further.
	peaks := make([]int, 0, len(marked))
	for k := range marked {
		peaks = append(peaks, k)
	}
	for _, k := range peaks {
		for d := -leak; d <= leak; d++ {
			nb := k + d
			if !alive[nb] {
				continue
			}
			df := math.Abs(float64(nb-k) * sp.binHz)
			if df <= snrCarrierLeakHz+1e-9 {
				marked[nb] = true
			}
		}
	}
	var sum float64
	n := 0
	var markedBins []int
	for _, k := range bins {
		if marked[k] {
			markedBins = append(markedBins, k)
			continue
		}
		kept = append(kept, k)
		sum += sp.density[k]
		n++
	}
	if n > 0 {
		noise = sum / float64(n)
	}
	sort.Ints(markedBins)
	for i := 0; i < len(markedBins); {
		j := i
		for j+1 < len(markedBins) && markedBins[j+1] == markedBins[j]+1 {
			j++
		}
		lo := float64(markedBins[i])*sp.binHz - 0.5*sp.binHz
		hi := float64(markedBins[j])*sp.binHz + 0.5*sp.binHz
		carriers = append(carriers, snrHzRange{lo: lo, hi: hi})
		i = j + 1
	}
	return noise, carriers, kept
}

func snrFreqInRanges(f float64, ranges []snrHzRange) bool {
	for _, r := range ranges {
		if f+1e-9 >= r.lo && f-1e-9 <= r.hi {
			return true
		}
	}
	return false
}

func snrMeasureInBand(gap []float64, bw int) (PreBurstNoise, bool) {
	if len(gap) < 2 {
		return PreBurstNoise{}, false
	}
	sp := snrOneSidedDensity(gap)
	lo, hi := snrSignalBand(bw)
	blocks := snrBlockMedians(sp, lo, hi, snrInbandBlockHz)
	if len(blocks) == 0 {
		return PreBurstNoise{}, false
	}
	meds := make([]float64, len(blocks))
	for i, b := range blocks {
		meds[i] = b.median
	}
	ref := snrMedian(meds)
	kept, _ := snrDropFiltered(blocks, ref)
	if len(kept) == 0 {
		kept = blocks
	}
	noise, carriers, remain := snrCarrierGuard(sp, snrBinsOf(kept))
	if len(remain) == 0 || noise < 0 {
		return PreBurstNoise{}, false
	}
	saved := PreBurstNoise{valid: true, density: noise, bw: bw}
	for _, b := range kept {
		if saved.nBlocks >= snrMaxBlocks {
			break
		}
		saved.blocks[saved.nBlocks] = snrHzRange{lo: b.lo, hi: b.hi}
		saved.nBlocks++
	}
	for _, c := range carriers {
		if saved.nCarriers >= snrMaxCarriers {
			break
		}
		saved.carriers[saved.nCarriers] = c
		saved.nCarriers++
	}
	return saved, true
}

func snrSavedRanges(saved PreBurstNoise) (blocks, carriers []snrHzRange) {
	for i := 0; i < saved.nBlocks; i++ {
		blocks = append(blocks, saved.blocks[i])
	}
	for i := 0; i < saved.nCarriers; i++ {
		carriers = append(carriers, saved.carriers[i])
	}
	return blocks, carriers
}

const snrChirpCacheMax = 64

type snrChirpKey struct {
	bw, span, n int
	cfoHz       int
}

var (
	snrChirpMu    sync.Mutex
	snrChirpCache = map[snrChirpKey]snrSpectrum{}
)

func snrQuantizeCFO(cfo float64) float64 {
	return 5 * math.Round(cfo/5)
}

func snrReferenceChirp(bw, span, nfft int, cfo float64) snrSpectrum {
	cfo = snrQuantizeCFO(cfo)
	key := snrChirpKey{bw: bw, span: span, n: nfft, cfoHz: int(cfo)}
	snrChirpMu.Lock()
	if sp, ok := snrChirpCache[key]; ok {
		snrChirpMu.Unlock()
		return sp
	}
	snrChirpMu.Unlock()
	var chirp []float64
	if span >= proto.CtrlChirpSamples {
		chirp = DoublePreambleBW(1, bw)
	} else {
		chirp = PreambleBW(1, bw)
	}
	if cfo != 0 {
		// ApplyCFOCorrection removes an offset, so negate the detected CFO
		// to move the reference the same way as the received chirp.
		chirp = ApplyCFOCorrection(chirp, -cfo)
	}
	if len(chirp) > span {
		chirp = chirp[:span]
	}
	sp := snrOneSidedDensity(chirp)
	snrChirpMu.Lock()
	if len(snrChirpCache) >= snrChirpCacheMax {
		snrChirpCache = map[snrChirpKey]snrSpectrum{}
	}
	snrChirpCache[key] = sp
	snrChirpMu.Unlock()
	return sp
}

func snrChirpEnergy(sp snrSpectrum, bins []int) float64 {
	var e float64
	for _, k := range bins {
		if k >= 0 && k < len(sp.density) {
			e += sp.density[k] * sp.binHz
		}
	}
	return e
}

func snrIntegrateSignal(sp snrSpectrum, bw, span int, cfo float64, blocks []snrHzRange, carriers []snrHzRange, noiseDens float64) (signal float64, ok bool, usable bool) {
	sigLo, sigHi := snrSignalBand(bw)
	var cand []int
	if len(blocks) == 0 {
		cand = snrBinsIn(sp, sigLo, sigHi)
	} else {
		seen := map[int]bool{}
		for _, b := range blocks {
			for _, k := range snrBinsIn(sp, b.lo, b.hi) {
				f := float64(k) * sp.binHz
				if f+1e-9 < sigLo || f-1e-9 > sigHi {
					continue
				}
				if !seen[k] {
					seen[k] = true
					cand = append(cand, k)
				}
			}
		}
	}
	if len(cand) == 0 {
		return 0, false, false
	}
	var kept []int
	for _, k := range cand {
		f := float64(k) * sp.binHz
		if snrFreqInRanges(f, carriers) {
			continue
		}
		kept = append(kept, k)
	}
	if len(kept) == 0 {
		return 0, false, false
	}
	var power float64
	for _, k := range kept {
		power += sp.density[k] * sp.binHz
	}
	bwMeas := float64(len(kept)) * sp.binHz
	signal = power - noiseDens*bwMeas
	if len(kept) < len(cand) {
		if bw == 500 {
			// Hann weighting puts 500 Hz chirp energy toward the top of the
			// band, where the up and down chirps meet. Restore excluded
			// energy from a CFO-shifted reference chirp.
			ref := snrReferenceChirp(bw, span, sp.n, cfo)
			before := snrChirpEnergy(ref, cand)
			remain := snrChirpEnergy(ref, kept)
			if before <= 0 || remain/before < 0.5 {
				return 0, false, false
			}
			signal /= remain / before
		} else {
			bwBefore := float64(len(cand)) * sp.binHz
			if bwMeas > 0 {
				signal *= bwBefore / bwMeas
			}
		}
	}
	return signal, true, true
}

func snrFinish(signal, noiseDens float64, signalOK bool) (float64, bool) {
	noise2500 := noiseDens * snrRefHz
	if noise2500 <= 0 {
		return snrFloorDB, false
	}
	if !signalOK || signal <= 0 {
		return snrFloorDB, true
	}
	db := 10 * math.Log10(signal/noise2500)
	if db > snrCeilDB {
		db = snrCeilDB
	}
	if db < snrFloorDB {
		db = snrFloorDB
	}
	return db, true
}

func snrSidebandNoise(pre snrSpectrum, refBoost float64, haveBoost bool) (noise float64, filtered bool, dropped int, ownRef float64, blocks []snrBlock) {
	blocks = snrSidebandBlocks(pre)
	if len(blocks) == 0 {
		return 0, true, 0, 0, blocks
	}
	meds := make([]float64, len(blocks))
	for i, b := range blocks {
		meds[i] = b.median
	}
	ownRef = snrPercentile75(meds)
	ref := ownRef
	if haveBoost && refBoost > ref {
		ref = refBoost
	}
	kept, dropped := snrDropFiltered(blocks, ref)
	filtered = dropped > 0
	if filtered {
		return 0, true, dropped, ownRef, blocks
	}
	noise, _, remain := snrCarrierGuard(pre, snrBinsOf(kept))
	if len(remain) == 0 {
		return 0, false, 0, ownRef, blocks
	}
	return noise, false, 0, ownRef, blocks
}

// snrFromPreambleSpectrum estimates SNR from a bandpassed buffer.
// samples must already have passed through dsp.RXBandpass.
func snrFromPreambleSpectrum(samples, raw []float64, start, bw, span int, cfo float64, opt snrOpts) snrEstimate {
	out := snrEstimate{db: snrFloorDB}
	if span <= 0 {
		span = proto.ChirpSamples
	}
	if start < 0 || start+span > len(samples) || span < 2 {
		return out
	}
	preamble := samples[start : start+span]
	pre := snrOneSidedDensity(preamble)
	if pre.n == 0 {
		return out
	}

	savedOK := opt.saved.valid && (opt.saved.bw == 0 || opt.saved.bw == bw)
	if opt.insideBurst && opt.saved.valid && opt.saved.bw != 0 && opt.saved.bw != bw {
		savedOK = false
	}

	var gap []float64
	gapOK := false
	if !opt.insideBurst {
		gap, gapOK = snrGapSlice(samples, raw, start, span)
	}

	var saved PreBurstNoise
	if gapOK {
		if m, ok := snrMeasureInBand(gap, bw); ok {
			saved = m
			out.saved = m
		}
	}

	preMed := 0.0
	havePreMed := false
	if gapOK {
		if m, ok := snrInBandMedian(gap, bw); ok {
			preMed, havePreMed = m, true
		}
	} else if opt.insideBurst && savedOK {
		preMed, havePreMed = opt.saved.density, opt.saved.density > 0
		saved = opt.saved
	}

	useSaved := opt.insideBurst && savedOK
	inBandNoise := PreBurstNoise{}
	haveInBand := false
	if useSaved {
		inBandNoise, haveInBand = opt.saved, true
	} else if saved.valid {
		inBandNoise, haveInBand = saved, true
	}

	needInBand := bw == 500
	sideNoise := 0.0
	filtered := false
	dropped := 0
	ownRef := 0.0
	var sideBlocks []snrBlock
	if bw != 500 {
		boost := 0.0
		haveBoost := false
		if havePreMed {
			boost, haveBoost = preMed, true
		}
		sideNoise, filtered, dropped, ownRef, sideBlocks = snrSidebandNoise(pre, boost, haveBoost)
		out.filtered = filtered
		out.droppedBlocks = dropped
		if havePreMed && ownRef > 0 {
			out.preBurstRatio = preMed / ownRef
		}
		unfilteredOwn := false
		if ownRef > 0 {
			_, droppedOwn := snrDropFiltered(sideBlocks, ownRef)
			unfilteredOwn = droppedOwn == 0
		}
		if unfilteredOwn && havePreMed && ownRef > 0 && preMed > snrAmbiguousRatio*ownRef && snrSidebandsFlat(sideBlocks) {
			out.ambiguous = true
			needInBand = true
		}
		if filtered {
			needInBand = true
		}
	} else if havePreMed {
		_, _, _, ownRef, sideBlocks = snrSidebandNoise(pre, 0, false)
		if ownRef > 0 {
			out.preBurstRatio = preMed / ownRef
		}
		_ = sideBlocks
	}

	if !needInBand {
		out.method = snrMethodSideband
		var carriers []snrHzRange
		if haveInBand {
			_, carriers = snrSavedRanges(inBandNoise)
		}
		sig, ok, usable := snrIntegrateSignal(pre, bw, span, cfo, nil, carriers, sideNoise)
		if !usable {
			out.db = snrFloorDB
			out.valid = false
			return out
		}
		out.db, out.valid = snrFinish(sig, sideNoise, ok)
		return out
	}

	out.method = snrMethodInBand
	if !haveInBand {
		db, _ := snrCompatibilityFallback(pre, bw)
		out.db = db
		out.valid = false
		return out
	}
	blocks, carriers := snrSavedRanges(inBandNoise)
	sig, ok, usable := snrIntegrateSignal(pre, bw, span, cfo, blocks, carriers, inBandNoise.density)
	if !usable {
		out.db = snrFloorDB
		out.valid = false
		return out
	}
	out.db, out.valid = snrFinish(sig, inBandNoise.density, ok)
	if !out.valid && inBandNoise.density*snrRefHz <= 0 {
		out.db = snrFloorDB
	}
	return out
}

func snrCompatibilityFallback(pre snrSpectrum, bw int) (float64, bool) {
	noise, filtered, _, _, _ := snrSidebandNoise(pre, 0, false)
	if filtered || noise <= 0 {
		return snrFloorDB, false
	}
	sig, ok, _ := snrIntegrateSignal(pre, bw, proto.ChirpSamples, 0, nil, nil, noise)
	db, valid := snrFinish(sig, noise, ok)
	if !valid {
		return snrFloorDB, false
	}
	return db, false
}

func applySNR(r *Result, samples, raw []float64, opt snrOpts) {
	if r == nil || !r.Found {
		return
	}
	span := proto.ChirpSamples
	if r.Double {
		span = proto.CtrlChirpSamples
	}
	est := snrFromPreambleSpectrum(samples, raw, r.Offset, r.BW, span, r.CFOHz, opt)
	r.SNRDb = est.db
	r.SNRValid = est.valid
	r.PreBurstNoise = est.saved
	r.snrMethod = est.method
	r.preBurstRatio = est.preBurstRatio
	r.snrAmbiguous = est.ambiguous
	r.snrFiltered = est.filtered
	r.snrDropped = est.droppedBlocks
}
