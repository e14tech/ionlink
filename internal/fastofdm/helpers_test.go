package fastofdm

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
	addNoiseFromPower(samples, nominalPwr, snrDB, rng)
}

func addNoiseFromPower(samples []float64, sigPower, snrDB float64, rng *rand.Rand) {
	if sigPower < 1e-18 {
		sigPower = 1e-18
	}
	snr := math.Pow(10, snrDB/10)
	sigma := math.Sqrt((sigPower / snr) * 6000.0 / 2500.0)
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
	return applyCFO(x, hz)
}

func goldenShort() []byte {
	bits := make([]byte, shortPayloadBits)
	putBits(bits, 0, 2, 4)
	putBits(bits, 4, 0xA5, 8)
	bits[12] = 1
	putBits(bits, 13, 0x55, 7)
	putBits(bits, 20, 0x3C, 8)
	putBits(bits, 28, 4, 4)
	putBits(bits, 32, 2, 2)
	return bits
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func sweepEnabled(t *testing.T) {
	t.Helper()
	if os.Getenv("IONLINK_OFDM_SWEEP") != "1" {
		t.Skip("set IONLINK_OFDM_SWEEP=1 to run")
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

func envelopePAPR(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	a := dsp.Hilbert(x)
	var peak, mean float64
	for _, v := range a {
		p := dsp.Mag2(v)
		if p > peak {
			peak = p
		}
		mean += p
	}
	mean /= float64(len(a))
	if mean <= 0 || peak <= 0 {
		return 0
	}
	return 10 * math.Log10(peak/mean)
}

func outOfBandFraction(audio []float64) float64 {
	n := dsp.NextPow2(len(audio))
	buf := make([]float64, n)
	copy(buf, audio)
	spec := dsp.FFTReal(buf)
	var in, all float64
	for k := 0; k <= n/2; k++ {
		f := float64(k) * float64(sampleRate) / float64(n)
		p := real(spec[k])*real(spec[k]) + imag(spec[k])*imag(spec[k])
		all += p
		if f >= 1250 && f <= 1750 {
			in += p
		}
	}
	if all <= 0 {
		return 0
	}
	return (all - in) / all
}

func percentile(v []float64, p float64) float64 {
	if len(v) == 0 {
		return 0
	}
	cp := append([]float64(nil), v...)
	for i := 1; i < len(cp); i++ {
		x := cp[i]
		j := i
		for j > 0 && cp[j-1] > x {
			cp[j] = cp[j-1]
			j--
		}
		cp[j] = x
	}
	idx := int(math.Round(p * float64(len(cp)-1)))
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}
