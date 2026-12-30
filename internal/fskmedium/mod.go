package fskmedium

// Modulate encodes payload bits and returns CPFSK samples at 0 Hz CFO.
func Modulate(t Type, payload []byte) ([]float64, error) {
	return ModulateCFO(t, payload, 0)
}

// ModulateCFO encodes payload bits and returns CPFSK samples shifted by cfoHz.
func ModulateCFO(t Type, payload []byte, cfoHz float64) ([]float64, error) {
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
