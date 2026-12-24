package sync

import (
	"math"
	"math/rand"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestDetectRejectsQuietRoomClicks(t *testing.T) {
	rng := rand.New(rand.NewSource(21))
	n := proto.SampleRate // 1 s
	buf := make([]float64, n)
	noiseRMS := 0.00115 // ≈ −58.8 dBFS
	for i := range buf {
		buf[i] = rng.NormFloat64() * noiseRMS
	}
	// Periodic mechanical clock ticks: 8 ms broadband bursts every 250 ms.
	tick := proto.SampleRate * 8 / 1000
	for t0 := proto.SampleRate / 8; t0+tick < n; t0 += proto.SampleRate / 4 {
		for i := 0; i < tick; i++ {
			env := 1 - float64(i)/float64(tick)
			buf[t0+i] += 0.08 * env * rng.NormFloat64()
		}
	}
	r := Detect(buf, 0.18)
	if r.Found {
		t.Fatalf("click burst locked as chirp: peak %.2f double=%v offset=%d", r.Peak, r.Double, r.Offset)
	}
}

func TestDetectRejectsSub300HzRumble(t *testing.T) {
	n := proto.SampleRate
	buf := make([]float64, n)
	for i := range buf {
		tt := float64(i) / float64(proto.SampleRate)
		buf[i] = 0.18*math.Sin(2*math.Pi*92*tt) + 0.10*math.Sin(2*math.Pi*180*tt) + 0.06*math.Sin(2*math.Pi*340*tt)
	}
	r := Detect(buf, 0.18)
	if r.Found {
		t.Fatalf("rumble locked as chirp: peak %.2f bw=%d", r.Peak, r.BW)
	}
}

func TestDetectRejectsDeadSilenceKeepsMinus58dBFS(t *testing.T) {
	silent := make([]float64, proto.SampleRate)
	rng := rand.New(rand.NewSource(5))
	for i := range silent {
		silent[i] = rng.NormFloat64() * 4e-5 // below 0.0001 RMS
	}
	if dsp.RMS(silent) >= dsp.RXSilenceRMS() {
		t.Fatalf("silence fixture RMS %.6g", dsp.RMS(silent))
	}
	if r := Detect(silent, 0.18); r.Found {
		t.Fatal("dead silence locked")
	}

	pre := Preamble(0.0016)
	pad := 300
	buf := append(make([]float64, pad), pre...)
	buf = append(buf, make([]float64, 400)...)
	for i := range buf {
		buf[i] += rng.NormFloat64() * 0.00119 // −58.5 dBFS floor
	}
	if dsp.RMS(buf) < 0.001 {
		t.Fatalf("weak HF fixture RMS %.6g, want near −58 dBFS", dsp.RMS(buf))
	}
	r := Detect(buf, 0.10)
	if !r.Found {
		t.Fatalf("−58 dBFS chirp missed peak %.3f", r.Peak)
	}
	if absInt(r.Offset-pad) > 12 {
		t.Fatalf("−58 dBFS offset %d, want near %d", r.Offset, pad)
	}
}

func TestDetectWeakAWGNSensitivityPreserved(t *testing.T) {
	pre := Preamble(0.2)
	ok := 0
	trials := 6
	for seed := int64(1); seed <= int64(trials); seed++ {
		pad := make([]float64, 300)
		buf := append(append(pad, pre...), make([]float64, 300)...)
		noisy := channel.Apply(buf, channel.Config{SNRDb: -12, CFOHz: 40, Seed: seed})
		// Scale the whole observation to −60 dBFS to prove CFAR stays
		// scale-invariant after local-energy normalisation.
		dsp.NormalizeRMS(noisy, 0.001)
		r := Detect(noisy, 0.10)
		if r.Found && absInt(r.Offset-300) <= 12 && math.Abs(r.CFOHz-40) < 12 {
			ok++
		}
	}
	if ok < 5 {
		t.Fatalf("−12 dB / −60 dBFS success %d/%d", ok, trials)
	}
}

func TestLocalEnergyNormMatchesStationaryAWGN(t *testing.T) {
	rng := rand.New(rand.NewSource(9))
	n := proto.SampleRate
	noise := make([]float64, n)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.05
	}
	_, best2, sUp, _ := scoreBuffer(noise, 2300, lagWide)
	if sUp == nil {
		t.Fatal("no scores")
	}
	if best2.s2 > 80 {
		t.Fatalf("stationary AWGN produced S2 %.2f", best2.s2)
	}
}
