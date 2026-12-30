package fskctrl

import "math"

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
	if n < FadeSamp {
		u := 0.0
		if FadeSamp > 1 {
			u = float64(n) / float64(FadeSamp-1)
		}
		g *= raisedCosine(u)
	}
	if n >= total-FadeSamp {
		k := total - 1 - n
		u := 0.0
		if FadeSamp > 1 {
			u = float64(k) / float64(FadeSamp-1)
		}
		g *= raisedCosine(u)
	}
	return g
}

func instFreq(tones []int, n int, cfoHz float64) float64 {
	nsym := len(tones)
	s := n / SymSamp
	if s >= nsym {
		s = nsym - 1
	}
	pos := n % SymSamp
	fCur := ToneHz(tones[s], cfoHz)
	// Frequency ramp is centred on each symbol boundary: last 24 samples of
	// the previous symbol and first 24 samples of the new symbol.
	if pos >= SymSamp-FadeSamp && s+1 < nsym {
		k := pos - (SymSamp - FadeSamp) // 0..23
		u := float64(k) / float64(RampSamp-1)
		fNext := ToneHz(tones[s+1], cfoHz)
		return fCur + raisedCosine(u)*(fNext-fCur)
	}
	if pos < FadeSamp && s > 0 {
		k := FadeSamp + pos // 24..47
		u := float64(k) / float64(RampSamp-1)
		fPrev := ToneHz(tones[s-1], cfoHz)
		return fPrev + raisedCosine(u)*(fCur-fPrev)
	}
	return fCur
}

// ModulateTones generates CPFSK audio for a tone sequence. cfoHz shifts every tone.
func ModulateTones(tones []int, cfoHz float64) []float64 {
	if len(tones) == 0 {
		return nil
	}
	total := len(tones) * SymSamp
	out := make([]float64, total)
	phase := 0.0
	peak := PeakAmp
	for n := 0; n < total; n++ {
		f := instFreq(tones, n, cfoHz)
		out[n] = fadeGain(n, total) * peak * math.Sin(phase)
		phase += 2 * math.Pi * f / float64(SampleRate)
	}
	return out
}

// Modulate encodes payload bits and returns CPFSK samples.
func Modulate(length Length, payload []byte) ([]float64, error) {
	ch, err := EncodeChain(length, payload)
	if err != nil {
		return nil, err
	}
	return ModulateTones(ch.Tones, 0), nil
}

type toneTables struct {
	cos [NTones][SymSamp]float64
	sin [NTones][SymSamp]float64
}

// hannWin is the periodic Hann window used by the SNR estimator.
// It is filled once at init and never mutated afterwards.
var hannWin [SymSamp]float64

// cachedToneTables holds correlator tables for integer CFOs in [-65, 65].
// Index i stores CFO i-65. Filled once at init and never mutated afterwards.
var cachedToneTables [131]*toneTables

func init() {
	for n := 0; n < SymSamp; n++ {
		hannWin[n] = 0.5 * (1 - math.Cos(2*math.Pi*float64(n)/float64(SymSamp)))
	}
	for cfo := -65; cfo <= 65; cfo++ {
		cachedToneTables[cfo+65] = buildTables(float64(cfo))
	}
}

func makeTables(cfoHz float64) *toneTables {
	if cfoHz == math.Trunc(cfoHz) {
		i := int(cfoHz)
		if i >= -65 && i <= 65 {
			return cachedToneTables[i+65]
		}
	}
	return buildTables(cfoHz)
}

func buildTables(cfoHz float64) *toneTables {
	t := &toneTables{}
	for k := 0; k < NTones; k++ {
		w := 2 * math.Pi * ToneHz(k, cfoHz) / float64(SampleRate)
		for n := 0; n < SymSamp; n++ {
			ang := w * float64(n)
			t.cos[k][n] = math.Cos(ang)
			t.sin[k][n] = math.Sin(ang)
		}
	}
	return t
}

func hannPeriodic(n int) float64 {
	return hannWin[n]
}

func toneEnergiesHann(seg []float64, tab *toneTables, out *[NTones]float64) {
	for k := 0; k < NTones; k++ {
		var re, im float64
		c := tab.cos[k][:]
		s := tab.sin[k][:]
		for n := 0; n < SymSamp; n++ {
			x := seg[n] * hannWin[n]
			re += x * c[n]
			im += x * s[n]
		}
		out[k] = re*re + im*im
	}
}

func toneEnergies(seg []float64, tab *toneTables, out *[NTones]float64) {
	seg = seg[:SymSamp]
	for k := 0; k < NTones; k++ {
		var re0, re1, im0, im1 float64
		c := tab.cos[k][:]
		s := tab.sin[k][:]
		for n := 0; n < SymSamp; n += 2 {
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

func normalizeEnergies(e *[NTones]float64) {
	var sum float64
	for k := 0; k < NTones; k++ {
		sum += e[k]
	}
	if sum < 1e-30 {
		for k := 0; k < NTones; k++ {
			e[k] = 1.0 / float64(NTones)
		}
		return
	}
	inv := 1.0 / sum
	for k := 0; k < NTones; k++ {
		e[k] *= inv
	}
}

func symbolSoftBits(norm *[NTones]float64) [4]float64 {
	// Positive LLR means bit 0, matching fec.ConvDecode.
	var llr [4]float64
	for b := 0; b < 4; b++ {
		max0 := -1.0
		max1 := -1.0
		shift := 3 - b
		for v := 0; v < 16; v++ {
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
	return llr
}

func hardTone(norm *[NTones]float64) int {
	best := 0
	for k := 1; k < NTones; k++ {
		if norm[k] > norm[best] {
			best = k
		}
	}
	return best
}

// DemodSymbolEnergies returns per-symbol normalized 16-tone energies.
func DemodSymbolEnergies(samples []float64, start int, nsym int, cfoHz float64) [][NTones]float64 {
	raw := DemodSymbolEnergiesRaw(samples, start, nsym, cfoHz)
	for s := range raw {
		normalizeEnergies(&raw[s])
	}
	return raw
}

// DemodSymbolEnergiesRaw returns per-symbol un-normalized 16-tone energies.
func DemodSymbolEnergiesRaw(samples []float64, start int, nsym int, cfoHz float64) [][NTones]float64 {
	return demodSymbolEnergies(samples, start, nsym, cfoHz, false)
}

// DemodSymbolEnergiesSNR returns un-normalized tone energies with a periodic
// Hann window. Used only by the SNR estimate.
func DemodSymbolEnergiesSNR(samples []float64, start int, nsym int, cfoHz float64) [][NTones]float64 {
	return demodSymbolEnergies(samples, start, nsym, cfoHz, true)
}

func demodSymbolEnergies(samples []float64, start int, nsym int, cfoHz float64, hann bool) [][NTones]float64 {
	tab := makeTables(cfoHz)
	out := make([][NTones]float64, nsym)
	for s := 0; s < nsym; s++ {
		off := start + s*SymSamp
		if off < 0 || off+SymSamp > len(samples) {
			break
		}
		var e [NTones]float64
		if hann {
			toneEnergiesHann(samples[off:off+SymSamp], tab, &e)
		} else {
			toneEnergies(samples[off:off+SymSamp], tab, &e)
		}
		out[s] = e
	}
	return out
}

func dataSoftFromEnergies(length Length, energies [][NTones]float64) []float64 {
	pos := dataPositions(length)
	soft := make([]float64, length.CodedBits())
	for i, p := range pos {
		llr := symbolSoftBits(&energies[p])
		copy(soft[i*4:], llr[:])
	}
	return soft
}
