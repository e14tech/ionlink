package dsp

import (
	"math"
	"math/rand"
	"testing"

	"github.com/e14tech/ionlink/internal/proto"
)

func TestRXBandpassRejectsSub300HzRumble(t *testing.T) {
	n := proto.SampleRate
	x := make([]float64, n)
	for i := range x {
		tt := float64(i) / float64(proto.SampleRate)
		x[i] = 0.20*math.Sin(2*math.Pi*120*tt) + 0.12*math.Sin(2*math.Pi*220*tt) + 0.04*math.Sin(2*math.Pi*360*tt)
	}
	y := RXBandpass(x)
	if RMS(y) > 0.25*RMS(x) {
		t.Fatalf("rumble RMS after BPF %.5f, input %.5f", RMS(y), RMS(x))
	}

	inBand := make([]float64, n)
	for i := range inBand {
		inBand[i] = 0.20 * math.Sin(2*math.Pi*1500*float64(i)/float64(proto.SampleRate))
	}
	z := RXBandpass(inBand)
	if RMS(z) < 0.90*RMS(inBand) {
		t.Fatalf("1500 Hz tone lost in passband: out %.5f in %.5f", RMS(z), RMS(inBand))
	}
}

func TestRXFilterStreamingRejectsRumbleKeepsVoiceBand(t *testing.T) {
	f := NewRXFilter()
	n := proto.SampleRate
	rumble := make([]float64, n)
	tone := make([]float64, n)
	for i := 0; i < n; i++ {
		tt := float64(i) / float64(proto.SampleRate)
		rumble[i] = 0.25 * math.Sin(2*math.Pi*90*tt)
		tone[i] = 0.25 * math.Sin(2*math.Pi*1500*tt)
	}
	// Discard the IIR settle, then compare the steady-state tail.
	_ = f.Process(rumble[:n/4])
	outR := f.Process(rumble[n/4:])
	f.Reset()
	_ = f.Process(tone[:n/4])
	outT := f.Process(tone[n/4:])
	if RMS(outR) > 0.20*RMS(rumble[n/4:]) {
		t.Fatalf("streaming rumble RMS %.5f", RMS(outR))
	}
	if RMS(outT) < 0.70*RMS(tone[n/4:]) {
		t.Fatalf("streaming 1500 Hz RMS %.5f", RMS(outT))
	}
}

func TestRXSilenceFloorIsMinus80dBFS(t *testing.T) {
	if RXSilenceRMS() != 0.0001 {
		t.Fatalf("silence floor %g, want 0.0001", RXSilenceRMS())
	}
	rng := rand.New(rand.NewSource(3))
	weak := make([]float64, 2048)
	for i := range weak {
		weak[i] = rng.NormFloat64() * 0.00119 // ≈ −58.5 dBFS IC-7410 USB-D
	}
	if RMS(weak) < RXSilenceRMS() {
		t.Fatal("−58 dBFS floor check constructed a silent buffer")
	}
}
