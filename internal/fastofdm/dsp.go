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

func mixAnalytic(analytic []complex128, mixHz float64) []complex128 {
	out := make([]complex128, len(analytic))
	w := -2 * math.Pi * mixHz / float64(sampleRate)
	phase := 0.0
	for i, v := range analytic {
		out[i] = v * dsp.Expj(phase)
		phase += w
	}
	return out
}

func normCorr(rx, tmpl []complex128) float64 {
	if len(rx) != len(tmpl) || len(rx) == 0 {
		return 0
	}
	var c complex128
	var er, et float64
	for i := range rx {
		c += rx[i] * dsp.Conj(tmpl[i])
		er += dsp.Mag2(rx[i])
		et += dsp.Mag2(tmpl[i])
	}
	if er < 1e-18 || et < 1e-18 {
		return 0
	}
	sc := dsp.Mag(c) / math.Sqrt(er*et)
	if sc > 1 {
		sc = 1
	}
	return sc
}

func scoreExact(samples []float64, start int, cfoHz float64) float64 {
	if start < 0 || start+preambleSamples > len(samples) {
		return 0
	}
	rx := mixAnalytic(dsp.Hilbert(samples[start:start+preambleSamples]), slotCenterHz+cfoHz)
	tmpl := mixAnalytic(preambleAnalytic, slotCenterHz)
	return normCorr(rx, tmpl)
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
	// Mix the 1500 Hz slot to baseband before the 8-sample average.
	// Averaging the passband waveform would null 1500 Hz.
	rx := mixDecimate(analytic, slotCenterHz+cfoHz, coarseDecim)
	tmpl := mixDecimate(preambleAnalytic, slotCenterHz, coarseDecim)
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
