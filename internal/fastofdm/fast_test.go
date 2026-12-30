package fastofdm

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/fskfast"
	"github.com/e14tech/ionlink/internal/fskmedium"
	"github.com/e14tech/ionlink/internal/phy"
)

func TestCRCCheckValues(t *testing.T) {
	msg := []byte("123456789")
	if got := CRC16CCITT(msg); got != 0x29B1 {
		t.Fatalf("CRC-16/CCITT-FALSE = 0x%04X, want 0x29B1", got)
	}
	bits := make([]byte, 0, len(msg)*8)
	for _, b := range msg {
		for k := 7; k >= 0; k-- {
			bits = append(bits, (b>>k)&1)
		}
	}
	if got := CRC16BitsMSB(bits); got != 0x29B1 {
		t.Fatalf("CRC-16 bits = 0x%04X, want 0x29B1", got)
	}
	payloads := [][]byte{goldenShort()}
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 8; i++ {
		p := make([]byte, shortPayloadBits)
		for j := range p {
			p[j] = byte(rng.Intn(2))
		}
		payloads = append(payloads, p)
	}
	for i, p := range payloads {
		got := CRC16BitsMSB(p)
		want := fskfast.CRC16BitsMSB(p)
		if got != want {
			t.Fatalf("payload %d CRC 0x%04X, fskfast 0x%04X", i, got, want)
		}
	}
}

func TestFrameGeometry(t *testing.T) {
	cases := []struct {
		t       Type
		syms    int
		samples int
		data    int
		repeat  int
		known   []int
		air     float64
	}{
		{TypeOQ, 14, 4480, 7, 14, []int{0, 1, 2, 3, 4, 5, 13}, 0.3733},
		{TypeOB, 21, 6720, 13, 5, []int{0, 1, 2, 3, 4, 5, 12, 20}, 0.5600},
	}
	for _, tc := range cases {
		s := specOf(tc.t)
		if s.totalSyms != tc.syms {
			t.Fatalf("%s symbols %d, want %d", tc.t, s.totalSyms, tc.syms)
		}
		if s.samples() != tc.samples || Samples(tc.t) != tc.samples {
			t.Fatalf("%s samples %d, want %d", tc.t, s.samples(), tc.samples)
		}
		if s.dataSyms != tc.data || len(s.dataAt) != tc.data {
			t.Fatalf("%s data symbols %d, want %d", tc.t, s.dataSyms, tc.data)
		}
		if s.repeatBits != tc.repeat {
			t.Fatalf("%s repeat bits %d, want %d", tc.t, s.repeatBits, tc.repeat)
		}
		if motherBits != 112 {
			t.Fatalf("mother bits %d, want 112", motherBits)
		}
		if len(s.knownAt) != len(tc.known) {
			t.Fatalf("%s known symbols %v", tc.t, s.knownAt)
		}
		for i, k := range tc.known {
			if s.knownAt[i] != k {
				t.Fatalf("%s known %v, want %v", tc.t, s.knownAt, tc.known)
			}
		}
		air := float64(tc.samples) / float64(sampleRate)
		if math.Abs(air-tc.air) > 5e-5 {
			t.Fatalf("%s airtime %.4f, want %.4f", tc.t, air, tc.air)
		}
		if s.positions != tc.data*nBins {
			t.Fatalf("%s positions %d", tc.t, s.positions)
		}
		if s.positions*s.bitsPerSym != ilvN+tc.repeat {
			t.Fatalf("%s filled bits mismatch", tc.t)
		}
	}
	if preambleSamples != 1920 {
		t.Fatalf("preamble samples %d", preambleSamples)
	}
}

func TestInterleaverInverse(t *testing.T) {
	coded := make([]byte, ilvN)
	for i := range coded {
		coded[i] = byte(i & 1)
	}
	ilv := interleave(coded, ilvS, ilvN)
	soft := make([]float64, ilvN)
	for i, b := range ilv {
		if b&1 == 0 {
			soft[i] = 1
		} else {
			soft[i] = -1
		}
	}
	back := deinterleaveSoft(soft, ilvS)
	for i, b := range coded {
		want := 1.0
		if b&1 != 0 {
			want = -1
		}
		if back[i] != want {
			t.Fatalf("deinterleave mismatch at %d", i)
		}
	}
}

func TestRepeatFillAndLLRSum(t *testing.T) {
	for _, typ := range AllTypes {
		s := specOf(typ)
		ilv := make([]byte, ilvN)
		for i := range ilv {
			ilv[i] = byte((i * 3) & 1)
		}
		filled := fillRepeats(ilv, s.repeatBits)
		if len(filled) != ilvN+s.repeatBits {
			t.Fatalf("%s filled %d", typ, len(filled))
		}
		for i := 0; i < s.repeatBits; i++ {
			if filled[ilvN+i] != ilv[i] {
				t.Fatalf("%s repeat bit %d", typ, i)
			}
		}
		soft := make([]float64, len(filled))
		for i, b := range filled {
			if b&1 == 0 {
				soft[i] = 1.5
			} else {
				soft[i] = -1.5
			}
		}
		comb := combineRepeatLLR(soft, ilvN, s.repeatBits)
		for i := 0; i < ilvN; i++ {
			want := 1.5
			if ilv[i]&1 != 0 {
				want = -1.5
			}
			if i < s.repeatBits {
				want *= 2
			}
			if comb[i] != want {
				t.Fatalf("%s combined LLR %d = %g, want %g", typ, i, comb[i], want)
			}
		}
	}
}

func TestSpectrumPowerAndPAPR(t *testing.T) {
	pay := goldenShort()
	var paprOQ, paprOB []float64
	rng := rand.New(rand.NewSource(3))
	for n := 0; n < 16; n++ {
		p := make([]byte, shortPayloadBits)
		if n == 0 {
			p = pay
		} else {
			for i := range p {
				p[i] = byte(rng.Intn(2))
			}
		}
		for _, typ := range AllTypes {
			audio, err := Modulate(typ, p)
			if err != nil {
				t.Fatal(err)
			}
			if n == 0 {
				oob := outOfBandFraction(audio)
				t.Logf("%s out-of-band share %.5f", typ, oob)
				if oob > 0.08 {
					t.Fatalf("%s out-of-band share %.4f is large", typ, oob)
				}
				pwr := meanPower(audio)
				if math.Abs(pwr-nominalPwr)/nominalPwr > 0.01 {
					t.Fatalf("%s mean power %.5f, want 0.04", typ, pwr)
				}
			}
			papr := envelopePAPR(audio)
			if typ == TypeOQ {
				paprOQ = append(paprOQ, papr)
			} else {
				paprOB = append(paprOB, papr)
			}
		}
	}
	f8, err := fskfast.Modulate(fskfast.TypeF8, pay)
	if err != nil {
		t.Fatal(err)
	}
	paprF8 := envelopePAPR(f8)
	t.Logf("envelope PAPR F8 %.2f dB", paprF8)
	t.Logf("envelope PAPR O-Q median %.2f dB p95 %.2f dB", percentile(paprOQ, 0.50), percentile(paprOQ, 0.95))
	t.Logf("envelope PAPR O-B median %.2f dB p95 %.2f dB", percentile(paprOB, 0.50), percentile(paprOB, 0.95))

	seq := KnownSequence()
	useful := scSymbol(seq)
	t.Logf("known Zadoff-Chu useful-symbol PAPR %.2f dB", envelopePAPR(useful))
}

func TestModulatorFixedWaveform(t *testing.T) {
	pay := goldenShort()
	for _, typ := range AllTypes {
		a, err := Modulate(typ, pay)
		if err != nil {
			t.Fatal(err)
		}
		b, err := Modulate(typ, pay)
		if err != nil {
			t.Fatal(err)
		}
		if len(a) != Samples(typ) {
			t.Fatalf("%s length %d", typ, len(a))
		}
		for i := range a {
			if a[i] != b[i] {
				t.Fatalf("%s waveform changed at sample %d", typ, i)
			}
		}
	}
	if _, err := Modulate(Type(99), goldenShort()); err == nil {
		t.Fatal("unknown type should fail")
	}
	if _, err := Modulate(TypeOQ, goldenShort()[:10]); err == nil {
		t.Fatal("short payload should fail")
	}
	bad := goldenShort()
	bad[0] = 2
	if _, err := Modulate(TypeOQ, bad); err == nil {
		t.Fatal("payload bit 2 should fail")
	}
	if _, err := ModulateCFO(TypeOB, goldenShort(), math.NaN()); err == nil {
		t.Fatal("NaN CFO should fail")
	}
}

func TestRejectBadInputsNoPanic(t *testing.T) {
	_ = Detect(nil)
	_ = Detect([]float64{})
	_ = Detect(make([]float64, 10))
	_ = Detect(make([]float64, Samples(TypeOQ)))
	nan := make([]float64, Samples(TypeOB)+8)
	nan[3] = math.NaN()
	_ = Detect(nan)
	inf := make([]float64, Samples(TypeOQ)+8)
	inf[1] = math.Inf(1)
	_ = Decode(inf)
	silent := make([]float64, Samples(TypeOB)+8)
	_ = Detect(silent)
	if _, err := SearchTimed(nil, TypeOQ, 0); err == nil {
		t.Fatal("empty timed search should fail")
	}
	if _, err := SearchTimedWithOptions(make([]float64, Samples(TypeOQ)), TypeOQ, 0, Options{FreqWindow: true, FreqHalfWidthHz: -1}); err == nil {
		t.Fatal("negative half-width should fail")
	}
}

func TestRoundTripCleanAndModerateSNR(t *testing.T) {
	for _, typ := range AllTypes {
		pay := goldenShort()
		for _, cfo := range []float64{0, 30, -45} {
			audio, err := ModulateCFO(typ, pay, cfo)
			if err != nil {
				t.Fatal(err)
			}
			res, err := DecodeAt(audio, Detection{Type: typ, Start: 0, FreqHz: cfo})
			if err != nil {
				t.Fatalf("%s clean CFO %.1f: %v", typ, cfo, err)
			}
			if !bitsEqual(res.Payload, pay) {
				t.Fatalf("%s clean payload mismatch", typ)
			}
			if res.DecisionDirected {
				t.Fatalf("%s used a decision-directed pass", typ)
			}

			noisy := append([]float64(nil), audio...)
			addAWGN2500(noisy, 3, rand.New(rand.NewSource(11+int64(typ)+int64(cfo))))
			res, err = DecodeAt(noisy, Detection{Type: typ, Start: 0, FreqHz: cfo})
			if err != nil {
				t.Fatalf("%s 3 dB CFO %.1f: %v", typ, cfo, err)
			}
			if !bitsEqual(res.Payload, pay) {
				t.Fatalf("%s 3 dB payload mismatch", typ)
			}
		}
	}
}

func TestBatchDetectOffset(t *testing.T) {
	noiseFalse := 0
	rng := rand.New(rand.NewSource(4))
	noise := make([]float64, 3*sampleRate)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.2
	}
	for _, typ := range AllTypes {
		dets := DetectType(noise, typ)
		noiseFalse += len(dets)
		t.Logf("%s noise-only candidates %d threshold %.3f", typ, len(dets), IdleThreshold(typ))
	}
	t.Logf("noise-only false candidates total %d", noiseFalse)

	for _, typ := range AllTypes {
		pay := goldenShort()
		audio, err := ModulateCFO(typ, pay, 30)
		if err != nil {
			t.Fatal(err)
		}
		lead := 1800
		buf := concatLead(make([]float64, lead), audio)
		dets := DetectType(buf, typ)
		found := false
		var best Detection
		for _, d := range dets {
			if absInt(d.Start-lead) <= 8 {
				found = true
				best = d
			}
		}
		if !found {
			t.Fatalf("%s: detections %+v, want start near %d", typ, dets, lead)
		}
		if math.Abs(best.FreqHz-30) > 1.5 {
			t.Fatalf("%s: freq %.2f, want ~30", typ, best.FreqHz)
		}
		res, err := DecodeAt(buf, best)
		if err != nil {
			t.Fatalf("%s decode: %v", typ, err)
		}
		if !bitsEqual(res.Payload, pay) {
			t.Fatalf("%s decoded payload mismatch", typ)
		}
	}
}

func TestTimedSearchWindow(t *testing.T) {
	for _, typ := range AllTypes {
		pay := goldenShort()
		audio, err := ModulateCFO(typ, pay, 17.3)
		if err != nil {
			t.Fatal(err)
		}
		trueStart := 9000
		buf := concatLead(make([]float64, trueStart), audio)
		inside := trueStart - int(0.3*float64(sampleRate))
		got, err := SearchTimed(buf, typ, inside)
		if err != nil {
			t.Fatalf("%s timed search 0.3 s early: %v", typ, err)
		}
		if absInt(got.Start-trueStart) > 8 {
			t.Fatalf("%s timed start %d, want %d", typ, got.Start, trueStart)
		}
		if !bitsEqual(got.Payload, pay) {
			t.Fatalf("%s timed payload mismatch", typ)
		}

		outside := trueStart - int(0.7*float64(sampleRate))
		if outside < 0 {
			outside = 0
		}
		if _, err := SearchTimed(buf, typ, outside); err == nil {
			t.Fatalf("%s timed search should ignore a frame outside ±0.5 s", typ)
		}
	}
}

func TestIntegerCFO(t *testing.T) {
	for _, typ := range AllTypes {
		pay := goldenShort()
		for _, cfo := range []float64{binHz, -binHz} {
			audio, err := ModulateCFO(typ, pay, cfo)
			if err != nil {
				t.Fatal(err)
			}
			lead := 1200
			buf := concatLead(make([]float64, lead), audio)
			got, err := SearchTimed(buf, typ, lead)
			if err != nil {
				t.Fatalf("%s integer CFO %.3f: %v", typ, cfo, err)
			}
			if math.Abs(got.FreqHz-cfo) > 1.5 {
				t.Fatalf("%s integer CFO got %.3f, want %.3f", typ, got.FreqHz, cfo)
			}
			if !bitsEqual(got.Payload, pay) {
				t.Fatalf("%s integer CFO payload mismatch", typ)
			}
		}
	}
}

func TestSNREstimateAWGN(t *testing.T) {
	levels := []float64{-6, 0, 6}
	for _, typ := range AllTypes {
		pay := goldenShort()
		audio, err := Modulate(typ, pay)
		if err != nil {
			t.Fatal(err)
		}
		for i, snr := range levels {
			noisy := append([]float64(nil), audio...)
			addAWGN2500(noisy, snr, rand.New(rand.NewSource(100+int64(typ)*10+int64(i))))
			d := Detection{Type: typ, Start: 0, FreqHz: 0}
			est, ok := estimateSNR(noisy, d)
			if !ok {
				t.Fatalf("%s SNR %.0f estimate invalid", typ, snr)
			}
			if math.Abs(est-snr) > 2.0 {
				t.Fatalf("%s SNR %.0f estimate %.2f, error %.2f dB", typ, snr, est, est-snr)
			}
			t.Logf("%s SNR %.0f estimate %.2f", typ, snr, est)
		}
	}
}

func TestDecodeTiming(t *testing.T) {
	pay := goldenShort()
	for _, typ := range AllTypes {
		audio, err := ModulateCFO(typ, pay, 12)
		if err != nil {
			t.Fatal(err)
		}
		trueStart := 2400
		hit := concatLead(make([]float64, trueStart), audio)
		t0 := time.Now()
		_, err = SearchTimed(hit, typ, trueStart)
		hitDT := time.Since(t0)
		if err != nil {
			t.Fatalf("%s timed hit: %v", typ, err)
		}
		miss := make([]float64, len(hit))
		rng := rand.New(rand.NewSource(99))
		for i := range miss {
			miss[i] = rng.NormFloat64() * 0.2
		}
		t1 := time.Now()
		_, _ = SearchTimed(miss, typ, trueStart)
		missDT := time.Since(t1)
		t.Logf("%s timed search hit %s miss %s", typ, hitDT, missDT)
	}
	f8, err := fskfast.ModulateCFO(fskfast.TypeF8, pay, 12)
	if err != nil {
		t.Fatal(err)
	}
	trueStart := 2400
	hit := concatLead(make([]float64, trueStart), f8)
	t0 := time.Now()
	_, err = fskfast.SearchTimed(hit, fskfast.TypeF8, trueStart)
	hitDT := time.Since(t0)
	if err != nil {
		t.Fatalf("F8 timed hit: %v", err)
	}
	miss := make([]float64, len(hit))
	rng := rand.New(rand.NewSource(99))
	for i := range miss {
		miss[i] = rng.NormFloat64() * 0.2
	}
	t1 := time.Now()
	_, _ = fskfast.SearchTimed(miss, fskfast.TypeF8, trueStart)
	t.Logf("F8 timed search hit %s miss %s", hitDT, time.Since(t1))
}

func TestCrossDecodeCleanFrames(t *testing.T) {
	pay := goldenShort()
	oq, err := Modulate(TypeOQ, pay)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := Modulate(TypeOB, pay)
	if err != nil {
		t.Fatal(err)
	}
	f8got := fskfast.DecodeTypes(oq, []fskfast.Type{fskfast.TypeF8}, fskfast.Options{})
	if len(f8got) != 0 {
		t.Logf("CRC-good F8 cross decode of clean O-Q: %d", len(f8got))
		t.Fatalf("F8 decoder reported a clean O-Q frame")
	}
	f8got = fskfast.DecodeTypes(ob, []fskfast.Type{fskfast.TypeF8}, fskfast.Options{})
	if len(f8got) != 0 {
		t.Logf("CRC-good F8 cross decode of clean O-B: %d", len(f8got))
		t.Fatalf("F8 decoder reported a clean O-B frame")
	}

	type ref struct {
		name    string
		samples []float64
	}
	f4, err := fskfast.Modulate(fskfast.TypeF4, pay)
	if err != nil {
		t.Fatal(err)
	}
	f8, err := fskfast.Modulate(fskfast.TypeF8, pay)
	if err != nil {
		t.Fatal(err)
	}
	ma, err := fskmedium.Modulate(fskmedium.TypeMA, pay)
	if err != nil {
		t.Fatal(err)
	}
	long := make([]byte, 104)
	putBits(long, 0, 9, 4)
	putBits(long, 6, 0x2A, 8)
	mlb, err := fskmedium.Modulate(fskmedium.TypeMLB, long)
	if err != nil {
		t.Fatal(err)
	}
	ss, err := phy.ModulateFSKCtrl(phy.FSKCtrlLengthShort, pay)
	if err != nil {
		t.Fatal(err)
	}
	slPay, err := phy.PackFSKCtrlLong(phy.FSKCtrlLongFrame{
		Purpose: phy.FSKCtrlPurposeCall, Session: 0x2A, To: "CQ", From: "KE0CPH",
	})
	if err != nil {
		t.Fatal(err)
	}
	sl, err := phy.ModulateFSKCtrl(phy.FSKCtrlLengthLong, slPay)
	if err != nil {
		t.Fatal(err)
	}
	h := phy.GearLHeader{Type: phy.GearLDataType, Session: 0x2A, Seq: 1, Length: 8}
	gl, err := phy.ModulateGearL(h, []byte{1, 2, 3, 4, 5, 6, 7, 8})
	if err != nil {
		t.Fatal(err)
	}
	refs := []ref{
		{"F8", f8}, {"F4", f4}, {"M-A", ma}, {"ML-B", mlb},
		{"slow-short", ss}, {"slow-long", sl}, {"gear-L", gl},
	}
	for _, r := range refs {
		got := Decode(r.samples)
		if len(got) != 0 {
			t.Logf("CRC-good OFDM cross decode of clean %s: %+v", r.name, got)
			t.Fatalf("OFDM decoder reported a clean %s frame", r.name)
		}
		t.Logf("clean %s not reported as an OFDM reply", r.name)
	}

	// Shared preamble: searching both types must try both decoders.
	both := DecodeTypes(oq, AllTypes, Options{})
	found := false
	for _, r := range both {
		if r.Type == TypeOQ && bitsEqual(r.Payload, pay) {
			found = true
		}
	}
	if !found {
		t.Fatal("DecodeTypes missed a clean O-Q frame")
	}
}

func TestDecimatedPreambleKeepsEnergy(t *testing.T) {
	tmpl := mixDecimate(preambleAnalytic, slotCenterHz, coarseDecim)
	var eDec, eFull float64
	for _, v := range tmpl {
		eDec += real(v)*real(v) + imag(v)*imag(v)
	}
	for _, v := range preambleAnalytic {
		eFull += real(v)*real(v) + imag(v)*imag(v)
	}
	ratio := (eDec / float64(len(tmpl))) / (eFull / float64(len(preambleAnalytic)))
	t.Logf("decimated preamble mean-power ratio %.3f", ratio)
	if ratio < 0.80 {
		t.Fatalf("decimated preamble kept only %.3f of its energy", ratio)
	}
}

func TestTimedSearchAWGNFixedSeed(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for _, typ := range AllTypes {
		ok := 0
		const n = 8
		for i := 0; i < n; i++ {
			pay := make([]byte, shortPayloadBits)
			for j := range pay {
				pay[j] = byte(rng.Intn(2))
			}
			cfo := -50 + rng.Float64()*100
			audio, err := ModulateCFO(typ, pay, cfo)
			if err != nil {
				t.Fatal(err)
			}
			noisy := append([]float64(nil), audio...)
			addAWGN2500(noisy, 0, rng)
			lead := 600 + rng.Intn(400)
			buf := concatLead(make([]float64, lead), noisy)
			got, err := SearchTimed(buf, typ, lead+rng.Intn(200)-100)
			if err == nil && bitsEqual(got.Payload, pay) {
				ok++
			}
		}
		t.Logf("%s timed 0 dB AWGN decoded %d/%d", typ, ok, n)
		if ok < 7 {
			t.Fatalf("%s timed search decoded %d/%d, want nearly all", typ, ok, n)
		}
	}
}

func TestNoiseEstimateFactor(t *testing.T) {
	pay := goldenShort()
	for _, typ := range AllTypes {
		audio, err := Modulate(typ, pay)
		if err != nil {
			t.Fatal(err)
		}
		for _, snr := range []float64{0, 6} {
			noisy := append([]float64(nil), audio...)
			addAWGN2500(noisy, snr, rand.New(rand.NewSource(9+int64(typ))))
			est := estimateChannel(noisy, specOf(typ), 0, 0)
			var estN float64
			for _, v := range est.noise {
				estN += v
			}
			estN /= float64(len(est.noise))
			ref := referenceBinNoise(snr)
			if ref <= 0 || estN/ref < 0.25 || estN/ref > 4 {
				t.Fatalf("%s SNR %.0f noise estimate %.3f, reference %.3f", typ, snr, estN, ref)
			}
			t.Logf("%s SNR %.0f noise estimate %.3f reference %.3f ratio %.2f", typ, snr, estN, ref, estN/ref)
		}
	}
}

func referenceBinNoise(snr float64) float64 {
	sigma := math.Sqrt(expectedNoisePower(nominalPwr, snr))
	rng := rand.New(rand.NewSource(99))
	var sum float64
	const nwin = 32
	for w := 0; w < nwin; w++ {
		u := make([]complex128, fftSize)
		for i := range u {
			u[i] = complex(rng.NormFloat64()*sigma, 0)
		}
		// Local FFT to stay independent of the decoder.
		freq := fftReal(u)
		for k := 0; k < nBins; k++ {
			x := knownBins[k]
			y := freq[binLo+k] / x
			sum += real(y)*real(y) + imag(y)*imag(y)
		}
	}
	return sum / float64(nwin*nBins)
}

func TestCFORefineMultipathAndPhase(t *testing.T) {
	pay := goldenShort()
	for _, typ := range AllTypes {
		audio, err := ModulateCFO(typ, pay, 21.5)
		if err != nil {
			t.Fatal(err)
		}
		delay := 24 // 2 ms
		two := make([]float64, len(audio)+delay)
		for i, v := range audio {
			two[i] += v
			two[i+delay] += 0.65 * v
		}
		est := estimateChannel(two, specOf(typ), 0, 20)
		if math.Abs(est.cfo-21.5) > 1.5 {
			t.Fatalf("%s two-path CFO %.2f, want ~21.5", typ, est.cfo)
		}
		got, err := DecodeAt(two, Detection{Type: typ, Start: 0, FreqHz: 20})
		if err != nil || !bitsEqual(got.Payload, pay) {
			t.Fatalf("%s two-path decode: %v", typ, err)
		}

		flipped := make([]float64, len(audio))
		for i, v := range audio {
			flipped[i] = -v
		}
		est = estimateChannel(flipped, specOf(typ), 0, 21.5)
		if math.Abs(est.cfo-21.5) > 1.0 {
			t.Fatalf("%s phase-inverted CFO %.2f, want ~21.5", typ, est.cfo)
		}
		got, err = DecodeAt(flipped, Detection{Type: typ, Start: 0, FreqHz: 21.5})
		if err != nil || !bitsEqual(got.Payload, pay) {
			t.Fatalf("%s phase-inverted decode: %v", typ, err)
		}
	}
}

func TestSearchTimedTypesTriesBoth(t *testing.T) {
	pay := goldenShort()
	audio, err := Modulate(TypeOB, pay)
	if err != nil {
		t.Fatal(err)
	}
	lead := 2000
	buf := concatLead(make([]float64, lead), audio)
	got := SearchTimedTypes(buf, AllTypes, lead, Options{})
	foundOB := false
	for _, r := range got {
		if r.Type == TypeOB && bitsEqual(r.Payload, pay) {
			foundOB = true
		}
	}
	if !foundOB {
		t.Fatalf("SearchTimedTypes missed O-B: %+v", got)
	}
}
