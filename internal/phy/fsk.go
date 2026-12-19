package phy

import (
	"math"

	"github.com/e14tech/ionlink/internal/proto"
)

const fskTones = 16

func fskFreq(tone int) float64 {
	spacing := 500.0 / float64(fskTones)
	return proto.ChirpHzLo + (float64(tone)+0.5)*spacing
}

// gray16 maps a 4-bit value to a tone index using Gray coding.
func gray16(v int) int {
	return v ^ (v >> 1)
}

func ungray16(g int) int {
	v := g
	v ^= v >> 1
	v ^= v >> 2
	v ^= v >> 4
	return v & 15
}

// ModulateFSK generates constant-envelope 16-FSK samples for bits (length multiple of 4).
func ModulateFSK(bits []byte, symSamp int, amp float64) []float64 {
	nsym := len(bits) / 4
	out := make([]float64, nsym*symSamp)
	phase := 0.0
	for s := 0; s < nsym; s++ {
		v := int(bits[s*4]&1)<<3 | int(bits[s*4+1]&1)<<2 | int(bits[s*4+2]&1)<<1 | int(bits[s*4+3]&1)
		tone := gray16(v)
		f := fskFreq(tone)
		w := 2 * math.Pi * f / float64(proto.SampleRate)
		for n := 0; n < symSamp; n++ {
			out[s*symSamp+n] = amp * math.Sin(phase)
			phase += w
		}
	}
	return out
}

func goertzel(samples []float64, freq float64) float64 {
	w := 2 * math.Pi * freq / float64(proto.SampleRate)
	coeff := 2 * math.Cos(w)
	var s0, s1, s2 float64
	for _, x := range samples {
		s0 = x + coeff*s1 - s2
		s2 = s1
		s1 = s0
	}
	re := s1 - s2*math.Cos(w)
	im := s2 * math.Sin(w)
	return re*re + im*im
}

// DemodFSK returns soft LLRs (positive => bit 0) for 16-FSK symbols.
func DemodFSK(samples []float64, symSamp int) []float64 {
	nsym := len(samples) / symSamp
	out := make([]float64, nsym*4)
	energy := make([]float64, fskTones)
	for s := 0; s < nsym; s++ {
		seg := samples[s*symSamp : (s+1)*symSamp]
		maxE := 1e-18
		for t := 0; t < fskTones; t++ {
			energy[t] = goertzel(seg, fskFreq(t))
			if energy[t] > maxE {
				maxE = energy[t]
			}
		}
		// Convert energy to a metric. Use log-energy for max-log LLRs.
		metric := make([]float64, fskTones)
		for t := 0; t < fskTones; t++ {
			metric[t] = math.Log(energy[t] + 1e-18)
		}
		for b := 0; b < 4; b++ {
			max0 := -1e30
			max1 := -1e30
			shift := 3 - b
			for v := 0; v < 16; v++ {
				tone := gray16(v)
				m := metric[tone]
				if (v>>shift)&1 == 0 {
					if m > max0 {
						max0 = m
					}
				} else if m > max1 {
					max1 = m
				}
			}
			out[s*4+b] = max0 - max1
		}
	}
	return out
}

// FSKSymbolCount returns how many 16-FSK symbols are needed for nbits.
func FSKSymbolCount(nbits int) int {
	return (nbits + 3) / 4
}
