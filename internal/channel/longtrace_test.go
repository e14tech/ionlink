package channel

import (
	"math"
	"sync"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

var (
	sharedTraceOnce sync.Once
	sharedGood      *LongTrace
	sharedModerate  *LongTrace
	sharedPoor      *LongTrace
	sharedDisturbed *LongTrace
)

func sharedTraces() {
	sharedTraceOnce.Do(func() {
		sharedGood = NewLongTraceITU(11, ITUGood)
		sharedModerate = NewLongTraceITU(12, ITUModerate)
		sharedPoor = NewLongTraceITU(13, ITUPoor)
		sharedDisturbed = NewLongTraceITU(14, ITUDisturbed)
	})
}

func toneAmp(n int, amp float64) []float64 {
	x := make([]float64, n)
	for i := range x {
		x[i] = amp * math.Sin(2*math.Pi*1500*float64(i)/float64(proto.SampleRate))
	}
	return x
}

func TestLongTraceGainRatePresets(t *testing.T) {
	cases := []struct {
		d    float64
		want int
	}{
		{0.1, 2},
		{0.5, 10},
		{1.0, 20},
		{2.5, 50},
	}
	for _, c := range cases {
		if got := longTraceGainRate(c.d); got != c.want {
			t.Fatalf("doppler %g: gain rate %d want %d", c.d, got, c.want)
		}
		if proto.SampleRate%c.want != 0 {
			t.Fatalf("gain rate %d does not divide %d", c.want, proto.SampleRate)
		}
	}
}

func TestLongTraceGenerationCost(t *testing.T) {
	start := time.Now()
	tr := NewLongTraceITU(99, ITUGood)
	elapsed := time.Since(start)
	bytes := 2 * tr.nfft * 16
	t.Logf("ITU Good trace: %.3fs period, gain %d Hz, FFT %d, generation %s, gains ~%d KiB",
		tr.DurationSeconds(), tr.GainRateHz(), tr.nfft, elapsed, bytes/1024)
	if tr.DurationSeconds() < longTraceMinSeconds {
		t.Fatalf("duration %g < %g", tr.DurationSeconds(), longTraceMinSeconds)
	}
	start = time.Now()
	tr = NewLongTraceITU(100, ITUDisturbed)
	elapsed = time.Since(start)
	bytes = 2 * tr.nfft * 16
	t.Logf("ITU Disturbed trace: %.3fs period, gain %d Hz, FFT %d, generation %s, gains ~%d KiB",
		tr.DurationSeconds(), tr.GainRateHz(), tr.nfft, elapsed, bytes/1024)
}

func TestLongTraceStatistics(t *testing.T) {
	sharedTraces()
	for _, tr := range []*LongTrace{sharedGood, sharedModerate, sharedPoor, sharedDisturbed} {
		p1 := pathMeanPower(tr.h1)
		p2 := pathMeanPower(tr.h2)
		if math.Abs(p1-1) > 1e-12 || math.Abs(p2-1) > 1e-12 {
			t.Fatalf("doppler %g: path powers %g %g, want 1", tr.dopplerHz, p1, p2)
		}
		checkRayleigh(t, tr.h1, tr.dopplerHz)
		checkRayleigh(t, tr.h2, tr.dopplerHz)
		c := pathCorr(tr.h1, tr.h2)
		if c > 0.08 {
			t.Fatalf("doppler %g: path correlation %g, want near 0", tr.dopplerHz, c)
		}
	}
}

func pathMeanPower(h []complex128) float64 {
	var p float64
	for _, v := range h {
		p += real(v)*real(v) + imag(v)*imag(v)
	}
	return p / float64(len(h))
}

func pathCorr(a, b []complex128) float64 {
	var s complex128
	var pa, pb float64
	for i := range a {
		s += a[i] * dsp.Conj(b[i])
		pa += real(a[i])*real(a[i]) + imag(a[i])*imag(a[i])
		pb += real(b[i])*real(b[i]) + imag(b[i])*imag(b[i])
	}
	den := math.Sqrt(pa * pb)
	if den == 0 {
		return 0
	}
	return dsp.Mag(s) / den
}

func checkRayleigh(t *testing.T, h []complex128, doppler float64) {
	t.Helper()
	n := len(h)
	var sumR float64
	var below, above int
	for _, v := range h {
		r := dsp.Mag(v)
		sumR += r
		if r < 0.5 {
			below++
		}
		if r > 1.5 {
			above++
		}
	}
	meanR := sumR / float64(n)
	if math.Abs(meanR-math.Sqrt(math.Pi/4)) > 0.04 {
		t.Fatalf("doppler %g: mean envelope %g, want ~0.886", doppler, meanR)
	}
	fb := float64(below) / float64(n)
	fa := float64(above) / float64(n)
	if math.Abs(fb-0.2212) > 0.04 {
		t.Fatalf("doppler %g: P(R<0.5)=%g", doppler, fb)
	}
	if math.Abs(fa-0.1054) > 0.04 {
		t.Fatalf("doppler %g: P(R>1.5)=%g", doppler, fa)
	}
}

func TestLongTraceDopplerWidth(t *testing.T) {
	sharedTraces()
	for _, tr := range []*LongTrace{sharedGood, sharedModerate, sharedPoor, sharedDisturbed} {
		nom := tr.dopplerHz
		for pi, path := range [][]complex128{tr.h1, tr.h2} {
			spread := spectrumSpread(path, float64(tr.gainRate))
			if math.Abs(spread-nom)/nom > 0.10 {
				t.Fatalf("doppler %g path %d: measured spread %g", nom, pi+1, spread)
			}
			acfS := acfSpread(path, float64(tr.gainRate), nom)
			if math.Abs(acfS-nom)/nom > 0.15 {
				t.Fatalf("doppler %g path %d: ACF-implied spread %g", nom, pi+1, acfS)
			}
		}
	}

	tr := sharedModerate
	for k := 0; k < 32; k++ {
		g := tr.gainAt(tr.h1, k*tr.step)
		if g != tr.h1[k] {
			t.Fatalf("interpolated knot %d: %v want %v", k, g, tr.h1[k])
		}
		if tr.step >= 2 {
			mid := k*tr.step + tr.step/2
			got := tr.gainAt(tr.h1, mid)
			want := 0.5 * (tr.h1[k] + tr.h1[k+1])
			if dsp.Mag(got-want) > 1e-12 {
				t.Fatalf("midpoint %d: %v want average %v", mid, got, want)
			}
		}
	}
	// Off-knot samples: start one audio sample past a knot so every
	// sample is a true interpolant, then measure Doppler spread.
	offKnot := interpGainSeries(tr, tr.h1, 50, 1)
	spread := spectrumSpread(offKnot, 50)
	if math.Abs(spread-tr.dopplerHz)/tr.dopplerHz > 0.10 {
		t.Fatalf("interpolated off-knot spread %g want ~%g", spread, tr.dopplerHz)
	}
	offKnot2 := interpGainSeries(tr, tr.h2, 50, 1)
	spread2 := spectrumSpread(offKnot2, 50)
	if math.Abs(spread2-tr.dopplerHz)/tr.dopplerHz > 0.10 {
		t.Fatalf("interpolated path-2 off-knot spread %g want ~%g", spread2, tr.dopplerHz)
	}
}

func interpGainSeries(tr *LongTrace, path []complex128, fs, startOff int) []complex128 {
	step := proto.SampleRate / fs
	n := tr.nAudio / step
	// Keep a power-of-two length for the later FFT spread estimate.
	n = dsp.NextPow2(n / 2)
	if n < 256 {
		n = 256
	}
	out := make([]complex128, n)
	for i := 0; i < n; i++ {
		out[i] = tr.gainAt(path, startOff+i*step)
	}
	return out
}

func spectrumSpread(h []complex128, fs float64) float64 {
	n := len(h)
	spec := make([]complex128, n)
	copy(spec, h)
	dsp.FFT(spec)
	var sumP, sumF2 float64
	for k := 0; k < n; k++ {
		f := float64(k) * fs / float64(n)
		if k > n/2 {
			f = float64(k-n) * fs / float64(n)
		}
		p := real(spec[k])*real(spec[k]) + imag(spec[k])*imag(spec[k])
		sumP += p
		sumF2 += f * f * p
	}
	if sumP == 0 {
		return 0
	}
	return 2 * math.Sqrt(sumF2/sumP)
}

func acfMag(h []complex128, lag int) float64 {
	var s complex128
	var p float64
	n := len(h)
	for i := 0; i < n; i++ {
		j := i + lag
		if j >= n {
			j -= n
		}
		s += h[i] * dsp.Conj(h[j])
		p += real(h[i])*real(h[i]) + imag(h[i])*imag(h[i])
	}
	if p == 0 {
		return 0
	}
	return dsp.Mag(s) / p
}

func interpACFMag(tr *LongTrace, path []complex128, lagAudio int) float64 {
	n := tr.nfft
	var s complex128
	var p float64
	stride := tr.step
	for i := 0; i < n*stride; i += stride {
		a := tr.gainAt(path, i)
		b := tr.gainAt(path, i+lagAudio)
		s += a * dsp.Conj(b)
		p += real(a)*real(a) + imag(a)*imag(a)
	}
	if p == 0 {
		return 0
	}
	return dsp.Mag(s) / p
}

func acfSpread(h []complex128, fs, nom float64) float64 {
	tau := 0.35 / nom
	lag := int(tau*fs + 0.5)
	if lag < 1 {
		lag = 1
	}
	tau = float64(lag) / fs
	r := acfMag(h, lag)
	if r <= 0 || r >= 1 {
		return 0
	}
	return math.Sqrt(-2*math.Log(r)) / (math.Pi * tau)
}

func TestLongTraceShortClipsITUGood(t *testing.T) {
	sharedTraces()
	tr := sharedGood
	lengths := []float64{0.65, 1.33, 2.56, 3.33, 5.0}
	const nClip = 36
	inAmp := 0.2
	inPow := 0.5 * inAmp * inAmp

	for _, sec := range lengths {
		n := int(sec*float64(proto.SampleRate) + 0.5)
		x := toneAmp(n, inAmp)
		minP, maxP := math.Inf(1), 0.0
		var sumP float64
		var powers, ratios, dphi []float64
		for c := 0; c < nClip; c++ {
			off := (c*tr.nAudio)/nClip + 12345
			y, err := tr.FadeAt(x, off)
			if err != nil {
				t.Fatal(err)
			}
			if len(y) != n+tr.delay {
				t.Fatalf("len %d want %d", len(y), n+tr.delay)
			}
			p := signalPower(y[:n])
			powers = append(powers, p)
			sumP += p
			if p < minP {
				minP = p
			}
			if p > maxP {
				maxP = p
			}
			h1 := tr.gainAt(tr.h1, off+n/2)
			h2 := tr.gainAt(tr.h2, off+n/2)
			r2 := dsp.Mag(h2)
			if r2 < 1e-9 {
				r2 = 1e-9
			}
			ratios = append(ratios, dsp.Mag(h1)/r2)
			prod := h1 * dsp.Conj(h2)
			dphi = append(dphi, math.Atan2(imag(prod), real(prod)))
		}
		meanP := sumP / float64(nClip)
		if math.Abs(meanP-inPow)/inPow > 0.45 {
			t.Fatalf("%.2fs: mean clip power %g want ~%g", sec, meanP, inPow)
		}
		if maxP/minP < 4 {
			t.Fatalf("%.2fs: power ratio max/min %g, want substantial variation", sec, maxP/minP)
		}
		if minP > 0.45*inPow {
			t.Fatalf("%.2fs: no deep fade, min power %g input %g", sec, minP, inPow)
		}
		if maxP < 1.15*inPow {
			t.Fatalf("%.2fs: no enhanced clip, max power %g input %g", sec, maxP, inPow)
		}
		if stddev(powers)/meanP < 0.25 {
			t.Fatalf("%.2fs: power std/mean %g too small", sec, stddev(powers)/meanP)
		}
		if stddev(ratios) < 0.15 {
			t.Fatalf("%.2fs: path magnitude ratio std %g, paths look locked", sec, stddev(ratios))
		}
		if circStd(dphi) < 0.4 {
			t.Fatalf("%.2fs: path phase std %g, paths look locked", sec, circStd(dphi))
		}
	}
}

func stddev(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	var s, s2 float64
	for _, v := range x {
		s += v
		s2 += v * v
	}
	m := s / float64(len(x))
	v := s2/float64(len(x)) - m*m
	if v < 0 {
		v = 0
	}
	return math.Sqrt(v)
}

func circStd(phi []float64) float64 {
	var c, s float64
	for _, p := range phi {
		c += math.Cos(p)
		s += math.Sin(p)
	}
	n := float64(len(phi))
	r := math.Hypot(c/n, s/n)
	if r >= 1 {
		return 0
	}
	return math.Sqrt(-2 * math.Log(r))
}

func TestLongTraceNoPerClipNormalization(t *testing.T) {
	sharedTraces()
	tr := sharedGood
	nLong := 3 * proto.SampleRate
	nSub := proto.SampleRate
	off := 77777
	subOff := 4000
	long := toneAmp(nLong, 0.2)
	yLong, err := tr.FadeAt(long, off)
	if err != nil {
		t.Fatal(err)
	}
	clip := append([]float64(nil), long[subOff:subOff+nSub]...)
	ySub, err := tr.FadeAt(clip, off+subOff)
	if err != nil {
		t.Fatal(err)
	}
	// Hilbert edge effects stay near the subclip ends; the interior must
	// match the corresponding interior of the longer faded clip.
	margin := 512
	var maxDiff float64
	for i := margin; i < nSub-margin; i++ {
		d := math.Abs(ySub[i] - yLong[subOff+i])
		if d > maxDiff {
			maxDiff = d
		}
	}
	if maxDiff > 2e-3 {
		t.Fatalf("subclip interior differs from longer clip by %g", maxDiff)
	}

	x := toneAmp(2400, 0.15)
	x2 := toneAmp(2400, 0.30)
	y1, err := tr.FadeAt(x, 2222)
	if err != nil {
		t.Fatal(err)
	}
	y2, err := tr.FadeAt(x2, 2222)
	if err != nil {
		t.Fatal(err)
	}
	for i := range y1 {
		if math.Abs(y2[i]-2*y1[i]) > 1e-9 {
			t.Fatalf("sample %d: doubled input gave %g, want %g", i, y2[i], 2*y1[i])
		}
	}

	// Deep fade: output RMS must stay well below the input and match the
	// independently reconstructed gains. Per-clip RMS restore would hide this.
	probe := toneAmp(proto.SampleRate, 0.2)
	deepOff, deepP := 0, math.Inf(1)
	for k := 0; k < 80; k++ {
		cand := k * tr.nAudio / 80
		y, err := tr.FadeAt(probe, cand)
		if err != nil {
			t.Fatal(err)
		}
		p := signalPower(y[:len(probe)])
		if p < deepP {
			deepP, deepOff = p, cand
		}
	}
	yDeep, err := tr.FadeAt(probe, deepOff)
	if err != nil {
		t.Fatal(err)
	}
	rmsIn := dsp.RMS(probe)
	rmsOut := dsp.RMS(yDeep[:len(probe)])
	if rmsOut > 0.55*rmsIn {
		t.Fatalf("deep-fade RMS %g not clearly below input RMS %g", rmsOut, rmsIn)
	}
	want := expectedFade(tr, probe, deepOff)
	if rms := dsp.RMS(diffSamples(yDeep, want)); rms > 1e-9 {
		t.Fatalf("deep-fade output does not match trace gains, residual RMS %g", rms)
	}
	if math.Abs(dsp.RMS(want[:len(probe)])-rmsOut) > 1e-12 {
		t.Fatal("deep-fade RMS does not match reconstructed gains")
	}
}

func expectedFade(tr *LongTrace, x []float64, offset int) []float64 {
	analytic := dsp.Hilbert(x)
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

func TestLongTraceNoiseIndependentOfFading(t *testing.T) {
	sharedTraces()
	tr := sharedGood
	n := proto.SampleRate
	x := toneAmp(n, 0.2)
	cfg := Config{SNRDb: 10, Seed: 21}

	deepOff, strongOff := 0, 0
	deepP, strongP := math.Inf(1), 0.0
	for k := 0; k < 40; k++ {
		off := k * tr.nAudio / 40
		y, err := tr.FadeAt(x, off)
		if err != nil {
			t.Fatal(err)
		}
		p := signalPower(y[:n])
		if p < deepP {
			deepP, deepOff = p, off
		}
		if p > strongP {
			strongP, strongOff = p, off
		}
	}
	if strongP < 4*deepP {
		t.Fatalf("could not find contrasting fades: deep %g strong %g", deepP, strongP)
	}

	cleanDeep, err := tr.ApplyAt(x, Config{Seed: 21, NoAWGN: true}, LongTraceOptions{Offset: deepOff})
	if err != nil {
		t.Fatal(err)
	}
	noisyDeep, err := tr.ApplyAt(x, cfg, LongTraceOptions{Offset: deepOff})
	if err != nil {
		t.Fatal(err)
	}
	cleanStrong, err := tr.ApplyAt(x, Config{Seed: 21, NoAWGN: true}, LongTraceOptions{Offset: strongOff})
	if err != nil {
		t.Fatal(err)
	}
	noisyStrong, err := tr.ApplyAt(x, cfg, LongTraceOptions{Offset: strongOff})
	if err != nil {
		t.Fatal(err)
	}
	noiseDeep := diffSamples(noisyDeep, cleanDeep)
	noiseStrong := diffSamples(noisyStrong, cleanStrong)
	if len(noiseDeep) != len(noiseStrong) {
		t.Fatal("noise length")
	}
	for i := range noiseDeep {
		if math.Abs(noiseDeep[i]-noiseStrong[i]) > 1e-12 {
			t.Fatalf("noise sample %d changed with fading depth: %g vs %g", i, noiseDeep[i], noiseStrong[i])
		}
	}
	wantVar := signalPower(x) / math.Pow(10, cfg.SNRDb/10) * (6000.0 / 2500.0)
	gotVar := signalPower(noiseDeep)
	if math.Abs(gotVar-wantVar)/wantVar > 0.15 {
		t.Fatalf("noise variance %g want ~%g", gotVar, wantVar)
	}

	// Silent padded input with an explicit active-frame power.
	pad := make([]float64, n)
	ref := 0.04
	cleanPad, err := tr.ApplyAt(pad, Config{Seed: 8, NoAWGN: true}, LongTraceOptions{Offset: 50, NoiseRefPower: ref})
	if err != nil {
		t.Fatal(err)
	}
	noisyPad, err := tr.ApplyAt(pad, Config{SNRDb: 6, Seed: 8}, LongTraceOptions{Offset: 50, NoiseRefPower: ref})
	if err != nil {
		t.Fatal(err)
	}
	noisePad := diffSamples(noisyPad, cleanPad)
	wantPad := ref / math.Pow(10, 6.0/10) * (6000.0 / 2500.0)
	gotPad := signalPower(noisePad)
	if math.Abs(gotPad-wantPad)/wantPad > 0.15 {
		t.Fatalf("padded noise variance %g want ~%g", gotPad, wantPad)
	}

	// Default silent reference uses the same 1e-6 floor as addAWGN.
	cleanSil, err := tr.ApplyAt(pad, Config{Seed: 9, NoAWGN: true}, LongTraceOptions{Offset: 60})
	if err != nil {
		t.Fatal(err)
	}
	noisySil, err := tr.ApplyAt(pad, Config{SNRDb: 0, Seed: 9}, LongTraceOptions{Offset: 60})
	if err != nil {
		t.Fatal(err)
	}
	if signalPower(diffSamples(noisySil, cleanSil)) == 0 {
		t.Fatal("silent default noise was zero")
	}

	// NoAWGN leaves the faded signal unchanged.
	noiseless, err := tr.ApplyAt(x, Config{Seed: 21, NoAWGN: true}, LongTraceOptions{Offset: strongOff})
	if err != nil {
		t.Fatal(err)
	}
	faded, err := tr.FadeAt(x, strongOff)
	if err != nil {
		t.Fatal(err)
	}
	for i := range faded {
		if noiseless[i] != faded[i] {
			t.Fatal("NoAWGN output differs from FadeAt")
		}
	}
}

func diffSamples(a, b []float64) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		out[i] = a[i] - b[i]
	}
	return out
}

func TestLongTraceDeterminismAndInputs(t *testing.T) {
	sharedTraces()
	tr := sharedGood
	x := toneAmp(2400, 0.2)
	orig := append([]float64(nil), x...)

	y1, err := tr.FadeAt(x, 1234)
	if err != nil {
		t.Fatal(err)
	}
	y2, err := tr.FadeAt(x, 1234)
	if err != nil {
		t.Fatal(err)
	}
	for i := range y1 {
		if y1[i] != y2[i] {
			t.Fatal("FadeAt not deterministic")
		}
	}
	y3, err := tr.FadeAt(x, 1234+tr.nAudio)
	if err != nil {
		t.Fatal(err)
	}
	for i := range y1 {
		if y1[i] != y3[i] {
			t.Fatal("periodic wrap of offset changed the clip")
		}
	}
	y4, err := tr.FadeAt(x, 9999)
	if err != nil {
		t.Fatal(err)
	}
	same := true
	for i := range y1 {
		if y1[i] != y4[i] {
			same = false
			break
		}
	}
	if same {
		t.Fatal("different offsets produced identical fading")
	}
	for i := range x {
		if x[i] != orig[i] {
			t.Fatal("FadeAt modified the input")
		}
	}
	if len(y1) != len(x)+tr.delay {
		t.Fatalf("tail: len %d want %d", len(y1), len(x)+tr.delay)
	}

	empty, err := tr.FadeAt(nil, 0)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty FadeAt: %v %v", empty, err)
	}
	empty, err = tr.FadeAt([]float64{}, 0)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty slice FadeAt: %v %v", empty, err)
	}

	tooLong := make([]float64, tr.nAudio)
	if _, err := tr.FadeAt(tooLong, 0); err == nil {
		t.Fatal("oversized clip should fail")
	}

	trA := NewLongTraceITU(42, ITUModerate)
	trB := NewLongTraceITU(42, ITUModerate)
	ya, err := trA.Fade(x)
	if err != nil {
		t.Fatal(err)
	}
	yb, err := trB.Fade(x)
	if err != nil {
		t.Fatal(err)
	}
	if trA.LastOffset() != trB.LastOffset() {
		t.Fatalf("random offsets %d vs %d", trA.LastOffset(), trB.LastOffset())
	}
	for i := range ya {
		if ya[i] != yb[i] {
			t.Fatal("repeated seeds produced different Fade output")
		}
	}
	replay, err := trA.FadeAt(x, trA.LastOffset())
	if err != nil {
		t.Fatal(err)
	}
	for i := range ya {
		if ya[i] != replay[i] {
			t.Fatal("explicit-offset replay did not match random clip")
		}
	}

	cfg := Config{ITU: "good", SNRDb: 12, CFOHz: 15, QRN: true, Seed: 17}
	a, err := ApplyLongTrace(x, cfg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ApplyLongTrace(x, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != len(x)+tr.delay {
		t.Fatalf("ApplyLongTrace len %d", len(a))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatal("ApplyLongTrace not deterministic")
		}
	}

	// Enabling noise must not change a noiseless replay at the same offset.
	off := 31415
	fadeOnly, err := tr.ApplyAt(x, Config{Seed: 5, NoAWGN: true, CFOHz: 7}, LongTraceOptions{Offset: off})
	if err != nil {
		t.Fatal(err)
	}
	withNoise, err := tr.ApplyAt(x, Config{Seed: 5, SNRDb: 20, CFOHz: 7}, LongTraceOptions{Offset: off})
	if err != nil {
		t.Fatal(err)
	}
	cleanAgain, err := tr.ApplyAt(x, Config{Seed: 5, NoAWGN: true, CFOHz: 7}, LongTraceOptions{Offset: off})
	if err != nil {
		t.Fatal(err)
	}
	for i := range fadeOnly {
		if fadeOnly[i] != cleanAgain[i] {
			t.Fatal("noise enable changed fading")
		}
		if withNoise[i] == fadeOnly[i] && i == 0 {
			// first sample could theoretically match; check power later
		}
	}
	if signalPower(diffSamples(withNoise, fadeOnly)) == 0 {
		t.Fatal("AWGN added nothing")
	}

	// No fading: same length as input, still applies CFO.
	plain, err := ApplyLongTrace(x, Config{CFOHz: 20, NoAWGN: true, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(plain) != len(x) {
		t.Fatalf("no-fading length %d want %d", len(plain), len(x))
	}
	want := Apply(x, Config{CFOHz: 20, NoAWGN: true, Seed: 1})
	for i := range want {
		if plain[i] != want[i] {
			t.Fatal("no-fading CFO path diverged from Apply")
		}
	}

	// Config precedence: unknown ITU is moderate.
	trU, err := NewLongTraceConfig(3, Config{ITU: "nope"})
	if err != nil {
		t.Fatal(err)
	}
	if trU.DelayMs() != ITUModerate.DelayMs || trU.DopplerHz() != ITUModerate.DopplerHz {
		t.Fatal("unknown ITU should be moderate")
	}
	trC, err := NewLongTraceConfig(3, Config{QSB: true})
	if err != nil {
		t.Fatal(err)
	}
	if trC.DelayMs() != 1.0 || trC.DopplerHz() != 0.5 {
		t.Fatal("custom defaults")
	}
	none, err := NewLongTraceConfig(3, Config{Seed: 3})
	if err != nil || none != nil {
		t.Fatal("no-fading config should yield a nil trace")
	}
}

func TestLongTraceDelayMatchesPresets(t *testing.T) {
	sharedTraces()
	presets := []*LongTrace{sharedGood, sharedModerate, sharedPoor, sharedDisturbed}
	wantDelay := []int{6, 12, 24, 24} // 0.5, 1.0, 2.0, 2.0 ms at 12 kHz
	for i, tr := range presets {
		if tr.DelaySamples() != wantDelay[i] {
			t.Fatalf("%g ms: delay samples %d want %d", tr.DelayMs(), tr.DelaySamples(), wantDelay[i])
		}
		got := measurePathDelay(t, tr)
		t.Logf("preset delay %.1f ms: stored %d samples, measured %d", tr.DelayMs(), tr.DelaySamples(), got)
		if got != tr.DelaySamples() {
			t.Fatalf("preset delay %.1f ms: measured %d samples, want %d", tr.DelayMs(), got, tr.DelaySamples())
		}
	}
}

func measurePathDelay(t *testing.T, tr *LongTrace) int {
	t.Helper()
	// Short windowed burst. Accumulate squared correlation over many
	// offsets so fading phase cannot pull the delayed-path peak.
	burstN := 4
	n := burstN + tr.delay + 96
	x := make([]float64, n)
	for i := 0; i < burstN; i++ {
		w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(burstN-1))
		x[i] = w * math.Sin(2*math.Pi*1800*float64(i)/float64(proto.SampleRate)+0.3)
	}
	burst := x[:burstN+8]
	const maxLag = 48 // fixed search range, independent of the expected delay
	acc := make([]float64, maxLag+1)
	for trial := 0; trial < 64; trial++ {
		off := trial * tr.nAudio / 64
		y, err := tr.FadeAt(x, off)
		if err != nil {
			t.Fatal(err)
		}
		for lag := 0; lag <= maxLag && lag < len(y); lag++ {
			var s float64
			for i := 0; i < len(burst) && i+lag < len(y); i++ {
				s += y[i+lag] * burst[i]
			}
			acc[lag] += s * s
		}
	}
	bestLag, best := 0, -1.0
	const lo = 3 // exclude lag 0 and its immediate neighbours
	for lag := lo; lag <= maxLag; lag++ {
		if acc[lag] > best {
			best = acc[lag]
			bestLag = lag
		}
	}
	return bestLag
}

func TestLongTraceConcurrentFadeAt(t *testing.T) {
	sharedTraces()
	tr := sharedGood
	x := toneAmp(1200, 0.2)
	var wg sync.WaitGroup
	errc := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(off int) {
			defer wg.Done()
			y1, err := tr.FadeAt(x, off)
			if err != nil {
				errc <- err
				return
			}
			y2, err := tr.FadeAt(x, off)
			if err != nil {
				errc <- err
				return
			}
			for i := range y1 {
				if y1[i] != y2[i] {
					errc <- errMismatch
					return
				}
			}
		}(1000 * g)
	}
	wg.Wait()
	close(errc)
	for err := range errc {
		t.Fatal(err)
	}
}

var errMismatch = errString("concurrent FadeAt mismatch")

type errString string

func (e errString) Error() string { return string(e) }

func TestLongTraceStream(t *testing.T) {
	sharedTraces()
	tr := sharedModerate
	// Cross the old 12 s and 20 s points.
	x := toneAmp(proto.SampleRate*21, 0.2)
	// Insert a silent stretch so some chunks are silence.
	for i := proto.SampleRate * 12; i < proto.SampleRate*12+800; i++ {
		x[i] = 0
	}

	checkStreamAudio(t, tr, 77, 12, x, 0.01, 1e-12)

	// Delayed path carries across chunks: a burst at the end of chunk 1
	// must affect the start of chunk 2.
	st := NewLongTraceStreamFrom(tr, 5, 0)
	pre := make([]float64, 400)
	burst := toneAmp(80, 0.4)
	first := append(append([]float64(nil), pre...), burst...)
	second := make([]float64, 400)
	_ = st.Apply(first)
	tail := st.Apply(second)
	energy := signalPower(tail[:tr.delay+8])
	if energy == 0 {
		t.Fatal("delayed path did not carry into the next chunk")
	}

	var nilSt *LongTraceStream
	in := []float64{1, 2, 3}
	if got := nilSt.Apply(in); len(got) != 3 || got[0] != 1 {
		t.Fatal("nil stream")
	}
	stE := NewLongTraceStreamFrom(tr, 1, 0)
	if got := stE.Apply(nil); got != nil {
		t.Fatal("nil input")
	}
	if got := stE.Apply([]float64{}); len(got) != 0 {
		t.Fatal("empty chunk")
	}
	pass := NewLongTraceStreamFrom(nil, 1, 25)
	got := pass.Apply(in)
	if len(got) != 3 || got[0] != 1 || got[2] != 3 {
		t.Fatal("nil-trace stream should pass audio through without CFO")
	}
}

func TestLongTraceStreamWrapAndChunkGains(t *testing.T) {
	tr := newLongTrace(21, 2.0, 2.5, 4.0)
	if tr.DurationSeconds() < 4 {
		t.Fatalf("short trace duration %g", tr.DurationSeconds())
	}
	x := toneAmp(tr.Len()+proto.SampleRate, 0.2)
	for i := 100; i < 400; i++ {
		x[i] = 0
	}
	checkStreamAudio(t, tr, 3, 0, x, 0.01, 1e-12)
	checkStreamAudio(t, tr, 3, 18, x, 0.01, 1e-12)

	st3 := NewLongTraceStreamFrom(tr, 9, 0)
	_ = st3.Apply(make([]float64, 500))
	tone := toneAmp(200, 0.2)
	ya := st3.Apply(tone)
	st4 := NewLongTraceStreamFrom(tr, 9, 0)
	_ = st4.Apply(make([]float64, 500))
	yb := st4.Apply(tone)
	for i := range ya {
		if ya[i] != yb[i] {
			t.Fatal("silence advance not deterministic")
		}
	}
}

func checkStreamAudio(t *testing.T, tr *LongTrace, seed int64, cfo float64, x []float64, chunkRMSTol, oneTol float64) {
	t.Helper()
	stOne := NewLongTraceStreamFrom(tr, seed, cfo)
	stChunk := NewLongTraceStreamFrom(tr, seed, cfo)
	if stOne.StartOffset() != stChunk.StartOffset() {
		t.Fatal("stream start offset not deterministic")
	}
	one := stOne.Apply(x)
	chunked := applyIrregularChunks(stChunk, x)
	if len(one) != len(x) || len(chunked) != len(x) {
		t.Fatal("stream length")
	}
	if stOne.pos != stChunk.pos {
		t.Fatalf("chunking changed stream position: %d vs %d", stOne.pos, stChunk.pos)
	}
	if d := dsp.RMS(diffSamples(one, chunked)); d > chunkRMSTol {
		t.Fatalf("chunked stream RMS differs from one-shot by %g (tol %g)", d, chunkRMSTol)
	}
	want := expectedStream(tr, x, stOne.StartOffset(), cfo)
	if d := maxAbsDiff(one, want); d > oneTol {
		t.Fatalf("one-shot stream differs from independent gains by %g (tol %g)", d, oneTol)
	}
	if d := dsp.RMS(diffSamples(chunked, want)); d > chunkRMSTol {
		t.Fatalf("chunked stream RMS differs from independent gains by %g (tol %g)", d, chunkRMSTol)
	}
	// Continuity of the actual audio across 12 s, 20 s and the wrap.
	checkAudioContinuity(t, one, proto.SampleRate*12)
	checkAudioContinuity(t, one, proto.SampleRate*20)
	wrapAt := tr.Len() - stOne.StartOffset()
	if wrapAt < 0 {
		wrapAt += tr.Len()
	}
	checkAudioContinuity(t, one, wrapAt)
}

func applyIrregularChunks(st *LongTraceStream, x []float64) []float64 {
	sizes := []int{360, 0, 480, 127, 512, 64, 0, 900, 240}
	var out []float64
	off, si := 0, 0
	for off < len(x) {
		sz := sizes[si%len(sizes)]
		si++
		if sz == 0 {
			_ = st.Apply([]float64{})
			_ = st.Apply(nil)
			continue
		}
		end := off + sz
		if end > len(x) {
			end = len(x)
		}
		out = append(out, st.Apply(x[off:end])...)
		off = end
	}
	return out
}

func expectedStream(tr *LongTrace, x []float64, start int, cfo float64) []float64 {
	analytic := dsp.Hilbert(x)
	delay := tr.delay
	dline := make([]complex128, delay)
	out := make([]float64, len(x))
	scale := 1 / math.Sqrt2
	phase := 0.0
	w := 2 * math.Pi * cfo / float64(proto.SampleRate)
	for i, a := range analytic {
		if cfo != 0 {
			a *= dsp.Expj(phase)
			phase += w
		}
		h1 := tr.gainAt(tr.h1, start+i) * complex(scale, 0)
		v := h1 * a
		delayed := dline[0]
		copy(dline, dline[1:])
		dline[len(dline)-1] = a
		h2 := tr.gainAt(tr.h2, start+i) * complex(scale, 0)
		v += h2 * delayed
		out[i] = real(v)
	}
	return out
}

func maxAbsDiff(a, b []float64) float64 {
	var m float64
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		d := math.Abs(a[i] - b[i])
		if d > m {
			m = d
		}
	}
	return m
}

func checkAudioContinuity(t *testing.T, y []float64, at int) {
	t.Helper()
	if at <= 1 || at >= len(y)-1 {
		return
	}
	var typical float64
	n := 0
	lo := at - 200
	if lo < 1 {
		lo = 1
	}
	hi := at + 200
	if hi > len(y) {
		hi = len(y)
	}
	for i := lo; i < hi; i++ {
		if i == at {
			continue
		}
		typical += math.Abs(y[i] - y[i-1])
		n++
	}
	if n == 0 {
		return
	}
	typical /= float64(n)
	jump := math.Abs(y[at] - y[at-1])
	if jump > 25*typical+1e-3 {
		t.Fatalf("audio jump %g at sample %d, typical step %g", jump, at, typical)
	}
}

func TestLongTraceStreamMatchesSharedTrace(t *testing.T) {
	sharedTraces()
	tr := sharedPoor
	st := NewLongTraceStream(8, "poor", 0)
	st2 := NewLongTraceStreamFrom(NewLongTraceITU(8, ITUPoor), 8, 0)
	x := toneAmp(800, 0.2)
	a := st.Apply(x)
	b := st2.Apply(x)
	if st.StartOffset() != st2.StartOffset() {
		t.Fatal("NewLongTraceStream start")
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatal("shared-trace stream diverged from constructed stream")
		}
	}
	_ = tr
}

func TestLongTraceCustomDopplerAndNoFloor(t *testing.T) {
	// Limits and values just outside them. Rejected values must not
	// generate a trace; 30 Hz is accepted by the validator without
	// building a full-length 30 Hz trace in this fast test.
	if _, err := NewLongTrace(1, 1.0, 0.009); err == nil {
		t.Fatal("0.009 Hz should be rejected")
	}
	if _, err := NewLongTrace(1, 1.0, 30.001); err == nil {
		t.Fatal("30.001 Hz should be rejected")
	}
	if dop, err := normalizeLongTraceDoppler(0.01); err != nil || dop != 0.01 {
		t.Fatalf("0.01 Hz: %g %v", dop, err)
	}
	if dop, err := normalizeLongTraceDoppler(30); err != nil || dop != 30 {
		t.Fatalf("30 Hz: %g %v", dop, err)
	}
	if dop, err := normalizeLongTraceDoppler(0); err != nil || dop != 0.5 {
		t.Fatalf("default doppler: %g %v", dop, err)
	}
	if dop, err := normalizeLongTraceDoppler(math.NaN()); err != nil || dop != 0.5 {
		t.Fatalf("NaN doppler: %g %v", dop, err)
	}

	tr, err := NewLongTrace(4, 1.0, 0.01)
	if err != nil {
		t.Fatal(err)
	}
	if tr.DopplerHz() != 0.01 {
		t.Fatalf("custom doppler %g", tr.DopplerHz())
	}
	x := toneAmp(1200, 0.2)
	y, err := tr.FadeAt(x, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(y) != len(x)+tr.delay {
		t.Fatal("custom tail")
	}

	// Internal short-trace helper may bypass the public limit.
	short := newLongTrace(4, 1.0, 0.05, 32)
	if short.DopplerHz() != 0.05 {
		t.Fatalf("short helper doppler %g", short.DopplerHz())
	}

	if _, err := NewLongTraceConfig(3, Config{QSB: true, Doppler: 30.5}); err == nil {
		t.Fatal("config Doppler 30.5 should fail")
	}
	if _, err := ApplyLongTrace(x, Config{QSB: true, Doppler: 0.001, NoAWGN: true, Seed: 2}); err == nil {
		t.Fatal("ApplyLongTrace must not fall back to no fading on bad Doppler")
	}
	ok, err := NewLongTraceConfig(3, Config{QSB: true, Doppler: 0.01})
	if err != nil || ok == nil || ok.DopplerHz() != 0.01 {
		t.Fatalf("config 0.01 Hz: %v %v", ok, err)
	}
}
