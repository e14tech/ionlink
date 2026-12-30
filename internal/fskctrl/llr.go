package fskctrl

// llrWeighting selects the soft-bit energy scaling used by decodeSoft.
// The default remains the original per-symbol normalization.
type llrWeighting int

const (
	llrOld llrWeighting = iota
	llrRaw
	llrHybrid
)

// decodeWeighting is an unexported test switch. Production decode uses llrOld.
var decodeWeighting = llrOld

// hybridClip is the symmetric clip applied to hybrid soft bits, in
// noise-normalized energy units. One constant is used for both lengths.
const hybridClip = 20.0

// hybridMin8Mean is the mean of the 8 lowest of 16 i.i.d. exponential
// random variables with mean 1. For Exp order statistics,
// E[X_(k)] = sum_{j=1}^{k} 1/(n-j+1). Averaging k=1..8 with n=16 gives
// 0.33712814962814963, so dividing the 8-lowest mean by this factor
// yields an unbiased estimate of the per-bin noise energy.
const hybridMin8Mean = 0.33712814962814963

func dataSoftFromRaw(length Length, raw [][NTones]float64) []float64 {
	switch decodeWeighting {
	case llrRaw:
		return dataSoftRaw(length, raw)
	case llrHybrid:
		return dataSoftHybrid(length, raw)
	default:
		norm := make([][NTones]float64, len(raw))
		for i := range raw {
			e := raw[i]
			normalizeEnergies(&e)
			norm[i] = e
		}
		return dataSoftFromEnergies(length, norm)
	}
}

func dataSoftRaw(length Length, raw [][NTones]float64) []float64 {
	pos := dataPositions(length)
	var mean float64
	n := 0
	for _, p := range pos {
		if p < 0 || p >= len(raw) {
			continue
		}
		var sum float64
		for k := 0; k < NTones; k++ {
			sum += raw[p][k]
		}
		mean += sum
		n++
	}
	scale := 1.0
	if n > 0 && mean > 0 {
		scale = float64(n) / mean
	}
	soft := make([]float64, length.CodedBits())
	for i, p := range pos {
		e := raw[p]
		for k := 0; k < NTones; k++ {
			e[k] *= scale
		}
		llr := symbolSoftBits(&e)
		copy(soft[i*4:], llr[:])
	}
	return soft
}

func dataSoftHybrid(length Length, raw [][NTones]float64) []float64 {
	nsym := len(raw)
	est := make([]float64, nsym)
	for s := 0; s < nsym; s++ {
		est[s] = hybridSymbolNoise(raw[s])
	}
	med := medianFloat(est)
	if med < 1e-30 {
		med = 1e-30
	}
	scaled := make([][NTones]float64, nsym)
	for s := 0; s < nsym; s++ {
		den := est[s]
		if den < med {
			den = med
		}
		if den < 1e-30 {
			den = 1e-30
		}
		inv := 1.0 / den
		for k := 0; k < NTones; k++ {
			scaled[s][k] = raw[s][k] * inv
		}
	}
	pos := dataPositions(length)
	soft := make([]float64, length.CodedBits())
	for i, p := range pos {
		llr := symbolSoftBits(&scaled[p])
		for b := 0; b < 4; b++ {
			if llr[b] > hybridClip {
				llr[b] = hybridClip
			} else if llr[b] < -hybridClip {
				llr[b] = -hybridClip
			}
		}
		copy(soft[i*4:], llr[:])
	}
	return soft
}

func hybridSymbolNoise(e [NTones]float64) float64 {
	var v [NTones]float64
	copy(v[:], e[:])
	// Partial selection of the 8 smallest values.
	for i := 0; i < 8; i++ {
		min := i
		for j := i + 1; j < NTones; j++ {
			if v[j] < v[min] {
				min = j
			}
		}
		v[i], v[min] = v[min], v[i]
	}
	var sum float64
	for i := 0; i < 8; i++ {
		sum += v[i]
	}
	return (sum / 8) / hybridMin8Mean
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
