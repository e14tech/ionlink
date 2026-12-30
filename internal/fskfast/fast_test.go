package fskfast

import (
	"math"
	"math/rand"
	"testing"
	"time"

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
		want := fskmedium.CRC16BitsMSB(p)
		if got != want {
			t.Fatalf("payload %d CRC 0x%04X, medium 0x%04X", i, got, want)
		}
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
		{TypeF4, 80, 7680, 112, []int{0, 68}, 56},
		{TypeF8, 50, 9600, 114, []int{0, 44}, 38},
	}
	for _, tc := range cases {
		s := specOf(tc.t)
		if s.totalSyms != tc.syms {
			t.Fatalf("%s symbols %d, want %d", tc.t, s.totalSyms, tc.syms)
		}
		if s.samples() != tc.samples {
			t.Fatalf("%s samples %d, want %d", tc.t, s.samples(), tc.samples)
		}
		if Samples(tc.t) != tc.samples {
			t.Fatalf("%s Samples() %d, want %d", tc.t, Samples(tc.t), tc.samples)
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
	if len(specF8.repeatPos) != 2 || specF8.repeatPos[0] != 28 || specF8.repeatPos[1] != 84 {
		t.Fatalf("F8 repeat positions %v, want [28 84]", specF8.repeatPos)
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

func TestRepeatRoundTrip(t *testing.T) {
	mother := make([]byte, specF8.motherBits)
	for i := range mother {
		mother[i] = byte((i * 5) & 1)
	}
	coded := repeatMother(&specF8, mother)
	if len(coded) != specF8.codedBits {
		t.Fatalf("repeated length %d", len(coded))
	}
	soft := make([]float64, len(coded))
	for i, b := range coded {
		if b&1 == 0 {
			soft[i] = 2
		} else {
			soft[i] = -2
		}
	}
	comb := combineRepeatsSoft(&specF8, soft)
	for i := 0; i < specF8.motherBits; i++ {
		want := 2.0
		if mother[i]&1 != 0 {
			want = -2
		}
		n := 1
		for _, pos := range specF8.repeatPos {
			if pos == i {
				n++
			}
		}
		if comb[i] != want*float64(n) {
			t.Fatalf("F8 mother %d combined %g, want %g", i, comb[i], want*float64(n))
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
		for i := 0; i < 4 && i < len(s.dataPos); i++ {
			p := s.dataPos[i]
			if ch.Tones[p] != ch.DataTones[i] {
				t.Fatalf("%s data tone %d mismatch", typ, i)
			}
			v := getBits(ch.Interleaved, i*s.bitsPerSym, s.bitsPerSym)
			if ch.DataTones[i] != grayMap(v) {
				t.Fatalf("%s Gray map mismatch at data symbol %d", typ, i)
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

	if _, err := Modulate(Type(99), goldenShort()); err == nil {
		t.Fatal("unknown type should fail")
	}
	if _, err := Modulate(TypeF4, goldenShort()[:10]); err == nil {
		t.Fatal("short payload should fail")
	}
	bad := goldenShort()
	bad[0] = 2
	if _, err := Modulate(TypeF4, bad); err == nil {
		t.Fatal("payload bit 2 should fail")
	}
	if _, err := ModulateCFO(TypeF4, goldenShort(), math.NaN()); err == nil {
		t.Fatal("NaN CFO should fail")
	}
}

func TestRejectBadInputsNoPanic(t *testing.T) {
	_ = Detect(nil)
	_ = Detect([]float64{})
	_ = Detect(make([]float64, 10))
	_ = Detect(make([]float64, Samples(TypeF4)))
	nan := make([]float64, Samples(TypeF8)+8)
	nan[3] = math.NaN()
	_ = Detect(nan)
	inf := make([]float64, Samples(TypeF4)+8)
	inf[1] = math.Inf(1)
	_ = Decode(inf)
	if _, err := SearchTimed(nil, TypeF4, 0); err == nil {
		t.Fatal("empty timed search should fail")
	}
	if _, err := SearchTimedWithOptions(make([]float64, Samples(TypeF4)), TypeF4, 0, Options{FreqWindow: true, FreqHalfWidthHz: -1}); err == nil {
		t.Fatal("negative half-width should fail")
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

		narrow, err := SearchTimedWithOptions(buf, typ, inside, Options{
			FreqWindow: true, FreqCenterHz: 17.3, FreqHalfWidthHz: 10,
		})
		if err != nil {
			t.Fatalf("%s narrowed timed search: %v", typ, err)
		}
		if !bitsEqual(narrow.Payload, pay) {
			t.Fatalf("%s narrowed payload mismatch", typ)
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
		sess := payloadSession(pay)
		ok := DecodeTypes(audio, AllTypes, Options{FilterSession: true, Session: sess})
		if len(ok) == 0 {
			t.Fatalf("%s session filter dropped the matching session", typ)
		}
		bad := DecodeTypes(audio, AllTypes, Options{FilterSession: true, Session: sess ^ 0x5A})
		if len(bad) != 0 {
			t.Fatalf("%s session filter kept a mismatched session", typ)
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
	levels := []float64{-6, 0, 6}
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
		{TypeF4, -9.0, 3},
		{TypeF8, -10.0, 12},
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

type refClip struct {
	name    string
	samples []float64
	nSamp   int
}

func mustMod(t *testing.T, name string, audio []float64, err error) refClip {
	t.Helper()
	if err != nil {
		t.Fatalf("%s modulate: %v", name, err)
	}
	return refClip{name: name, samples: audio, nSamp: len(audio)}
}

func referenceClips(t *testing.T) []refClip {
	t.Helper()
	pay := goldenShort()
	f4, err := Modulate(TypeF4, pay)
	cF4 := mustMod(t, "F4", f4, err)
	f8, err := Modulate(TypeF8, pay)
	cF8 := mustMod(t, "F8", f8, err)
	ma, err := fskmedium.Modulate(fskmedium.TypeMA, pay)
	cMA := mustMod(t, "M-A", ma, err)
	long := make([]byte, 104)
	putBits(long, 0, 9, 4)
	putBits(long, 6, 0x2A, 8)
	mlb, err := fskmedium.Modulate(fskmedium.TypeMLB, long)
	cMLB := mustMod(t, "ML-B", mlb, err)
	ss, err := phy.ModulateFSKCtrl(phy.FSKCtrlLengthShort, pay)
	cSS := mustMod(t, "slow-short", ss, err)
	slPay, err := phy.PackFSKCtrlLong(phy.FSKCtrlLongFrame{
		Purpose: phy.FSKCtrlPurposeCall, Session: 0x2A, To: "CQ", From: "KE0CPH",
	})
	if err != nil {
		t.Fatal(err)
	}
	sl, err := phy.ModulateFSKCtrl(phy.FSKCtrlLengthLong, slPay)
	cSL := mustMod(t, "slow-long", sl, err)
	h := phy.GearLHeader{Type: phy.GearLDataType, Session: 0x2A, Seq: 1, Length: 8}
	gp := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	gl, err := phy.ModulateGearL(h, gp)
	cGL := mustMod(t, "gear-L", gl, err)
	return []refClip{cF4, cF8, cMA, cMLB, cSS, cSL, cGL}
}

type energyCube struct {
	hop  int
	cfo  []float64
	nwin int
	e    [][][]float64
}

func buildEnergyCube(clip []float64, s *spec, hop int, cfos []float64) energyCube {
	nwin := 0
	if len(clip) >= s.symSamp {
		nwin = (len(clip)-s.symSamp)/hop + 1
	}
	c := energyCube{hop: hop, cfo: cfos, nwin: nwin, e: make([][][]float64, len(cfos))}
	tabs := make([]*toneTables, len(cfos))
	for i, f := range cfos {
		tabs[i] = buildTables(s, f)
		c.e[i] = make([][]float64, nwin)
	}
	buf := make([]float64, s.nTones)
	for w := 0; w < nwin; w++ {
		off := w * hop
		seg := clip[off : off+s.symSamp]
		for ci := range cfos {
			toneEnergies(seg, tabs[ci], s.symSamp, buf)
			row := make([]float64, s.nTones)
			copy(row, buf)
			c.e[ci][w] = row
		}
	}
	return c
}

func cubeScore(c energyCube, s *spec, cfoIdx, start int) float64 {
	if start < 0 || c.hop <= 0 || start%c.hop != 0 {
		return -1
	}
	var sum float64
	n := 0
	for _, g := range s.syncGroups {
		for i, tone := range g.tones {
			winStart := start + (g.pos+i)*s.symSamp
			if winStart%c.hop != 0 {
				return -1
			}
			w := winStart / c.hop
			if w < 0 || w >= c.nwin {
				return -1
			}
			sum += expectedToneShare(c.e[cfoIdx][w], tone)
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func TestSyncCrossMatch(t *testing.T) {
	refs := referenceClips(t)
	cfos := []float64{-60, 0, 60}
	selfScore := map[Type]float64{}
	for _, typ := range AllTypes {
		s := specOf(typ)
		audio, err := Modulate(typ, goldenShort())
		if err != nil {
			t.Fatal(err)
		}
		sc := scoreExact(audio, 0, s, 0)
		selfScore[typ] = sc
		if sc < s.idleThreshold {
			t.Fatalf("%s clean self score %.3f below threshold %.3f", typ, sc, s.idleThreshold)
		}
		t.Logf("%s clean self score %.4f threshold %.3f", typ, sc, s.idleThreshold)
	}

	for _, typ := range AllTypes {
		s := specOf(typ)
		need := s.samples()
		for _, ref := range refs {
			self := (typ == TypeF4 && ref.name == "F4") || (typ == TypeF8 && ref.name == "F8")
			otherSym := 96
			switch ref.name {
			case "F8":
				otherSym = 192
			case "M-A", "gear-L":
				otherSym = 768
			case "ML-B", "slow-short", "slow-long":
				otherSym = 384
			}
			shortSym := s.symSamp
			if otherSym < shortSym {
				shortSym = otherSym
			}
			hop := shortSym / 2
			if hop < 1 {
				hop = 1
			}
			pad := need
			buf := make([]float64, pad+len(ref.samples)+pad)
			copy(buf[pad:], ref.samples)
			trueStart := pad
			worst := 0.0
			cube := buildEnergyCube(buf, s, hop, cfos)
			maxStart := len(buf) - need
			for start := 0; start <= maxStart; start += hop {
				if self && absInt(start-trueStart) <= s.symSamp {
					continue
				}
				for ci := range cfos {
					sc := cubeScore(cube, s, ci, start)
					if sc > worst {
						worst = sc
					}
				}
			}
			t.Logf("%s detector vs %s: worst sidelobe/cross %.4f (self %.4f, hop %d)", typ, ref.name, worst, selfScore[typ], hop)
			if selfScore[typ] < worst+0.2 {
				t.Fatalf("%s detector vs %s: self %.4f is not 0.2 above worst %.4f", typ, ref.name, selfScore[typ], worst)
			}
			if !self {
				alone := DecodeTypes(ref.samples, []Type{typ}, Options{})
				if len(alone) != 0 {
					t.Fatalf("%s reported %d frames on clean %s", typ, len(alone), ref.name)
				}
			}
		}
	}
}
