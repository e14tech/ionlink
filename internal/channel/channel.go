// Package channel simulates HF impairments for IonLink modem tests:
// AWGN calibrated to a 2.5 kHz SNR reference, carrier offset, QRN impulse
// bursts, and a two-path Rayleigh Watterson channel with ITU-R F.1487 presets.
package channel

import (
	"math"
	"math/rand"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

// ITUPreset is one ITU-R F.1487 / CCIR two-path HF channel.
type ITUPreset struct {
	Name      string
	DelayMs   float64
	DopplerHz float64
}

// ITU-R F.1487 presets requested for IonLink v0.2.
var (
	ITUGood      = ITUPreset{Name: "Good", DelayMs: 0.5, DopplerHz: 0.1}
	ITUModerate  = ITUPreset{Name: "Moderate", DelayMs: 1.0, DopplerHz: 0.5}
	ITUPoor      = ITUPreset{Name: "Poor", DelayMs: 2.0, DopplerHz: 1.0}
	ITUDisturbed = ITUPreset{Name: "Disturbed", DelayMs: 2.0, DopplerHz: 2.5}
)

// PresetByName returns an ITU preset. Unknown names yield ITUModerate.
func PresetByName(name string) ITUPreset {
	switch name {
	case "good", "Good", "GOOD":
		return ITUGood
	case "poor", "Poor", "POOR":
		return ITUPoor
	case "disturbed", "Disturbed", "DISTURBED":
		return ITUDisturbed
	default:
		return ITUModerate
	}
}

// Config controls a simulated HF channel.
type Config struct {
	SNRDb     float64 // 2.5 kHz reference SNR; 0 disables AWGN if DisableAWGN
	CFOHz     float64
	QRN       bool
	QSB       bool
	Seed      int64
	NoAWGN    bool
	Doppler   float64 // QSB Doppler spread, Hz (default 0.5)
	DelayMs   float64 // second-path delay; 0 means 1.0 ms when QSB is set
	ITU       string  // optional preset name: good, moderate, poor, disturbed
	Watterson bool    // force the two-path model even if QSB is false
}

// Apply returns a new sample buffer with the configured impairments.
func Apply(samples []float64, cfg Config) []float64 {
	rng := rand.New(rand.NewSource(cfg.Seed))
	out := make([]float64, len(samples))
	copy(out, samples)

	if cfg.CFOHz != 0 {
		out = shiftCFO(out, cfg.CFOHz)
	}
	if cfg.ITU != "" {
		p := PresetByName(cfg.ITU)
		out = watterson(out, rng, p.DelayMs, p.DopplerHz)
	} else if cfg.QSB || cfg.Watterson {
		dop := cfg.Doppler
		if dop <= 0 {
			dop = 0.5
		}
		delay := cfg.DelayMs
		if delay <= 0 {
			delay = 1.0
		}
		out = watterson(out, rng, delay, dop)
	}
	if cfg.QRN {
		addQRN(out, rng)
	}
	if !cfg.NoAWGN {
		addAWGN(out, rng, cfg.SNRDb)
	}
	return out
}

// ApplyITU applies a named ITU preset plus optional AWGN and CFO.
func ApplyITU(samples []float64, preset ITUPreset, snrDb, cfoHz float64, seed int64) []float64 {
	return Apply(samples, Config{
		SNRDb: snrDb,
		CFOHz: cfoHz,
		Seed:  seed,
		ITU:   preset.Name,
	})
}

func shiftCFO(x []float64, cfo float64) []float64 {
	a := dsp.Hilbert(x)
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
	noiseVar := ps / snr * (6000.0 / 2500.0)
	sigma := math.Sqrt(noiseVar)
	for i := range x {
		x[i] += rng.NormFloat64() * sigma
	}
}

func addQRN(x []float64, rng *rand.Rand) {
	n := len(x)
	if n < 64 {
		return
	}
	bursts := 1 + n/8000
	for b := 0; b < bursts; b++ {
		start := rng.Intn(n - 32)
		width := 8 + rng.Intn(24)
		amp := 0.35 + rng.Float64()*0.45
		for i := 0; i < width && start+i < n; i++ {
			x[start+i] += (rng.Float64()*2 - 1) * amp
		}
	}
}

// watterson applies a two-path complex Rayleigh channel.
// Each path is an independent Gaussian-spectrum process. Path gains are
// scaled so the average power of the sum is unity before RMS restoration.
func watterson(x []float64, rng *rand.Rand, delayMs, doppler float64) []float64 {
	n := len(x)
	if n == 0 {
		return x
	}
	analytic := dsp.Hilbert(x)
	g1i, g1q := complexGaussProcess(n, rng, doppler)
	g2i, g2q := complexGaussProcess(n, rng, doppler)
	delay := int(delayMs*float64(proto.SampleRate)/1000.0 + 0.5)
	if delay < 1 {
		delay = 1
	}
	scale := 1 / math.Sqrt2
	// Keep the delayed path tail so the receiver sees the full impulse response.
	outN := n + delay
	if len(g1i) < outN {
		// complexGaussProcess was generated for n; extend fading with the last value.
		g1i = append(g1i, repeatLast(g1i, delay)...)
		g1q = append(g1q, repeatLast(g1q, delay)...)
		g2i = append(g2i, repeatLast(g2i, delay)...)
		g2q = append(g2q, repeatLast(g2q, delay)...)
	}
	faded := make([]complex128, outN)
	for i := 0; i < outN; i++ {
		var v complex128
		if i < n {
			h1 := complex(g1i[i], g1q[i]) * complex(scale, 0)
			v = h1 * analytic[i]
		}
		if i >= delay && i-delay < n {
			h2 := complex(g2i[i], g2q[i]) * complex(scale, 0)
			v += h2 * analytic[i-delay]
		}
		faded[i] = v
	}
	out := dsp.RealPart(faded)
	inRMS := dsp.RMS(x)
	outRMS := dsp.RMS(out)
	if outRMS > 0 && inRMS > 0 {
		dsp.Scale(out, inRMS/outRMS)
	}
	return out
}

func repeatLast(x []float64, n int) []float64 {
	out := make([]float64, n)
	if len(x) == 0 {
		return out
	}
	for i := range out {
		out[i] = x[len(x)-1]
	}
	return out
}

// complexGaussProcess returns I and Q of a unit-variance complex Gaussian
// process whose Doppler spectrum is Gaussian with the given spread (Hz).
func complexGaussProcess(n int, rng *rand.Rand, doppler float64) ([]float64, []float64) {
	nfft := dsp.NextPow2(n + 256)
	if nfft < 256 {
		nfft = 256
	}
	specI := make([]complex128, nfft)
	specQ := make([]complex128, nfft)
	fs := float64(proto.SampleRate)
	// 2-sigma Doppler spread: sigma = doppler/2. Floor keeps Good (0.1 Hz) fading.
	sigma := doppler / 2
	if sigma < 0.05 {
		sigma = 0.05
	}
	for k := 0; k < nfft; k++ {
		f := float64(k) * fs / float64(nfft)
		if k > nfft/2 {
			f = float64(k-nfft) * fs / float64(nfft)
		}
		w := math.Exp(-0.5 * (f / sigma) * (f / sigma))
		// Shape white noise; scale later to unit variance.
		specI[k] = complex(rng.NormFloat64()*w, rng.NormFloat64()*w)
		specQ[k] = complex(rng.NormFloat64()*w, rng.NormFloat64()*w)
	}
	dsp.IFFT(specI)
	dsp.IFFT(specQ)
	iOut := make([]float64, n)
	qOut := make([]float64, n)
	var p float64
	for i := 0; i < n; i++ {
		iOut[i] = real(specI[i])
		qOut[i] = real(specQ[i])
		p += iOut[i]*iOut[i] + qOut[i]*qOut[i]
	}
	rms := math.Sqrt(p / float64(n))
	if rms > 0 {
		inv := 1 / rms
		for i := 0; i < n; i++ {
			iOut[i] *= inv
			qOut[i] *= inv
		}
	}
	return iOut, qOut
}

// AWGNOnly is a convenience for calibrated noise without fading or impulses.
func AWGNOnly(samples []float64, snrDb float64, seed int64) []float64 {
	return Apply(samples, Config{SNRDb: snrDb, Seed: seed})
}

// Echo is one delayed acoustic reflection.
type Echo struct {
	DelayMs float64
	GainDb  float64
}

// RoomEchoes is a typical indoor impulse response: direct path plus
// reflections at 3, 7, and 12 ms.
func RoomEchoes() []Echo {
	return []Echo{
		{DelayMs: 3, GainDb: -6},
		{DelayMs: 7, GainDb: -10},
		{DelayMs: 12, GainDb: -15},
	}
}

// ApplyAcoustic simulates a laptop-speaker to laptop-mic path: room echoes,
// a mild 300–3400 Hz transducer bandpass, carrier offset, sample-rate drift,
// and AWGN.
func ApplyAcoustic(samples []float64, echoes []Echo, snrDb, cfoHz, driftPPM float64, seed int64) []float64 {
	out := applyEchoes(samples, echoes)
	out = bandpass(out, 300, 3400)
	if driftPPM != 0 {
		out = resamplePPM(out, driftPPM)
	}
	return Apply(out, Config{SNRDb: snrDb, CFOHz: cfoHz, Seed: seed})
}

func applyEchoes(x []float64, echoes []Echo) []float64 {
	maxDelay := 0
	for _, e := range echoes {
		d := int(e.DelayMs*float64(proto.SampleRate)/1000.0 + 0.5)
		if d > maxDelay {
			maxDelay = d
		}
	}
	out := make([]float64, len(x)+maxDelay)
	copy(out, x)
	for _, e := range echoes {
		d := int(e.DelayMs*float64(proto.SampleRate)/1000.0 + 0.5)
		if d < 1 {
			continue
		}
		g := math.Pow(10, e.GainDb/20)
		for i := 0; i < len(x); i++ {
			out[i+d] += g * x[i]
		}
	}
	inRMS := dsp.RMS(x)
	outRMS := dsp.RMS(out)
	if inRMS > 0 && outRMS > 0 {
		dsp.Scale(out, inRMS/outRMS)
	}
	return out
}

func bandpass(x []float64, loHz, hiHz float64) []float64 {
	if len(x) == 0 {
		return x
	}
	nfft := dsp.NextPow2(len(x))
	spec := make([]complex128, nfft)
	for i, v := range x {
		spec[i] = complex(v, 0)
	}
	dsp.FFT(spec)
	binHz := float64(proto.SampleRate) / float64(nfft)
	for k := 0; k < nfft; k++ {
		f := float64(k) * binHz
		if k > nfft/2 {
			f = float64(nfft-k) * binHz
		}
		if f < loHz || f > hiHz {
			spec[k] = 0
		}
	}
	dsp.IFFT(spec)
	out := make([]float64, len(x))
	for i := range out {
		out[i] = real(spec[i])
	}
	return out
}

func resamplePPM(x []float64, ppm float64) []float64 {
	if len(x) == 0 || ppm == 0 {
		out := make([]float64, len(x))
		copy(out, x)
		return out
	}
	ratio := 1 + ppm*1e-6
	n := int(float64(len(x))/ratio + 0.5)
	if n < 1 {
		n = 1
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		src := float64(i) * ratio
		j := int(src)
		frac := src - float64(j)
		if j+1 < len(x) {
			out[i] = x[j]*(1-frac) + x[j+1]*frac
		} else if j < len(x) {
			out[i] = x[j]
		}
	}
	return out
}
