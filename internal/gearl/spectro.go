package gearl

import (
	"math"

	"github.com/e14tech/ionlink/internal/dsp"
)

// Coarse spectrogram: one CZT per 768-sample window. The CZT grid is 0.125 Hz
// so every coarse tone+CFO bin lands on an exact bin: tone spacing 15.625 Hz
// and CFO step 2.5 Hz are both multiples of 0.125 Hz, and the lowest tone at
// -60 Hz is 1,197.8125 Hz.

const (
	cztDFHz = 0.125
)

type specBank struct {
	cfos   []float64
	nCFO   int
	f0     float64
	m      int
	idx    []int // [cfo*NTones+tone]
	czt    *fastCZT
	out    []complex128
	raw    [NTones]float64
	normed [NTones]float32
}

func newSpecBank() *specBank {
	cfos := cfoGrid(coarseCFOStep)
	f0 := ToneHz(0, SearchCFOMin)
	f1 := ToneHz(NTones-1, SearchCFOMax)
	m := int(math.Round((f1-f0)/cztDFHz)) + 1
	b := &specBank{
		cfos: cfos,
		nCFO: len(cfos),
		f0:   f0,
		m:    m,
		idx:  make([]int, len(cfos)*NTones),
		out:  make([]complex128, m),
	}
	for ci, cfo := range cfos {
		for k := 0; k < NTones; k++ {
			f := ToneHz(k, cfo)
			b.idx[ci*NTones+k] = int(math.Round((f - f0) / cztDFHz))
		}
	}
	w0 := 2 * math.Pi * f0 / float64(SampleRate)
	dw := 2 * math.Pi * cztDFHz / float64(SampleRate)
	b.czt = newFastCZT(SymSamp, m, w0, dw)
	return b
}

func (b *specBank) windowNorm(seg []float64, dst [][NTones]float32) {
	b.czt.runReal(seg, b.out)
	for ci := 0; ci < b.nCFO; ci++ {
		var e [NTones]float64
		for k := 0; k < NTones; k++ {
			z := b.out[b.idx[ci*NTones+k]]
			re := real(z)
			im := imag(z)
			e[k] = re*re + im*im
		}
		normalizeEnergies(&e)
		for k := 0; k < NTones; k++ {
			dst[ci][k] = float32(e[k])
		}
	}
}

type fastCZT struct {
	n, m, l int
	a       []complex128
	bf      []complex128
	chirpA  []complex128
	chirpO  []complex128
}

func newFastCZT(n, m int, w0, dw float64) *fastCZT {
	l := dsp.NextPow2(n + m - 1)
	c := &fastCZT{
		n:      n,
		m:      m,
		l:      l,
		a:      make([]complex128, l),
		bf:     make([]complex128, l),
		chirpA: make([]complex128, n),
		chirpO: make([]complex128, m),
	}
	b := make([]complex128, l)
	for i := 0; i < n; i++ {
		fi := float64(i)
		c.chirpA[i] = dsp.Expj(-(w0*fi + 0.5*dw*fi*fi))
	}
	for t := 0; t < m; t++ {
		ft := float64(t)
		b[t] = dsp.Expj(0.5 * dw * ft * ft)
		c.chirpO[t] = dsp.Expj(-0.5 * dw * ft * ft)
	}
	for t := 1; t < n; t++ {
		ft := float64(t)
		b[l-t] = dsp.Expj(0.5 * dw * ft * ft)
	}
	copy(c.bf, b)
	dsp.FFT(c.bf)
	return c
}

func (c *fastCZT) runReal(x []float64, out []complex128) {
	a := c.a
	for i := range a {
		a[i] = 0
	}
	n := c.n
	if n > len(x) {
		n = len(x)
	}
	for i := 0; i < n; i++ {
		a[i] = complex(x[i], 0) * c.chirpA[i]
	}
	dsp.FFT(a)
	bf := c.bf
	for i := range a {
		a[i] *= bf[i]
	}
	dsp.IFFT(a)
	for k := 0; k < c.m; k++ {
		out[k] = a[k] * c.chirpO[k]
	}
}
