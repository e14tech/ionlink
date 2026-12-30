package fskctrl

import (
	"math"
	"math/rand"
)

func parseBits(s string) []byte {
	out := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '1' {
			out[i] = 1
		}
	}
	return out
}

func bitsString(bits []byte) string {
	b := make([]byte, len(bits))
	for i, v := range bits {
		if v&1 != 0 {
			b[i] = '1'
		} else {
			b[i] = '0'
		}
	}
	return string(b)
}

func addAWGN2500(samples []float64, snrDB float64, rng *rand.Rand) {
	var p float64
	for _, x := range samples {
		p += x * x
	}
	if len(samples) == 0 {
		return
	}
	p /= float64(len(samples))
	if p < 1e-18 {
		p = 1e-18
	}
	snr := math.Pow(10, snrDB/10)
	pNoise2500 := p / snr
	sigma := math.Sqrt(pNoise2500 * 6000.0 / 2500.0)
	for i := range samples {
		samples[i] += rng.NormFloat64() * sigma
	}
}

func concatLead(lead []float64, frame []float64) []float64 {
	out := make([]float64, len(lead)+len(frame)+64)
	copy(out, lead)
	copy(out[len(lead):], frame)
	return out
}

func goldenShortPayload() []byte {
	bits, err := PackShort(ShortFrame{Type: ShortACK, Session: 0xA5, APP: true, SACK: 0x55, NextExp: 0x3C, Gear: 4, Length: 2})
	if err != nil {
		panic(err)
	}
	return bits
}

func goldenLongPayload() []byte {
	bits, err := PackLong(LongFrame{
		Purpose: PurposeCall, Session: 0x2A,
		To: "CQ", From: "KE0CPH",
		Bandwidth: 1, FeatureLevel: 9, TestOnly: true,
	})
	if err != nil {
		panic(err)
	}
	return bits
}
