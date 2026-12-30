package fskmedium

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

func TestCRCCheckValues(t *testing.T) {
	msg := []byte("123456789")
	if got := CRC16CCITT(msg); got != 0x29B1 {
		t.Fatalf("CRC-16/CCITT-FALSE = 0x%04X, want 0x29B1", got)
	}
	if got := CRC24OpenPGP(msg); got != 0x21CF02 {
		t.Fatalf("CRC-24/OPENPGP = 0x%06X, want 0x21CF02", got)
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
	if got := CRC24BitsMSB(bits); got != 0x21CF02 {
		t.Fatalf("CRC-24 bits = 0x%06X, want 0x21CF02", got)
	}
}

func TestFrameGeometry(t *testing.T) {
	cases := []struct {
		t         Type
		syms      int
		samples   int
		coded     int
		syncPos   []int
		dataCount int
	}{
		{TypeMB, 80, 30720, 224, []int{0, 68}, 56},
		{TypeMA, 40, 30720, 155, []int{0, 18, 37}, 31},
		{TypeMLB, 112, 43008, 352, []int{0, 52, 102}, 88},
	}
	for _, tc := range cases {
		s := specOf(tc.t)
		if s.totalSyms != tc.syms {
			t.Fatalf("%s symbols %d, want %d", tc.t, s.totalSyms, tc.syms)
		}
		if s.samples() != tc.samples {
			t.Fatalf("%s samples %d, want %d", tc.t, s.samples(), tc.samples)
		}
		if s.codedBits != tc.coded {
			t.Fatalf("%s coded bits %d, want %d", tc.t, s.codedBits, tc.coded)
		}
		if len(s.syncGroups) != len(tc.syncPos) {
			t.Fatalf("%s sync groups %d", tc.t, len(s.syncGroups))
		}
		for i, pos := range tc.syncPos {
			if s.syncGroups[i].pos != pos {
				t.Fatalf("%s sync group %d pos %d, want %d", tc.t, i, s.syncGroups[i].pos, pos)
			}
		}
		if s.nData() != tc.dataCount {
			t.Fatalf("%s data symbols %d, want %d", tc.t, s.nData(), tc.dataCount)
		}
		if s.nData()*s.bitsPerSym != s.codedBits {
			t.Fatalf("%s data bits %d, coded %d", tc.t, s.nData()*s.bitsPerSym, s.codedBits)
		}
	}

	wantKeep := []int{1, 3, 6, 9, 11, 14, 16, 19, 22, 24, 27, 29, 32, 35, 37, 40, 42, 45, 48, 50, 53, 56, 58, 61, 63, 66, 69, 71, 74, 76, 79, 82, 84, 87, 89, 92, 95, 97, 100, 102, 105, 108, 110}
	if len(specMA.keptG12Pos) != 43 {
		t.Fatalf("M-A kept g1/g2 %d, want 43", len(specMA.keptG12Pos))
	}
	for i, p := range wantKeep {
		if specMA.keptG12Pos[i] != p {
			t.Fatalf("M-A kept pos[%d]=%d, want %d", i, specMA.keptG12Pos[i], p)
		}
	}

	wantRep := []int{1, 4, 7, 11, 14, 17, 20, 23, 27, 30}
	if len(specMLB.repeatPos) != 84 {
		t.Fatalf("ML-B repeats %d, want 84", len(specMLB.repeatPos))
	}
	for i, p := range wantRep {
		if specMLB.repeatPos[i] != p {
			t.Fatalf("ML-B repeat[%d]=%d, want %d", i, specMLB.repeatPos[i], p)
		}
	}
}

func TestInterleaverInverse(t *testing.T) {
	for _, typ := range AllTypes {
		s := specOf(typ)
		coded := make([]byte, s.codedBits)
		for i := range coded {
			coded[i] = byte(i & 1)
		}
		ilv := interleave(coded, s.ilvS, s.codedBits)
		soft := make([]float64, s.codedBits)
		for i, b := range ilv {
			if b&1 == 0 {
				soft[i] = 1
			} else {
				soft[i] = -1
			}
		}
		back := deinterleaveSoft(soft, s.ilvS)
		for i, b := range coded {
			want := 1.0
			if b&1 != 0 {
				want = -1
			}
			if back[i] != want {
				t.Fatalf("%s deinterleave mismatch at %d", typ, i)
			}
		}
	}
}

func TestRepeatAndPunctureRoundTrip(t *testing.T) {
	// M-A depuncture of clean bits.
	mother := make([]byte, specMA.motherBits)
	for i := range mother {
		mother[i] = byte((i * 3) & 1)
	}
	coded := punctureMother(&specMA, mother)
	if len(coded) != specMA.codedBits {
		t.Fatalf("punctured length %d", len(coded))
	}
	soft := make([]float64, len(coded))
	for i, b := range coded {
		if b&1 == 0 {
			soft[i] = 4
		} else {
			soft[i] = -4
		}
	}
	dep := depunctureSoft(&specMA, soft)
	for i := 0; i < specMA.motherBits; i++ {
		if specMA.codedKept[i] {
			want := 4.0
			if mother[i]&1 != 0 {
				want = -4
			}
			if dep[i] != want {
				t.Fatalf("M-A kept mother %d = %g, want %g", i, dep[i], want)
			}
		} else if dep[i] != 0 {
			t.Fatalf("M-A punctured mother %d = %g, want 0", i, dep[i])
		}
	}

	// ML-B repetition combining.
	mother = make([]byte, specMLB.motherBits)
	for i := range mother {
		mother[i] = byte((i * 5) & 1)
	}
	coded = repeatMother(&specMLB, mother)
	if len(coded) != specMLB.codedBits {
		t.Fatalf("repeated length %d", len(coded))
	}
	soft = make([]float64, len(coded))
	for i, b := range coded {
		if b&1 == 0 {
			soft[i] = 2
		} else {
			soft[i] = -2
		}
	}
	comb := combineRepeatsSoft(&specMLB, soft)
	for i := 0; i < specMLB.motherBits; i++ {
		want := 2.0
		if mother[i]&1 != 0 {
			want = -2
		}
		n := 1
		for _, pos := range specMLB.repeatPos {
			if pos == i {
				n++
			}
		}
		if comb[i] != want*float64(n) {
			t.Fatalf("ML-B mother %d combined %g, want %g", i, comb[i], want*float64(n))
		}
	}
}

func TestModulatorFixedTonesAndPhase(t *testing.T) {
	for _, typ := range AllTypes {
		s := specOf(typ)
		pay := payloadFor(typ)
		ch, err := encodeChain(typ, pay)
		if err != nil {
			t.Fatal(err)
		}
		audio := modulateTones(s, ch.Tones, 0)
		if len(audio) != s.samples() {
			t.Fatalf("%s length %d, want %d", typ, len(audio), s.samples())
		}
		for _, g := range s.syncGroups {
			for i, tone := range g.tones {
				if ch.Tones[g.pos+i] != tone {
					t.Fatalf("%s sync tone at %d = %d, want %d", typ, g.pos+i, ch.Tones[g.pos+i], tone)
				}
			}
		}
		// A few data tones must match Gray-mapped interleaved bits.
		for i := 0; i < 4 && i < len(s.dataPos); i++ {
			p := s.dataPos[i]
			if ch.Tones[p] != ch.DataTones[i] {
				t.Fatalf("%s data tone %d mismatch", typ, i)
			}
		}

		phase := 0.0
		maxFreq := toneHz(s, s.nTones-1, 0)
		maxStep := peakAmp * 2 * math.Sin(math.Pi*maxFreq/float64(sampleRate)) * 1.05
		for n := 0; n < len(audio); n++ {
			f := instFreq(s, ch.Tones, n, 0)
			want := fadeGain(n, len(audio)) * peakAmp * math.Sin(phase)
			if math.Abs(audio[n]-want) > 1e-12 {
				t.Fatalf("%s sample %d = %g, want %g", typ, n, audio[n], want)
			}
			if n > 0 && math.Abs(audio[n]-audio[n-1]) > maxStep+1e-9 {
				t.Fatalf("%s phase jump at sample %d", typ, n)
			}
			phase += 2 * math.Pi * f / float64(sampleRate)
		}
		for sym := 1; sym < s.totalSyms; sym++ {
			b := sym * s.symSamp
			if math.Abs(audio[b]-audio[b-1]) > maxStep+1e-9 {
				t.Fatalf("%s boundary %d delta %g", typ, sym, math.Abs(audio[b]-audio[b-1]))
			}
		}
	}
}

func TestRoundTripCleanAndModerateSNR(t *testing.T) {
	for _, typ := range AllTypes {
		pay := payloadFor(typ)
		audio, err := Modulate(typ, pay)
		if err != nil {
			t.Fatal(err)
		}
		for _, disable := range []bool{false, true} {
			opt := Options{DisableIterative: disable}
			res, err := DecodeAtWithOptions(audio, Detection{Type: typ, Start: 0, FreqHz: 0}, opt)
			if err != nil {
				t.Fatalf("%s clean disable=%v: %v", typ, disable, err)
			}
			if !bitsEqual(res.Payload, pay) {
				t.Fatalf("%s clean payload mismatch", typ)
			}
			if res.Iterative {
				t.Fatalf("%s clean decode used iterative fallback", typ)
			}

			noisy := append([]float64(nil), audio...)
			addAWGN2500(noisy, 0, rand.New(rand.NewSource(11+int64(typ))))
			res, err = DecodeAtWithOptions(noisy, Detection{Type: typ, Start: 0, FreqHz: 0}, opt)
			if err != nil {
				t.Fatalf("%s 0 dB disable=%v: %v", typ, disable, err)
			}
			if !bitsEqual(res.Payload, pay) {
				t.Fatalf("%s 0 dB payload mismatch", typ)
			}
		}
	}
}

func TestBatchDetectOffset(t *testing.T) {
	for _, typ := range AllTypes {
		pay := payloadFor(typ)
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
		pay := payloadFor(typ)
		audio, err := Modulate(typ, pay)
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

func TestMixupReportsOnlyTrueType(t *testing.T) {
	for _, typ := range AllTypes {
		pay := payloadFor(typ)
		audio, err := Modulate(typ, pay)
		if err != nil {
			t.Fatal(err)
		}
		got := DecodeTypes(audio, AllTypes, Options{})
		if len(got) == 0 {
			t.Fatalf("%s: no CRC-good result", typ)
		}
		for _, r := range got {
			if r.Type != typ {
				t.Fatalf("%s mix-up reported %s", typ, r.Type)
			}
			if !bitsEqual(r.Payload, pay) {
				t.Fatalf("%s mix-up payload mismatch", typ)
			}
		}
	}
}

func TestPlainSuccessNotIterative(t *testing.T) {
	for _, typ := range AllTypes {
		pay := payloadFor(typ)
		audio, err := Modulate(typ, pay)
		if err != nil {
			t.Fatal(err)
		}
		noisy := append([]float64(nil), audio...)
		addAWGN2500(noisy, -4, rand.New(rand.NewSource(21+int64(typ))))
		plain, err := DecodeAtWithOptions(noisy, Detection{Type: typ, Start: 0}, Options{DisableIterative: true})
		if err != nil {
			t.Fatalf("%s plain -4 dB: %v", typ, err)
		}
		got, err := DecodeAt(noisy, Detection{Type: typ, Start: 0})
		if err != nil {
			t.Fatal(err)
		}
		if got.Iterative {
			t.Fatalf("%s plain success marked iterative", typ)
		}
		if !bitsEqual(got.Payload, plain.Payload) || !bitsEqual(got.Payload, pay) {
			t.Fatalf("%s payload changed on plain success", typ)
		}
	}
}

func TestSNREstimateAWGN(t *testing.T) {
	levels := []float64{-8, -4, 0, 6}
	for _, typ := range AllTypes {
		pay := payloadFor(typ)
		audio, err := Modulate(typ, pay)
		if err != nil {
			t.Fatal(err)
		}
		for i, snr := range levels {
			noisy := append([]float64(nil), audio...)
			addAWGN2500(noisy, snr, rand.New(rand.NewSource(100+int64(typ)*10+int64(i))))
			res, err := DecodeAt(noisy, Detection{Type: typ, Start: 0, FreqHz: 0})
			if err != nil {
				t.Fatalf("%s SNR %.0f decode: %v", typ, snr, err)
			}
			if !res.SNRValid {
				t.Fatalf("%s SNR %.0f estimate invalid", typ, snr)
			}
			if math.Abs(res.SNRDB-snr) > 2.0 {
				t.Fatalf("%s SNR %.0f estimate %.2f, error %.2f dB", typ, snr, res.SNRDB, res.SNRDB-snr)
			}
		}
	}
}

func TestDecodeTiming(t *testing.T) {
	for _, typ := range AllTypes {
		pay := payloadFor(typ)
		audio, err := Modulate(typ, pay)
		if err != nil {
			t.Fatal(err)
		}
		dets := DetectType(audio, typ)
		if len(dets) == 0 {
			t.Fatalf("%s: no detection on clean frame", typ)
		}
		t0 := time.Now()
		res, err := DecodeAt(audio, dets[0])
		plainDT := time.Since(t0)
		if err != nil {
			t.Fatal(err)
		}
		if res.Iterative {
			t.Fatalf("%s clean decode used iterative fallback", typ)
		}
		t.Logf("%s plain success decode of a detected frame: %s", typ, plainDT)

		rng := rand.New(rand.NewSource(99))
		noise := make([]float64, Samples(typ))
		for i := range noise {
			noise[i] = rng.NormFloat64() * 0.2
		}
		d := Detection{Type: typ, Start: 0}
		_, _, _ = decodeAt(noise, d, Options{})
		t1 := time.Now()
		_, tr, _ := decodeAt(noise, d, Options{})
		failDT := time.Since(t1)
		t.Logf("%s full 6-pass fallback failure: %s passes=%d", typ, failDT, tr.passes)
		if tr.passes != iterMaxPasses {
			t.Fatalf("%s expected %d iterative passes on noise, got %d", typ, iterMaxPasses, tr.passes)
		}
	}
}

func TestFallbackRecoversPlainFailure(t *testing.T) {
	cases := []struct {
		typ  Type
		snr  float64
		seed int64
	}{
		{TypeMB, -14.0, 4},
		{TypeMA, -15.0, 1},
		{TypeMLB, -13.0, 4},
	}
	for _, tc := range cases {
		pay := payloadFor(tc.typ)
		audio, err := Modulate(tc.typ, pay)
		if err != nil {
			t.Fatal(err)
		}
		noisy := append([]float64(nil), audio...)
		addAWGN2500(noisy, tc.snr, rand.New(rand.NewSource(tc.seed)))
		if _, err := DecodeAtWithOptions(noisy, Detection{Type: tc.typ, Start: 0}, Options{DisableIterative: true}); err == nil {
			t.Fatalf("%s seed %d: plain unexpectedly succeeded", tc.typ, tc.seed)
		}
		res, err := DecodeAt(noisy, Detection{Type: tc.typ, Start: 0})
		if err != nil {
			t.Fatalf("%s seed %d: fallback failed: %v", tc.typ, tc.seed, err)
		}
		if !res.Iterative || !bitsEqual(res.Payload, pay) {
			t.Fatalf("%s seed %d: fallback payload/flag mismatch iterative=%v", tc.typ, tc.seed, res.Iterative)
		}
		t.Logf("%s fallback recovers plain failure at SNR %.1f seed %d", tc.typ, tc.snr, tc.seed)
	}
}
