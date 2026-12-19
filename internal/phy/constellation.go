package phy

import "math"

// MapBits maps bits (MSB-first groups) onto unit-average-power symbols.
func MapBits(bits []byte, bitsPerSym int) []complex128 {
	n := len(bits) / bitsPerSym
	out := make([]complex128, n)
	for i := 0; i < n; i++ {
		out[i] = mapSymbol(bits[i*bitsPerSym:(i+1)*bitsPerSym], bitsPerSym)
	}
	return out
}

func mapSymbol(b []byte, bps int) complex128 {
	switch bps {
	case 1: // BPSK
		if b[0]&1 == 0 {
			return complex(1, 0)
		}
		return complex(-1, 0)
	case 2: // Gray QPSK
		i := 1.0
		q := 1.0
		if b[0]&1 != 0 {
			i = -1
		}
		if b[1]&1 != 0 {
			q = -1
		}
		s := math.Sqrt2 / 2
		return complex(i*s, q*s)
	case 3: // Gray 8PSK
		idx := int(b[0]&1)<<2 | int(b[1]&1)<<1 | int(b[2]&1)
		// Gray order
		gray := [8]int{0, 1, 3, 2, 6, 7, 5, 4}
		k := gray[idx]
		ang := math.Pi/8 + float64(k)*math.Pi/4
		return complex(math.Cos(ang), math.Sin(ang))
	case 4: // Gray 16QAM
		i := qam4Level(b[0], b[1])
		q := qam4Level(b[2], b[3])
		norm := 1 / math.Sqrt(10)
		return complex(i*norm, q*norm)
	case 6: // Gray 64QAM
		i := qam8Level(b[0], b[1], b[2])
		q := qam8Level(b[3], b[4], b[5])
		norm := 1 / math.Sqrt(42)
		return complex(i*norm, q*norm)
	default:
		return 0
	}
}

func qam4Level(b0, b1 byte) float64 {
	// Gray: 00 -> +3, 01 -> +1, 11 -> -1, 10 -> -3
	switch (b0&1)<<1 | (b1 & 1) {
	case 0:
		return 3
	case 1:
		return 1
	case 3:
		return -1
	default:
		return -3
	}
}

func qam8Level(b0, b1, b2 byte) float64 {
	// Gray 8-PAM: 000 +7, 001 +5, 011 +3, 010 +1, 110 −1, 111 −3, 101 −5, 100 −7.
	switch (b0&1)<<2 | (b1&1)<<1 | (b2 & 1) {
	case 0:
		return 7
	case 1:
		return 5
	case 3:
		return 3
	case 2:
		return 1
	case 6:
		return -1
	case 7:
		return -3
	case 5:
		return -5
	default:
		return -7
	}
}

// SoftDemap produces LLRs (positive => bit 0) for equalized symbols.
// noiseVar is the post-equalization noise variance per complex symbol.
func SoftDemap(syms []complex128, bitsPerSym int, noiseVar float64) []float64 {
	if noiseVar < 1e-8 {
		noiseVar = 1e-8
	}
	out := make([]float64, len(syms)*bitsPerSym)
	for i, s := range syms {
		llr := demapSymbol(s, bitsPerSym, noiseVar)
		copy(out[i*bitsPerSym:], llr)
	}
	return out
}

func demapSymbol(s complex128, bps int, nv float64) []float64 {
	switch bps {
	case 1:
		return []float64{2 * real(s) / nv}
	case 2:
		// QPSK points at (±1±j)/√2; LLR = 2√2 Re(s) / nv.
		sc := 2 * math.Sqrt2 / nv
		return []float64{sc * real(s), sc * imag(s)}
	case 3:
		return demap8PSK(s, nv)
	case 4:
		return demapQAM(s, 4, nv)
	case 6:
		return demapQAM(s, 6, nv)
	default:
		return nil
	}
}

func demap8PSK(s complex128, nv float64) []float64 {
	// Max-log over 8 Gray points.
	var max0 [3]float64
	var max1 [3]float64
	for i := 0; i < 3; i++ {
		max0[i] = -1e30
		max1[i] = -1e30
	}
	for idx := 0; idx < 8; idx++ {
		bits := []byte{byte(idx >> 2 & 1), byte(idx >> 1 & 1), byte(idx & 1)}
		p := mapSymbol(bits, 3)
		// metric = -|s-p|^2 / nv
		dr := real(s) - real(p)
		di := imag(s) - imag(p)
		m := -(dr*dr + di*di) / nv
		for b := 0; b < 3; b++ {
			if bits[b] == 0 {
				if m > max0[b] {
					max0[b] = m
				}
			} else if m > max1[b] {
				max1[b] = m
			}
		}
	}
	return []float64{max0[0] - max1[0], max0[1] - max1[1], max0[2] - max1[2]}
}

func demapQAM(s complex128, bps int, nv float64) []float64 {
	n := 1 << bps
	max0 := make([]float64, bps)
	max1 := make([]float64, bps)
	for i := 0; i < bps; i++ {
		max0[i] = -1e30
		max1[i] = -1e30
	}
	bits := make([]byte, bps)
	for idx := 0; idx < n; idx++ {
		for b := 0; b < bps; b++ {
			bits[b] = byte(idx >> (bps - 1 - b) & 1)
		}
		p := mapSymbol(bits, bps)
		dr := real(s) - real(p)
		di := imag(s) - imag(p)
		m := -(dr*dr + di*di) / nv
		for b := 0; b < bps; b++ {
			if bits[b] == 0 {
				if m > max0[b] {
					max0[b] = m
				}
			} else if m > max1[b] {
				max1[b] = m
			}
		}
	}
	out := make([]float64, bps)
	for b := 0; b < bps; b++ {
		out[b] = max0[b] - max1[b]
	}
	return out
}
