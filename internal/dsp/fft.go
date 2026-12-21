package dsp

import (
	"math"
	"sync"
)

type fftPlan struct {
	rev []int32
	tw  []complex128 // tw[k] = exp(-2πjk/n), k < n/2
}

var fftPlans sync.Map // int -> *fftPlan

func planFor(n int) *fftPlan {
	if p, ok := fftPlans.Load(n); ok {
		return p.(*fftPlan)
	}
	p := &fftPlan{rev: make([]int32, n), tw: make([]complex128, n/2)}
	bits := 0
	for 1<<bits < n {
		bits++
	}
	for i := 0; i < n; i++ {
		r := 0
		for b := 0; b < bits; b++ {
			if i&(1<<b) != 0 {
				r |= 1 << (bits - 1 - b)
			}
		}
		p.rev[i] = int32(r)
	}
	for k := range p.tw {
		ang := -2 * math.Pi * float64(k) / float64(n)
		p.tw[k] = complex(math.Cos(ang), math.Sin(ang))
	}
	if n <= 1<<20 {
		fftPlans.Store(n, p)
	}
	return p
}

// FFT computes an in-place radix-2 Cooley–Tukey FFT. len(x) must be a power of two.
func FFT(x []complex128) {
	n := len(x)
	if n <= 1 {
		return
	}
	if n&(n-1) != 0 {
		panic("dsp.FFT: length must be a power of two")
	}
	p := planFor(n)
	for i, r := range p.rev {
		if j := int(r); i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	tw := p.tw
	for length := 2; length <= n; length <<= 1 {
		half := length >> 1
		step := n / length
		for i := 0; i < n; i += length {
			a := x[i : i+half]
			b := x[i+half : i+length]
			for k := range a {
				u := a[k]
				v := b[k] * tw[k*step]
				a[k] = u + v
				b[k] = u - v
			}
		}
	}
}

// IFFT computes an in-place inverse FFT with 1/N scaling.
func IFFT(x []complex128) {
	n := len(x)
	for i := range x {
		x[i] = complex(real(x[i]), -imag(x[i]))
	}
	FFT(x)
	inv := 1 / float64(n)
	for i := range x {
		x[i] = complex(real(x[i])*inv, -imag(x[i])*inv)
	}
}

// FFTReal computes the FFT of a real sequence, returning a newly allocated spectrum.
func FFTReal(samples []float64) []complex128 {
	x := make([]complex128, len(samples))
	for i, s := range samples {
		x[i] = complex(s, 0)
	}
	FFT(x)
	return x
}

// NextPow2 returns the smallest power of two >= n (minimum 1).
func NextPow2(n int) int {
	if n <= 1 {
		return 1
	}
	p := 1
	for p < n {
		p <<= 1
	}
	return p
}

// CZT evaluates X[k] = sum_n x[n]*exp(-j*(w0+k*dw)*n) for k in [0, m)
// with Bluestein's chirp-z algorithm.
func CZT(x []complex128, m int, w0, dw float64) []complex128 {
	n := len(x)
	if n == 0 || m <= 0 {
		return make([]complex128, max(m, 0))
	}
	l := NextPow2(n + m - 1)
	a := make([]complex128, l)
	for i, v := range x {
		fi := float64(i)
		a[i] = v * Expj(-(w0*fi + 0.5*dw*fi*fi))
	}
	b := make([]complex128, l)
	for t := 0; t < m; t++ {
		ft := float64(t)
		b[t] = Expj(0.5 * dw * ft * ft)
	}
	for t := 1; t < n; t++ {
		ft := float64(t)
		b[l-t] = Expj(0.5 * dw * ft * ft)
	}
	FFT(a)
	FFT(b)
	for i := range a {
		a[i] *= b[i]
	}
	IFFT(a)
	out := make([]complex128, m)
	for k := 0; k < m; k++ {
		fk := float64(k)
		out[k] = a[k] * Expj(-0.5*dw*fk*fk)
	}
	return out
}
