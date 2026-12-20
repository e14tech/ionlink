package fec

// Rate-1/2 constraint-length-7 convolutional code for v0.5.0 control frames.
// Generators (octal): 171, 133. Same tail as the rate-1/4 code.

var convG12 = [2]uint8{0171, 0133}

// ConvEncodeR12 encodes bits with 6 tail zeros and returns 2*(len(bits)+6) coded bits.
func ConvEncodeR12(bits []byte) []byte {
	in := make([]byte, len(bits)+convTail)
	copy(in, bits)
	out := make([]byte, 0, len(in)*2)
	var state uint8
	for _, b := range in {
		r := uint8((uint(state) << 1) | uint(b&1))
		out = append(out, convParity(r, convG12[0]), convParity(r, convG12[1]))
		state = r & (convStates - 1)
	}
	return out
}

// ConvDecodeR12 performs soft Viterbi decoding. llr length must be a multiple of 2.
// Positive LLR means bit 0. nInfo is the number of information bits (excluding tail).
func ConvDecodeR12(llr []float64, nInfo int) []byte {
	nSteps := len(llr) / 2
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
		obs := llr[t*2 : t*2+2]
		for s := 0; s < convStates; s++ {
			if metric[s] >= inf/2 {
				continue
			}
			for b := 0; b < 2; b++ {
				r := uint8((s << 1) | b)
				ns := int(r & (convStates - 1))
				var branch float64
				for g := 0; g < 2; g++ {
					p := convParity(r, convG12[g])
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
