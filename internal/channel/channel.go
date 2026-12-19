// Package channel simulates HF impairments for IonLink modem tests:
// AWGN calibrated to a 2.5 kHz SNR reference, carrier offset, QRN impulse
// bursts, and Watterson/Rayleigh QSB fading.
package channel

import (
	"math"
	"math/rand"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

// Config controls a simulated HF channel.
type Config struct {
	SNRDb   float64 // 2.5 kHz reference SNR; 0 disables AWGN if DisableAWGN
	CFOHz   float64
	QRN     bool
	QSB     bool
	Seed    int64
	NoAWGN  bool
	Doppler float64 // QSB Doppler spread, Hz (default 0.5)
}

// Apply returns a new sample buffer with the configured impairments.
func Apply(samples []float64, cfg Config) []float64 {
	rng := rand.New(rand.NewSource(cfg.Seed))
	out := make([]float64, len(samples))
	copy(out, samples)

	if cfg.CFOHz != 0 {
		out = shiftCFO(out, cfg.CFOHz)
	}
	if cfg.QSB {
		dop := cfg.Doppler
		if dop <= 0 {
			dop = 0.5
		}
		out = watterson(out, rng, dop)
	}
	if cfg.QRN {
		addQRN(out, rng)
	}
	if !cfg.NoAWGN {
		addAWGN(out, rng, cfg.SNRDb)
	}
	return out
}

func shiftCFO(x []float64, cfo float64) []float64 {
	a := dsp.Hilbert(x)
	// Positive CFO shifts the spectrum up: multiply by exp(+j 2 pi cfo n / fs).
	w := 2 * math.Pi * cfo / float64(proto.SampleRate)
	for n := range a {
		a[n] *= dsp.Expj(w * float64(n))
	}
	return dsp.RealPart(a)
}

func signalPower(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	var s float64
	for _, v := range x {
		s += v * v
	}
	return s / float64(len(x))
}

func addAWGN(x []float64, rng *rand.Rand, snrDb float64) {
	ps := signalPower(x)
	if ps == 0 {
		ps = 1e-6
	}
	snr := math.Pow(10, snrDb/10)
	// Real noise occupies Fs/2 = 6000 Hz. Reference bandwidth is 2500 Hz.
	noiseVar := ps / snr * (6000.0 / 2500.0)
	sigma := math.Sqrt(noiseVar)
	for i := range x {
		x[i] += rng.NormFloat64() * sigma
	}
}

func addQRN(x []float64, rng *rand.Rand) {
	// Sparse static crashes: short high-amplitude bursts.
	n := len(x)
	if n < 64 {
		return
	}
	bursts := 1 + n/8000
	for b := 0; b < bursts; b++ {
		start := rng.Intn(n - 32)
		width := 8 + rng.Intn(24)
		// Burst amplitude is large compared with the 0.2 transmit RMS, but
		// short enough that interleaving and HARQ can still recover the frame.
		amp := 0.35 + rng.Float64()*0.45
		for i := 0; i < width && start+i < n; i++ {
			x[start+i] += (rng.Float64()*2 - 1) * amp
		}
	}
}

// watterson applies a two-path Rayleigh fading channel with the given Doppler.
func watterson(x []float64, rng *rand.Rand, doppler float64) []float64 {
	n := len(x)
	// Complex fading processes, independent per path.
	g1 := rayleighProcess(n, rng, doppler)
	g2 := rayleighProcess(n, rng, doppler)
	delay := 12 // 1.0 ms at 12 kHz
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		v := g1[i] * x[i]
		if i >= delay {
			v += 0.35 * g2[i] * x[i-delay]
		}
		out[i] = v
	}
	// Restore approximate RMS so SNR calibration remains meaningful.
	inRMS := dsp.RMS(x)
	outRMS := dsp.RMS(out)
	if outRMS > 0 && inRMS > 0 {
		dsp.Scale(out, inRMS/outRMS)
	}
	return out
}

func rayleighProcess(n int, rng *rand.Rand, doppler float64) []float64 {
	// Generate band-limited complex Gaussian noise via a simple IIR smoother.
	// alpha chosen so the correlation time is about 1/doppler.
	fs := float64(proto.SampleRate)
	alpha := math.Exp(-2 * math.Pi * doppler / fs)
	if alpha > 0.9999 {
		alpha = 0.9999
	}
	out := make([]float64, n)
	var i, q float64
	norm := math.Sqrt(1 - alpha*alpha)
	// Warm up so the process is stationary before the frame starts.
	for k := 0; k < 4000; k++ {
		i = alpha*i + norm*rng.NormFloat64()
		q = alpha*q + norm*rng.NormFloat64()
	}
	for k := 0; k < n; k++ {
		i = alpha*i + norm*rng.NormFloat64()
		q = alpha*q + norm*rng.NormFloat64()
		out[k] = math.Hypot(i, q) / math.Sqrt2
	}
	return out
}

// AWGNOnly is a convenience for calibrated noise without fading or impulses.
func AWGNOnly(samples []float64, snrDb float64, seed int64) []float64 {
	return Apply(samples, Config{SNRDb: snrDb, Seed: seed})
}
