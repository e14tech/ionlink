package fastofdm

import (
	"fmt"
	"math"
)

// Modulate encodes payload bits and returns OFDM samples at 0 Hz CFO.
func Modulate(t Type, payload []byte) ([]float64, error) {
	return ModulateCFO(t, payload, 0)
}

// ModulateCFO encodes payload bits and returns OFDM samples shifted by cfoHz.
func ModulateCFO(t Type, payload []byte, cfoHz float64) ([]float64, error) {
	if math.IsNaN(cfoHz) || math.IsInf(cfoHz, 0) {
		return nil, fmt.Errorf("non-finite CFO")
	}
	ch, err := encodeChain(t, payload)
	if err != nil {
		return nil, err
	}
	s := specOf(t)
	audio := modulateFrame(s, ch)
	if cfoHz != 0 {
		audio = applyCFO(audio, cfoHz)
		scaleToNominal(audio)
	}
	return audio, nil
}

func modulateFrame(s *spec, ch chain) []float64 {
	out := make([]float64, 0, s.samples())
	dataIdx := 0
	knownIdx := 0
	for sym := 0; sym < s.totalSyms; sym++ {
		var useful []float64
		if knownIdx < len(s.knownAt) && s.knownAt[knownIdx] == sym {
			sign := 1.0
			if sym < preambleSyms {
				sign = preambleCover[sym]
			}
			useful = scSymbol(knownSC(sign))
			knownIdx++
		} else {
			useful = scSymbol(ch.SC[dataIdx])
			dataIdx++
		}
		out = appendSymbol(out, useful)
	}
	applyFade(out)
	scaleToNominal(out)
	return out
}
