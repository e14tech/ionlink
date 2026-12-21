// Package sync generates and detects the IonLink LFM chirp preambles.
package sync

import (
	"fmt"
	"math"
	"sync"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

const (
	cfarS2      = 15.0
	cfarS4      = 22.0
	cfarS2copy2 = 6.0
	lagNarrow   = 60
	lagWide     = 800 // ±200 Hz on the 500 Hz chirp (d ≈ 3.84 samples/Hz)
)

// Result is a successful preamble detection.
type Result struct {
	Offset int     // sample index of chirp start (first copy for a double chirp)
	CFOHz  float64 // coarse carrier-frequency offset
	SNRDb  float64 // estimated SNR in dB (2.5 kHz reference, approximate)
	Peak   float64 // CFAR combined score (S4 for control, S2 for data)
	Found  bool
	Copy   int // 0 = first/only chirp, 1 = second copy of a control double-chirp
	Double bool
	BW     int // 500 or 2300 chirp band that locked
}

func chirpPhase(n, nSamp int, f0, f1 float64) float64 {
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

// UpChirp returns the 80 ms 1000→2000 Hz chirp.
func UpChirp(amp float64) []float64 {
	return UpChirpBW(amp, 2300)
}

// DownChirp returns the 80 ms 2000→1000 Hz chirp.
func DownChirp(amp float64) []float64 {
	return DownChirpBW(amp, 2300)
}

// UpChirpBW returns the 80 ms up-chirp for bandwidth 500 or 2300.
func UpChirpBW(amp float64, bw int) []float64 {
	lo, hi := proto.ChirpBand(bw)
	return genChirp(proto.ChirpHalfSamp, lo, hi, amp)
}

// DownChirpBW returns the 80 ms down-chirp for bandwidth 500 or 2300.
func DownChirpBW(amp float64, bw int) []float64 {
	lo, hi := proto.ChirpBand(bw)
	return genChirp(proto.ChirpHalfSamp, hi, lo, amp)
}

// Preamble returns the 160 ms up+down chirp, RMS-normalized to amp.
func Preamble(amp float64) []float64 {
	return PreambleBW(amp, 2300)
}

// PreambleBW returns the 160 ms data-frame preamble for bw 500 or 2300.
func PreambleBW(amp float64, bw int) []float64 {
	up := UpChirpBW(1, bw)
	dn := DownChirpBW(1, bw)
	out := make([]float64, 0, proto.ChirpSamples)
	out = append(out, up...)
	out = append(out, dn...)
	dsp.NormalizeRMS(out, amp)
	return out
}

// DoublePreamble returns two back-to-back 160 ms chirps (320 ms) for control frames.
func DoublePreamble(amp float64) []float64 {
	return DoublePreambleBW(amp, 2300)
}

// DoublePreambleBW returns the 320 ms control preamble for bw 500 or 2300.
func DoublePreambleBW(amp float64, bw int) []float64 {
	one := PreambleBW(amp, bw)
	out := make([]float64, 0, proto.CtrlChirpSamples)
	out = append(out, one...)
	out = append(out, one...)
	return out
}

var (
	tmplMu    sync.Mutex
	tmplCache = map[string][]complex128{}
)

func basebandChirp(nSamp int, f0, f1 float64) []complex128 {
	key := fmt.Sprintf("%d:%.1f:%.1f", nSamp, f0, f1)
	tmplMu.Lock()
	if t, ok := tmplCache[key]; ok {
		tmplMu.Unlock()
		return t
	}
	tmplMu.Unlock()
	out := make([]complex128, nSamp)
	for n := 0; n < nSamp; n++ {
		out[n] = complex(math.Sin(chirpPhase(n, nSamp, f0, f1)), 0) * dsp.Expj(-2*math.Pi*proto.CenterHz*float64(n)/float64(proto.SampleRate))
	}
	tmplMu.Lock()
	tmplCache[key] = out
	tmplMu.Unlock()
	return out
}

func powerCorr(c []complex128) []float64 {
	out := make([]float64, len(c))
	for i, v := range c {
		out[i] = dsp.Mag2(v)
	}
	return out
}

func cfarNorm(p []float64) []float64 {
	out := make([]float64, len(p))
	if len(p) == 0 {
		return out
	}
	n0 := dsp.Median(p) / math.Ln2
	// A buffer that is mostly silence has a near-zero median. Dividing by
	// that floor turns sidelobes into huge false chirp scores.
	maxP := 0.0
	for _, v := range p {
		if v > maxP {
			maxP = v
		}
	}
	if floor := maxP * 1e-3; n0 < floor {
		n0 = floor
	}
	if n0 < 1e-18 {
		n0 = 1e-18
	}
	for i, v := range p {
		out[i] = v / n0
	}
	return out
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

type chirpScore struct {
	i, d    int
	s2, s4  float64
	s2copy2 float64
	bw      int
}

func scoreBuffer(samples []float64, bw, maxLag int) (best4, best2 chirpScore, sUp, sDn []float64) {
	need := proto.ChirpHalfSamp
	if len(samples) < 2*need {
		return chirpScore{}, chirpScore{}, nil, nil
	}
	clipped := dsp.SoftClipQRN(samples)
	bb := dsp.MixDown(clipped, float64(proto.SampleRate), proto.CenterHz)
	lo, hi := proto.ChirpBand(bw)
	up := basebandChirp(proto.ChirpHalfSamp, lo, hi)
	dn := basebandChirp(proto.ChirpHalfSamp, hi, lo)
	corrUp := dsp.CorrelateComplex(bb, up)
	corrDn := dsp.CorrelateComplex(bb, dn)
	if len(corrUp) == 0 || len(corrDn) == 0 {
		return chirpScore{}, chirpScore{}, nil, nil
	}
	sUp = cfarNorm(powerCorr(corrUp))
	sDn = cfarNorm(powerCorr(corrDn))
	half := proto.ChirpHalfSamp
	best4.s4 = -1
	best2.s2 = -1
	best4.bw, best2.bw = bw, bw
	last2 := len(sUp) - 1
	// Full sample resolution so the reported peak is the true maximum.
	stride := 1
	for i := 0; i <= last2; i += stride {
		for d := -maxLag; d <= maxLag; d++ {
			j := i + half + d
			if j < 0 || j >= len(sDn) {
				continue
			}
			if sUp[i] < 4 || sDn[j] < 4 {
				continue
			}
			s2 := sUp[i] + sDn[j]
			if s2 > best2.s2 {
				best2 = chirpScore{i: i, d: d, s2: s2, bw: bw}
			}
			i2 := i + 2*half
			j2 := i2 + half + d
			if i2 < len(sUp) && j2 >= 0 && j2 < len(sDn) && sUp[i2] >= 4 && sDn[j2] >= 4 {
				s2b := sUp[i2] + sDn[j2]
				s4 := s2 + s2b
				if s4 > best4.s4 {
					best4 = chirpScore{i: i, d: d, s2: s2, s4: s4, s2copy2: s2b, bw: bw}
				}
			}
		}
	}
	// Local refine around the coarse peaks.
	refine := func(sc chirpScore, control bool) chirpScore {
		if sc.s2 < 0 && sc.s4 < 0 {
			return sc
		}
		best := sc
		for i := sc.i - stride; i <= sc.i+stride; i++ {
			if i < 0 || i > last2 {
				continue
			}
			for d := sc.d - 2; d <= sc.d+2; d++ {
				j := i + half + d
				if j < 0 || j >= len(sDn) || sUp[i] < 4 || sDn[j] < 4 {
					continue
				}
				s2 := sUp[i] + sDn[j]
				if !control && s2 > best.s2 {
					best = chirpScore{i: i, d: d, s2: s2, bw: bw}
				}
				if control {
					i2 := i + 2*half
					j2 := i2 + half + d
					if i2 < len(sUp) && j2 >= 0 && j2 < len(sDn) && sUp[i2] >= 4 && sDn[j2] >= 4 {
						s2b := sUp[i2] + sDn[j2]
						s4 := s2 + s2b
						if s4 > best.s4 {
							best = chirpScore{i: i, d: d, s2: s2, s4: s4, s2copy2: s2b, bw: bw}
						}
					}
				}
			}
		}
		return best
	}
	best2 = refine(best2, false)
	best4 = refine(best4, true)
	return best4, best2, sUp, sDn
}

func threshS4(minPeak float64) float64 {
	if minPeak >= 1 {
		return minPeak
	}
	return cfarS4
}

func threshS2(minPeak float64) float64 {
	if minPeak >= 1 {
		return minPeak
	}
	return cfarS2
}

func resultFromScore(samples []float64, sc chirpScore, control bool, minPeak float64) Result {
	half := proto.ChirpHalfSamp
	start := sc.i + sc.d/2
	if start < 0 {
		start = 0
	}
	if start >= len(samples) {
		start = len(samples) - 1
	}
	bwHz := proto.ChirpBandwidthHz(sc.bw)
	cfo := float64(sc.d) * bwHz / (2 * float64(half))
	span := proto.ChirpSamples
	if control {
		span = proto.CtrlChirpSamples
	}
	cfo = refineCFOSpan(samples, start, cfo, span, sc.bw)
	if !control && sc.s2 < 90 {
		start, cfo = refineTimingCFO(samples, start, cfo, span, sc.bw)
	}
	peak := sc.s2
	found := sc.s2 >= threshS2(minPeak)
	dbl := false
	if control {
		peak = sc.s4
		found = sc.s4 >= threshS4(minPeak)
		dbl = found && sc.s2copy2 >= threshS2(0) && sc.s2copy2 >= 0.70*sc.s2
	}
	if start < 0 {
		start = 0
	}
	snr := estimateSNR(samples, start, cfo, peak, sc.bw, span)
	return Result{
		Offset: start,
		CFOHz:  cfo,
		SNRDb:  snr,
		Peak:   peak,
		Found:  found,
		Double: dbl,
		BW:     sc.bw,
	}
}

// Detect slides CFAR-normalised matched filters and combines chirp halves
// before thresholding. Control frames use the 320 ms double chirp (S4);
// data frames use the 160 ms single chirp (S2).
func Detect(samples []float64, minPeak float64) Result {
	best := detectOnce(samples, minPeak)
	if best.Found && math.Abs(best.CFOHz) > 250 {
		best.Found = false
	}
	// A chirp at sample 0 with large CFO can push the up-peak off the
	// front of the buffer. Retry after trial derotations.
	nearMiss := !best.Found && best.Peak >= 0.5*threshS2(minPeak)
	if nearMiss || (best.Found && best.Offset < proto.ChirpHalfSamp && math.Abs(best.CFOHz) > 40) {
		for _, trial := range []float64{-200, -150, -100, -50, 50, 100, 150, 200} {
			corr := ApplyCFOCorrection(samples, trial)
			r := detectOnce(corr, minPeak)
			if !r.Found || math.Abs(r.CFOHz) > 80 {
				continue
			}
			r.CFOHz += trial
			if math.Abs(r.CFOHz) > 250 {
				continue
			}
			if !best.Found || r.Peak > best.Peak {
				best = r
			}
		}
	}
	return best
}

func detectOnce(samples []float64, minPeak float64) Result {
	if len(samples) < proto.ChirpSamples {
		return Result{}
	}
	best := Result{}
	for _, bw := range []int{2300, 500} {
		// Always use the wide lag window so ±200 Hz CFO still lands on the
		// true up/down pair. A narrow-only lock can exceed S2 on a sidelobe.
		r := detectBW(samples, minPeak, bw, lagWide)
		switch {
		case r.Found && (!best.Found || r.Peak > best.Peak):
			best = r
		case !best.Found && !r.Found && r.Peak > best.Peak:
			best = r
		}
		if best.Found && best.Peak >= 80 && best.BW == 2300 {
			break
		}
	}
	if best.Found && best.Peak < 200 && best.Offset >= 1000 {
		best = preferEarlierLock(samples, best, minPeak)
	}
	return best
}

func preferEarlierLock(samples []float64, best Result, minPeak float64) Result {
	prefix := samples[:best.Offset]
	if len(prefix) < proto.ChirpSamples {
		return best
	}
	r := detectBW(prefix, minPeak, best.BW, lagWide)
	if r.Found && r.Offset < best.Offset && r.Peak >= best.Peak {
		return r
	}
	return best
}

func detectBW(samples []float64, minPeak float64, bw, maxLag int) Result {
	best4, best2, sUp, sDn := scoreBuffer(samples, bw, maxLag)

	// A false S4 peak inside Gear L FSK must not override a much stronger
	// single-chirp lock at the true data preamble.
	if best4.s4 >= threshS4(minPeak) && best4.s2copy2 >= threshS2(minPeak) && best4.s2copy2 >= 0.70*best4.s2 && best4.s2 >= 0.60*best2.s2 {
		best4 = earliestS4(sUp, sDn, best4, maxLag, threshS4(minPeak))
		// S4 detection can bias the shared lag; recover timing/CFO from the
		// stronger 2-half lock of copy #1 or copy #2.
		best4 = refineControlFromS2(sUp, sDn, best4, maxLag)
		return resultFromScore(samples, best4, true, minPeak)
	}
	if best2.s2 >= threshS2(minPeak) {
		best2 = earliestS2(sUp, sDn, best2, maxLag, threshS2(minPeak))
		r := resultFromScore(samples, best2, false, minPeak)
		// A data-length lock 160 ms into a control preamble is copy #2.
		// Copy #2 of a control preamble sits one chirp after copy #1.
		// A short leftover prefix must not be treated as that first copy.
		if best2.i >= proto.ChirpSamples-80 {
			prevI := best2.i - proto.ChirpSamples
			scoreI := prevI
			if scoreI < 0 {
				scoreI = 0
			}
			if prevI >= -80 {
				prev4, _, _, _ := scoreAtCopy(samples, bw, maxLag, scoreI)
				if prev4.s2 >= threshS2(minPeak) && prev4.s2+best2.s2 >= threshS4(minPeak) {
					r.Copy = 1
					r.Double = true
					r.Offset = scoreI + prev4.d/2
					if r.Offset < 0 {
						r.Offset = 0
					}
					r.Peak = prev4.s2 + best2.s2
					r.Found = true
				}
			}
		}
		if !r.Double && best2.i+proto.CtrlChirpSamples <= len(samples) {
			next, _, _, _ := scoreAtCopy(samples, bw, maxLag, best2.i+proto.ChirpSamples)
			// A second copy must look like another chirp, not Gear L FSK or
			// OFDM that happens to correlate with the LFM template.
			if next.s2 >= threshS2(minPeak) && next.s2 >= 0.45*best2.s2 && best2.s2+next.s2 >= threshS4(minPeak) {
				r.Double = true
				r.Peak = best2.s2 + next.s2
			}
		}
		return r
	}
	peak := best2.s2
	if best4.s4 > peak {
		peak = best4.s4
	}
	return Result{Peak: peak, BW: bw}
}

func refineControlFromS2(sUp, sDn []float64, sc chirpScore, maxLag int) chirpScore {
	if sUp == nil {
		return sc
	}
	half := proto.ChirpHalfSamp
	best := chirpScore{s2: -1, bw: sc.bw}
	for _, i0 := range []int{sc.i, sc.i + 2*half} {
		for di := -4; di <= 4; di++ {
			i := i0 + di
			if i < 0 || i >= len(sUp) {
				continue
			}
			for d := -maxLag; d <= maxLag; d++ {
				j := i + half + d
				if j < 0 || j >= len(sDn) {
					continue
				}
				s2 := sUp[i] + sDn[j]
				if s2 > best.s2 {
					best = chirpScore{i: i, d: d, s2: s2, bw: sc.bw}
				}
			}
		}
	}
	if best.s2 < 0 {
		return sc
	}
	// Keep copy #1 timing when copy #2 won the S2 refine.
	if best.i >= sc.i+half {
		best.i -= 2 * half
		if best.i < 0 {
			best.i = 0
		}
	}
	sc.i, sc.d, sc.s2 = best.i, best.d, best.s2
	return sc
}

func earliestS2(sUp, sDn []float64, best chirpScore, maxLag int, thresh float64) chirpScore {
	if sUp == nil {
		return best
	}
	half := proto.ChirpHalfSamp
	// best is already the strongest S2 peak. A far earlier peak may
	// replace it only when it is nearly as strong, so a weak precursor
	// cannot steal the lock. A nearby earlier ray may replace it inside
	// 2 ms when it is at least 70% of the peak.
	far := 0.95 * best.s2
	if far < thresh {
		far = thresh
	}
	for i := 0; i < best.i; i++ {
		localD, localS := 0, -1.0
		for d := -maxLag; d <= maxLag; d++ {
			j := i + half + d
			if j < 0 || j >= len(sDn) {
				continue
			}
			s2 := sUp[i] + sDn[j]
			if s2 > localS {
				localS, localD = s2, d
			}
		}
		if localS >= far {
			return chirpScore{i: i, d: localD, s2: localS, bw: best.bw}
		}
	}
	need := 0.70 * best.s2
	if need < thresh {
		need = thresh
	}
	start := best.i - 24
	if start < 0 {
		start = 0
	}
	for i := start; i < best.i; i++ {
		localD, localS := 0, -1.0
		for d := -maxLag; d <= maxLag; d++ {
			j := i + half + d
			if j < 0 || j >= len(sDn) {
				continue
			}
			s2 := sUp[i] + sDn[j]
			if s2 > localS {
				localS, localD = s2, d
			}
		}
		if localS >= need {
			return chirpScore{i: i, d: localD, s2: localS, bw: best.bw}
		}
	}
	return best
}

func earliestS4(sUp, sDn []float64, best chirpScore, maxLag int, thresh float64) chirpScore {
	if sUp == nil {
		return best
	}
	half := proto.ChirpHalfSamp
	// best is already the strongest S4 peak. A far earlier peak may
	// replace it only when it is nearly as strong, so a weak precursor
	// cannot steal the lock. A nearby earlier ray may replace it inside
	// 2 ms when it is at least 70% of the peak.
	far := 0.95 * best.s4
	if far < thresh {
		far = thresh
	}
	for i := 0; i < best.i; i++ {
		local := chirpScore{i: i, s4: -1, bw: best.bw}
		for d := -maxLag; d <= maxLag; d++ {
			j := i + half + d
			i2 := i + 2*half
			j2 := i2 + half + d
			if j < 0 || j >= len(sDn) || i2 >= len(sUp) || j2 < 0 || j2 >= len(sDn) {
				continue
			}
			s2 := sUp[i] + sDn[j]
			s2b := sUp[i2] + sDn[j2]
			s4 := s2 + s2b
			if s4 > local.s4 {
				local = chirpScore{i: i, d: d, s2: s2, s4: s4, s2copy2: s2b, bw: best.bw}
			}
		}
		if local.s4 >= far {
			return local
		}
	}
	need := 0.70 * best.s4
	if need < thresh {
		need = thresh
	}
	start := best.i - 24
	if start < 0 {
		start = 0
	}
	for i := start; i < best.i; i++ {
		local := chirpScore{i: i, s4: -1, bw: best.bw}
		for d := -maxLag; d <= maxLag; d++ {
			j := i + half + d
			i2 := i + 2*half
			j2 := i2 + half + d
			if j < 0 || j >= len(sDn) || i2 >= len(sUp) || j2 < 0 || j2 >= len(sDn) {
				continue
			}
			s2 := sUp[i] + sDn[j]
			s2b := sUp[i2] + sDn[j2]
			s4 := s2 + s2b
			if s4 > local.s4 {
				local = chirpScore{i: i, d: d, s2: s2, s4: s4, s2copy2: s2b, bw: best.bw}
			}
		}
		if local.s4 >= need {
			return local
		}
	}
	return best
}

func scoreAtCopy(samples []float64, bw, maxLag, i0 int) (chirpScore, chirpScore, []float64, []float64) {
	best4, best2, sUp, sDn := scoreBuffer(samples, bw, maxLag)
	if i0 < 0 || sUp == nil {
		return best4, best2, sUp, sDn
	}
	half := proto.ChirpHalfSamp
	local := chirpScore{i: i0, bw: bw, s2: -1}
	for d := -maxLag; d <= maxLag; d++ {
		j := i0 + half + d
		if i0 >= len(sUp) || j < 0 || j >= len(sDn) {
			continue
		}
		s2 := sUp[i0] + sDn[j]
		if s2 > local.s2 {
			local = chirpScore{i: i0, d: d, s2: s2, bw: bw}
		}
	}
	return local, local, sUp, sDn
}

// DetectCandidates returns up to maxN local chirp peaks from a rolling
// CFAR correlation over the newest audio.
func DetectCandidates(samples []float64, minPeak float64, maxN int) []Result {
	if maxN <= 0 {
		maxN = 4
	}
	if len(samples) < proto.ChirpSamples {
		return nil
	}
	win := samples
	base := 0
	maxWin := proto.SampleRate * 2
	if len(win) > maxWin {
		base = len(win) - maxWin
		win = win[base:]
	}
	r := Detect(win, minPeak)
	if r.Found {
		r.Offset += base
		return []Result{r}
	}
	return nil
}

func absIntSync(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func analyticPreambleBW(bw int) []complex128 {
	return dsp.Hilbert(PreambleBW(1, bw))
}

func analyticSpan(bw, span int) []complex128 {
	if span >= proto.CtrlChirpSamples {
		return dsp.Hilbert(DoublePreambleBW(1, bw))
	}
	return analyticPreambleBW(bw)
}

func analyticMetric(seg, tmpl []complex128, cfo float64) float64 {
	n := len(seg)
	if len(tmpl) < n {
		n = len(tmpl)
	}
	var acc complex128
	w := -2 * math.Pi * cfo / float64(proto.SampleRate)
	step := dsp.Expj(w)
	ph := complex(1, 0)
	for i := 0; i < n; i++ {
		acc += seg[i] * ph * dsp.Conj(tmpl[i])
		ph *= step
		if i&31 == 31 {
			// Keep the rotating phasor on the unit circle.
			mag := math.Hypot(real(ph), imag(ph))
			if mag > 0 {
				ph /= complex(mag, 0)
			}
		}
	}
	return dsp.Mag2(acc)
}

func refineTimingCFO(samples []float64, start int, coarse float64, span, bw int) (int, float64) {
	bestStart := start
	bestCFO := refineCFOSpan(samples, start, coarse, span, bw)
	bestMet := analyticAt(samples, bestStart, bestCFO, span, bw)
	for d := -24; d <= 24; d += 4 {
		st := start + d
		if st < 0 || st+span > len(samples) {
			continue
		}
		cfo := refineCFOSpan(samples, st, coarse, span, bw)
		met := analyticAt(samples, st, cfo, span, bw)
		if met > bestMet {
			bestMet = met
			bestStart = st
			bestCFO = cfo
		}
	}
	return bestStart, bestCFO
}

func analyticAt(samples []float64, start int, cfo float64, span, bw int) float64 {
	if start < 0 || start+span > len(samples) {
		if start >= 0 && start+proto.ChirpSamples <= len(samples) {
			span = proto.ChirpSamples
		} else {
			return 0
		}
	}
	seg := dsp.Hilbert(samples[start : start+span])
	tmpl := analyticSpan(bw, span)
	return analyticMetric(seg, tmpl, cfo)
}

func refineCFOSpan(samples []float64, start int, coarse float64, span, bw int) float64 {
	if start < 0 || start+span > len(samples) {
		if start >= 0 && start+proto.ChirpSamples <= len(samples) {
			span = proto.ChirpSamples
		} else {
			return coarse
		}
	}
	seg := dsp.Hilbert(samples[start : start+span])
	tmpl := analyticSpan(bw, span)
	best := coarse
	bestMet := -1.0
	// Echo and bandpass can bias the lag CFO by more than 2.5 Hz. Sweep a
	// wider window first, then apply the spec 0.15 Hz fine grid.
	for df := coarse - 60; df <= coarse+60+1e-9; df += 0.5 {
		met := analyticMetric(seg, tmpl, df)
		if met > bestMet {
			bestMet = met
			best = df
		}
	}
	coarse = best
	bestMet = -1
	for df := coarse - 2.5; df <= coarse+2.5+1e-9; df += 0.15 {
		met := analyticMetric(seg, tmpl, df)
		if met > bestMet {
			bestMet = met
			best = df
		}
	}
	return best
}

func estimateSNR(samples []float64, start int, cfo, peak float64, bw, span int) float64 {
	if span <= 0 {
		span = proto.ChirpSamples
	}
	if start >= 0 && start+span <= len(samples) {
		seg := samples[start : start+span]
		if math.Abs(cfo) > 0.05 {
			seg = ApplyCFOCorrection(seg, cfo)
		}
		var tmpl []float64
		if span >= proto.CtrlChirpSamples {
			tmpl = DoublePreambleBW(1, bw)
		} else {
			tmpl = PreambleBW(1, bw)
		}
		n := span
		if len(tmpl) < n {
			n = len(tmpl)
		}
		var dot, tt float64
		for i := 0; i < n; i++ {
			dot += seg[i] * tmpl[i]
			tt += tmpl[i] * tmpl[i]
		}
		if tt > 0 {
			gain := dot / tt
			var sig, noise float64
			for i := 0; i < n; i++ {
				s := gain * tmpl[i]
				d := seg[i] - s
				sig += s * s
				noise += d * d
			}
			sig /= float64(n)
			noise /= float64(n)
			if noise < 1e-12 {
				noise = 1e-12
			}
			noise2500 := noise * (2500.0 / 6000.0)
			db := 10 * math.Log10(sig/noise2500+1e-12)
			if db > 40 {
				db = 40
			}
			if db < -30 {
				db = -30
			}
			// Multipath/echo inflates the sample residual. Keep the CFAR
			// peak as a floor so a strong lock is not reported as 0 dB.
			if peak > 0 {
				cfar := 10*math.Log10(peak/cfarS2+1e-12) - 4
				if cfar > db {
					db = cfar
				}
				if db > 40 {
					db = 40
				}
			}
			return db
		}
	}
	if peak <= 0 {
		return -30
	}
	db := 10 * math.Log10(peak/cfarS2+1e-12)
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
