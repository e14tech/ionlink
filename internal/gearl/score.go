package gearl

func expectedToneShare(e *[NTones]float64, tone int) float64 {
	var tot float64
	for k := 0; k < NTones; k++ {
		tot += e[k]
	}
	if tot < 1e-30 {
		return 0
	}
	return e[tone] / tot
}

func scoreExact(samples []float64, start int, tab *toneTables) float64 {
	var sum float64
	n := 0
	i := 0
	for g := 0; g < 5; g++ {
		for k := 0; k < syncGroupLen[g]; k++ {
			off := start + (syncGroupPos[g]+k)*SymSamp
			if off < 0 || off+SymSamp > len(samples) {
				return 0
			}
			var e [NTones]float64
			toneEnergies(samples[off:off+SymSamp], tab, &e)
			sum += expectedToneShare(&e, syncTones[i])
			n++
			i++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func scoreExactCFO(samples []float64, start int, cfoHz float64) float64 {
	return scoreExact(samples, start, makeTables(cfoHz))
}
