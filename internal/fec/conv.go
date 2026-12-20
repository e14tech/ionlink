package fec

// Rate-1/4 constraint-length-7 convolutional code for ultra-short control frames.
// Generators (octal): 171, 165, 153, 133.

const (
	convK      = 7
	convStates = 1 << (convK - 1)
	convTail   = convK - 1
)

var convG = [4]uint8{0171, 0165, 0153, 0133}

func convParity(reg uint8, g uint8) byte {
	x := reg & g
	var p byte
	for x != 0 {
		p ^= x & 1
		x >>= 1
	}
	return p
}

// ConvEncode encodes bits with 6 tail zeros and returns 4*(len(bits)+6) coded bits.
func ConvEncode(bits []byte) []byte {
	in := make([]byte, len(bits)+convTail)
	copy(in, bits)
	out := make([]byte, 0, len(in)*4)
	var state uint8
	for _, b := range in {
		r := uint8((uint(state) << 1) | uint(b&1))
		for g := 0; g < 4; g++ {
			out = append(out, convParity(r, convG[g]))
		}
		state = r & (convStates - 1)
	}
	return out
}

// ConvDecode performs soft Viterbi decoding. llr length must be a multiple of 4.
// Positive LLR means bit 0. nInfo is the number of information bits (excluding tail).
func ConvDecode(llr []float64, nInfo int) []byte {
	nSteps := len(llr) / 4
	const inf = 1e30
	metric := make([]float64, convStates)
	next := make([]float64, convStates)
	for i := range metric {
		metric[i] = inf
	}
	metric[0] = 0
	prev := make([][]uint8, nSteps)
	pbit := make([][]byte, nSteps)
	for t := 0; t < nSteps; t++ {
		prev[t] = make([]uint8, convStates)
		pbit[t] = make([]byte, convStates)
		for i := range next {
			next[i] = inf
		}
		obs := llr[t*4 : t*4+4]
		for s := 0; s < convStates; s++ {
			if metric[s] >= inf/2 {
				continue
			}
			for b := 0; b < 2; b++ {
				r := uint8((s << 1) | b)
				ns := int(r & (convStates - 1))
				var branch float64
				for g := 0; g < 4; g++ {
					p := convParity(r, convG[g])
					if p == 0 {
						branch += obs[g]
					} else {
						branch -= obs[g]
					}
				}
				cost := metric[s] - branch
				if cost < next[ns] {
					next[ns] = cost
					prev[t][ns] = uint8(s)
					pbit[t][ns] = byte(b)
				}
			}
		}
		metric, next = next, metric
	}
	// ConvEncode appends 6 zero tail bits, so the trellis must terminate in
	// state 0. Starting traceback from the free minimum-cost state throws
	// away that constraint and costs coding gain on control frames.
	bits := make([]byte, nSteps)
	s := 0
	for t := nSteps - 1; t >= 0; t-- {
		bits[t] = pbit[t][s]
		s = int(prev[t][s])
	}
	if nInfo > len(bits) {
		nInfo = len(bits)
	}
	out := make([]byte, nInfo)
	copy(out, bits[:nInfo])
	return out
}

// ConvTail is the number of tail bits appended by ConvEncode.
func ConvTail() int { return convTail }
