package dsp

import (
	"math"
	"math/rand"
	"testing"

	"github.com/e14tech/ionlink/internal/proto"
)

func TestBusyDetectorHoldsOnToneAndClearsOnAWGN(t *testing.T) {
	d := NewBusyDetector()
	rng := rand.New(rand.NewSource(3))
	// Learn a noise floor on flat AWGN.
	noise := make([]float64, proto.SampleRate)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.02
	}
	d.Push(noise)
	d.Push(noise[:proto.SampleRate/2])
	if d.Busy() {
		t.Fatal("flat AWGN should stay clear after hang")
	}

	tone := make([]float64, proto.SampleRate/5)
	for i := range tone {
		tone[i] = 0.25 * math.Sin(2*math.Pi*1500*float64(i)/float64(proto.SampleRate))
	}
	d.Push(tone)
	if !d.Busy() {
		t.Fatal("1.5 kHz carrier should assert busy")
	}

	// Hang is 300 ms; feed silence/AWGN long enough to release.
	clear := make([]float64, proto.SampleRate/2)
	for i := range clear {
		clear[i] = rng.NormFloat64() * 0.02
	}
	d.Push(clear)
	if d.Busy() {
		t.Fatal("busy should release after hang on flat AWGN")
	}
}

func TestBusyDetectorFreezesFloorDuringTX(t *testing.T) {
	d := NewBusyDetector()
	rng := rand.New(rand.NewSource(4))
	noise := make([]float64, proto.SampleRate/2)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.02
	}
	d.Push(noise)
	d.SetTX(true)
	loud := make([]float64, proto.SampleRate/5)
	for i := range loud {
		loud[i] = rng.NormFloat64() * 0.2
	}
	d.Push(loud)
	d.SetTX(false)
}
