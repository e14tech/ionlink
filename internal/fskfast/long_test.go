package fskfast

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/fskmedium"
	"github.com/e14tech/ionlink/internal/phy"
)

func TestCRC24CheckValues(t *testing.T) {
	msg := []byte("123456789")
	if got := CRC24OpenPGP(msg); got != 0x21CF02 {
		t.Fatalf("CRC-24/OPENPGP = 0x%06X, want 0x21CF02", got)
	}
	bits := make([]byte, 0, len(msg)*8)
	for _, b := range msg {
		for k := 7; k >= 0; k-- {
			bits = append(bits, (b>>k)&1)
		}
	}
	if got := CRC24BitsMSB(bits); got != 0x21CF02 {
		t.Fatalf("CRC-24 bits = 0x%06X, want 0x21CF02", got)
	}
	payloads := [][]byte{goldenLong()}
	rng := rand.New(rand.NewSource(11))
	for i := 0; i < 8; i++ {
		p := make([]byte, longPayloadBits)
		for j := range p {
			p[j] = byte(rng.Intn(2))
		}
		payloads = append(payloads, p)
	}
	for i, p := range payloads {
		got := CRC24BitsMSB(p)
		want := fskmedium.CRC24BitsMSB(p)
		if got != want {
			t.Fatalf("payload %d CRC-24 0x%06X, medium 0x%06X", i, got, want)
		}
	}
}

func TestFL8Geometry(t *testing.T) {
	s := specOf(TypeFL8)
	if s.totalSyms != 106 {
		t.Fatalf("FL8 symbols %d, want 106", s.totalSyms)
	}
	if s.samples() != 20352 || Samples(TypeFL8) != 20352 {
		t.Fatalf("FL8 samples %d, want 20352", s.samples())
	}
	if PayloadBits(TypeFL8) != 104 {
		t.Fatalf("FL8 payload bits %d, want 104", PayloadBits(TypeFL8))
	}
	if s.codedBits != 270 || s.motherBits != 268 || s.infoBits != 128 {
		t.Fatalf("FL8 coded %d mother %d info %d", s.codedBits, s.motherBits, s.infoBits)
	}
	if s.ilvS != 167 {
		t.Fatalf("FL8 interleaver S %d, want 167", s.ilvS)
	}
	if gcd(s.ilvS, s.codedBits) != 1 {
		t.Fatalf("gcd(%d,%d) != 1", s.ilvS, s.codedBits)
	}
	wantPos := []int{0, 51, 100}
	if len(s.syncGroups) != 3 {
		t.Fatalf("FL8 sync groups %d", len(s.syncGroups))
	}
	for i, pos := range wantPos {
		if s.syncGroups[i].pos != pos {
			t.Fatalf("FL8 sync group %d pos %d, want %d", i, s.syncGroups[i].pos, pos)
		}
	}
	if len(s.syncGroups[0].tones) != 6 || len(s.syncGroups[1].tones) != 4 || len(s.syncGroups[2].tones) != 6 {
		t.Fatalf("FL8 sync group lengths %d %d %d", len(s.syncGroups[0].tones), len(s.syncGroups[1].tones), len(s.syncGroups[2].tones))
	}
	if s.nData() != 90 {
		t.Fatalf("FL8 data symbols %d, want 90", s.nData())
	}
	if s.nData()*s.bitsPerSym != s.codedBits {
		t.Fatalf("FL8 data bits %d, coded %d", s.nData()*s.bitsPerSym, s.codedBits)
	}
	if len(s.repeatPos) != 2 || s.repeatPos[0] != 67 || s.repeatPos[1] != 201 {
		t.Fatalf("FL8 repeat positions %v, want [67 201]", s.repeatPos)
	}
	if IdleThreshold(TypeFL8) != 0.340 {
		t.Fatalf("FL8 idle threshold %.3f, want 0.340", IdleThreshold(TypeFL8))
	}
	if Samples(TypeF8) != 9600 || Samples(TypeF4) != 7680 {
		t.Fatal("F4/F8 sample counts changed")
	}
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	if a < 0 {
		return -a
	}
	return a
}

func TestF4F8BitExactReferences(t *testing.T) {
	pay := goldenShort()
	wantTones := map[Type][]int{
		TypeF4: {1, 3, 0, 2, 1, 0, 3, 2, 1, 0, 2, 3, 0, 2, 1, 0, 0, 2, 0, 1, 2, 0, 1, 1, 1, 3, 3, 0, 1, 3, 2, 0, 3, 1, 3, 3, 2, 3, 3, 3, 0, 3, 3, 1, 0, 0, 3, 2, 3, 0, 2, 1, 0, 2, 1, 3, 3, 0, 3, 3, 3, 0, 0, 3, 1, 0, 0, 2, 0, 3, 2, 0, 1, 3, 1, 2, 3, 0, 1, 2},
		TypeF8: {2, 6, 4, 7, 5, 0, 2, 2, 6, 6, 5, 3, 0, 6, 7, 6, 7, 6, 4, 2, 3, 2, 6, 0, 1, 6, 7, 5, 0, 5, 7, 4, 0, 0, 3, 0, 4, 5, 0, 1, 0, 5, 6, 3, 1, 5, 3, 0, 7, 2},
	}
	wantHash := map[Type]string{
		TypeF4: "c2302fc6a7a06f3a29a94316c132f170ba0ddc0add289a89771e8898a1b2635e",
		TypeF8: "c975a56a7e22c7aa9866cc397e5c5692df7b7752f7668ba02a91d555fc886174",
	}
	wantDet := map[Type]struct {
		start int
		freq  float64
		score float64
	}{
		TypeF4: {0, 0.25, 0.98969275285011704},
		TypeF8: {0, 0.25, 0.9913733291746879},
	}
	for _, typ := range AllTypes {
		tones, err := Tones(typ, pay)
		if err != nil {
			t.Fatal(err)
		}
		if len(tones) != len(wantTones[typ]) {
			t.Fatalf("%s tone count %d, want %d", typ, len(tones), len(wantTones[typ]))
		}
		for i, tone := range tones {
			if tone != wantTones[typ][i] {
				t.Fatalf("%s tone %d = %d, want %d", typ, i, tone, wantTones[typ][i])
			}
		}
		audio, err := Modulate(typ, pay)
		if err != nil {
			t.Fatal(err)
		}
		if got := hashSamples(audio); got != wantHash[typ] {
			t.Fatalf("%s sample hash %s, want %s", typ, got, wantHash[typ])
		}
		dets := DetectType(audio, typ)
		if len(dets) == 0 {
			t.Fatalf("%s: no detection on reference frame", typ)
		}
		w := wantDet[typ]
		if dets[0].Start != w.start || dets[0].FreqHz != w.freq || dets[0].Score != w.score {
			t.Fatalf("%s detection start %d freq %.17g score %.17g, want start %d freq %.17g score %.17g",
				typ, dets[0].Start, dets[0].FreqHz, dets[0].Score, w.start, w.freq, w.score)
		}
		res, err := DecodeAt(audio, Detection{Type: typ, Start: 0, FreqHz: 0})
		if err != nil {
			t.Fatal(err)
		}
		if res.Iterative || !bitsEqual(res.Payload, pay) {
			t.Fatalf("%s reference decode mismatch", typ)
		}
	}
}

func hashSamples(x []float64) string {
	h := sha256.New()
	var buf [8]byte
	for _, v := range x {
		binary.LittleEndian.PutUint64(buf[:], math.Float64bits(v))
		h.Write(buf[:])
	}
	return fmtHex(h.Sum(nil))
}

func fmtHex(b []byte) string {
	const hexdigits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = hexdigits[v>>4]
		out[i*2+1] = hexdigits[v&0x0f]
	}
	return string(out)
}

func TestFL8InterleaverAndRepeats(t *testing.T) {
	s := specOf(TypeFL8)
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
			t.Fatalf("FL8 deinterleave mismatch at %d", i)
		}
	}

	mother := make([]byte, s.motherBits)
	for i := range mother {
		mother[i] = byte((i * 5) & 1)
	}
	rep := repeatMother(s, mother)
	if len(rep) != s.codedBits {
		t.Fatalf("FL8 repeated length %d", len(rep))
	}
	soft = make([]float64, len(rep))
	for i, b := range rep {
		if b&1 == 0 {
			soft[i] = 2
		} else {
			soft[i] = -2
		}
	}
	comb := combineRepeatsSoft(s, soft)
	for i := 0; i < s.motherBits; i++ {
		want := 2.0
		if mother[i]&1 != 0 {
			want = -2
		}
		n := 1
		for _, pos := range s.repeatPos {
			if pos == i {
				n++
			}
		}
		if comb[i] != want*float64(n) {
			t.Fatalf("FL8 mother %d combined %g, want %g", i, comb[i], want*float64(n))
		}
	}
}

func TestFL8ModulatorFixedTonesAndPhase(t *testing.T) {
	s := specOf(TypeFL8)
	pay := goldenLong()
	ch, err := encodeChain(TypeFL8, pay)
	if err != nil {
		t.Fatal(err)
	}
	audio := modulateTones(s, ch.Tones, 0)
	if len(audio) != s.samples() {
		t.Fatalf("FL8 length %d, want %d", len(audio), s.samples())
	}
	wantSync := [][]int{{5, 1, 7, 2, 4, 0}, {3, 6, 0, 5}, {1, 6, 3, 7, 0, 4}}
	for gi, g := range s.syncGroups {
		for i, tone := range g.tones {
			if tone != wantSync[gi][i] {
				t.Fatalf("FL8 stored sync tone %d/%d = %d, want %d", gi, i, tone, wantSync[gi][i])
			}
			if ch.Tones[g.pos+i] != tone {
				t.Fatalf("FL8 sync tone at %d = %d, want %d", g.pos+i, ch.Tones[g.pos+i], tone)
			}
		}
	}
	for i := 0; i < 6 && i < len(s.dataPos); i++ {
		p := s.dataPos[i]
		if ch.Tones[p] != ch.DataTones[i] {
			t.Fatalf("FL8 data tone %d mismatch", i)
		}
		v := getBits(ch.Interleaved, i*s.bitsPerSym, s.bitsPerSym)
		if ch.DataTones[i] != grayMap(v) {
			t.Fatalf("FL8 Gray map mismatch at data symbol %d", i)
		}
	}

	phase := 0.0
	maxFreq := toneHz(s, s.nTones-1, 0)
	maxStep := peakAmp * 2 * math.Sin(math.Pi*maxFreq/float64(sampleRate)) * 1.05
	for n := 0; n < len(audio); n++ {
		f := instFreq(s, ch.Tones, n, 0)
		want := fadeGain(n, len(audio)) * peakAmp * math.Sin(phase)
		if math.Abs(audio[n]-want) > 1e-12 {
			t.Fatalf("FL8 sample %d = %g, want %g", n, audio[n], want)
		}
		if n > 0 && math.Abs(audio[n]-audio[n-1]) > maxStep+1e-9 {
			t.Fatalf("FL8 phase jump at sample %d", n)
		}
		phase += 2 * math.Pi * f / float64(sampleRate)
	}

	if _, err := Modulate(TypeFL8, goldenShort()); err == nil {
		t.Fatal("FL8 short payload should fail")
	}
	if _, err := Modulate(TypeFL8, goldenLong()[:20]); err == nil {
		t.Fatal("FL8 truncated payload should fail")
	}
	bad := goldenLong()
	bad[0] = 2
	if _, err := Modulate(TypeFL8, bad); err == nil {
		t.Fatal("FL8 payload bit 2 should fail")
	}
	if _, err := ModulateCFO(TypeFL8, goldenLong(), math.NaN()); err == nil {
		t.Fatal("FL8 NaN CFO should fail")
	}
}

func TestFL8SessionFilterBits(t *testing.T) {
	short := goldenShort()
	long := goldenLong()
	if payloadSession(short) != 0xA5 {
		t.Fatalf("short session %d, want 0xA5", payloadSession(short))
	}
	if payloadSessionFor(TypeF4, short) != 0xA5 || payloadSessionFor(TypeF8, short) != 0xA5 {
		t.Fatal("F4/F8 session filter must read bits 4..11")
	}
	if payloadSessionFor(TypeFL8, long) != 0x2A {
		t.Fatalf("FL8 session %d, want 0x2A from bits 6..13", payloadSessionFor(TypeFL8, long))
	}
	if payloadSession(long) == 0x2A {
		t.Fatal("short-frame session helper should not read FL8 bits 6..13")
	}

	audio, err := Modulate(TypeFL8, long)
	if err != nil {
		t.Fatal(err)
	}
	ok := DecodeTypes(audio, []Type{TypeFL8}, Options{FilterSession: true, Session: 0x2A})
	if len(ok) == 0 {
		t.Fatal("FL8 session filter dropped the matching session")
	}
	bad := DecodeTypes(audio, []Type{TypeFL8}, Options{FilterSession: true, Session: 0x2A ^ 0x5A})
	if len(bad) != 0 {
		t.Fatal("FL8 session filter kept a mismatched session")
	}
	wrongOff := DecodeTypes(audio, []Type{TypeFL8}, Options{FilterSession: true, Session: payloadSession(long)})
	if payloadSession(long) != 0x2A && len(wrongOff) != 0 {
		t.Fatal("FL8 session filter used short-frame bits 4..11")
	}
}

func TestFL8RoundTripCleanAndModerateSNR(t *testing.T) {
	pay := goldenLong()
	audio, err := Modulate(TypeFL8, pay)
	if err != nil {
		t.Fatal(err)
	}
	for _, disable := range []bool{false, true} {
		opt := Options{DisableIterative: disable}
		res, err := DecodeAtWithOptions(audio, Detection{Type: TypeFL8, Start: 0, FreqHz: 0}, opt)
		if err != nil {
			t.Fatalf("FL8 clean disable=%v: %v", disable, err)
		}
		if !bitsEqual(res.Payload, pay) {
			t.Fatal("FL8 clean payload mismatch")
		}
		if res.Iterative {
			t.Fatal("FL8 clean decode used iterative fallback")
		}

		noisy := append([]float64(nil), audio...)
		addAWGN2500(noisy, 0, rand.New(rand.NewSource(31)))
		res, err = DecodeAtWithOptions(noisy, Detection{Type: TypeFL8, Start: 0, FreqHz: 0}, opt)
		if err != nil {
			t.Fatalf("FL8 0 dB disable=%v: %v", disable, err)
		}
		if !bitsEqual(res.Payload, pay) {
			t.Fatal("FL8 0 dB payload mismatch")
		}
	}
}

func TestFL8BatchDetectOffset(t *testing.T) {
	pay := goldenLong()
	audio, err := ModulateCFO(TypeFL8, pay, 30)
	if err != nil {
		t.Fatal(err)
	}
	lead := 1800
	buf := concatLead(make([]float64, lead), audio)
	dets := DetectType(buf, TypeFL8)
	found := false
	var best Detection
	for _, d := range dets {
		if absInt(d.Start-lead) <= 8 {
			found = true
			best = d
		}
	}
	if !found {
		t.Fatalf("FL8: detections %+v, want start near %d", dets, lead)
	}
	if math.Abs(best.FreqHz-30) > 1.5 {
		t.Fatalf("FL8: freq %.2f, want ~30", best.FreqHz)
	}
	res, err := DecodeAt(buf, best)
	if err != nil {
		t.Fatalf("FL8 decode: %v", err)
	}
	if !bitsEqual(res.Payload, pay) {
		t.Fatal("FL8 decoded payload mismatch")
	}
}

func TestFL8TimedSearchWindow(t *testing.T) {
	pay := goldenLong()
	audio, err := ModulateCFO(TypeFL8, pay, 17.3)
	if err != nil {
		t.Fatal(err)
	}
	trueStart := 9000
	buf := concatLead(make([]float64, trueStart), audio)
	inside := trueStart - int(0.3*float64(sampleRate))
	got, err := SearchTimed(buf, TypeFL8, inside)
	if err != nil {
		t.Fatalf("FL8 timed search 0.3 s early: %v", err)
	}
	if absInt(got.Start-trueStart) > 8 {
		t.Fatalf("FL8 timed start %d, want %d", got.Start, trueStart)
	}
	if !bitsEqual(got.Payload, pay) {
		t.Fatal("FL8 timed payload mismatch")
	}

	outside := trueStart - int(0.7*float64(sampleRate))
	if outside < 0 {
		outside = 0
	}
	if _, err := SearchTimed(buf, TypeFL8, outside); err == nil {
		t.Fatal("FL8 timed search should ignore a frame outside ±0.5 s")
	}
}

func TestFL8MultiTypeDecode(t *testing.T) {
	long := goldenLong()
	fl8, err := Modulate(TypeFL8, long)
	if err != nil {
		t.Fatal(err)
	}
	got := DecodeTypes(fl8, []Type{TypeF8, TypeFL8}, Options{})
	if len(got) == 0 {
		t.Fatal("clean FL8: no CRC-good result")
	}
	for _, r := range got {
		if r.Type != TypeFL8 {
			t.Fatalf("clean FL8 reported as %s", r.Type)
		}
		if !bitsEqual(r.Payload, long) {
			t.Fatal("clean FL8 payload mismatch")
		}
	}
	if def := Decode(fl8); len(def) != 0 {
		t.Fatalf("default Decode reported %d frames on clean FL8", len(def))
	}

	short := goldenShort()
	f8, err := Modulate(TypeF8, short)
	if err != nil {
		t.Fatal(err)
	}
	got = DecodeTypes(f8, []Type{TypeF8, TypeFL8}, Options{})
	if len(got) == 0 {
		t.Fatal("clean F8: no CRC-good result")
	}
	for _, r := range got {
		if r.Type != TypeF8 {
			t.Fatalf("clean F8 reported as %s", r.Type)
		}
		if !bitsEqual(r.Payload, short) {
			t.Fatal("clean F8 payload mismatch")
		}
	}
}

func TestFL8SNREstimateAWGN(t *testing.T) {
	levels := []float64{-6, 0, 6}
	pay := goldenLong()
	audio, err := Modulate(TypeFL8, pay)
	if err != nil {
		t.Fatal(err)
	}
	for i, snr := range levels {
		noisy := append([]float64(nil), audio...)
		addAWGN2500(noisy, snr, rand.New(rand.NewSource(200+int64(i))))
		res, err := DecodeAt(noisy, Detection{Type: TypeFL8, Start: 0, FreqHz: 0})
		if err != nil {
			t.Fatalf("FL8 SNR %.0f decode: %v", snr, err)
		}
		if !res.SNRValid {
			t.Fatalf("FL8 SNR %.0f estimate invalid", snr)
		}
		if math.Abs(res.SNRDB-snr) > 2.0 {
			t.Fatalf("FL8 SNR %.0f estimate %.2f, error %.2f dB", snr, res.SNRDB, res.SNRDB-snr)
		}
	}
}

func TestFL8DecodeTiming(t *testing.T) {
	pay := goldenLong()
	audio, err := Modulate(TypeFL8, pay)
	if err != nil {
		t.Fatal(err)
	}
	dets := DetectType(audio, TypeFL8)
	if len(dets) == 0 {
		t.Fatal("FL8: no detection on clean frame")
	}
	t0 := time.Now()
	res, err := DecodeAt(audio, dets[0])
	plainDT := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Iterative {
		t.Fatal("FL8 clean decode used iterative fallback")
	}
	t.Logf("FL8 plain success decode of a detected frame: %s", plainDT)

	rng := rand.New(rand.NewSource(99))
	noise := make([]float64, Samples(TypeFL8))
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.2
	}
	_, _, _ = decodeAt(noise, Detection{Type: TypeFL8, Start: 0}, Options{})
	t1 := time.Now()
	_, tr, _ := decodeAt(noise, Detection{Type: TypeFL8, Start: 0}, Options{})
	failDT := time.Since(t1)
	t.Logf("FL8 full 6-pass fallback failure: %s passes=%d", failDT, tr.passes)
	if tr.passes != iterMaxPasses {
		t.Fatalf("FL8 expected %d iterative passes on noise, got %d", iterMaxPasses, tr.passes)
	}
}

func TestFL8FallbackRecoversPlainFailure(t *testing.T) {
	pay := goldenLong()
	audio, err := Modulate(TypeFL8, pay)
	if err != nil {
		t.Fatal(err)
	}
	const snr = -9.0
	const seed = 12
	noisy := append([]float64(nil), audio...)
	addAWGN2500(noisy, snr, rand.New(rand.NewSource(seed)))
	if _, err := DecodeAtWithOptions(noisy, Detection{Type: TypeFL8, Start: 0}, Options{DisableIterative: true}); err == nil {
		t.Fatalf("FL8 seed %d: plain unexpectedly succeeded", seed)
	}
	res, err := DecodeAt(noisy, Detection{Type: TypeFL8, Start: 0})
	if err != nil {
		t.Fatalf("FL8 seed %d: fallback failed: %v", seed, err)
	}
	if !res.Iterative || !bitsEqual(res.Payload, pay) {
		t.Fatalf("FL8 seed %d: fallback payload/flag mismatch iterative=%v", seed, res.Iterative)
	}
	t.Logf("FL8 fallback recovers plain failure at SNR %.1f seed %d", snr, seed)
}

type xrefFrame struct {
	name     string
	symSamp  int
	nTones   int
	toneLo   float64
	toneStep float64
	groups   []syncGroup
	nSamp    int
}

func xrefFrames() []xrefFrame {
	return []xrefFrame{
		{name: "F4", symSamp: 96, nTones: 4, toneLo: 1250, toneStep: 125, nSamp: Samples(TypeF4), groups: specF4.syncGroups},
		{name: "F8", symSamp: 192, nTones: 8, toneLo: 1250, toneStep: 62.5, nSamp: Samples(TypeF8), groups: specF8.syncGroups},
		{name: "FL8", symSamp: 192, nTones: 8, toneLo: 1250, toneStep: 62.5, nSamp: Samples(TypeFL8), groups: specFL8.syncGroups},
		{name: "M-A", symSamp: 768, nTones: 32, toneLo: 1250, toneStep: 15.625, nSamp: fskmedium.Samples(fskmedium.TypeMA), groups: []syncGroup{
			{0, []int{18, 10, 31}}, {18, []int{31, 15, 13}}, {37, []int{15, 1, 26}},
		}},
		{name: "ML-B", symSamp: 384, nTones: 16, toneLo: 1250, toneStep: 31.25, nSamp: fskmedium.Samples(fskmedium.TypeMLB), groups: []syncGroup{
			{0, []int{7, 10, 1, 14, 4, 9, 3, 0, 6, 15}}, {52, []int{12, 4, 8, 1}}, {102, []int{6, 0, 10, 7, 13, 3, 14, 8, 5, 2}},
		}},
		{name: "slow-short", symSamp: 384, nTones: 16, toneLo: 1250, toneStep: 31.25, nSamp: phy.FSKCtrlShortSamples, groups: []syncGroup{
			{0, []int{4, 8, 14, 11, 5, 12, 0, 7, 4, 7, 15, 6, 11, 7, 5, 9, 3, 6, 8, 3, 14, 10, 15, 1}},
			{136, []int{12, 10, 2, 6, 1, 1, 12, 0, 1, 15, 8, 13, 4, 13, 12, 11, 9, 3, 6, 1, 1, 12, 8, 2}},
		}},
		{name: "slow-long", symSamp: 384, nTones: 16, toneLo: 1250, toneStep: 31.25, nSamp: phy.FSKCtrlLongSamples, groups: []syncGroup{
			{0, []int{10, 0, 3, 11, 1, 0, 3, 3, 6, 1, 5, 7, 4, 7, 6, 10, 9, 1, 8, 0, 10, 8, 2, 5}},
			{124, []int{6, 13, 9, 11, 8, 2, 13, 12, 15, 15, 12, 11, 11, 3, 4, 4, 10, 1, 10, 3, 15, 12, 3, 8}},
			{249, []int{10, 2, 14, 6, 10, 5, 7, 11, 10, 14, 3, 13, 6, 2, 10, 5, 14, 1, 9, 10, 13, 2, 8}},
		}},
		{name: "gear-L", symSamp: 768, nTones: 32, toneLo: 1250, toneStep: 15.625, nSamp: phy.GearLSamples, groups: []syncGroup{
			{0, []int{10, 25, 9, 1, 13, 22, 7, 28, 16, 29, 2, 21}},
			{66, []int{31, 10, 4, 15, 2, 0, 17, 31, 27, 10, 18, 23}},
			{139, []int{23, 15, 7, 1, 22, 8, 11, 30, 2, 30, 16, 24}},
			{212, []int{28, 22, 11, 17, 30, 6, 1, 13, 9, 27, 21}},
			{278, []int{8, 31, 0, 25, 16, 0, 23, 20, 15, 5, 12}},
		}},
	}
}

func xrefToneHz(f xrefFrame, k int, cfo float64) float64 {
	return f.toneLo + (float64(k)+0.5)*f.toneStep + cfo
}

type xrefTables struct {
	cos [][]float64
	sin [][]float64
}

func buildXrefTables(f xrefFrame, cfo float64) xrefTables {
	t := xrefTables{
		cos: make([][]float64, f.nTones),
		sin: make([][]float64, f.nTones),
	}
	for k := 0; k < f.nTones; k++ {
		t.cos[k] = make([]float64, f.symSamp)
		t.sin[k] = make([]float64, f.symSamp)
		w := 2 * math.Pi * xrefToneHz(f, k, cfo) / float64(sampleRate)
		for i := 0; i < f.symSamp; i++ {
			ang := w * float64(i)
			t.cos[k][i] = math.Cos(ang)
			t.sin[k][i] = math.Sin(ang)
		}
	}
	return t
}

func xrefEnergies(seg []float64, tab xrefTables, e []float64) {
	for k := 0; k < len(tab.cos); k++ {
		var re, im float64
		c := tab.cos[k]
		sn := tab.sin[k]
		for s := 0; s < len(seg); s++ {
			x := seg[s]
			re += x * c[s]
			im += x * sn[s]
		}
		e[k] = re*re + im*im
	}
}

func xrefScoreTab(samples []float64, start int, f xrefFrame, tab xrefTables) float64 {
	var sum float64
	n := 0
	e := make([]float64, f.nTones)
	for _, g := range f.groups {
		for i, tone := range g.tones {
			off := start + (g.pos+i)*f.symSamp
			if off < 0 || off+f.symSamp > len(samples) {
				return -1
			}
			xrefEnergies(samples[off:off+f.symSamp], tab, e)
			sum += expectedToneShare(e, tone)
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func xrefScore(samples []float64, start int, f xrefFrame, cfo float64) float64 {
	return xrefScoreTab(samples, start, f, buildXrefTables(f, cfo))
}

func TestFL8SyncCrossMatch(t *testing.T) {
	frames := xrefFrames()
	byName := map[string]xrefFrame{}
	for _, f := range frames {
		byName[f.name] = f
	}
	refs := referenceClips(t)
	fl8Audio, err := Modulate(TypeFL8, goldenLong())
	if err != nil {
		t.Fatal(err)
	}
	refs = append(refs, refClip{name: "FL8", samples: fl8Audio, nSamp: len(fl8Audio)})

	cfos := []float64{-60, 0, 60}
	selfScore := map[string]float64{}
	for _, f := range frames {
		var clip []float64
		for _, ref := range refs {
			if ref.name == f.name {
				clip = ref.samples
				break
			}
		}
		if clip == nil {
			t.Fatalf("missing clip %s", f.name)
		}
		sc := xrefScore(clip, 0, f, 0)
		selfScore[f.name] = sc
		t.Logf("%s clean self score %.4f", f.name, sc)
	}
	if selfScore["FL8"] < specFL8.idleThreshold {
		t.Fatalf("FL8 clean self score %.3f below threshold %.3f", selfScore["FL8"], specFL8.idleThreshold)
	}

	scorePair := func(det, src xrefFrame, clip []float64, self bool) float64 {
		need := 0
		for _, g := range det.groups {
			for i := range g.tones {
				end := (g.pos + i + 1) * det.symSamp
				if end > need {
					need = end
				}
			}
		}
		if det.nSamp > need {
			need = det.nSamp
		}
		shortSym := det.symSamp
		if src.symSamp < shortSym {
			shortSym = src.symSamp
		}
		hop := shortSym / 2
		if hop < 1 {
			hop = 1
		}
		pad := need
		buf := make([]float64, pad+len(clip)+pad)
		copy(buf[pad:], clip)
		trueStart := pad
		worst := 0.0
		maxStart := len(buf) - det.symSamp
		tabs := make([]xrefTables, len(cfos))
		for i, cfo := range cfos {
			tabs[i] = buildXrefTables(det, cfo)
		}
		nwin := 0
		if len(buf) >= det.symSamp {
			nwin = (len(buf)-det.symSamp)/hop + 1
		}
		cube := make([][][]float64, len(cfos))
		e := make([]float64, det.nTones)
		for ci := range cfos {
			cube[ci] = make([][]float64, nwin)
			for w := 0; w < nwin; w++ {
				off := w * hop
				xrefEnergies(buf[off:off+det.symSamp], tabs[ci], e)
				row := make([]float64, det.nTones)
				copy(row, e)
				cube[ci][w] = row
			}
		}
		for start := 0; start <= maxStart; start += hop {
			if self && absInt(start-trueStart) <= det.symSamp {
				continue
			}
			if start%hop != 0 {
				continue
			}
			for ci := range cfos {
				var sum float64
				n := 0
				ok := true
				for _, g := range det.groups {
					for i, tone := range g.tones {
						winStart := start + (g.pos+i)*det.symSamp
						if winStart%hop != 0 {
							ok = false
							break
						}
						w := winStart / hop
						if w < 0 || w >= nwin {
							ok = false
							break
						}
						sum += expectedToneShare(cube[ci][w], tone)
						n++
					}
					if !ok {
						break
					}
				}
				if !ok || n == 0 {
					continue
				}
				sc := sum / float64(n)
				if sc > worst {
					worst = sc
				}
			}
		}
		return worst
	}

	fl8 := byName["FL8"]
	for _, src := range frames {
		var clip []float64
		for _, ref := range refs {
			if ref.name == src.name {
				clip = ref.samples
				break
			}
		}
		self := src.name == "FL8"
		worst := scorePair(fl8, src, clip, self)
		t.Logf("FL8 detector vs %s: worst sidelobe/cross %.4f (self %.4f)", src.name, worst, selfScore["FL8"])
		if selfScore["FL8"] < worst+0.2 {
			t.Fatalf("FL8 detector vs %s: self %.4f is not 0.2 above worst %.4f", src.name, selfScore["FL8"], worst)
		}
		if !self {
			alone := DecodeTypes(clip, []Type{TypeFL8}, Options{})
			if len(alone) != 0 {
				t.Fatalf("FL8 reported %d CRC-good frames on clean %s", len(alone), src.name)
			}
		}
	}

	for _, detName := range []string{"F4", "F8", "M-A", "ML-B", "slow-short", "slow-long", "gear-L"} {
		det := byName[detName]
		worst := scorePair(det, fl8, fl8Audio, false)
		t.Logf("%s detector vs FL8: worst cross %.4f (self %.4f)", detName, worst, selfScore[detName])
		if selfScore[detName] < worst+0.2 {
			t.Fatalf("%s detector vs FL8: self %.4f is not 0.2 above worst %.4f", detName, selfScore[detName], worst)
		}
	}

	if got := DecodeTypes(fl8Audio, []Type{TypeF8, TypeF4}, Options{}); len(got) != 0 {
		t.Fatalf("clean FL8 reported as F8/F4: %+v", got)
	}
	if got := DecodeTypes(fl8Audio, AllTypes, Options{}); len(got) != 0 {
		t.Fatalf("default AllTypes reported %d CRC-good frames on clean FL8", len(got))
	}
}
