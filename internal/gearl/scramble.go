package gearl

const scramblerSeed = 0x4A80

// prbsMother holds the 1,176-bit scrambling sequence. Filled once at init.
var prbsMother [MotherBits]byte

func init() {
	seq := scramblerBits(MotherBits)
	copy(prbsMother[:], seq)
}

// scramblerBits generates n bits of the additive scrambler x^15 + x^14 + 1
// with seed 0x4A80.
func scramblerBits(n int) []byte {
	out := make([]byte, n)
	reg := uint16(scramblerSeed)
	for i := 0; i < n; i++ {
		fb := byte(((reg >> 1) ^ reg) & 1)
		out[i] = fb
		reg = (reg >> 1) | (uint16(fb) << 14)
	}
	return out
}

func scrambleMother(mother []byte) []byte {
	out := make([]byte, len(mother))
	for i := range mother {
		out[i] = mother[i] ^ prbsMother[i]
	}
	return out
}

func descrambleLLR(llr []float64) {
	for i := range llr {
		if i < MotherBits && prbsMother[i] == 1 {
			llr[i] = -llr[i]
		}
	}
}
