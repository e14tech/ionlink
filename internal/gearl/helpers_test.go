package gearl

import (
	"math"
	"math/rand"
)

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

func testPayload(n int, seed int64) []byte {
	rng := rand.New(rand.NewSource(seed))
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(rng.Intn(256))
	}
	return out
}

func testHeader(session, seq byte, n int) Header {
	return Header{Type: DataType, Session: session, Seq: seq, Length: n}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
