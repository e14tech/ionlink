package phy

import (
	"math"

	"github.com/e14tech/ionlink/internal/dsp"
)

const (
	mfskIterSNRMin     = 0.5
	mfskIterSNRMax     = 20.0
	mfskIterNoiseFloor = 1e-30
	mfskSNRFloorDB     = -30.0
	mfskSNRRefHz       = 2500.0
)

type mfskSpecBank struct {
	p      *mfskParams
	cfos   []float64
	nCFO   int
	f0     float64
	m      int
	idx    []int // [cfo*nTones+tone]
	czt    *mfskFastCZT
	out    []complex128
	raw    []float64
	normed []float32
}

func mfskNewSpecBank(p *mfskParams, coarseCFOStep float64) *mfskSpecBank {
	cfos := mfskCFOGrid(coarseCFOStep)
	f0 := mfskToneHz(p, 0, mfskSearchCFOMin)
	f1 := mfskToneHz(p, p.nTones-1, mfskSearchCFOMax)
	m := int(math.Round((f1-f0)/p.cztDFHz)) + 1
	b := &mfskSpecBank{
		p:      p,
		cfos:   cfos,
		nCFO:   len(cfos),
		f0:     f0,
		m:      m,
		idx:    make([]int, len(cfos)*p.nTones),
		out:    make([]complex128, m),
		raw:    make([]float64, p.nTones),
		normed: make([]float32, len(cfos)*p.nTones),
	}
	for ci, cfo := range cfos {
		for k := 0; k < p.nTones; k++ {
			f := mfskToneHz(p, k, cfo)
			b.idx[ci*p.nTones+k] = int(math.Round((f - f0) / p.cztDFHz))
		}
	}
	w0 := 2 * math.Pi * f0 / float64(mfskSampleRate)
	dw := 2 * math.Pi * p.cztDFHz / float64(mfskSampleRate)
	b.czt = mfskNewFastCZT(p.symSamp, m, w0, dw)
	return b
}

func (b *mfskSpecBank) fillNorm(seg []float64) {
	b.czt.runReal(seg, b.out)
	nTones := b.p.nTones
	e := b.raw
	for ci := 0; ci < b.nCFO; ci++ {
		for k := 0; k < nTones; k++ {
			z := b.out[b.idx[ci*nTones+k]]
			re := real(z)
			im := imag(z)
			e[k] = re*re + im*im
		}
		var sum float64
		for k := 0; k < nTones; k++ {
			sum += e[k]
		}
		base := ci * nTones
		if b.p.silentZero && sum < 1e-30 {
			for k := 0; k < nTones; k++ {
				b.normed[base+k] = 0
			}
			continue
		}
		mfskNormalizeEnergies(e)
		for k := 0; k < nTones; k++ {
			b.normed[base+k] = float32(e[k])
		}
	}
}

type mfskFastCZT struct {
	n, m, l int
	a       []complex128
	bf      []complex128
	chirpA  []complex128
	chirpO  []complex128
}

func mfskNewFastCZT(n, m int, w0, dw float64) *mfskFastCZT {
	l := dsp.NextPow2(n + m - 1)
	c := &mfskFastCZT{
		n:      n,
		m:      m,
		l:      l,
		a:      make([]complex128, l),
		bf:     make([]complex128, l),
		chirpA: make([]complex128, n),
		chirpO: make([]complex128, m),
	}
	buf := make([]complex128, l)
	for i := 0; i < n; i++ {
		fi := float64(i)
		c.chirpA[i] = dsp.Expj(-(w0*fi + 0.5*dw*fi*fi))
	}
	for t := 0; t < m; t++ {
		ft := float64(t)
		buf[t] = dsp.Expj(0.5 * dw * ft * ft)
		c.chirpO[t] = dsp.Expj(-0.5 * dw * ft * ft)
	}
	for t := 1; t < n; t++ {
		ft := float64(t)
		buf[l-t] = dsp.Expj(0.5 * dw * ft * ft)
	}
	copy(c.bf, buf)
	dsp.FFT(c.bf)
	return c
}

func (c *mfskFastCZT) runReal(x []float64, out []complex128) {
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

func mfskNoiseBinMean(e []float64, tone int) float64 {
	var sum float64
	n := 0
	for k := 0; k < len(e); k++ {
		if k == tone || k == tone-1 || k == tone+1 {
			continue
		}
		sum += e[k]
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

// mfskSNRFromSums converts accumulated tone-bin signal and noise into a
// calibrated SNR referenced to 2500 Hz. biasDB is applied only by the caller
// that needs it.
func mfskSNRFromSums(ssum, nsum float64, m int, binHz, biasDB float64) (float64, bool) {
	if m == 0 || nsum <= 0 {
		return mfskSNRFloorDB, true
	}
	sig := ssum - nsum
	if sig <= 0 {
		return mfskSNRFloorDB, true
	}
	rho := sig / nsum
	snr2500 := rho * binHz / mfskSNRRefHz
	if snr2500 < 1e-12 {
		return mfskSNRFloorDB, true
	}
	return 10*math.Log10(snr2500) + biasDB, true
}

func mfskHybridSymbolNoise(e []float64, lowest int, mean float64) float64 {
	v := append([]float64(nil), e...)
	for i := 0; i < lowest; i++ {
		min := i
		for j := i + 1; j < len(v); j++ {
			if v[j] < v[min] {
				min = j
			}
		}
		v[i], v[min] = v[min], v[i]
	}
	var sum float64
	for i := 0; i < lowest; i++ {
		sum += v[i]
	}
	return (sum / float64(lowest)) / mean
}

func mfskScaleSymbol(e []float64, den float64) {
	if den < mfskIterNoiseFloor {
		den = mfskIterNoiseFloor
	}
	inv := 1.0 / den
	for k := 0; k < len(e); k++ {
		v := e[k] * inv
		if v < 0 || !mfskFinite(v) {
			v = 0
		}
		e[k] = v
	}
}

func mfskToneLLR(e []float64, g float64, out []float64) {
	for k := 0; k < len(e); k++ {
		arg := 2.0 * math.Sqrt(g*e[k])
		if !mfskFinite(arg) {
			arg = 0
		}
		out[k] = mfskLogI0(arg)
	}
}

func mfskClampToneSNR(sig, noise float64, n int) float64 {
	g := mfskIterSNRMin
	if n > 0 && noise > 0 && mfskFinite(sig) && mfskFinite(noise) {
		g = sig/noise - 1
	}
	if !mfskFinite(g) {
		g = mfskIterSNRMin
	}
	if g < mfskIterSNRMin {
		g = mfskIterSNRMin
	}
	if g > mfskIterSNRMax {
		g = mfskIterSNRMax
	}
	return g
}
