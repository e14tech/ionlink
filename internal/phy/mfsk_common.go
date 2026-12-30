package phy

import "math"

// Shared CPFSK parameters for the v0.7.0 slow control frames and the gear L
// data frame. Sample rate, tone base, ramps, fades, peak amplitude and the
// CFO search range are identical; symbol length, tone count, bits per symbol,
// tone spacing and the CZT step differ.
const (
	mfskSampleRate   = 12000
	mfskToneLoHz     = 1250.0
	mfskRampSamp     = 48 // 4 ms raised-cosine frequency ramp
	mfskFadeSamp     = 24 // 2 ms raised-cosine amplitude fade
	mfskPeakAmp      = 0.20 * 1.4142135623730951
	mfskSearchCFOMin = -60.0
	mfskSearchCFOMax = 60.0
)

type mfskParams struct {
	symSamp    int
	nTones     int
	bitsPerSym int
	toneSpace  float64
	cztDFHz    float64
	hann       []float64
	// silentZero makes coarse spectrogram silent symbols score 0.
	// Gear L uses this so silent sync symbols match gearLExpectedToneShare.
	// The control receiver keeps the 1/nTones fill from mfskNormalizeEnergies.
	silentZero bool
}

var (
	mfskCtrl = &mfskParams{
		symSamp:    384,
		nTones:     16,
		bitsPerSym: 4,
		toneSpace:  31.25,
		cztDFHz:    1.25,
	}
	mfskGearL = &mfskParams{
		symSamp:    768,
		nTones:     32,
		bitsPerSym: 5,
		toneSpace:  15.625,
		cztDFHz:    0.625,
		silentZero: true,
	}
)

func init() {
	mfskCtrl.hann = mfskHannWindow(mfskCtrl.symSamp)
	mfskGearL.hann = mfskHannWindow(mfskGearL.symSamp)
	for i := 0; i <= mfskDemapStarN; i++ {
		d := float64(i) * mfskDemapStarLim / mfskDemapStarN
		mfskDemapStarTab[i] = math.Log1p(math.Exp(-d))
	}
}

func mfskHannWindow(symSamp int) []float64 {
	w := make([]float64, symSamp)
	for n := 0; n < symSamp; n++ {
		w[n] = 0.5 * (1 - math.Cos(2*math.Pi*float64(n)/float64(symSamp)))
	}
	return w
}

func mfskToneHz(p *mfskParams, k int, cfoHz float64) float64 {
	return mfskToneLoHz + (float64(k)+0.5)*p.toneSpace + cfoHz
}

func mfskRaisedCosine(u float64) float64 {
	if u <= 0 {
		return 0
	}
	if u >= 1 {
		return 1
	}
	return 0.5 * (1 - math.Cos(math.Pi*u))
}

func mfskFadeGain(n, total int) float64 {
	g := 1.0
	if n < mfskFadeSamp {
		u := 0.0
		if mfskFadeSamp > 1 {
			u = float64(n) / float64(mfskFadeSamp-1)
		}
		g *= mfskRaisedCosine(u)
	}
	if n >= total-mfskFadeSamp {
		k := total - 1 - n
		u := 0.0
		if mfskFadeSamp > 1 {
			u = float64(k) / float64(mfskFadeSamp-1)
		}
		g *= mfskRaisedCosine(u)
	}
	return g
}

func mfskInstFreq(p *mfskParams, tones []int, n int, cfoHz float64) float64 {
	nsym := len(tones)
	s := n / p.symSamp
	if s >= nsym {
		s = nsym - 1
	}
	pos := n % p.symSamp
	fCur := mfskToneHz(p, tones[s], cfoHz)
	// Frequency ramp is centred on each symbol boundary: last 24 samples of
	// the previous symbol and first 24 samples of the new symbol.
	if pos >= p.symSamp-mfskFadeSamp && s+1 < nsym {
		k := pos - (p.symSamp - mfskFadeSamp) // 0..23
		u := float64(k) / float64(mfskRampSamp-1)
		fNext := mfskToneHz(p, tones[s+1], cfoHz)
		return fCur + mfskRaisedCosine(u)*(fNext-fCur)
	}
	if pos < mfskFadeSamp && s > 0 {
		k := mfskFadeSamp + pos // 24..47
		u := float64(k) / float64(mfskRampSamp-1)
		fPrev := mfskToneHz(p, tones[s-1], cfoHz)
		return fPrev + mfskRaisedCosine(u)*(fCur-fPrev)
	}
	return fCur
}

// mfskModulateTones generates CPFSK audio for a tone sequence. cfoHz shifts every tone.
func mfskModulateTones(p *mfskParams, tones []int, cfoHz float64) []float64 {
	if len(tones) == 0 {
		return nil
	}
	total := len(tones) * p.symSamp
	out := make([]float64, total)
	phase := 0.0
	peak := mfskPeakAmp
	for n := 0; n < total; n++ {
		f := mfskInstFreq(p, tones, n, cfoHz)
		out[n] = mfskFadeGain(n, total) * peak * math.Sin(phase)
		phase += 2 * math.Pi * f / float64(mfskSampleRate)
	}
	return out
}

// mfskToneTables holds correlator cos/sin rows. Each row is one tone.
type mfskToneTables struct {
	cos [][]float64
	sin [][]float64
}

func mfskBuildTables(p *mfskParams, cfoHz float64) *mfskToneTables {
	t := &mfskToneTables{
		cos: make([][]float64, p.nTones),
		sin: make([][]float64, p.nTones),
	}
	for k := 0; k < p.nTones; k++ {
		t.cos[k] = make([]float64, p.symSamp)
		t.sin[k] = make([]float64, p.symSamp)
		w := 2 * math.Pi * mfskToneHz(p, k, cfoHz) / float64(mfskSampleRate)
		for n := 0; n < p.symSamp; n++ {
			ang := w * float64(n)
			t.cos[k][n] = math.Cos(ang)
			t.sin[k][n] = math.Sin(ang)
		}
	}
	return t
}

func mfskToneEnergiesHann(seg []float64, tab *mfskToneTables, hann []float64, out []float64) {
	nTones := len(tab.cos)
	symSamp := len(hann)
	for k := 0; k < nTones; k++ {
		var re, im float64
		c := tab.cos[k]
		s := tab.sin[k]
		for n := 0; n < symSamp; n++ {
			x := seg[n] * hann[n]
			re += x * c[n]
			im += x * s[n]
		}
		out[k] = re*re + im*im
	}
}

func mfskToneEnergies(seg []float64, tab *mfskToneTables, symSamp int, out []float64) {
	seg = seg[:symSamp]
	nTones := len(tab.cos)
	for k := 0; k < nTones; k++ {
		var re0, re1, im0, im1 float64
		c := tab.cos[k]
		s := tab.sin[k]
		for n := 0; n < symSamp; n += 2 {
			x0, x1 := seg[n], seg[n+1]
			re0 += x0 * c[n]
			re1 += x1 * c[n+1]
			im0 += x0 * s[n]
			im1 += x1 * s[n+1]
		}
		re := re0 + re1
		im := im0 + im1
		out[k] = re*re + im*im
	}
}

func mfskNormalizeEnergies(e []float64) {
	nTones := len(e)
	var sum float64
	for k := 0; k < nTones; k++ {
		sum += e[k]
	}
	if sum < 1e-30 {
		for k := 0; k < nTones; k++ {
			e[k] = 1.0 / float64(nTones)
		}
		return
	}
	inv := 1.0 / sum
	for k := 0; k < nTones; k++ {
		e[k] *= inv
	}
}

func mfskSymbolSoftBits(norm []float64, bitsPerSym int, llr []float64) {
	// Positive LLR means bit 0, matching fec.ConvDecode.
	nTones := len(norm)
	for b := 0; b < bitsPerSym; b++ {
		max0 := -1.0
		max1 := -1.0
		shift := bitsPerSym - 1 - b
		for v := 0; v < nTones; v++ {
			m := norm[mfskGrayMap(v)]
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

func mfskHardTone(norm []float64) int {
	best := 0
	for k := 1; k < len(norm); k++ {
		if norm[k] > norm[best] {
			best = k
		}
	}
	return best
}

func mfskGrayMap(v int) int { return v ^ (v >> 1) }

// mfskLogI0 returns log(I0(x)). I0 is even, so the argument is taken in absolute
// value. The approximation stays finite for large |x|.
func mfskLogI0(x float64) float64 {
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
		// Abramowitz & Stegun 9.8.1
		t := x / 3.75
		t2 := t * t
		i0 := 1.0 + t2*(3.5156229+t2*(3.0899424+t2*(1.2067492+t2*(0.2659732+t2*(0.0360768+t2*0.0045813)))))
		return math.Log(i0)
	}
	// Abramowitz & Stegun 9.8.2: I0(x) ≈ exp(x)/sqrt(x) * p(3.75/x)
	t := 3.75 / x
	p := 0.39894228 + t*(0.01328592+t*(0.00225319+t*(-0.00157565+t*(0.00916281+t*(-0.02057706+t*(0.02635537+t*(-0.01647633+t*0.00392377)))))))
	if p < 1e-300 {
		p = 1e-300
	}
	return x - 0.5*math.Log(x) + math.Log(p)
}

func mfskFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func mfskAllFinite(v []float64) bool {
	for _, x := range v {
		if !mfskFinite(x) {
			return false
		}
	}
	return true
}

func mfskClipAbs(v, lim float64) float64 {
	if v > lim {
		return lim
	}
	if v < -lim {
		return -lim
	}
	return v
}

func mfskMedianFloat(v []float64) float64 {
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

func mfskCFOGrid(step float64) []float64 {
	var out []float64
	for f := mfskSearchCFOMin; f <= mfskSearchCFOMax+1e-9; f += step {
		out = append(out, f)
	}
	return out
}

const (
	mfskDemapStarLim = 16.0
	mfskDemapStarN   = 2048
)

// mfskDemapStarTab[i] = log(1+exp(-d)) at d = i*mfskDemapStarLim/mfskDemapStarN. Filled once.
var mfskDemapStarTab [mfskDemapStarN + 1]float64

func mfskMaxStar(a, b float64) float64 {
	d := a - b
	if d < 0 {
		d = -d
	}
	m := a
	if b > m {
		m = b
	}
	if d >= mfskDemapStarLim {
		return m
	}
	x := d * (mfskDemapStarN / mfskDemapStarLim)
	i := int(x)
	f := x - float64(i)
	return m + mfskDemapStarTab[i] + f*(mfskDemapStarTab[i+1]-mfskDemapStarTab[i])
}
