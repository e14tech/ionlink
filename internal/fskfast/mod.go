package fskfast

import (
	"fmt"
	"math"
)

// Modulate encodes payload bits and returns CPFSK samples at 0 Hz CFO.
func Modulate(t Type, payload []byte) ([]float64, error) {
	return ModulateCFO(t, payload, 0)
}

// ModulateCFO encodes payload bits and returns CPFSK samples shifted by cfoHz.
func ModulateCFO(t Type, payload []byte, cfoHz float64) ([]float64, error) {
	if math.IsNaN(cfoHz) || math.IsInf(cfoHz, 0) {
		return nil, fmt.Errorf("non-finite CFO")
	}
	ch, err := encodeChain(t, payload)
	if err != nil {
		return nil, err
	}
	s := specOf(t)
	return modulateTones(s, ch.Tones, cfoHz), nil
}

// Tones returns the transmitted tone sequence for a payload.
func Tones(t Type, payload []byte) ([]int, error) {
	ch, err := encodeChain(t, payload)
	if err != nil {
		return nil, err
	}
	return ch.Tones, nil
}

// modulateRamp is the test-only modulator with a selectable ramp length.
// The public waveform always uses the 4 ms ramp.
func modulateRamp(t Type, payload []byte, cfoHz float64, ramp int) ([]float64, error) {
	if math.IsNaN(cfoHz) || math.IsInf(cfoHz, 0) {
		return nil, fmt.Errorf("non-finite CFO")
	}
	if ramp != rampSamp && ramp != rampSamp2ms {
		return nil, fmt.Errorf("unsupported ramp length %d", ramp)
	}
	ch, err := encodeChain(t, payload)
	if err != nil {
		return nil, err
	}
	return modulateTonesRamp(specOf(t), ch.Tones, cfoHz, ramp), nil
}
