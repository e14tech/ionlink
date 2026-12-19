package fec

// BytesToBits unpacks bytes MSB-first into a 0/1 bit slice.
func BytesToBits(b []byte) []byte {
	out := make([]byte, len(b)*8)
	for i, v := range b {
		for k := 0; k < 8; k++ {
			out[i*8+k] = (v >> (7 - k)) & 1
		}
	}
	return out
}

// BitsToBytes packs 0/1 bits MSB-first. Trailing bits that do not fill a byte
// are placed in the high bits of the last byte.
func BitsToBytes(bits []byte) []byte {
	n := (len(bits) + 7) / 8
	out := make([]byte, n)
	for i, bit := range bits {
		if bit&1 != 0 {
			out[i/8] |= 1 << (7 - uint(i%8))
		}
	}
	return out
}

// HardBits converts LLRs (positive => bit 0) to 0/1 bits.
func HardBits(llr []float64) []byte {
	out := make([]byte, len(llr))
	for i, v := range llr {
		if v < 0 {
			out[i] = 1
		}
	}
	return out
}

// BitsToLLR maps hard bits to large-magnitude LLRs (positive => 0).
func BitsToLLR(bits []byte, mag float64) []float64 {
	out := make([]float64, len(bits))
	for i, b := range bits {
		if b&1 == 0 {
			out[i] = mag
		} else {
			out[i] = -mag
		}
	}
	return out
}

// XorBits returns a XOR b (lengths must match).
func XorBits(a, b []byte) []byte {
	out := make([]byte, len(a))
	for i := range a {
		out[i] = a[i] ^ b[i]
	}
	return out
}
