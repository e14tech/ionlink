// Package sync generates and detects the IonLink LFM chirp preambles.
package sync

import (
	"fmt"
	"math"
	"sync"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

// CFAR scores are matched-filter powers normalised by the buffer median.
// The template is the transmitted real chirp mixed to baseband, so the
// delay-Doppler peak that CFO recovery uses stays intact. Noise S2 maxima
// on a short buffer sit near 40–55, and a −14 dB chirp is often only a
// little above that, so the lock floor stays at the original 15/22 and
// longer buffers raise the floor with the log of the search length.
const (
	cfarS2      = 15.0
	cfarS4      = 22.0
	lowS2       = 15.0
	lowS4       = 22.0
	refPos2     = 1561 // S2 offsets in the −14 dB timing buffer
	refPos4     = 1561
	slopeS2     = 28.0 // long buffers see noise-median CFAR, so the floor rises fast
	slopeS4     = 32.0
	cfarS2copy2 = 6.0 // each copy of a double chirp
	halfGate    = 4.0 // per-half floor for a single-chirp S2 pair
	s4HalfGate  = 2.0 // per-half floor inside S4, so one faded half cannot veto it
	copyLagTol  = 6   // ±3 Hz: both copies of one preamble share the CFO lag
	lagNarrow   = 60
	lagWide     = 800 // ±200 Hz on the 500 Hz chirp (d ≈ 3.84 samples/Hz)
)

// Result is a successful preamble detection.
//
// SNRDb is the estimated SNR in dB referenced to 2500 Hz. When SNRValid is
// false the number is a compatibility placeholder only and must never drive
// gear selection. The engine keeps its previous valid SNR, or treats SNR as
// unknown and leaves the gear alone if there is none.
//
// Callers should retain at least 120 ms of audio before the chirp. The
// estimator itself needs 90 ms (10 ms guard + 80 ms gap).
type Result struct {
	Offset int     // sample index of chirp start (first copy for a double chirp)
	CFOHz  float64 // coarse carrier-frequency offset
	SNRDb  float64 // estimated SNR in dB (2.5 kHz reference); ignore unless SNRValid
	Peak   float64 // CFAR combined score (S4 for control, S2 for data)
	Found  bool
	Copy   int // 0 = first/only chirp, 1 = second copy of a control double-chirp
	Double bool
	BW     int // 500 or 2300 chirp band that locked
	// SNRValid is false when the in-band noise measurement was required but
	// unavailable. SNRDb is then for compatibility only and must never drive
	// gear selection.
	SNRValid      bool
	PreBurstNoise PreBurstNoise
	thr           float64
	snrMethod     int
	preBurstRatio float64
	snrAmbiguous  bool
	snrFiltered   bool
	snrDropped    int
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
		// Real passband chirp mixed to baseband, matching the transmitted
		// preamble. The analytic form rejects the correlation image and
		// loses the delay-Doppler peak that CFO recovery depends on.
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

// cfarNormLocal divides matched-filter power by max(globalMedianNorm, localNoise).
// localNoise[i] is the expected noise correlator power from the energy in that
// 80 ms window. Stationary AWGN keeps localNoise ≈ globalMedianNorm, so weak
// HF chirps lose no sensitivity. A click or QRN burst raises local energy
// without matching the chirp, and the score collapses.
func cfarNormLocal(p, localEnergy []float64, tmplEnergy float64, nSamp int) []float64 {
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
	useLocal := len(localEnergy) == len(p) && tmplEnergy > 0 && nSamp > 0
	// Empirical calibration on stationary bandpassed AWGN: MixDown plus the
	// raised-cosine skirts make unscaled localN ≈ 0.623·n0, so 1.60 brings
	// localN onto n0. Subtract the matched real-chirp energy so a true
	// preamble is not self-cancelled by its own local power.
	const bwScale = 1.60
	for i, v := range p {
		n := n0
		if useLocal {
			eNoise := localEnergy[i] - 2.0*v/tmplEnergy
			if eNoise < 0 {
				eNoise = 0
			}
			localN := (eNoise * tmplEnergy / float64(nSamp)) * bwScale
			if localN > n {
				n = localN
			}
		}
		out[i] = v / n
	}
	return out
}

func windowEnergy(x []float64, win, nPos int) []float64 {
	out := make([]float64, nPos)
	if win <= 0 || nPos <= 0 || len(x) < win {
		return out
	}
	var sum float64
	for i := 0; i < win; i++ {
		sum += x[i] * x[i]
	}
	out[0] = sum
	last := nPos
	if max := len(x) - win + 1; last > max {
		last = max
	}
	for i := 1; i < last; i++ {
		sum += x[i+win-1]*x[i+win-1] - x[i-1]*x[i-1]
		if sum < 0 {
			sum = 0
		}
		out[i] = sum
	}
	return out
}

func chirpTemplateEnergy(bw int) float64 {
	lo, hi := proto.ChirpBand(bw)
	tmpl := basebandChirp(proto.ChirpHalfSamp, lo, hi)
	var e float64
	for _, v := range tmpl {
		e += dsp.Mag2(v)
	}
	return e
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

// chirpSpectrum returns the conjugate FFT of a baseband chirp template
// zero-padded to nfft, cached per template and size.
func chirpSpectrum(nSamp int, f0, f1 float64, nfft int) []complex128 {
	key := fmt.Sprintf("spec:%d:%.1f:%.1f:%d", nSamp, f0, f1, nfft)
	specMu.Lock()
	s, ok := specCache[key]
	specMu.Unlock()
	if ok {
		return s
	}
	t := basebandChirp(nSamp, f0, f1)
	s = make([]complex128, nfft)
	copy(s, t)
	dsp.FFT(s)
	for i, v := range s {
		s[i] = dsp.Conj(v)
	}
	specMu.Lock()
	specCache[key] = s
	specMu.Unlock()
	return s
}

var (
	specMu    sync.Mutex
	specCache = map[string][]complex128{}
)

// matchedPower returns |sum_k bb[i+k]*conj(tmpl[k])|^2 for every full
// overlap i, for the up and down chirp templates, from one forward FFT.
func matchedPower(bb []complex128, bw int) (pUp, pDn []float64) {
	half := proto.ChirpHalfSamp
	n := len(bb) - half + 1
	if n <= 0 {
		return nil, nil
	}
	lo, hi := proto.ChirpBand(bw)
	nfft := dsp.NextPow2(len(bb))
	sig := make([]complex128, nfft)
	copy(sig, bb)
	dsp.FFT(sig)
	run := func(spec []complex128) []float64 {
		x := make([]complex128, nfft)
		for i := range x {
			x[i] = sig[i] * spec[i]
		}
		dsp.IFFT(x)
		return powerCorr(x[:n])
	}
	pUp = run(chirpSpectrum(half, lo, hi, nfft))
	pDn = run(chirpSpectrum(half, hi, lo, nfft))
	return pUp, pDn
}

// windowMax returns, for each i in [0,n), the maximum of v over
// j in [i+off-maxLag, i+off+maxLag] clipped to v, and the leftmost j that
// reaches it. An empty or all -Inf window reports -Inf and j = -1.
func windowMax(v []float64, n, off, maxLag int) ([]float64, []int) {
	best := make([]float64, n)
	arg := make([]int, n)
	dq := make([]int, 0, 2*maxLag+2)
	head, next := 0, 0
	last := len(v) - 1
	for i := 0; i < n; i++ {
		lo := i + off - maxLag
		if lo < 0 {
			lo = 0
		}
		hi := i + off + maxLag
		if hi > last {
			hi = last
		}
		if next < lo {
			next = lo
		}
		for ; next <= hi; next++ {
			for len(dq) > head && v[dq[len(dq)-1]] < v[next] {
				dq = dq[:len(dq)-1]
			}
			dq = append(dq, next)
		}
		for head < len(dq) && dq[head] < lo {
			head++
		}
		if head > 4096 {
			dq = append(dq[:0], dq[head:]...)
			head = 0
		}
		if head < len(dq) && !math.IsInf(v[dq[head]], -1) {
			best[i], arg[i] = v[dq[head]], dq[head]
		} else {
			best[i], arg[i] = math.Inf(-1), -1
		}
	}
	return best, arg
}

// pairSum returns sDn[j] + sDn[j+2*half] (copy #2 down-chirp aligned with
// copy #1), or -Inf where copy #2 falls off the buffer or fails the gate.
func pairSum(sDn []float64, gate float64) []float64 {
	off := 2 * proto.ChirpHalfSamp
	out := make([]float64, len(sDn))
	for j := range out {
		j2 := j + off
		if j2 >= len(sDn) || sDn[j] < gate || sDn[j2] < gate {
			out[j] = math.Inf(-1)
			continue
		}
		out[j] = sDn[j] + sDn[j2]
	}
	return out
}

func gated(v []float64, gate float64) []float64 {
	out := make([]float64, len(v))
	for i, x := range v {
		if x < gate {
			out[i] = math.Inf(-1)
		} else {
			out[i] = x
		}
	}
	return out
}

type chirpScan struct {
	best4, best2 chirpScore
	sUp, sDn     []float64
	pUp, pDn     []float64
	energy       []float64
	tmplE        float64
}

func scoreBuffer(samples []float64, bw, maxLag int) (best4, best2 chirpScore, sUp, sDn []float64) {
	sc := scanChirps(samples, bw, maxLag)
	return sc.best4, sc.best2, sc.sUp, sc.sDn
}

func scanChirps(samples []float64, bw, maxLag int) chirpScan {
	var best4, best2 chirpScore
	var sUp, sDn []float64
	need := proto.ChirpHalfSamp
	if len(samples) < 2*need {
		return chirpScan{}
	}
	clipped := dsp.SoftClipQRN(samples)
	bb := dsp.MixDown(clipped, float64(proto.SampleRate), proto.CenterHz)
	pUp, pDn := matchedPower(bb, bw)
	if len(pUp) == 0 || len(pDn) == 0 {
		return chirpScan{}
	}
	halfWin := proto.ChirpHalfSamp
	localE := windowEnergy(clipped, halfWin, len(pUp))
	tmplE := chirpTemplateEnergy(bw)
	sUp = cfarNormLocal(pUp, localE, tmplE, halfWin)
	sDn = cfarNormLocal(pDn, localE[:len(pDn)], tmplE, halfWin)
	half := proto.ChirpHalfSamp
	best4.s4 = -1
	best2.s2 = -1
	best4.bw, best2.bw = bw, bw
	last2 := len(sUp) - 1
	// Full sample resolution: for each up-chirp index the best down-chirp
	// lag is a sliding-window maximum, so the search is O(N) per buffer.
	stride := 1
	dnMax, dnArg := windowMax(gated(sDn, halfGate), len(sUp), half, maxLag)
	pairMax, pairArg := windowMax(pairSum(sDn, s4HalfGate), len(sUp), half, maxLag)
	for i := 0; i <= last2; i++ {
		if sUp[i] >= halfGate {
			if j := dnArg[i]; j >= 0 && !math.IsInf(dnMax[i], -1) {
				if s2 := sUp[i] + sDn[j]; s2 > best2.s2 {
					best2 = chirpScore{i: i, d: j - i - half, s2: s2, bw: bw}
				}
			}
		}
		i2 := i + 2*half
		if sUp[i] < s4HalfGate || i2 >= len(sUp) || sUp[i2] < s4HalfGate {
			continue
		}
		if j := pairArg[i]; j >= 0 && !math.IsInf(pairMax[i], -1) {
			j2 := j + 2*half
			s2 := sUp[i] + sDn[j]
			s2b := sUp[i2] + sDn[j2]
			if s4 := s2 + s2b; s4 > best4.s4 {
				best4 = chirpScore{i: i, d: j - i - half, s2: s2, s4: s4, s2copy2: s2b, bw: bw}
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
				gate := halfGate
				if control {
					gate = s4HalfGate
				}
				if j < 0 || j >= len(sDn) || sUp[i] < gate || sDn[j] < gate {
					continue
				}
				s2 := sUp[i] + sDn[j]
				if !control && s2 > best.s2 {
					best = chirpScore{i: i, d: d, s2: s2, bw: bw}
				}
				if control {
					i2 := i + 2*half
					j2 := i2 + half + d
					if i2 < len(sUp) && j2 >= 0 && j2 < len(sDn) && sUp[i2] >= gate && sDn[j2] >= gate {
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
	return chirpScan{best4: best4, best2: best2, sUp: sUp, sDn: sDn, pUp: pUp, pDn: pDn, energy: localE, tmplE: tmplE}
}

// firstCopyRho is the weaker half's local-energy-normalised correlation at
// copy #1, on a 0–2 scale. Each half is searched within ±12 samples. If the
// nominal start lies before the buffer, only the down half is judged.
func firstCopyRho(sc chirpScan, i0, d int) float64 {
	if sc.tmplE <= 0 || len(sc.pUp) == 0 || len(sc.energy) == 0 {
		return 0
	}
	half := proto.ChirpHalfSamp
	up, dn := 0.0, 0.0
	for k := i0 - 12; k <= i0+12; k++ {
		if k >= 0 && k < len(sc.pUp) && k < len(sc.energy) && sc.energy[k] > 0 {
			if v := 2 * sc.pUp[k] / (sc.tmplE * sc.energy[k]); v > up {
				up = v
			}
		}
		j := k + half + d
		if j >= 0 && j < len(sc.pDn) && j < len(sc.energy) && sc.energy[j] > 0 {
			if v := 2 * sc.pDn[j] / (sc.tmplE * sc.energy[j]); v > dn {
				dn = v
			}
		}
	}
	if i0 < 0 {
		return dn
	}
	if dn < up {
		return dn
	}
	return up
}

func firstCopyOK(ratio, rho float64) bool {
	return (ratio >= 0.15 && rho >= 0.05) || rho >= 0.20
}

// thresholds holds the S2/S4 lock thresholds for one correlation buffer.
type thresholds struct {
	s2, s4 float64
}

// searchThresh returns thresholds for a buffer with nPos up-chirp offsets,
// keeping the noise false-lock probability per call roughly constant.
// minPeak >= 1 overrides both.
func searchThresh(minPeak float64, nPos int) thresholds {
	if minPeak >= 1 {
		return thresholds{s2: minPeak, s4: minPeak}
	}
	scale := func(base float64, n, ref int, slope, cap float64) float64 {
		if n <= ref {
			return base
		}
		t := base + slope*math.Log(float64(n)/float64(ref))
		if t > cap {
			t = cap
		}
		return t
	}
	return thresholds{
		s2: scale(cfarS2, nPos, refPos2, slopeS2, 120),
		s4: scale(cfarS4, nPos, refPos4, slopeS4, 160),
	}
}

func resultFromScore(samples []float64, sc chirpScore, control bool, th thresholds) Result {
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
	if start < 0 {
		start = 0
	}
	peak := sc.s2
	found := sc.s2 >= th.s2
	dbl := false
	thr := th.s2
	if control {
		peak = sc.s4
		thr = th.s4
		found = sc.s4 >= th.s4
		dbl = found && sc.s2copy2 >= cfarS2copy2 && sc.s2copy2 >= 0.35*sc.s2
	}
	return Result{
		Offset: start,
		CFOHz:  cfo,
		Peak:   peak,
		Found:  found,
		Double: dbl,
		BW:     sc.bw,
		thr:    thr,
	}
}

// Detect slides CFAR-normalised matched filters and combines chirp halves
// before thresholding. Control frames use the 320 ms double chirp (S4);
// data frames use the 160 ms single chirp (S2).
//
// SNR uses the same bandpassed buffer as detection. Callers should keep at
// least 120 ms of audio before the chirp; the estimator needs 90 ms.
func Detect(samples []float64, minPeak float64) Result {
	return detectSNR(samples, minPeak, snrOpts{})
}

// DetectInsideBurst is Detect for a frame that continues a burst. The audio
// immediately before the chirp is the previous frame's payload and is not
// used as noise. saved is the PreBurstNoise from the first frame of the burst.
func DetectInsideBurst(samples []float64, minPeak float64, saved PreBurstNoise) Result {
	return detectSNR(samples, minPeak, snrOpts{insideBurst: true, saved: saved})
}

func detectSNR(samples []float64, minPeak float64, opt snrOpts) Result {
	if len(samples) < proto.ChirpSamples {
		return Result{}
	}
	// Bandpass first so DC offset or 60 Hz hum on a muted mic cannot bypass
	// the silence floor. The floor stays at −80 dBFS so a −58 dBFS IC-7410
	// USB-D noise floor still detects. detectCandidatesSNR uses detectSNR, so
	// it inherits this RXBandpass + post-bandpass RMS guard.
	raw := samples
	samples = dsp.RXBandpass(samples)
	if dsp.RMS(samples) < dsp.RXSilenceRMS() {
		return Result{}
	}
	best := detectOnce(samples, minPeak)
	if best.Found && math.Abs(best.CFOHz) > 250 {
		best.Found = false
	}
	// A chirp at sample 0 with large CFO can push the up-peak off the
	// front of the buffer, and the uncorrected score then sits below the
	// lock floor. Retry the trial derotations on that near miss.
	near := best.thr
	if near <= 0 {
		near = cfarS2
	}
	// A noise maximum sits well below the long-buffer floor. Retry only a
	// score that nearly locked, or the gear-CFO case never reaches the floor.
	if best.Found && best.Offset < proto.ChirpHalfSamp && math.Abs(best.CFOHz) > 40 {
		best = retryCFO(samples, minPeak, best, false)
	} else if !best.Found && best.thr > 0 && best.thr < 40 && best.Peak >= 0.5*best.thr {
		// Short buffers keep the original near-miss retry. Their CFAR scores
		// are compressed, and −14 dB sometimes locks only after derotation.
		best = retryCFO(samples, minPeak, best, false)
	} else if !best.Found && best.thr >= 40 && best.Peak >= 0.40*best.thr {
		// A frame that starts at sample 0 with large CFO scores below the
		// long-buffer floor, and the best miss is often a later sidelobe.
		// Trial derotation of the prefix is enough to recover it. The long
		// threshold keeps a noise prefix from locking.
		best = retryCFO(samples, minPeak, best, true)
	}
	applySNR(&best, samples, raw, opt)
	if opt.insideBurst && opt.saved.valid && (opt.saved.bw == 0 || opt.saved.bw == best.BW) {
		best.PreBurstNoise = opt.saved
	}
	return best
}

func retryCFO(samples []float64, minPeak float64, best Result, prefixOnly bool) Result {
	src := samples
	pass := minPeak
	if prefixOnly {
		if len(src) > 3600 {
			src = src[:3600]
		}
		pass = best.thr
	}
	for _, trial := range []float64{-200, -150, -100, -50, 50, 100, 150, 200} {
		corr := ApplyCFOCorrection(src, trial)
		r := detectOnce(corr, pass)
		if !r.Found || math.Abs(r.CFOHz) > 80 {
			continue
		}
		if prefixOnly && r.Offset >= proto.ChirpHalfSamp {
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
	}
	// A 500 Hz chirp (gears 0–2) also correlates with the 2300 Hz template,
	// often with a large bogus CFO. Keep the stronger band instead of
	// stopping at the first 2300 Hz lock above the noise floor.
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
	sc := scanChirps(samples, bw, maxLag)
	best4, best2, sUp, sDn := sc.best4, sc.best2, sc.sUp, sc.sDn
	th := searchThresh(minPeak, len(sUp))

	// A false S4 peak inside Gear L FSK must not override a much stronger
	// single-chirp lock at the true data preamble.
	if best4.s4 >= th.s4 && best4.s2copy2 >= cfarS2copy2 && best4.s2copy2 >= 0.35*best4.s2 && best4.s2 >= 0.60*best2.s2 {
		cand := earliestS4(sUp, sDn, best4, maxLag, th.s4)
		// S4 detection can bias the shared lag; recover timing/CFO from the
		// stronger 2-half lock of copy #1 or copy #2.
		cand = refineControlFromS2(sUp, sDn, cand, maxLag)
		if r := resultFromScore(samples, cand, true, th); r.Found && r.Double {
			return r
		}
	}
	if best2.s2 >= th.s2 {
		best2 = earliestS2(sUp, sDn, best2, maxLag, th.s2)
		r := resultFromScore(samples, best2, false, th)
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
				// Copy #1 must sit at the same CFO lag. Cross-chirp
				// sidelobes of a strong data preamble land at random lags.
				prev4 := scoreAtCopy(sUp, sDn, bw, scoreI, best2.d, copyLagTol)
				// Copy #1 may be far weaker than copy #2 after AGC settle.
				// Same-lag plus local-energy rho reject a data-preamble sidelobe
				// without dropping a faint or buffer-edge first copy.
				ratio := 0.0
				if best2.s2 > 0 {
					ratio = prev4.s2 / best2.s2
				}
				rho := 0.0
				if prev4.s2 >= 15.0 && prev4.s2+best2.s2 >= th.s4 {
					rho = firstCopyRho(sc, prevI, best2.d)
				}
				if prev4.s2 >= 15.0 && firstCopyOK(ratio, rho) && prev4.s2+best2.s2 >= th.s4 {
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
			next := scoreAtCopy(sUp, sDn, bw, best2.i+proto.ChirpSamples, best2.d, copyLagTol)
			// A second copy must look like another chirp, not Gear L FSK or
			// OFDM that happens to correlate with the LFM template.
			if r.Found && next.s2 >= cfarS2copy2 && next.s2 >= 0.35*best2.s2 && best2.s2+next.s2 >= th.s4 {
				r.Double = true
				r.Peak = best2.s2 + next.s2
			}
		}
		return r
	}
	peak := best2.s2
	thr := th.s2
	off := best2.i + best2.d/2
	if best4.s4 > peak {
		peak = best4.s4
		thr = th.s4
		off = best4.i + best4.d/2
	}
	if off < 0 {
		off = 0
	}
	return Result{Offset: off, Peak: peak, BW: bw, thr: thr}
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
	// Step back only across the local 24-sample neighborhood. A whole-buffer
	// 0.95 scan can steal a real lock onto an earlier noise precursor.
	n := best.i
	if n > len(sUp) {
		n = len(sUp)
	}
	if n <= 0 {
		return best
	}
	need := 0.70 * best.s2
	if need < thresh {
		need = thresh
	}
	start := best.i - 24
	if start < 0 {
		start = 0
	}
	for i := start; i < n; i++ {
		localD, localS := 0, -1.0
		for d := -maxLag; d <= maxLag; d++ {
			j := i + half + d
			if j < 0 || j >= len(sDn) {
				continue
			}
			if s2 := sUp[i] + sDn[j]; s2 > localS {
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
	// Same rule as S2: step back only across the local 24-sample neighborhood.
	n := best.i
	if n > len(sUp) {
		n = len(sUp)
	}
	if n <= 0 {
		return best
	}
	pairs := pairSum(sDn, math.Inf(-1))
	local := func(i int, pm []float64, pa []int) chirpScore {
		i2 := i + 2*half
		j := pa[i]
		if i2 >= len(sUp) || j < 0 || math.IsInf(pm[i], -1) {
			return chirpScore{i: i, s4: -1, bw: best.bw}
		}
		j2 := j + 2*half
		s2 := sUp[i] + sDn[j]
		s2b := sUp[i2] + sDn[j2]
		return chirpScore{i: i, d: j - i - half, s2: s2, s4: s2 + s2b, s2copy2: s2b, bw: best.bw}
	}
	need := 0.70 * best.s4
	if need < thresh {
		need = thresh
	}
	nearMax, nearArg := windowMax(pairs, n, half, maxLag)
	start := best.i - 24
	if start < 0 {
		start = 0
	}
	for i := start; i < n; i++ {
		if l := local(i, nearMax, nearArg); l.s4 >= need {
			return l
		}
	}
	return best
}

// scoreAtCopy returns the best S2 pair whose up-chirp sits at index i0 and
// whose lag is within tol of d0.
func scoreAtCopy(sUp, sDn []float64, bw, i0, d0, tol int) chirpScore {
	half := proto.ChirpHalfSamp
	local := chirpScore{i: i0, bw: bw, s2: -1}
	if i0 < 0 || i0 >= len(sUp) {
		return local
	}
	for d := d0 - tol; d <= d0+tol; d++ {
		j := i0 + half + d
		if j < 0 || j >= len(sDn) {
			continue
		}
		s2 := sUp[i0] + sDn[j]
		if s2 > local.s2 {
			local = chirpScore{i: i0, d: d, s2: s2, bw: bw}
		}
	}
	return local
}

// DetectCandidates returns up to maxN local chirp peaks from a rolling
// CFAR correlation over the newest audio.
//
// Detection still examines only the last 2 seconds of a longer input.
// SNR is recomputed on the full input so the 90 ms pre-burst gap remains
// available when the chirp sits near the start of that window. Callers
// should keep at least 120 ms of audio before the chirp.
func DetectCandidates(samples []float64, minPeak float64, maxN int) []Result {
	return detectCandidatesSNR(samples, minPeak, maxN, snrOpts{})
}

// DetectCandidatesInsideBurst is DetectCandidates for a frame that continues
// a burst. Preceding payload audio is ignored for SNR.
func DetectCandidatesInsideBurst(samples []float64, minPeak float64, maxN int, saved PreBurstNoise) []Result {
	return detectCandidatesSNR(samples, minPeak, maxN, snrOpts{insideBurst: true, saved: saved})
}

func detectCandidatesSNR(samples []float64, minPeak float64, maxN int, opt snrOpts) []Result {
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
	r := detectSNR(win, minPeak, opt)
	if r.Found {
		r.Offset += base
		if base > 0 {
			full := dsp.RXBandpass(samples)
			applySNR(&r, full, samples, opt)
			if opt.insideBurst && opt.saved.valid && (opt.saved.bw == 0 || opt.saved.bw == r.BW) {
				r.PreBurstNoise = opt.saved
			}
		}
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

var analyticCache sync.Map // [2]int{bw, double} -> []complex128

func analyticSpan(bw, span int) []complex128 {
	dbl := 0
	if span >= proto.CtrlChirpSamples {
		dbl = 1
	}
	key := [2]int{bw, dbl}
	if t, ok := analyticCache.Load(key); ok {
		return t.([]complex128)
	}
	var t []complex128
	if dbl == 1 {
		t = dsp.Hilbert(DoublePreambleBW(1, bw))
	} else {
		t = analyticPreambleBW(bw)
	}
	analyticCache.Store(key, t)
	return t
}

// cfoGrid returns the start and point count of the sweep
// for df := lo; df <= hi+1e-9; df += step.
func cfoGrid(lo, hi, step float64) (float64, int) {
	n := 0
	for df := lo; df <= hi+1e-9; df += step {
		n++
	}
	return lo, n
}

// sweepCFO returns the first grid frequency that maximises
// analyticMetric(seg, tmpl, f) over f = lo + k*step, k < n.
func sweepCFO(prod []complex128, lo, step float64, n int) (float64, float64) {
	fs := float64(proto.SampleRate)
	vals := dsp.CZT(prod, n, 2*math.Pi*lo/fs, 2*math.Pi*step/fs)
	best, bestMet := lo, -1.0
	for k, v := range vals {
		if met := dsp.Mag2(v); met > bestMet {
			bestMet = met
			best = lo + float64(k)*step
		}
	}
	return best, bestMet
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
	n := len(seg)
	if len(tmpl) < n {
		n = len(tmpl)
	}
	prod := make([]complex128, n)
	for i := range prod {
		prod[i] = seg[i] * dsp.Conj(tmpl[i])
	}
	// Echo and bandpass can bias the lag CFO by more than 2.5 Hz. Sweep a
	// wider window first, then apply the spec 0.15 Hz fine grid. Each sweep
	// evaluates analyticMetric on its whole grid with one chirp-z transform.
	lo, cnt := cfoGrid(coarse-60, coarse+60, 0.5)
	coarse, _ = sweepCFO(prod, lo, 0.5, cnt)
	lo, cnt = cfoGrid(coarse-2.5, coarse+2.5, 0.15)
	best, _ := sweepCFO(prod, lo, 0.15, cnt)
	return best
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
