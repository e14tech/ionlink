package sync

import (
	"math"
	"math/rand"
	"testing"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestResultComparable(t *testing.T) {
	a := Result{Found: true, SNRValid: true, PreBurstNoise: PreBurstNoise{valid: true, density: 1}}
	b := a
	if a != b {
		t.Fatal("Result must stay comparable")
	}
}

func snrLeadSamples() int { return 1800 } // 150 ms, above the 120 ms caller margin

func makeChirpBuf(bw int, double bool, lead, tail int) (buf []float64, start int, span int) {
	var pre []float64
	if double {
		pre = DoublePreambleBW(0.2, bw)
		span = proto.CtrlChirpSamples
	} else {
		pre = PreambleBW(0.2, bw)
		span = proto.ChirpSamples
	}
	buf = make([]float64, lead+len(pre)+tail)
	copy(buf[lead:], pre)
	return buf, lead, span
}

func chirpMeanPower(buf []float64, start, span int) float64 {
	var p float64
	for i := 0; i < span && start+i < len(buf); i++ {
		p += buf[start+i] * buf[start+i]
	}
	if span <= 0 {
		return 0
	}
	return p / float64(span)
}

func addAWGN2500(buf []float64, sigPower, snrDB float64, rng *rand.Rand) {
	if sigPower < 1e-18 {
		sigPower = 1e-18
	}
	noiseVar := sigPower / math.Pow(10, snrDB/10) * (6000.0 / 2500.0)
	sigma := math.Sqrt(noiseVar)
	for i := range buf {
		buf[i] += rng.NormFloat64() * sigma
	}
}

func detectChirpSNR(t *testing.T, bw int, double bool, snr float64, seed int64) Result {
	t.Helper()
	lead := snrLeadSamples()
	buf, start, span := makeChirpBuf(bw, double, lead, 600)
	p := chirpMeanPower(buf, start, span)
	addAWGN2500(buf, p, snr, rand.New(rand.NewSource(seed)))
	r := Detect(buf, 0.10)
	if !r.Found {
		t.Fatalf("bw %d double=%v snr %.0f: not detected peak %.2f", bw, double, snr, r.Peak)
	}
	if absInt(r.Offset-start) > 24 {
		t.Fatalf("bw %d snr %.0f: offset %d want %d", bw, snr, r.Offset, start)
	}
	if double && !r.Double {
		t.Fatalf("double chirp not identified at snr %.0f", snr)
	}
	return r
}

func TestSNRAWGNChirps(t *testing.T) {
	cases := []struct {
		bw     int
		double bool
	}{
		{2300, false},
		{500, false},
		{2300, true},
	}
	for _, tc := range cases {
		for _, snr := range []float64{-5, 0, 10, 20} {
			r := detectChirpSNR(t, tc.bw, tc.double, snr, 11+int64(tc.bw)+int64(snr)+int64(10*b2i(tc.double)))
			if !r.SNRValid {
				t.Fatalf("bw %d double=%v snr %.0f: SNRValid false (est %.2f method %d)", tc.bw, tc.double, snr, r.SNRDb, r.snrMethod)
			}
			tol := 3.0
			if snr <= -5 {
				tol = 4.0
			}
			if math.Abs(r.SNRDb-snr) > tol {
				t.Fatalf("bw %d double=%v snr %.0f: estimate %.2f", tc.bw, tc.double, snr, r.SNRDb)
			}
		}
	}
}

func b2i(v bool) int {
	if v {
		return 1
	}
	return 0
}

func TestSNR500UsesPreBurstWhenUnfiltered(t *testing.T) {
	r := detectChirpSNR(t, 500, false, 10, 21)
	if r.snrMethod != snrMethodInBand {
		t.Fatalf("500 Hz method %d, want in-band", r.snrMethod)
	}
	if !r.PreBurstNoise.Valid() {
		t.Fatal("500 Hz detection should save pre-burst noise")
	}
}

func TestSNRMultipathDoesNotCollapse(t *testing.T) {
	lead := snrLeadSamples()
	buf, start, span := makeChirpBuf(2300, false, lead, 800)
	delay := 24
	echo := make([]float64, len(buf))
	copy(echo, buf)
	for i := delay; i < len(buf); i++ {
		echo[i] += 0.45 * buf[i-delay]
	}
	p := chirpMeanPower(echo, start, span)
	addAWGN2500(echo, p, 12, rand.New(rand.NewSource(5)))
	r := Detect(echo, 0.10)
	if !r.Found {
		t.Fatal("multipath chirp not detected")
	}
	if !r.SNRValid {
		t.Fatal("multipath SNR invalid")
	}
	if r.SNRDb < 4 {
		t.Fatalf("multipath estimate collapsed to %.2f dB", r.SNRDb)
	}
}

func attenuateHz(x []float64, lo, hi, gain float64) []float64 {
	nfft := dsp.NextPow2(len(x) + 256)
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
		if f >= lo && f <= hi {
			spec[k] *= complex(gain, 0)
		}
	}
	dsp.IFFT(spec)
	out := make([]float64, len(x))
	for i := range out {
		out[i] = real(spec[i])
	}
	return out
}

func TestSNRFilterGuardOneAndBothSidebands(t *testing.T) {
	lead := snrLeadSamples()
	clean, start, span := makeChirpBuf(2300, false, lead, 600)
	p := chirpMeanPower(clean, start, span)
	addTone := func(x []float64, hz, amp float64) {
		for i := range x {
			x[i] += amp * math.Sin(2*math.Pi*hz*float64(i)/float64(proto.SampleRate))
		}
	}
	check := func(name string, x []float64) {
		t.Helper()
		r := Detect(x, 0.10)
		if !r.Found {
			t.Fatalf("%s: not detected", name)
		}
		if !r.snrFiltered && r.snrDropped == 0 {
			t.Fatalf("%s: filter guard dropped no block", name)
		}
		if r.snrMethod != snrMethodInBand {
			t.Fatalf("%s: method %d, want in-band", name, r.snrMethod)
		}
		if !r.SNRValid {
			t.Fatalf("%s: SNR invalid", name)
		}
	}

	one := append([]float64(nil), clean...)
	addAWGN2500(one, p, 10, rand.New(rand.NewSource(31)))
	one = attenuateHz(one, 2100, 2800, 0.02)
	addTone(one, 2400, 0.08)
	check("one sideband", one)

	both := append([]float64(nil), clean...)
	addAWGN2500(both, p, 10, rand.New(rand.NewSource(32)))
	both = attenuateHz(both, 300, 900, 0.02)
	both = attenuateHz(both, 2100, 2800, 0.02)
	addTone(both, 550, 0.08)
	check("both sidebands", both)
}

func TestSNRNoFalseFilteringAWGN(t *testing.T) {
	lead := snrLeadSamples()
	clean, start, span := makeChirpBuf(2300, false, lead, 600)
	p := chirpMeanPower(clean, start, span)
	for seed := int64(1); seed <= 50; seed++ {
		buf := append([]float64(nil), clean...)
		addAWGN2500(buf, p, 6, rand.New(rand.NewSource(seed)))
		bp := dsp.RXBandpass(buf)
		r := Detect(buf, 0.10)
		if !r.Found {
			t.Fatalf("seed %d: not detected", seed)
		}
		est := snrFromPreambleSpectrum(bp, buf, r.Offset, 2300, proto.ChirpSamples, r.CFOHz, snrOpts{})
		if est.droppedBlocks != 0 {
			t.Fatalf("seed %d: filter guard dropped %d blocks on AWGN", seed, est.droppedBlocks)
		}
	}
}

func addCarriers(x []float64, hz []float64, amp float64) {
	for _, f := range hz {
		for i := range x {
			x[i] += amp * math.Sin(2*math.Pi*f*float64(i)/float64(proto.SampleRate))
		}
	}
}

func TestSNRCarrierGuard(t *testing.T) {
	lead := snrLeadSamples()
	clean, start, span := makeChirpBuf(2300, false, lead, 600)
	p := chirpMeanPower(clean, start, span)
	tones := []float64{550, 1600, 1990, 2400}
	run := func(name string, filtered bool, hz []float64) {
		t.Helper()
		buf := append([]float64(nil), clean...)
		addAWGN2500(buf, p, 10, rand.New(rand.NewSource(41)))
		addCarriers(buf, hz, 0.12)
		if filtered {
			buf = attenuateHz(buf, 300, 900, 0.03)
		}
		r := Detect(buf, 0.10)
		if !r.Found {
			t.Fatalf("%s: not detected", name)
		}
		if !r.SNRValid {
			t.Fatalf("%s: SNR invalid est %.2f", name, r.SNRDb)
		}
		if math.Abs(r.SNRDb-10) > 4 {
			t.Fatalf("%s: estimate %.2f", name, r.SNRDb)
		}
	}
	for _, f := range tones {
		run("wide "+itoaHz(f), false, []float64{f})
		run("filtered "+itoaHz(f), true, []float64{f})
	}
	run("wide together", false, tones)
	run("filtered together", true, tones)
}

func TestSNR500InBandCarrierPositions(t *testing.T) {
	lead := snrLeadSamples()
	clean, start, span := makeChirpBuf(500, false, lead, 600)
	p := chirpMeanPower(clean, start, span)
	for _, hz := range []float64{1280, 1400, 1500, 1600, 1720} {
		buf := append([]float64(nil), clean...)
		addAWGN2500(buf, p, 10, rand.New(rand.NewSource(int64(hz))))
		addCarriers(buf, []float64{hz}, 0.08)
		r := Detect(buf, 0.10)
		if !r.Found {
			t.Fatalf("carrier %.0f Hz: not detected", hz)
		}
		if !r.SNRValid {
			t.Fatalf("carrier %.0f Hz: SNR invalid est %.2f", hz, r.SNRDb)
		}
		if math.Abs(r.SNRDb-10) > 3 {
			t.Fatalf("carrier %.0f Hz: estimate %.2f", hz, r.SNRDb)
		}
	}
}

func TestSNR500CarrierWithCFO(t *testing.T) {
	lead := snrLeadSamples()
	clean, start, span := makeChirpBuf(500, false, lead, 600)
	p := chirpMeanPower(clean, start, span)
	// Carrier 8 dB below the chirp: power ratio 10^-0.8, amplitude sqrt(2P).
	amp := math.Sqrt(2 * p * math.Pow(10, -0.8))
	for _, cfo := range []float64{-50, 50} {
		buf := append([]float64(nil), clean...)
		shifted := channelShift(buf, cfo)
		addAWGN2500(shifted, p, 10, rand.New(rand.NewSource(80)))
		addCarriers(shifted, []float64{1640}, amp)
		r := Detect(shifted, 0.10)
		if !r.Found {
			t.Fatalf("cfo %.0f: not detected", cfo)
		}
		if absInt(r.Offset-start) > 24 {
			t.Fatalf("cfo %.0f: offset %d want %d", cfo, r.Offset, start)
		}
		if !r.SNRValid {
			t.Fatalf("cfo %.0f: SNR invalid est %.2f", cfo, r.SNRDb)
		}
		if math.Abs(r.SNRDb-10) > 1 {
			t.Fatalf("cfo %.0f: estimate %.2f, want within 1 dB of 10", cfo, r.SNRDb)
		}
	}
}

func channelShift(x []float64, cfo float64) []float64 {
	return ApplyCFOCorrection(x, -cfo)
}

func TestSNRHalfChirpEnergyInvalidKeepsSavedNoise(t *testing.T) {
	lead := snrLeadSamples()
	buf, start, _ := makeChirpBuf(500, false, lead, 600)
	p := chirpMeanPower(buf, start, proto.ChirpSamples)
	addAWGN2500(buf, p, 10, rand.New(rand.NewSource(19)))
	bp := dsp.RXBandpass(buf)
	saved, ok := snrMeasureInBand(bp[start-snrNeedBefore:start-snrGuardSamples], 500)
	if !ok {
		t.Fatal("need a valid pre-burst measurement")
	}
	// Exclude most of the 500 Hz signal band so less than half the chirp
	// energy remains in the kept bins.
	saved.nCarriers = 1
	saved.carriers[0] = snrHzRange{lo: 1200, hi: 1680}
	r := DetectInsideBurst(buf, 0.10, saved)
	if !r.Found {
		t.Fatal("frame should still detect")
	}
	if r.SNRValid {
		t.Fatalf("less than half chirp energy should be invalid, est %.2f", r.SNRDb)
	}
	if !r.PreBurstNoise.Valid() {
		t.Fatal("saved pre-burst noise should be kept")
	}
}

func TestSNRCarrierExclusionWidthAndRepeatable(t *testing.T) {
	lead := snrLeadSamples()
	clean, start, span := makeChirpBuf(500, false, lead, 600)
	p := chirpMeanPower(clean, start, span)
	buf := append([]float64(nil), clean...)
	addAWGN2500(buf, p, 12, rand.New(rand.NewSource(7)))
	addCarriers(buf, []float64{1600}, 0.10)
	bp := dsp.RXBandpass(buf)
	gap, ok := snrGapSlice(bp, buf, start, span)
	if !ok {
		t.Fatal("pre-burst gap unavailable")
	}
	sp := snrOneSidedDensity(gap)
	lo, hi := snrSignalBand(500)
	blocks := snrBlockMedians(sp, lo, hi, snrInbandBlockHz)
	meds := make([]float64, len(blocks))
	for i, b := range blocks {
		meds[i] = b.median
	}
	kept, _ := snrDropFiltered(blocks, snrMedian(meds))
	if len(kept) == 0 {
		kept = blocks
	}
	bins := snrBinsOf(kept)
	_, carriers1, _ := snrCarrierGuard(sp, bins)
	_, carriers2, _ := snrCarrierGuard(sp, bins)
	if len(carriers1) == 0 {
		t.Fatal("expected the 1600 Hz carrier to be marked")
	}
	if len(carriers1) != len(carriers2) {
		t.Fatalf("carrier ranges changed across calls: %+v vs %+v", carriers1, carriers2)
	}
	for i := range carriers1 {
		if carriers1[i] != carriers2[i] {
			t.Fatalf("carrier range %d changed: %+v vs %+v", i, carriers1[i], carriers2[i])
		}
	}
	vals := make([]float64, len(bins))
	for i, k := range bins {
		vals[i] = sp.density[k]
	}
	M := snrMedian(vals)
	var peaks []float64
	for _, k := range bins {
		if M > 0 && sp.density[k] > snrCarrierRatio*M {
			peaks = append(peaks, float64(k)*sp.binHz)
		}
	}
	if len(peaks) == 0 {
		t.Fatal("no original carrier peaks")
	}
	for _, r := range carriers1 {
		for f := r.lo; f <= r.hi+1e-9; f += sp.binHz / 2 {
			near := false
			for _, pk := range peaks {
				if math.Abs(f-pk) <= snrCarrierLeakHz+0.5*sp.binHz+1e-6 {
					near = true
					break
				}
			}
			if !near {
				t.Fatalf("excluded %.1f Hz is more than 25 Hz from original peaks %v (range [%.1f, %.1f])", f, peaks, r.lo, r.hi)
			}
		}
	}
}

func itoaHz(f float64) string {
	return string(rune('0'+int(f)/1000)) + string(rune('0'+(int(f)/100)%10)) + string(rune('0'+(int(f)/10)%10)) + string(rune('0'+int(f)%10))
}

func TestSNRExactBoundaries(t *testing.T) {
	pre := PreambleBW(0.25, 500)
	tail := 400

	okBuf := make([]float64, snrNeedBefore+len(pre)+tail)
	copy(okBuf[snrNeedBefore:], pre)
	p := chirpMeanPower(okBuf, snrNeedBefore, len(pre))
	addAWGN2500(okBuf, p, 12, rand.New(rand.NewSource(51)))
	r := Detect(okBuf, 0.10)
	if !r.Found {
		t.Fatal("1080-sample lead: not detected")
	}
	bp := dsp.RXBandpass(okBuf)
	est := snrFromPreambleSpectrum(bp, okBuf, snrNeedBefore, 500, proto.ChirpSamples, 0, snrOpts{})
	if !est.valid {
		t.Fatalf("1080-sample lead: estimator at the chirp start should be valid, est %.2f", est.db)
	}

	short := make([]float64, snrNeedBefore-1+len(pre)+tail)
	copy(short[snrNeedBefore-1:], pre)
	p = chirpMeanPower(short, snrNeedBefore-1, len(pre))
	addAWGN2500(short, p, 12, rand.New(rand.NewSource(52)))
	r = detectNoPanic(t, short, 0.10)
	if !r.Found {
		t.Fatal("1079-sample lead: detection should still succeed")
	}
	bpShort := dsp.RXBandpass(short)
	estShort := snrFromPreambleSpectrum(bpShort, short, snrNeedBefore-1, 500, proto.ChirpSamples, 0, snrOpts{})
	if estShort.valid {
		t.Fatalf("1079-sample lead: 500 Hz in-band SNR should be unavailable, est %.2f", estShort.db)
	}

	zero := make([]float64, len(pre)+tail)
	copy(zero, pre)
	p = chirpMeanPower(zero, 0, len(pre))
	addAWGN2500(zero, p, 12, rand.New(rand.NewSource(53)))
	r = detectNoPanic(t, zero, 0.10)
	if r.Found && r.SNRValid && r.BW == 500 {
		t.Fatal("chirp at sample 0: 500 Hz in-band SNR should be unavailable")
	}

	wide, start, span := makeChirpBuf(2300, false, 0, tail)
	p = chirpMeanPower(wide, start, span)
	addAWGN2500(wide, p, 12, rand.New(rand.NewSource(54)))
	r = detectNoPanic(t, wide, 0.10)
	if !r.Found {
		t.Fatal("2300 Hz chirp at sample 0 should still detect")
	}
}

func TestSNRZeroGapUnavailable(t *testing.T) {
	pre := PreambleBW(0.25, 500)
	buf := make([]float64, snrLeadSamples()+len(pre)+400)
	copy(buf[snrLeadSamples():], pre)
	// Digital silence in the gap, noise only on the chirp itself.
	p := chirpMeanPower(buf, snrLeadSamples(), len(pre))
	rng := rand.New(rand.NewSource(61))
	noiseVar := p / math.Pow(10, 12.0/10) * (6000.0 / 2500.0)
	sigma := math.Sqrt(noiseVar)
	for i := snrLeadSamples(); i < snrLeadSamples()+len(pre); i++ {
		buf[i] += rng.NormFloat64() * sigma
	}
	r := Detect(buf, 0.10)
	if !r.Found {
		t.Fatal("zero-gap chirp not detected")
	}
	if r.SNRValid {
		t.Fatalf("all-zero pre-burst gap should be unavailable, est %.2f", r.SNRDb)
	}
	if r.PreBurstNoise.Valid() {
		t.Fatal("all-zero gap must not be saved as pre-burst noise")
	}
}

func TestSNRInsideBurst(t *testing.T) {
	for _, bw := range []int{2300, 500} {
		lead := snrLeadSamples()
		pre := PreambleBW(0.2, bw)
		payload := make([]float64, 2400)
		rng := rand.New(rand.NewSource(70 + int64(bw)))
		for i := range payload {
			payload[i] = 0.15 * math.Sin(2*math.Pi*1500*float64(i)/float64(proto.SampleRate))
		}
		frame1 := append(append([]float64(nil), pre...), payload...)
		buf := make([]float64, lead+len(frame1)+len(pre)+400)
		copy(buf[lead:], frame1)
		copy(buf[lead+len(frame1):], pre)
		p := chirpMeanPower(buf, lead, len(pre))
		addAWGN2500(buf, p, 10, rng)

		first := Detect(buf[:lead+len(frame1)+50], 0.10)
		if !first.Found {
			t.Fatalf("bw %d: first frame not detected", bw)
		}
		if !first.PreBurstNoise.Valid() {
			t.Fatalf("bw %d: first frame did not save pre-burst noise", bw)
		}

		secondOff := lead + len(frame1)
		second := DetectInsideBurst(buf, 0.10, first.PreBurstNoise)
		// Detect returns the strongest lock, which may be the first chirp.
		// Search the tail that starts at the second preamble.
		tail := buf[secondOff-40:]
		second = DetectInsideBurst(tail, 0.10, first.PreBurstNoise)
		if !second.Found {
			t.Fatalf("bw %d: second frame not detected", bw)
		}
		if !second.SNRValid {
			t.Fatalf("bw %d: second frame SNR invalid", bw)
		}
		if math.Abs(second.SNRDb-10) > 4 {
			t.Fatalf("bw %d: second frame estimate %.2f", bw, second.SNRDb)
		}

		missing := DetectInsideBurst(tail, 0.10, PreBurstNoise{})
		if !missing.Found {
			t.Fatalf("bw %d: missing saved noise should still detect", bw)
		}
		if bw == 500 && missing.SNRValid {
			t.Fatal("500 Hz inside burst without saved noise must report SNRValid false")
		}

		cands := DetectCandidatesInsideBurst(tail, 0.10, 4, first.PreBurstNoise)
		if len(cands) == 0 || !cands[0].Found {
			t.Fatalf("bw %d: DetectCandidatesInsideBurst missed the frame", bw)
		}
	}
}

func TestSNRInsufficientAudioStillDetects(t *testing.T) {
	pre := Preamble(0.3)
	buf := append([]float64(nil), pre...)
	buf = append(buf, make([]float64, 300)...)
	p := chirpMeanPower(buf, 0, len(pre))
	addAWGN2500(buf, p, 8, rand.New(rand.NewSource(81)))
	r := Detect(buf, 0.12)
	if !r.Found {
		t.Fatal("chirp with no pre-burst audio should still detect")
	}
}

func TestSNRAmbiguousGapExposed(t *testing.T) {
	lead := snrLeadSamples()
	buf, start, span := makeChirpBuf(2300, false, lead, 600)
	p := chirpMeanPower(buf, start, span)
	addAWGN2500(buf, p, 10, rand.New(rand.NewSource(91)))
	// Contaminate the pre-burst gap with a stronger broadband signal.
	rng := rand.New(rand.NewSource(92))
	for i := start - snrNeedBefore; i < start-snrGuardSamples; i++ {
		buf[i] += rng.NormFloat64() * 0.5
	}
	r := Detect(buf, 0.10)
	if !r.Found {
		t.Fatal("contaminated-gap chirp not detected")
	}
	if r.preBurstRatio <= 10 {
		t.Fatalf("expected pre-burst/sideband ratio > 10, got %.2f", r.preBurstRatio)
	}
	if r.snrMethod != snrMethodInBand && !r.snrAmbiguous && !r.snrFiltered {
		t.Fatalf("ambiguous gap: method %d ambiguous=%v filtered=%v", r.snrMethod, r.snrAmbiguous, r.snrFiltered)
	}
}

func TestSNRScaleInvariantAndZeroLead(t *testing.T) {
	lead := snrLeadSamples()
	buf, start, span := makeChirpBuf(500, false, lead, 600)
	p := chirpMeanPower(buf, start, span)
	addAWGN2500(buf, p, 10, rand.New(rand.NewSource(101)))
	bp := dsp.RXBandpass(buf)
	base := snrFromPreambleSpectrum(bp, buf, start, 500, span, 0, snrOpts{})
	if !base.valid {
		t.Fatalf("reference estimate invalid: %.2f", base.db)
	}
	scaled := make([]float64, len(buf))
	for i, v := range buf {
		scaled[i] = v * 0.03162277660168379 // −30 dB
	}
	bpScaled := dsp.RXBandpass(scaled)
	got := snrFromPreambleSpectrum(bpScaled, scaled, start, 500, span, 0, snrOpts{})
	if !got.valid {
		t.Fatalf("scaled estimate invalid: %.2f", got.db)
	}
	if math.Abs(got.db-base.db) > 0.05 {
		t.Fatalf("−30 dB scale changed estimate %.3f -> %.3f", base.db, got.db)
	}

	pre := PreambleBW(0.25, 500)
	zeroLead := make([]float64, lead+len(pre)+400)
	copy(zeroLead[lead:], pre)
	p = chirpMeanPower(zeroLead, lead, len(pre))
	rng := rand.New(rand.NewSource(102))
	noiseVar := p / math.Pow(10, 12.0/10) * (6000.0 / 2500.0)
	sigma := math.Sqrt(noiseVar)
	for i := lead; i < lead+len(pre); i++ {
		zeroLead[i] += rng.NormFloat64() * sigma
	}
	bpZero := dsp.RXBandpass(zeroLead)
	est := snrFromPreambleSpectrum(bpZero, zeroLead, lead, 500, len(pre), 0, snrOpts{})
	if est.valid {
		t.Fatalf("zero-padded lead should be unavailable, est %.2f", est.db)
	}
}

func TestSNRSavedBandwidthMismatch(t *testing.T) {
	lead := snrLeadSamples()
	buf, start, _ := makeChirpBuf(500, false, lead, 600)
	p := chirpMeanPower(buf, start, proto.ChirpSamples)
	addAWGN2500(buf, p, 10, rand.New(rand.NewSource(111)))
	first := Detect(buf, 0.10)
	if !first.Found || !first.PreBurstNoise.Valid() {
		t.Fatal("need a valid 500 Hz pre-burst measurement")
	}
	wrong := first.PreBurstNoise
	// Force a stored bandwidth that does not match the later 500 Hz frame.
	wrong.bw = 2300
	tail := buf[start-40:]
	r := DetectInsideBurst(tail, 0.10, wrong)
	if !r.Found {
		t.Fatal("mismatched saved noise should still detect")
	}
	if r.SNRValid {
		t.Fatalf("saved noise from another bandwidth must be unavailable, est %.2f", r.SNRDb)
	}
}
