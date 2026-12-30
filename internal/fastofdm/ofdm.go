package fastofdm

import (
	"math"

	"github.com/e14tech/ionlink/internal/dsp"
)

var (
	dftTwiddle       [nBins][nBins]complex128
	idftTwiddle      [nBins][nBins]complex128
	knownBins        [nBins]complex128
	preambleWave     []float64
	preambleAnalytic []complex128
	knownUseful      []float64
)

func initTables() {
	scale := 1 / math.Sqrt(float64(nBins))
	for k := 0; k < nBins; k++ {
		for n := 0; n < nBins; n++ {
			ang := -2 * math.Pi * float64(k*n) / float64(nBins)
			dftTwiddle[k][n] = complex(scale*math.Cos(ang), scale*math.Sin(ang))
			idftTwiddle[n][k] = complex(scale*math.Cos(-ang), scale*math.Sin(-ang))
		}
	}
	kb := dft9(zadoffChu[:])
	copy(knownBins[:], kb)
	knownUseful = usefulFromBins(knownBins[:])
	preambleWave = buildPreambleUnscaled()
	preambleAnalytic = dsp.Hilbert(preambleWave)
}

func dft9(x []complex128) []complex128 {
	out := make([]complex128, nBins)
	for k := 0; k < nBins; k++ {
		var s complex128
		for n := 0; n < nBins; n++ {
			s += x[n] * dftTwiddle[k][n]
		}
		out[k] = s
	}
	return out
}

func idft9(x []complex128) []complex128 {
	out := make([]complex128, nBins)
	for n := 0; n < nBins; n++ {
		var s complex128
		for k := 0; k < nBins; k++ {
			s += x[k] * idftTwiddle[n][k]
		}
		out[n] = s
	}
	return out
}

func usefulFromBins(bins []complex128) []float64 {
	freq := make([]complex128, fftSize)
	for i := 0; i < nBins; i++ {
		b := binLo + i
		v := bins[i]
		freq[b] = v
		freq[fftSize-b] = dsp.Conj(v)
	}
	dsp.IFFT(freq)
	u := make([]float64, fftSize)
	for i := 0; i < fftSize; i++ {
		u[i] = real(freq[i])
	}
	return u
}

func appendSymbol(dst []float64, useful []float64) []float64 {
	start := len(dst)
	dst = append(dst, make([]float64, symbolLen)...)
	copy(dst[start:], useful[fftSize-cpLen:])
	copy(dst[start+cpLen:], useful)
	return dst
}

func scSymbol(sc []complex128) []float64 {
	return usefulFromBins(dft9(sc))
}

func knownSC(sign float64) []complex128 {
	out := make([]complex128, nBins)
	for i := 0; i < nBins; i++ {
		out[i] = zadoffChu[i] * complex(sign, 0)
	}
	return out
}

func buildPreambleUnscaled() []float64 {
	var out []float64
	for i := 0; i < preambleSyms; i++ {
		out = appendSymbol(out, scSymbol(knownSC(preambleCover[i])))
	}
	return out
}

func raisedCosine(u float64) float64 {
	if u <= 0 {
		return 0
	}
	if u >= 1 {
		return 1
	}
	return 0.5 * (1 - math.Cos(math.Pi*u))
}

func fadeGain(n, total int) float64 {
	g := 1.0
	if n < fadeSamp {
		u := 0.0
		if fadeSamp > 1 {
			u = float64(n) / float64(fadeSamp-1)
		}
		g *= raisedCosine(u)
	}
	if n >= total-fadeSamp {
		k := total - 1 - n
		u := 0.0
		if fadeSamp > 1 {
			u = float64(k) / float64(fadeSamp-1)
		}
		g *= raisedCosine(u)
	}
	return g
}

func applyFade(x []float64) {
	n := len(x)
	for i := 0; i < n; i++ {
		x[i] *= fadeGain(i, n)
	}
}

func meanPower(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	var p float64
	for _, v := range x {
		p += v * v
	}
	return p / float64(len(x))
}

func scaleToNominal(x []float64) {
	p := meanPower(x)
	if p <= 0 {
		return
	}
	g := math.Sqrt(nominalPwr / p)
	for i := range x {
		x[i] *= g
	}
}

func applyCFO(x []float64, cfoHz float64) []float64 {
	if cfoHz == 0 {
		out := make([]float64, len(x))
		copy(out, x)
		return out
	}
	analytic := dsp.Hilbert(x)
	out := make([]float64, len(x))
	w := 2 * math.Pi * cfoHz / float64(sampleRate)
	phase := 0.0
	for i, a := range analytic {
		out[i] = real(a * dsp.Expj(phase))
		phase += w
	}
	return out
}

func removeCFO(x []float64, cfoHz float64) []float64 {
	return applyCFO(x, -cfoHz)
}

func fftReal(x []complex128) []complex128 {
	freq := make([]complex128, fftSize)
	copy(freq, x)
	dsp.FFT(freq)
	return freq
}

func fftBins(useful []float64) []complex128 {
	freq := make([]complex128, fftSize)
	for i := 0; i < fftSize && i < len(useful); i++ {
		freq[i] = complex(useful[i], 0)
	}
	dsp.FFT(freq)
	out := make([]complex128, nBins)
	for i := 0; i < nBins; i++ {
		out[i] = freq[binLo+i]
	}
	return out
}

func extractUseful(samples []float64, start int) []float64 {
	// Skip the cyclic prefix so the FFT bins match the transmitted mapping.
	off := start + cpLen
	u := make([]float64, fftSize)
	if off < 0 || off+fftSize > len(samples) {
		return u
	}
	copy(u, samples[off:off+fftSize])
	return u
}

func symbolBins(samples []float64, frameStart, sym int) []complex128 {
	return fftBins(extractUseful(samples, frameStart+sym*symbolLen))
}
