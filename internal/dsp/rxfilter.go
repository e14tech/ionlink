package dsp

import (
	"math"

	"github.com/e14tech/ionlink/internal/proto"
)

// RX passband used on capture audio before busy detection and chirp search.
// The 2300 Hz OFDM occupancy sits near 469–2531 Hz, so the FFT path keeps a
// raised-cosine transition around these corners and a flat passband.
const (
	RXBandLoHz     = 300.0
	RXBandHiHz     = 2800.0
	rxTransLoHz    = 250.0
	rxTransHiHz    = 2900.0
	rxSilenceRMS   = 0.0001 // −80 dBFS; IC-7410 USB-D sits near 0.00119 RMS
	butterHPFOrder = 4
	butterLPFOrder = 4
)

// RXSilenceRMS is the dead-silence floor applied to chirp detection.
func RXSilenceRMS() float64 { return rxSilenceRMS }

// RXBandpass returns a zero-phase copy of x with energy outside ~300–2800 Hz
// removed. Timing of in-band chirps is preserved so Detect offsets stay valid.
func RXBandpass(x []float64) []float64 {
	if len(x) == 0 {
		return nil
	}
	nfft := NextPow2(len(x) + 256)
	spec := make([]complex128, nfft)
	for i, v := range x {
		spec[i] = complex(v, 0)
	}
	FFT(spec)
	binHz := float64(proto.SampleRate) / float64(nfft)
	for k := 0; k < nfft; k++ {
		f := float64(k) * binHz
		if k > nfft/2 {
			f = float64(nfft-k) * binHz
		}
		spec[k] *= complex(rxBandGain(f), 0)
	}
	IFFT(spec)
	out := make([]float64, len(x))
	for i := range out {
		out[i] = real(spec[i])
	}
	return out
}

func rxBandGain(f float64) float64 {
	switch {
	case f <= rxTransLoHz || f >= rxTransHiHz:
		return 0
	case f < RXBandLoHz:
		return 0.5 * (1 - math.Cos(math.Pi*(f-rxTransLoHz)/(RXBandLoHz-rxTransLoHz)))
	case f > RXBandHiHz:
		return 0.5 * (1 + math.Cos(math.Pi*(f-RXBandHiHz)/(rxTransHiHz-RXBandHiHz)))
	default:
		return 1
	}
}

// RXFilter is a streaming 300–2800 Hz Butterworth bandpass for live capture.
type RXFilter struct {
	stages []biquad
}

type biquad struct {
	b0, b1, b2 float64
	a1, a2     float64
	z1, z2     float64
}

// NewRXFilter builds a causal 4th-order HPF + 4th-order LPF at 12 kHz.
func NewRXFilter() *RXFilter {
	f := &RXFilter{}
	fs := float64(proto.SampleRate)
	f.stages = append(f.stages, butterworthHP(RXBandLoHz, fs, butterHPFOrder)...)
	f.stages = append(f.stages, butterworthLP(RXBandHiHz, fs, butterLPFOrder)...)
	return f
}

// Process filters samples and returns a newly allocated buffer.
func (f *RXFilter) Process(x []float64) []float64 {
	if f == nil || len(x) == 0 {
		out := make([]float64, len(x))
		copy(out, x)
		return out
	}
	out := make([]float64, len(x))
	for i, v := range x {
		y := v
		for s := range f.stages {
			y = f.stages[s].step(y)
		}
		out[i] = y
	}
	return out
}

// Reset clears filter memory.
func (f *RXFilter) Reset() {
	if f == nil {
		return
	}
	for i := range f.stages {
		f.stages[i].z1 = 0
		f.stages[i].z2 = 0
	}
}

func (b *biquad) step(x float64) float64 {
	// Transposed direct form II.
	y := b.b0*x + b.z1
	b.z1 = b.b1*x - b.a1*y + b.z2
	b.z2 = b.b2*x - b.a2*y
	return y
}

func butterworthQs(order int) []float64 {
	nSec := order / 2
	qs := make([]float64, nSec)
	for k := 0; k < nSec; k++ {
		// Pole angles for even-order Butterworth sections.
		theta := math.Pi * float64(2*k+1) / float64(2*order)
		qs[k] = 1 / (2 * math.Cos(theta))
	}
	return qs
}

func butterworthLP(fc, fs float64, order int) []biquad {
	w0 := 2 * math.Pi * fc / fs
	cosw := math.Cos(w0)
	sinw := math.Sin(w0)
	var out []biquad
	for _, q := range butterworthQs(order) {
		alpha := sinw / (2 * q)
		a0 := 1 + alpha
		out = append(out, biquad{
			b0: ((1 - cosw) / 2) / a0,
			b1: (1 - cosw) / a0,
			b2: ((1 - cosw) / 2) / a0,
			a1: (-2 * cosw) / a0,
			a2: (1 - alpha) / a0,
		})
	}
	return out
}

func butterworthHP(fc, fs float64, order int) []biquad {
	w0 := 2 * math.Pi * fc / fs
	cosw := math.Cos(w0)
	sinw := math.Sin(w0)
	var out []biquad
	for _, q := range butterworthQs(order) {
		alpha := sinw / (2 * q)
		a0 := 1 + alpha
		out = append(out, biquad{
			b0: ((1 + cosw) / 2) / a0,
			b1: (-(1 + cosw)) / a0,
			b2: ((1 + cosw) / 2) / a0,
			a1: (-2 * cosw) / a0,
			a2: (1 - alpha) / a0,
		})
	}
	return out
}
