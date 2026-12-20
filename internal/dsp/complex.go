package dsp

import (
	"math"
	"sort"
)

// Mag returns |z|.
func Mag(z complex128) float64 {
	return math.Hypot(real(z), imag(z))
}

// Mag2 returns |z|^2.
func Mag2(z complex128) float64 {
	return real(z)*real(z) + imag(z)*imag(z)
}

// Conj returns the complex conjugate.
func Conj(z complex128) complex128 {
	return complex(real(z), -imag(z))
}

// Expj returns exp(j*phi).
func Expj(phi float64) complex128 {
	return complex(math.Cos(phi), math.Sin(phi))
}

// RMS returns the root-mean-square of real samples.
func RMS(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	var s float64
	for _, v := range x {
		s += v * v
	}
	return math.Sqrt(s / float64(len(x)))
}

// PeakAbs returns the maximum absolute sample value.
func PeakAbs(x []float64) float64 {
	var p float64
	for _, v := range x {
		a := math.Abs(v)
		if a > p {
			p = a
		}
	}
	return p
}

// PAPR returns peak-to-average power ratio in dB.
func PAPR(x []float64) float64 {
	rms := RMS(x)
	if rms == 0 {
		return 0
	}
	peak := PeakAbs(x)
	return 20 * math.Log10(peak/rms)
}

// Clip clips samples to ±limit.
func Clip(x []float64, limit float64) {
	for i, v := range x {
		if v > limit {
			x[i] = limit
		} else if v < -limit {
			x[i] = -limit
		}
	}
}

// Scale multiplies samples in place.
func Scale(x []float64, g float64) {
	for i := range x {
		x[i] *= g
	}
}

// NormalizeRMS scales samples to the requested RMS (no-op if silent).
func NormalizeRMS(x []float64, target float64) {
	r := RMS(x)
	if r == 0 {
		return
	}
	Scale(x, target/r)
}

// Hilbert returns the analytic signal of a real sequence via FFT.
func Hilbert(x []float64) []complex128 {
	n := NextPow2(len(x))
	spec := make([]complex128, n)
	for i, v := range x {
		spec[i] = complex(v, 0)
	}
	FFT(spec)
	// Zero negative frequencies; double positive (except DC and Nyquist).
	for k := 1; k < n/2; k++ {
		spec[k] *= 2
	}
	for k := n/2 + 1; k < n; k++ {
		spec[k] = 0
	}
	IFFT(spec)
	out := make([]complex128, len(x))
	copy(out, spec[:len(x)])
	return out
}

// MixDown multiplies a real passband signal by exp(-j*2*pi*fc*n/fs), producing baseband.
func MixDown(x []float64, fs, fc float64) []complex128 {
	out := make([]complex128, len(x))
	w := -2 * math.Pi * fc / fs
	for n, v := range x {
		out[n] = complex(v, 0) * Expj(w*float64(n))
	}
	return out
}

// ApplyCFO rotates a complex baseband sequence by -cfoHz.
func ApplyCFO(x []complex128, fs, cfoHz float64) {
	w := -2 * math.Pi * cfoHz / fs
	for n := range x {
		x[n] *= Expj(w * float64(n))
	}
}

// RealPart extracts the real part of a complex sequence.
func RealPart(x []complex128) []float64 {
	out := make([]float64, len(x))
	for i, v := range x {
		out[i] = real(v)
	}
	return out
}

// CorrelateReal returns the sliding real correlation of sig with tmpl at the given lag origin.
// out[i] = sum_k sig[i+k]*tmpl[k] for i in [0, len(sig)-len(tmpl)].
func CorrelateReal(sig, tmpl []float64) []float64 {
	n := len(sig) - len(tmpl) + 1
	if n <= 0 {
		return nil
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		var s float64
		for k, t := range tmpl {
			s += sig[i+k] * t
		}
		out[i] = s
	}
	return out
}

// CorrelateComplex returns sliding correlation of sig with tmpl (sum sig[i+k]*conj(tmpl[k])).
func CorrelateComplex(sig, tmpl []complex128) []complex128 {
	n := len(sig) - len(tmpl) + 1
	if n <= 0 {
		return nil
	}
	if n*len(tmpl) < 250000 {
		out := make([]complex128, n)
		for i := 0; i < n; i++ {
			var s complex128
			for k, t := range tmpl {
				s += sig[i+k] * Conj(t)
			}
			out[i] = s
		}
		return out
	}
	nfft := NextPow2(len(sig) + len(tmpl) - 1)
	fs := make([]complex128, nfft)
	fh := make([]complex128, nfft)
	copy(fs, sig)
	// Correlation is convolution with the conjugated time-reversed template.
	for k := range tmpl {
		fh[k] = Conj(tmpl[len(tmpl)-1-k])
	}
	FFT(fs)
	FFT(fh)
	for i := 0; i < nfft; i++ {
		fs[i] *= fh[i]
	}
	IFFT(fs)
	out := make([]complex128, n)
	off := len(tmpl) - 1
	copy(out, fs[off:off+n])
	return out
}

// Mean returns the arithmetic mean.
func Mean(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	var s float64
	for _, v := range x {
		s += v
	}
	return s / float64(len(x))
}

// Median returns the median of x. The input is not modified.
func Median(x []float64) float64 {
	n := len(x)
	if n == 0 {
		return 0
	}
	cp := make([]float64, n)
	copy(cp, x)
	sort.Float64s(cp)
	if n%2 == 1 {
		return cp[n/2]
	}
	return 0.5 * (cp[n/2-1] + cp[n/2])
}

// SoftClipQRN clamps |x[n]| > 3.5 * 1.4826 * median(|x|) while preserving sign.
func SoftClipQRN(x []float64) []float64 {
	out := make([]float64, len(x))
	copy(out, x)
	if len(x) == 0 {
		return out
	}
	abs := make([]float64, len(x))
	for i, v := range x {
		if v < 0 {
			abs[i] = -v
		} else {
			abs[i] = v
		}
	}
	sigma := 1.4826 * Median(abs)
	if sigma < 1e-12 {
		return out
	}
	lim := 3.5 * sigma
	for i, v := range out {
		if v > lim {
			out[i] = lim
		} else if v < -lim {
			out[i] = -lim
		}
	}
	return out
}
