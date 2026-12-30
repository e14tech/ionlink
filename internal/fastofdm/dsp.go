package fastofdm

import (
	"math"

	"github.com/e14tech/ionlink/internal/dsp"
)

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func allFinite(v []float64) bool {
	for _, x := range v {
		if !finite(x) {
			return false
		}
	}
	return true
}

func samplesUsable(samples []float64) bool {
	if len(samples) == 0 {
		return false
	}
	return allFinite(samples)
}

func cfoGrid(step float64) []float64 {
	return cfoGridRange(searchCFOMin, searchCFOMax, step, 0, false)
}

func cfoGridRange(lo, hi, step, center float64, aroundCenter bool) []float64 {
	if step <= 0 {
		step = coarseCFOStep
	}
	var out []float64
	if aroundCenter {
		out = append(out, center)
		for d := step; center-d >= lo-1e-12 || center+d <= hi+1e-12; d += step {
			if center-d >= lo-1e-12 {
				out = append(out, center-d)
			}
			if center+d <= hi+1e-12 {
				out = append(out, center+d)
			}
			if d > (hi-lo)+step {
				break
			}
		}
		return uniqueSortedCFO(out, lo, hi)
	}
	for f := lo; f <= hi+1e-12; f += step {
		out = append(out, f)
	}
	if len(out) == 0 || math.Abs(out[len(out)-1]-hi) > 1e-9 {
		out = append(out, hi)
	}
	return out
}

func uniqueSortedCFO(v []float64, lo, hi float64) []float64 {
	if len(v) == 0 {
		return nil
	}
	cp := append([]float64(nil), v...)
	for i := 0; i < len(cp); i++ {
		for j := i + 1; j < len(cp); j++ {
			if cp[j] < cp[i] {
				cp[i], cp[j] = cp[j], cp[i]
			}
		}
	}
	out := []float64{}
	for _, x := range cp {
		if x < lo-1e-12 || x > hi+1e-12 {
			continue
		}
		if len(out) == 0 || math.Abs(x-out[len(out)-1]) > 1e-9 {
			out = append(out, x)
		}
	}
	return out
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

func preambleEnergy() float64 {
	var e float64
	for _, v := range preambleWave {
		e += v * v
	}
	return e
}

func windowEnergy(samples []float64, start, n int) float64 {
	if start < 0 || start+n > len(samples) {
		return 0
	}
	var e float64
	for i := 0; i < n; i++ {
		v := samples[start+i]
		e += v * v
	}
	return e
}

func mixIQ(samples []float64, cfoHz float64) (iOut, qOut []float64) {
	n := len(samples)
	iOut = make([]float64, n)
	qOut = make([]float64, n)
	w := -2 * math.Pi * cfoHz / float64(sampleRate)
	phase := 0.0
	for k := 0; k < n; k++ {
		c := math.Cos(phase)
		s := math.Sin(phase)
		iOut[k] = samples[k] * c
		qOut[k] = samples[k] * s
		phase += w
	}
	return iOut, qOut
}

func templateIQ(cfoHz float64) (ti, tq []float64) {
	n := len(preambleWave)
	ti = make([]float64, n)
	tq = make([]float64, n)
	w := 2 * math.Pi * cfoHz / float64(sampleRate)
	phase := 0.0
	for k := 0; k < n; k++ {
		// Mix the known preamble up to cfoHz so a received frame at that
		// offset matches the template.
		a := preambleAnalytic[k]
		rot := dsp.Expj(phase)
		v := a * rot
		ti[k] = real(v)
		tq[k] = imag(v)
		phase += w
	}
	return ti, tq
}

func corrAt(samples []float64, start int, ti, tq []float64) float64 {
	n := len(ti)
	if start < 0 || start+n > len(samples) {
		return 0
	}
	var ci, cq float64
	for k := 0; k < n; k++ {
		x := samples[start+k]
		ci += x * ti[k]
		cq += x * tq[k]
	}
	en := windowEnergy(samples, start, n)
	if en < minCorrEnergy() {
		return 0
	}
	den := math.Sqrt(en * preambleEnergy())
	if den < 1e-18 {
		return 0
	}
	sc := math.Hypot(ci, cq) / den
	if sc > 1 {
		sc = 1
	}
	return sc
}

func minCorrEnergy() float64 {
	// Reject near-silent windows so a partial overlap cannot inflate the
	// normalized preamble score.
	return 1e-4 * preambleEnergy()
}

func scoreExact(samples []float64, start int, cfoHz float64) float64 {
	ti, tq := templateIQ(cfoHz)
	return corrAt(samples, start, ti, tq)
}

func slidingEnergy(samples []float64, n int) []float64 {
	if len(samples) < n {
		return nil
	}
	out := make([]float64, len(samples)-n+1)
	var e float64
	for i := 0; i < n; i++ {
		e += samples[i] * samples[i]
	}
	out[0] = e
	for s := 1; s < len(out); s++ {
		e += samples[s+n-1]*samples[s+n-1] - samples[s-1]*samples[s-1]
		if e < 0 {
			e = 0
		}
		out[s] = e
	}
	return out
}

func fftCorr(rx, tmpl []float64) []float64 {
	n := len(rx)
	m := len(tmpl)
	if n < m {
		return nil
	}
	L := dsp.NextPow2(n + m - 1)
	a := make([]complex128, L)
	b := make([]complex128, L)
	for i, v := range rx {
		a[i] = complex(v, 0)
	}
	for i, v := range tmpl {
		b[i] = complex(v, 0)
	}
	dsp.FFT(a)
	dsp.FFT(b)
	for i := 0; i < L; i++ {
		a[i] *= dsp.Conj(b[i])
	}
	dsp.IFFT(a)
	out := make([]float64, n-m+1)
	for i := range out {
		out[i] = real(a[i])
	}
	return out
}

func mixDecimate(analytic []complex128, mixHz float64, decim int) []complex128 {
	if decim < 1 {
		decim = 1
	}
	n := len(analytic) / decim
	out := make([]complex128, n)
	w := -2 * math.Pi * mixHz / float64(sampleRate)
	phase := 0.0
	inv := 1 / float64(decim)
	for i := 0; i < n; i++ {
		var acc complex128
		for k := 0; k < decim; k++ {
			acc += analytic[i*decim+k] * dsp.Expj(phase)
			phase += w
		}
		out[i] = acc * complex(inv, 0)
	}
	return out
}

func fftCorrComplex(rx, tmpl []complex128) []complex128 {
	n := len(rx)
	m := len(tmpl)
	if n < m {
		return nil
	}
	L := dsp.NextPow2(n + m - 1)
	a := make([]complex128, L)
	b := make([]complex128, L)
	copy(a, rx)
	copy(b, tmpl)
	dsp.FFT(a)
	dsp.FFT(b)
	for i := 0; i < L; i++ {
		a[i] *= dsp.Conj(b[i])
	}
	dsp.IFFT(a)
	out := make([]complex128, n-m+1)
	copy(out, a[:len(out)])
	return out
}

func slidingEnergyComplex(x []complex128, n int) []float64 {
	if len(x) < n {
		return nil
	}
	out := make([]float64, len(x)-n+1)
	var e float64
	for i := 0; i < n; i++ {
		e += dsp.Mag2(x[i])
	}
	out[0] = e
	for s := 1; s < len(out); s++ {
		e += dsp.Mag2(x[s+n-1]) - dsp.Mag2(x[s-1])
		if e < 0 {
			e = 0
		}
		out[s] = e
	}
	return out
}

func coarseCorrScores(analytic []complex128, cfoHz float64) []float64 {
	rx := mixDecimate(analytic, cfoHz, coarseDecim)
	tmpl := mixDecimate(preambleAnalytic, 0, coarseDecim)
	corr := fftCorrComplex(rx, tmpl)
	if corr == nil {
		return nil
	}
	en := slidingEnergyComplex(rx, len(tmpl))
	var pe float64
	for _, v := range tmpl {
		pe += dsp.Mag2(v)
	}
	out := make([]float64, len(corr))
	minE := 1e-4 * pe
	for i := range out {
		if en[i] < minE || pe <= 0 {
			continue
		}
		sc := dsp.Mag(corr[i]) / math.Sqrt(en[i]*pe)
		if sc > 1 {
			sc = 1
		}
		out[i] = sc
	}
	return out
}

func corrScores(samples []float64, cfoHz float64) []float64 {
	ti, tq := templateIQ(cfoHz)
	ci := fftCorr(samples, ti)
	cq := fftCorr(samples, tq)
	if ci == nil || cq == nil {
		return nil
	}
	en := slidingEnergy(samples, preambleSamples)
	pe := preambleEnergy()
	out := make([]float64, len(ci))
	for i := range out {
		if en[i] < minCorrEnergy() {
			continue
		}
		den := math.Sqrt(en[i] * pe)
		if den < 1e-18 {
			continue
		}
		sc := math.Hypot(ci[i], cq[i]) / den
		if sc > 1 {
			sc = 1
		}
		out[i] = sc
	}
	return out
}

func wrapPi(p float64) float64 {
	for p > math.Pi {
		p -= 2 * math.Pi
	}
	for p < -math.Pi {
		p += 2 * math.Pi
	}
	return p
}

func medianFloat(v []float64) float64 {
	n := len(v)
	if n == 0 {
		return 0
	}
	cp := append([]float64(nil), v...)
	for i := 1; i < n; i++ {
		x := cp[i]
		j := i
		for j > 0 && cp[j-1] > x {
			cp[j] = cp[j-1]
			j--
		}
		cp[j] = x
	}
	if n%2 == 1 {
		return cp[n/2]
	}
	return 0.5 * (cp[n/2-1] + cp[n/2])
}

func meanFloat(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	var s float64
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}
