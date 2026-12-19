package dsp

import "math"

// RaisedCosine returns an n-sample raised-cosine fade-in window (0 → 1).
func RaisedCosine(n int) []float64 {
	w := make([]float64, n)
	if n <= 1 {
		if n == 1 {
			w[0] = 1
		}
		return w
	}
	for i := 0; i < n; i++ {
		w[i] = 0.5 * (1 - math.Cos(math.Pi*float64(i)/float64(n-1)))
	}
	return w
}

// ApplyWOLA windows the first and last wola samples of each OFDM symbol
// (CP + useful) with a raised-cosine taper. Adjacent symbols are not overlapped
// here; the taper reduces spectral splatter at symbol edges while leaving the
// CP interior intact for timing recovery. wola is typically 8.
func ApplyWOLA(symbol []float64, wola int) {
	n := len(symbol)
	if wola <= 0 || 2*wola > n {
		return
	}
	win := RaisedCosine(wola)
	for i := 0; i < wola; i++ {
		symbol[i] *= win[i]
		symbol[n-1-i] *= win[i]
	}
}

// WOLAOverlapAdd concatenates windowed symbols with an overlap of wola samples.
// Each symbol is assumed to already include CP. The first wola samples of
// symbol i+1 are added to the last wola samples of symbol i after complementary
// raised-cosine weighting.
func WOLAOverlapAdd(symbols [][]float64, wola int) []float64 {
	if len(symbols) == 0 {
		return nil
	}
	symLen := len(symbols[0])
	if wola <= 0 {
		out := make([]float64, 0, len(symbols)*symLen)
		for _, s := range symbols {
			out = append(out, s...)
		}
		return out
	}
	win := RaisedCosine(wola)
	total := len(symbols)*symLen - (len(symbols)-1)*wola
	out := make([]float64, total)
	pos := 0
	for si, s := range symbols {
		tmp := make([]float64, len(s))
		copy(tmp, s)
		for i := 0; i < wola && i < len(tmp); i++ {
			tmp[i] *= win[i]
			tmp[len(tmp)-1-i] *= win[i]
		}
		if si == 0 {
			copy(out[pos:], tmp)
			pos += len(tmp) - wola
			continue
		}
		for i := 0; i < wola; i++ {
			out[pos+i] += tmp[i]
		}
		copy(out[pos+wola:], tmp[wola:])
		pos += len(tmp) - wola
	}
	return out
}
