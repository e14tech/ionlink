package phy

import (
	"math"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

func bitsPerTone(tones int) int {
	switch tones {
	case 4:
		return 2
	case 8:
		return 3
	case 16:
		return 4
	default:
		return 0
	}
}

func fskFreq(tone, tones int) float64 {
	spacing := 500.0 / float64(tones)
	return proto.ChirpHzLo500 + (float64(tone)+0.5)*spacing
}

// gray maps a bitsPerTone-wide value onto a tone index.
func gray(v int) int {
	return v ^ (v >> 1)
}

func padFSKBits(bits []byte, bps int) []byte {
	if bps <= 0 {
		return bits
	}
	rem := len(bits) % bps
	if rem == 0 {
		return bits
	}
	out := make([]byte, len(bits)+bps-rem)
	copy(out, bits)
	return out
}

// ModulateFSK generates constant-envelope M-FSK samples. tones must be 4, 8, or 16.
// bits are packed MSB-first into Gray-coded symbols; a short tail is zero-padded.
// rms is the target RMS, matching the chirp and OFDM gears. A sine of RMS rms
// has peak rms*sqrt(2).
func ModulateFSK(bits []byte, tones, symSamp int, rms float64) []float64 {
	bps := bitsPerTone(tones)
	if bps == 0 || symSamp <= 0 {
		return nil
	}
	bits = padFSKBits(bits, bps)
	nsym := len(bits) / bps
	out := make([]float64, nsym*symSamp)
	phase := 0.0
	mask := (1 << bps) - 1
	peak := rms * math.Sqrt2
	for s := 0; s < nsym; s++ {
		v := 0
		for b := 0; b < bps; b++ {
			v = (v << 1) | int(bits[s*bps+b]&1)
		}
		tone := gray(v) & mask
		f := fskFreq(tone, tones)
		w := 2 * math.Pi * f / float64(proto.SampleRate)
		for n := 0; n < symSamp; n++ {
			out[s*symSamp+n] = peak * math.Sin(phase)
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

// DemodFSK returns soft LLRs (positive => bit 0) for M-FSK symbols.
// Goertzel energy is independent of carrier phase. tones must be 4, 8, or 16.
func DemodFSK(samples []float64, tones, symSamp int) []float64 {
	bps := bitsPerTone(tones)
	if bps == 0 || symSamp <= 0 {
		return nil
	}
	nsym := len(samples) / symSamp
	out := make([]float64, nsym*bps)
	energy := make([]float64, tones)
	metric := make([]float64, tones)
	nVals := 1 << bps
	clipped := dsp.SoftClipQRN(samples)
	allE := make([]float64, 0, nsym*tones)
	frameE := make([][]float64, nsym)
	for s := 0; s < nsym; s++ {
		seg := clipped[s*symSamp : (s+1)*symSamp]
		row := make([]float64, tones)
		for t := 0; t < tones; t++ {
			row[t] = goertzel(seg, fskFreq(t, tones))
			allE = append(allE, row[t])
		}
		frameE[s] = row
	}
	n0 := dsp.Median(allE) / math.Ln2
	if n0 < 1e-18 {
		n0 = 1e-18
	}
	for s := 0; s < nsym; s++ {
		copy(energy, frameE[s])
		for t := 0; t < tones; t++ {
			m := energy[t] / n0
			// Cap impulse metrics. The ceiling is 40 so a full-RMS Gear L
			// body (peak 0.20*sqrt(2)) keeps the runner-up tone below the
			// clip; 20 tied that runner-up with the winner after WAV rounding.
			if m > 40 {
				m = 40
			}
			metric[t] = m
		}
		for b := 0; b < bps; b++ {
			max0 := -1e30
			max1 := -1e30
			shift := bps - 1 - b
			for v := 0; v < nVals; v++ {
				tone := gray(v)
				m := metric[tone]
				if (v>>shift)&1 == 0 {
					if m > max0 {
						max0 = m
					}
				} else if m > max1 {
					max1 = m
				}
			}
			out[s*bps+b] = 0.5 * (max0 - max1)
		}
	}
	return out
}

// DemodFSKTracked demodulates nsym symbols while tracking a slow sample-clock
// drift. Each symbol window may slip by ±2 samples around the predicted start.
func DemodFSKTracked(samples []float64, tones, symSamp, nsym int) []float64 {
	bps := bitsPerTone(tones)
	if bps == 0 || symSamp <= 0 || nsym <= 0 {
		return nil
	}
	out := make([]float64, 0, nsym*bps)
	off := 0
	for s := 0; s < nsym; s++ {
		bestOff := off
		bestE := -1.0
		for d := -2; d <= 2; d++ {
			st := off + d
			if st < 0 || st+symSamp > len(samples) {
				continue
			}
			seg := samples[st : st+symSamp]
			var e float64
			for t := 0; t < tones; t++ {
				e += goertzel(seg, fskFreq(t, tones))
			}
			if e > bestE {
				bestE = e
				bestOff = st
			}
		}
		if bestOff+symSamp > len(samples) {
			return nil
		}
		llr := DemodFSK(samples[bestOff:bestOff+symSamp], tones, symSamp)
		out = append(out, llr...)
		off = bestOff + symSamp
	}
	return out
}

// FSKSymbolCount returns how many M-FSK symbols are needed for nbits.
func FSKSymbolCount(nbits, tones int) int {
	bps := bitsPerTone(tones)
	if bps <= 0 {
		return 0
	}
	return (nbits + bps - 1) / bps
}
