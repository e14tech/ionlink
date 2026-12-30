package fskfast

import (
	"math"

	"github.com/e14tech/ionlink/internal/dsp"
)

const (
	demapStarLim   = 16.0
	demapStarN     = 2048
	iterSNRMin     = 0.5
	iterSNRMax     = 20.0
	iterNoiseFloor = 1e-30
)

// demapStarTab[i] = log(1+exp(-d)) at d = i*demapStarLim/demapStarN. Filled once.
var demapStarTab [demapStarN + 1]float64

func init() {
	for i := 0; i <= demapStarN; i++ {
		d := float64(i) * demapStarLim / demapStarN
		demapStarTab[i] = math.Log1p(math.Exp(-d))
	}
}

func toneHz(s *spec, k int, cfoHz float64) float64 {
	return toneLoHz + (float64(k)+0.5)*s.toneSpace + cfoHz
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

func instFreqRamp(s *spec, tones []int, n int, cfoHz float64, ramp int) float64 {
	nsym := len(tones)
	sym := n / s.symSamp
	if sym >= nsym {
		sym = nsym - 1
	}
	pos := n % s.symSamp
	half := ramp / 2
	fCur := toneHz(s, tones[sym], cfoHz)
	if pos >= s.symSamp-half && sym+1 < nsym {
		k := pos - (s.symSamp - half)
		u := float64(k) / float64(ramp-1)
		fNext := toneHz(s, tones[sym+1], cfoHz)
		return fCur + raisedCosine(u)*(fNext-fCur)
	}
	if pos < half && sym > 0 {
		k := half + pos
		u := float64(k) / float64(ramp-1)
		fPrev := toneHz(s, tones[sym-1], cfoHz)
		return fPrev + raisedCosine(u)*(fCur-fPrev)
	}
	return fCur
}

func instFreq(s *spec, tones []int, n int, cfoHz float64) float64 {
	return instFreqRamp(s, tones, n, cfoHz, rampSamp)
}

func modulateTones(s *spec, tones []int, cfoHz float64) []float64 {
	return modulateTonesRamp(s, tones, cfoHz, rampSamp)
}

func modulateTonesRamp(s *spec, tones []int, cfoHz float64, ramp int) []float64 {
	if len(tones) == 0 {
		return nil
	}
	total := len(tones) * s.symSamp
	out := make([]float64, total)
	phase := 0.0
	for n := 0; n < total; n++ {
		f := instFreqRamp(s, tones, n, cfoHz, ramp)
		out[n] = fadeGain(n, total) * peakAmp * math.Sin(phase)
		phase += 2 * math.Pi * f / float64(sampleRate)
	}
	return out
}

type toneTables struct {
	cos [][]float64
	sin [][]float64
}

func buildTables(s *spec, cfoHz float64) *toneTables {
	t := &toneTables{
		cos: make([][]float64, s.nTones),
		sin: make([][]float64, s.nTones),
	}
	for k := 0; k < s.nTones; k++ {
		t.cos[k] = make([]float64, s.symSamp)
		t.sin[k] = make([]float64, s.symSamp)
		w := 2 * math.Pi * toneHz(s, k, cfoHz) / float64(sampleRate)
		for n := 0; n < s.symSamp; n++ {
			ang := w * float64(n)
			t.cos[k][n] = math.Cos(ang)
			t.sin[k][n] = math.Sin(ang)
		}
	}
	return t
}

func toneEnergiesHann(seg []float64, tab *toneTables, hann []float64, out []float64) {
	nTones := len(tab.cos)
	symSamp := len(hann)
	for k := 0; k < nTones; k++ {
		var re, im float64
		c := tab.cos[k]
		sn := tab.sin[k]
		for n := 0; n < symSamp; n++ {
			x := seg[n] * hann[n]
			re += x * c[n]
			im += x * sn[n]
		}
		out[k] = re*re + im*im
	}
}

func toneEnergies(seg []float64, tab *toneTables, symSamp int, out []float64) {
	seg = seg[:symSamp]
	nTones := len(tab.cos)
	for k := 0; k < nTones; k++ {
		var re0, re1, im0, im1 float64
		c := tab.cos[k]
		sn := tab.sin[k]
		for n := 0; n < symSamp; n += 2 {
			x0, x1 := seg[n], seg[n+1]
			re0 += x0 * c[n]
			re1 += x1 * c[n+1]
			im0 += x0 * sn[n]
			im1 += x1 * sn[n+1]
		}
		re := re0 + re1
		im := im0 + im1
		out[k] = re*re + im*im
	}
}

func energySum(e []float64) float64 {
	var sum float64
	for _, v := range e {
		sum += v
	}
	return sum
}

func normalizeEnergies(e []float64) {
	nTones := len(e)
	sum := energySum(e)
	if sum < 1e-30 {
		for k := 0; k < nTones; k++ {
			e[k] = 0
		}
		return
	}
	inv := 1.0 / sum
	for k := 0; k < nTones; k++ {
		e[k] *= inv
	}
}

func expectedToneShare(e []float64, tone int) float64 {
	tot := energySum(e)
	if tot < 1e-30 {
		return 0
	}
	if tone < 0 || tone >= len(e) {
		return 0
	}
	return e[tone] / tot
}

func symbolSoftBits(norm []float64, bitsPerSym int, llr []float64) {
	nTones := len(norm)
	for b := 0; b < bitsPerSym; b++ {
		max0 := -1.0
		max1 := -1.0
		shift := bitsPerSym - 1 - b
		for v := 0; v < nTones; v++ {
			m := norm[grayMap(v)]
			if (v>>shift)&1 == 0 {
				if m > max0 {
					max0 = m
				}
			} else if m > max1 {
				max1 = m
			}
		}
		llr[b] = max0 - max1
	}
}

func logI0(x float64) float64 {
	if math.IsNaN(x) {
		return x
	}
	if x < 0 {
		x = -x
	}
	if math.IsInf(x, 1) {
		return x
	}
	if x == 0 {
		return 0
	}
	if x < 3.75 {
		t := x / 3.75
		t2 := t * t
		i0 := 1.0 + t2*(3.5156229+t2*(3.0899424+t2*(1.2067492+t2*(0.2659732+t2*(0.0360768+t2*0.0045813)))))
		return math.Log(i0)
	}
	t := 3.75 / x
	p := 0.39894228 + t*(0.01328592+t*(0.00225319+t*(-0.00157565+t*(0.00916281+t*(-0.02057706+t*(0.02635537+t*(-0.01647633+t*0.00392377)))))))
	if p < 1e-300 {
		p = 1e-300
	}
	return x - 0.5*math.Log(x) + math.Log(p)
}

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

func clipAbs(v, lim float64) float64 {
	if v > lim {
		return lim
	}
	if v < -lim {
		return -lim
	}
	return v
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

func cfoGrid(step float64) []float64 {
	return cfoGridRange(searchCFOMin, searchCFOMax, step, 0, false)
}

func cfoGridRange(lo, hi, step, center float64, includeCenter bool) []float64 {
	if step <= 0 || hi < lo {
		return nil
	}
	var out []float64
	add := func(v float64) {
		for _, x := range out {
			if math.Abs(x-v) < 1e-9 {
				return
			}
		}
		out = append(out, v)
	}
	for f := lo; f <= hi+1e-9; f += step {
		add(f)
	}
	add(lo)
	add(hi)
	if includeCenter {
		add(center)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func maxStar(a, b float64) float64 {
	d := a - b
	if d < 0 {
		d = -d
	}
	m := a
	if b > m {
		m = b
	}
	if d >= demapStarLim {
		return m
	}
	x := d * (demapStarN / demapStarLim)
	i := int(x)
	f := x - float64(i)
	return m + demapStarTab[i] + f*(demapStarTab[i+1]-demapStarTab[i])
}

func logSumExpN(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	acc := v[0]
	for i := 1; i < len(v); i++ {
		acc = maxStar(acc, v[i])
	}
	return acc
}

type specBank struct {
	s      *spec
	cfos   []float64
	nCFO   int
	f0     float64
	m      int
	idx    []int
	czt    *fastCZT
	out    []complex128
	raw    []float64
	normed []float32
}

func newSpecBank(s *spec, cfos []float64) *specBank {
	f0 := toneHz(s, 0, searchCFOMin)
	f1 := toneHz(s, s.nTones-1, searchCFOMax)
	m := int(math.Round((f1-f0)/s.cztDFHz)) + 1
	b := &specBank{
		s:      s,
		cfos:   cfos,
		nCFO:   len(cfos),
		f0:     f0,
		m:      m,
		idx:    make([]int, len(cfos)*s.nTones),
		out:    make([]complex128, m),
		raw:    make([]float64, s.nTones),
		normed: make([]float32, len(cfos)*s.nTones),
	}
	for ci, cfo := range cfos {
		for k := 0; k < s.nTones; k++ {
			f := toneHz(s, k, cfo)
			b.idx[ci*s.nTones+k] = int(math.Round((f - f0) / s.cztDFHz))
		}
	}
	w0 := 2 * math.Pi * f0 / float64(sampleRate)
	dw := 2 * math.Pi * s.cztDFHz / float64(sampleRate)
	b.czt = newFastCZT(s.symSamp, m, w0, dw)
	return b
}

func (b *specBank) fillNorm(seg []float64) {
	b.czt.runReal(seg, b.out)
	nTones := b.s.nTones
	e := b.raw
	for ci := 0; ci < b.nCFO; ci++ {
		for k := 0; k < nTones; k++ {
			z := b.out[b.idx[ci*nTones+k]]
			re := real(z)
			im := imag(z)
			e[k] = re*re + im*im
		}
		normalizeEnergies(e)
		base := ci * nTones
		for k := 0; k < nTones; k++ {
			b.normed[base+k] = float32(e[k])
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

func noiseBins(e []float64, tone int) (sum float64, n int) {
	for k := 0; k < len(e); k++ {
		if k == tone || k == tone-1 || k == tone+1 {
			continue
		}
		sum += e[k]
		n++
	}
	return sum, n
}

// snrFromSums converts accumulated signal and noise energies to a 2500 Hz SNR.
// Noise is the mean of every available noise bin of the used symbols, so each
// bin has equal weight. For 4-FSK a symbol has only one or two noise bins
// after the expected tone and its neighbours are excluded; a symbol with two
// bins therefore contributes twice as much to the noise estimate as a symbol
// with one. Signal is the mean expected-tone energy of the used symbols.
func snrFromSums(ssum, nsum float64, m int, binHz float64) (float64, bool) {
	if m == 0 || nsum <= 0 {
		return snrFloorDB, true
	}
	sig := ssum - nsum
	if sig <= 0 {
		return snrFloorDB, true
	}
	rho := sig / nsum
	snr2500 := rho * binHz / snrRefHz
	if snr2500 < 1e-12 {
		return snrFloorDB, true
	}
	return 10 * math.Log10(snr2500), true
}

func hybridSymbolNoise(e []float64, lowest int, mean float64) float64 {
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

func toneLLR(e []float64, g float64, out []float64) {
	for k := 0; k < len(e); k++ {
		arg := 2.0 * math.Sqrt(g*e[k])
		if !finite(arg) {
			arg = 0
		}
		out[k] = logI0(arg)
	}
}

func demodEnergies(samples []float64, start int, s *spec, cfoHz float64, hann bool) [][]float64 {
	tab := buildTables(s, cfoHz)
	out := make([][]float64, s.totalSyms)
	for i := 0; i < s.totalSyms; i++ {
		out[i] = make([]float64, s.nTones)
		off := start + i*s.symSamp
		if off < 0 || off+s.symSamp > len(samples) {
			continue
		}
		if hann {
			toneEnergiesHann(samples[off:off+s.symSamp], tab, s.hann, out[i])
		} else {
			toneEnergies(samples[off:off+s.symSamp], tab, s.symSamp, out[i])
		}
	}
	return out
}

func estimateSNR(s *spec, energies [][]float64, tones []int) (float64, bool) {
	if len(energies) == 0 {
		return 0, false
	}
	var ssum, noiseSum float64
	m := 0
	nBins := 0
	use := func(sym, tone int) {
		if sym < 0 || sym >= len(energies) {
			return
		}
		e := energies[sym]
		if tone < 0 || tone >= len(e) {
			return
		}
		ssum += e[tone]
		sum, n := noiseBins(e, tone)
		noiseSum += sum
		nBins += n
		m++
	}
	if len(tones) == s.totalSyms {
		for i, tone := range tones {
			use(i, tone)
		}
	} else {
		for _, g := range s.syncGroups {
			for i, tone := range g.tones {
				use(g.pos+i, tone)
			}
		}
	}
	nsum := 0.0
	if nBins > 0 {
		nsum = (noiseSum / float64(nBins)) * float64(m)
	}
	return snrFromSums(ssum, nsum, m, s.snrBinHz)
}

func scoreExact(samples []float64, start int, s *spec, cfoHz float64) float64 {
	tab := buildTables(s, cfoHz)
	var sum float64
	n := 0
	e := make([]float64, s.nTones)
	for _, g := range s.syncGroups {
		for i, tone := range g.tones {
			off := start + (g.pos+i)*s.symSamp
			if off < 0 || off+s.symSamp > len(samples) {
				return 0
			}
			toneEnergies(samples[off:off+s.symSamp], tab, s.symSamp, e)
			sum += expectedToneShare(e, tone)
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}
