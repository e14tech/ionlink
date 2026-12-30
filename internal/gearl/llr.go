package gearl

// hybridMin16Mean is the mean of the 16 lowest of 32 i.i.d. exponential
// random variables with mean 1. For Exp order statistics,
// E[X_(k)] = sum_{j=1}^{k} 1/(n-j+1). Averaging k=1..16 with n=32 gives
// 0.3222337977924732, so dividing the 16-lowest mean by this factor
// yields an unbiased estimate of the per-bin noise energy.
const hybridMin16Mean = 0.3222337977924732

func hybridSymbolNoise(e [NTones]float64) float64 {
	var v [NTones]float64
	copy(v[:], e[:])
	for i := 0; i < 16; i++ {
		min := i
		for j := i + 1; j < NTones; j++ {
			if v[j] < v[min] {
				min = j
			}
		}
		v[i], v[min] = v[min], v[i]
	}
	var sum float64
	for i := 0; i < 16; i++ {
		sum += v[i]
	}
	return (sum / 16) / hybridMin16Mean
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

func dataSoftFromRaw(raw [][NTones]float64) []float64 {
	norm := make([][NTones]float64, len(raw))
	for i := range raw {
		e := raw[i]
		normalizeEnergies(&e)
		norm[i] = e
	}
	return dataSoftFromEnergies(norm)
}
