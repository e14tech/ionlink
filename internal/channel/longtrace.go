package channel

import (
	"fmt"
	"math"
	"math/rand"
	"sync"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

// Long-trace defaults. Gains are generated at about 20 times the Doppler
// spread, at a rate that divides the 12 kHz audio clock, then linearly
// interpolated. The stored length is a complete FFT of at least
// longTraceMinSeconds, so the trace is naturally periodic.
const (
	longTraceMinSeconds = 4096.0
	longTraceRateFactor = 20.0
)

// LongTrace is a reusable two-path Rayleigh Watterson fading trace.
//
// Gains are generated once, scaled once over the whole trace, and never
// rescaled per clip, per path within a clip, or per stream chunk. Each
// path has unit mean power over the full trace; the two paths are combined
// with equal weights 1/sqrt(2), so the average combined power is 1.
//
// The Doppler amplitude weight is exp(-(f/D)^2), so the Gaussian power
// spectrum has standard deviation D/2 and ITU-R F.1487 spread D. This is
// the corrected width; the original per-clip model in Apply is unchanged.
//
// The complete FFT is retained, so the trace is periodic. A clip or stream
// that reaches the end continues at the start with no discontinuity and
// no rescaling. A clip longer than one period is rejected.
//
// After construction the gain sequences are immutable. FadeAt and ApplyAt
// are safe for concurrent use. Fade and Apply draw a random offset from an
// internal generator and may be called concurrently with each other; they
// remain independent of FadeAt. Concurrent random-offset callers cannot
// rely on LastOffset for replay: another caller may overwrite it. Capture
// the offset from a single-threaded Fade/Apply, or use FadeAt/ApplyAt.
//
// One trace is enough for a few hundred clips. Thousands of clips on slow
// fading (ITU Good, 0.1 Hz) should use several seeds so the clips are not
// all drawn from the same 68-minute realisation.
type LongTrace struct {
	seed      int64
	delayMs   float64
	dopplerHz float64
	delay     int
	gainRate  int
	step      int // audio samples per gain sample
	nfft      int
	nAudio    int
	h1        []complex128
	h2        []complex128

	mu     sync.Mutex
	offRNG *rand.Rand
	last   int
}

// LongTraceOptions controls one application of a LongTrace.
//
// Offset is a 12 kHz sample index into the periodic trace. RandomOffset
// ignores Offset and draws a uniform start. NoiseRefPower, when positive,
// is the AWGN reference power; otherwise the mean power of the original
// input samples is used. A deep fade never reduces the added noise.
type LongTraceOptions struct {
	Offset        int
	RandomOffset  bool
	NoiseRefPower float64
}

const (
	longTraceMinDopplerHz = 0.01
	longTraceMaxDopplerHz = 30.0
)

// NewLongTrace builds a long fading trace for the given delay and Doppler
// spread. Non-positive delay defaults to 1.0 ms; non-positive or non-finite
// Doppler defaults to 0.5 Hz. Custom Doppler must otherwise lie in
// [0.01, 30] Hz; values outside that range return an error. Very slow
// custom values produce fewer independent fades in one trace.
func NewLongTrace(seed int64, delayMs, dopplerHz float64) (*LongTrace, error) {
	dop, err := normalizeLongTraceDoppler(dopplerHz)
	if err != nil {
		return nil, err
	}
	return newLongTrace(seed, delayMs, dop, longTraceMinSeconds), nil
}

// NewLongTraceITU builds a long fading trace for an ITU-R F.1487 preset.
func NewLongTraceITU(seed int64, p ITUPreset) *LongTrace {
	return newLongTrace(seed, p.DelayMs, p.DopplerHz, longTraceMinSeconds)
}

// NewLongTraceConfig builds a trace using the same Config precedence as
// Apply: a nonempty ITU name selects PresetByName (unknown names mean
// moderate); otherwise QSB or Watterson use custom DelayMs and Doppler,
// with the same defaults. If the configuration enables no fading, the
// returned trace is nil and the error is nil. An unsupported custom
// Doppler returns an error and a nil trace; it never falls back to no fading.
func NewLongTraceConfig(seed int64, cfg Config) (*LongTrace, error) {
	delay, dop, ok, err := fadingParams(cfg)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return newLongTrace(seed, delay, dop, longTraceMinSeconds), nil
}

func fadingParams(cfg Config) (delayMs, dopplerHz float64, ok bool, err error) {
	if cfg.ITU != "" {
		p := PresetByName(cfg.ITU)
		return p.DelayMs, p.DopplerHz, true, nil
	}
	if cfg.QSB || cfg.Watterson {
		dop, err := normalizeLongTraceDoppler(cfg.Doppler)
		if err != nil {
			return 0, 0, false, err
		}
		delay := cfg.DelayMs
		if delay <= 0 || math.IsNaN(delay) || math.IsInf(delay, 0) {
			delay = 1.0
		}
		return delay, dop, true, nil
	}
	return 0, 0, false, nil
}

// normalizeLongTraceDoppler applies the public custom-Doppler rules.
func normalizeLongTraceDoppler(dopplerHz float64) (float64, error) {
	if dopplerHz <= 0 || math.IsNaN(dopplerHz) || math.IsInf(dopplerHz, 0) {
		return 0.5, nil
	}
	if dopplerHz < longTraceMinDopplerHz || dopplerHz > longTraceMaxDopplerHz {
		return 0, fmt.Errorf("channel: long-trace Doppler %g Hz is outside [0.01, 30] Hz", dopplerHz)
	}
	return dopplerHz, nil
}

func newLongTrace(seed int64, delayMs, dopplerHz, minSeconds float64) *LongTrace {
	if delayMs <= 0 || math.IsNaN(delayMs) || math.IsInf(delayMs, 0) {
		delayMs = 1.0
	}
	if dopplerHz <= 0 || math.IsNaN(dopplerHz) || math.IsInf(dopplerHz, 0) {
		dopplerHz = 0.5
	}
	if minSeconds <= 0 {
		minSeconds = longTraceMinSeconds
	}
	delay := int(delayMs*float64(proto.SampleRate)/1000.0 + 0.5)
	if delay < 1 {
		delay = 1
	}
	gainRate := longTraceGainRate(dopplerHz)
	nfft := dsp.NextPow2(int(math.Ceil(minSeconds * float64(gainRate))))
	if nfft < 16 {
		nfft = 16
	}
	step := proto.SampleRate / gainRate
	rng := rand.New(rand.NewSource(deriveSeed(seed, 1)))
	h1 := generateFadingPath(nfft, gainRate, dopplerHz, rng)
	h2 := generateFadingPath(nfft, gainRate, dopplerHz, rng)
	return &LongTrace{
		seed:      seed,
		delayMs:   delayMs,
		dopplerHz: dopplerHz,
		delay:     delay,
		gainRate:  gainRate,
		step:      step,
		nfft:      nfft,
		nAudio:    nfft * step,
		h1:        h1,
		h2:        h2,
		offRNG:    rand.New(rand.NewSource(deriveSeed(seed, 2))),
		last:      -1,
	}
}

// longTraceGainRate returns about 20 times the Doppler spread, rounded up
// to a positive divisor of 12000 Hz. The four ITU presets map to 2, 10,
// 20 and 50 Hz.
func longTraceGainRate(dopplerHz float64) int {
	target := longTraceRateFactor * dopplerHz
	if target < 1 {
		target = 1
	}
	fs := proto.SampleRate
	if target >= float64(fs) {
		return fs
	}
	best := fs
	for d := 1; d <= fs; d++ {
		if fs%d == 0 && float64(d) >= target && d < best {
			best = d
		}
	}
	return best
}

func generateFadingPath(nfft, gainRate int, doppler float64, rng *rand.Rand) []complex128 {
	spec := make([]complex128, nfft)
	fs := float64(gainRate)
	for k := 0; k < nfft; k++ {
		f := float64(k) * fs / float64(nfft)
		if k > nfft/2 {
			f = float64(k-nfft) * fs / float64(nfft)
		}
		w := math.Exp(-(f / doppler) * (f / doppler))
		spec[k] = complex(rng.NormFloat64()*w, rng.NormFloat64()*w)
	}
	dsp.IFFT(spec)
	var p float64
	for _, v := range spec {
		p += real(v)*real(v) + imag(v)*imag(v)
	}
	p /= float64(nfft)
	if p > 0 {
		inv := 1 / math.Sqrt(p)
		for i := range spec {
			spec[i] *= complex(inv, 0)
		}
	}
	return spec
}

func deriveSeed(seed int64, stream uint64) int64 {
	x := uint64(seed) + stream*0x9E3779B97F4A7C15
	x ^= x >> 30
	x *= 0xBF58476D1CE4E5B9
	x ^= x >> 27
	x *= 0x94D049BB133111EB
	x ^= x >> 31
	return int64(x)
}

// DelaySamples is the second-path delay in 12 kHz samples.
func (tr *LongTrace) DelaySamples() int { return tr.delay }

// DopplerHz is the ITU Doppler spread used to generate the trace.
func (tr *LongTrace) DopplerHz() float64 { return tr.dopplerHz }

// DelayMs is the second-path delay in milliseconds.
func (tr *LongTrace) DelayMs() float64 { return tr.delayMs }

// GainRateHz is the rate at which fading gains were generated.
func (tr *LongTrace) GainRateHz() int { return tr.gainRate }

// Len is the trace period in 12 kHz samples.
func (tr *LongTrace) Len() int { return tr.nAudio }

// DurationSeconds is the trace period in seconds.
func (tr *LongTrace) DurationSeconds() float64 {
	return float64(tr.nAudio) / float64(proto.SampleRate)
}

// LastOffset is the start offset chosen by the most recent Fade or Apply
// call, or -1 if none has been drawn. Concurrent random-offset callers
// cannot rely on LastOffset for replay.
func (tr *LongTrace) LastOffset() int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.last
}

func (tr *LongTrace) wrap(sample int) int {
	n := tr.nAudio
	s := sample % n
	if s < 0 {
		s += n
	}
	return s
}

// gainAt returns the linearly interpolated complex gain at a 12 kHz sample
// index. The index wraps around the periodic trace.
func (tr *LongTrace) gainAt(path []complex128, sample int) complex128 {
	s := tr.wrap(sample)
	i0 := s / tr.step
	rem := s % tr.step
	if rem == 0 {
		return path[i0]
	}
	i1 := i0 + 1
	if i1 == tr.nfft {
		i1 = 0
	}
	f := float64(rem) / float64(tr.step)
	g0 := path[i0]
	g1 := path[i1]
	return complex(real(g0)*(1-f)+real(g1)*f, imag(g0)*(1-f)+imag(g1)*f)
}

func (tr *LongTrace) checkClip(n int) error {
	if n+tr.delay > tr.nAudio {
		return fmt.Errorf("channel: long-trace clip length %d plus delay %d exceeds trace period %d", n, tr.delay, tr.nAudio)
	}
	return nil
}

func (tr *LongTrace) fadeAnalytic(analytic []complex128, offset int) []float64 {
	n := len(analytic)
	outN := n + tr.delay
	faded := make([]complex128, outN)
	scale := 1 / math.Sqrt2
	for i := 0; i < outN; i++ {
		var v complex128
		t := offset + i
		if i < n {
			v = tr.gainAt(tr.h1, t) * analytic[i] * complex(scale, 0)
		}
		if i >= tr.delay && i-tr.delay < n {
			v += tr.gainAt(tr.h2, t) * analytic[i-tr.delay] * complex(scale, 0)
		}
		faded[i] = v
	}
	return dsp.RealPart(faded)
}

// FadeAt applies two-path fading at a 12 kHz sample offset. The returned
// buffer has length len(x)+delay and the caller's input is not modified.
// Empty input returns an empty buffer. A clip whose length plus delay
// exceeds the trace period returns an error. Offset wraps around the
// periodic trace. Fading is not followed by RMS restoration.
func (tr *LongTrace) FadeAt(x []float64, offset int) ([]float64, error) {
	if tr == nil {
		return nil, fmt.Errorf("channel: nil LongTrace")
	}
	if len(x) == 0 {
		return []float64{}, nil
	}
	if err := tr.checkClip(len(x)); err != nil {
		return nil, err
	}
	analytic := dsp.Hilbert(x)
	return tr.fadeAnalytic(analytic, tr.wrap(offset)), nil
}

// Fade applies two-path fading at a uniform random start offset. The
// chosen offset is available from LastOffset. See FadeAt for length,
// empty-input and oversize behaviour.
func (tr *LongTrace) Fade(x []float64) ([]float64, error) {
	if tr == nil {
		return nil, fmt.Errorf("channel: nil LongTrace")
	}
	off := tr.drawOffset()
	return tr.FadeAt(x, off)
}

func (tr *LongTrace) drawOffset() int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	off := tr.offRNG.Intn(tr.nAudio)
	tr.last = off
	return off
}

// ApplyAt applies CFO, fading at offset, QRN and AWGN, in that order.
// Noise and QRN use sequences derived from cfg.Seed and do not depend on
// the fading offset. AWGN uses NoiseRefPower when it is positive,
// otherwise the mean power of the original input. The input is not
// modified. Empty input is returned empty, matching Apply.
// RandomOffset draws a new start and ignores Offset.
func (tr *LongTrace) ApplyAt(samples []float64, cfg Config, opt LongTraceOptions) ([]float64, error) {
	if len(samples) == 0 {
		return []float64{}, nil
	}
	out := make([]float64, len(samples))
	copy(out, samples)
	if cfg.CFOHz != 0 {
		out = shiftCFO(out, cfg.CFOHz)
	}
	if tr != nil {
		off := opt.Offset
		if opt.RandomOffset {
			off = tr.drawOffset()
		}
		faded, err := tr.FadeAt(out, off)
		if err != nil {
			return nil, err
		}
		out = faded
	}
	if cfg.QRN {
		addQRN(out, rand.New(rand.NewSource(deriveSeed(cfg.Seed, 3))))
	}
	if !cfg.NoAWGN {
		ps := opt.NoiseRefPower
		if ps <= 0 {
			ps = signalPower(samples)
		}
		addAWGNPower(out, rand.New(rand.NewSource(deriveSeed(cfg.Seed, 4))), cfg.SNRDb, ps)
	}
	return out, nil
}

// Apply draws a random fading offset and then applies CFO, fading, QRN
// and AWGN. The chosen offset is available from LastOffset.
func (tr *LongTrace) Apply(samples []float64, cfg Config, opt LongTraceOptions) ([]float64, error) {
	if tr != nil && len(samples) > 0 {
		opt.Offset = tr.drawOffset()
		opt.RandomOffset = false
	}
	return tr.ApplyAt(samples, cfg, opt)
}

// ApplyLongTrace is a one-shot convenience that builds a trace from
// cfg.Seed, draws one random clip, and applies the configured
// impairments. The result depends only on samples and cfg, not on any
// earlier call. Prefer NewLongTrace plus FadeAt or ApplyAt when applying
// many clips: generating a new 4096 s trace for every clip is expensive.
//
// If the configuration enables no fading, the output has the input length
// and still receives CFO, QRN and AWGN as configured. AWGN is calibrated
// from the original input power. NoiseRefPower can be supplied with
// ApplyLongTraceRef.
func ApplyLongTrace(samples []float64, cfg Config) ([]float64, error) {
	return ApplyLongTraceRef(samples, cfg, 0)
}

// ApplyLongTraceRef is ApplyLongTrace with an explicit AWGN reference
// power. A non-positive noiseRefPower uses the mean power of samples.
func ApplyLongTraceRef(samples []float64, cfg Config, noiseRefPower float64) ([]float64, error) {
	if len(samples) == 0 {
		return []float64{}, nil
	}
	tr, err := NewLongTraceConfig(cfg.Seed, cfg)
	if err != nil {
		return nil, err
	}
	opt := LongTraceOptions{RandomOffset: true, NoiseRefPower: noiseRefPower}
	if tr == nil {
		opt.RandomOffset = false
		return (*LongTrace)(nil).ApplyAt(samples, cfg, opt)
	}
	return tr.ApplyAt(samples, cfg, opt)
}

func addAWGNPower(x []float64, rng *rand.Rand, snrDb, ps float64) {
	if ps <= 0 {
		ps = 1e-6
	}
	snr := math.Pow(10, snrDb/10)
	noiseVar := ps / snr * (6000.0 / 2500.0)
	sigma := math.Sqrt(noiseVar)
	for i := range x {
		x[i] += rng.NormFloat64() * sigma
	}
}
