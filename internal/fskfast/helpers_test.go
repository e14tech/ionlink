package fskfast

import (
	"math"
	"math/rand"
	"os"
	"runtime"
	"sync"
	"testing"

	"github.com/e14tech/ionlink/internal/dsp"
)

func addAWGN2500(samples []float64, snrDB float64, rng *rand.Rand) {
	addNoiseFromPower(samples, nominalFramePower, snrDB, rng)
}

func addNoiseFromPower(samples []float64, sigPower, snrDB float64, rng *rand.Rand) {
	if sigPower < 1e-18 {
		sigPower = 1e-18
	}
	snr := math.Pow(10, snrDB/10)
	pNoise2500 := sigPower / snr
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

func shiftClipCFO(x []float64, hz float64) []float64 {
	analytic := dsp.Hilbert(x)
	out := make([]float64, len(x))
	w := 2 * math.Pi * hz / float64(sampleRate)
	phase := 0.0
	for i, a := range analytic {
		out[i] = real(a * dsp.Expj(phase))
		phase += w
	}
	return out
}

func goldenShort() []byte {
	bits := make([]byte, shortPayloadBits)
	putBits(bits, 0, 2, 4)    // ACK
	putBits(bits, 4, 0xA5, 8) // session
	bits[12] = 1              // APP
	putBits(bits, 13, 0x55, 7)
	putBits(bits, 20, 0x3C, 8)
	putBits(bits, 28, 4, 4)
	putBits(bits, 32, 2, 2)
	return bits
}

func goldenLong() []byte {
	bits := make([]byte, longPayloadBits)
	putBits(bits, 0, 9, 4)
	putBits(bits, 4, 0, 2)
	putBits(bits, 6, 0x2A, 8)
	for i := 14; i < 55; i++ {
		if i%3 == 0 {
			bits[i] = 1
		}
	}
	for i := 55; i < 96; i++ {
		if i%5 == 0 {
			bits[i] = 1
		}
	}
	putBits(bits, 96, 0x5A, 8)
	return bits
}

func payloadFor(t Type) []byte {
	if t == TypeFL8 {
		return goldenLong()
	}
	return goldenShort()
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func sweepEnabled(t *testing.T) {
	t.Helper()
	if os.Getenv("IONLINK_FSK_SWEEP") != "1" {
		t.Skip("set IONLINK_FSK_SWEEP=1 to run")
	}
}

func runParallel(n int, fn func(trial int)) {
	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > n {
		workers = n
	}
	var wg sync.WaitGroup
	ch := make(chan int, workers)
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for trial := range ch {
				fn(trial)
			}
		}()
	}
	for i := 0; i < n; i++ {
		ch <- i
	}
	close(ch)
	wg.Wait()
}

func framePower(samples []float64, start, n int) float64 {
	var p float64
	count := 0
	for i := 0; i < n && start+i < len(samples); i++ {
		if start+i < 0 {
			continue
		}
		p += samples[start+i] * samples[start+i]
		count++
	}
	if count <= 0 {
		return 0
	}
	return p / float64(count)
}

const nominalFramePower = 0.04

func expectedNoisePower(sigPower, snrDB float64) float64 {
	if sigPower < 1e-18 {
		sigPower = 1e-18
	}
	snr := math.Pow(10, snrDB/10)
	return (sigPower / snr) * 6000.0 / 2500.0
}

func placeAWGNClip(audio []float64, margin int) []float64 {
	clip := make([]float64, margin+len(audio)+margin)
	copy(clip[margin:], audio)
	return clip
}
