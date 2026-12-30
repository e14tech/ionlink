package phy

import (
	"github.com/e14tech/ionlink/internal/fec"
	"math"
	"testing"
)

func TestGearLScramblerCheckVector(t *testing.T) {
	bits := gearLScramblerBits(64)
	wantBits := "0000001111110110000010000011010000110000101110001010001110010011"
	got := make([]byte, 64)
	for i, b := range bits {
		if b == 1 {
			got[i] = '1'
		} else {
			got[i] = '0'
		}
	}
	if string(got) != wantBits {
		t.Fatalf("scrambler bits %s, want %s", got, wantBits)
	}
	wantBytes := []byte{0x03, 0xF6, 0x08, 0x34, 0x30, 0xB8, 0xA3, 0x93}
	gotBytes := gearLBitsToBytes(bits)
	if !gearLBytesEqual(gotBytes, wantBytes) {
		t.Fatalf("scrambler bytes %x, want %x", gotBytes, wantBytes)
	}
}

func TestGearLCRC32CCheckValue(t *testing.T) {
	got := fec.CRC32C([]byte("123456789"))
	if got != 0xE3069283 {
		t.Fatalf("CRC-32C(123456789) = 0x%08X, want 0xE3069283", got)
	}
}

func TestGearLPunctureList(t *testing.T) {
	if gearLCodedBits != 1155 {
		t.Fatalf("coded bits %d, want 1155", gearLCodedBits)
	}
	kept := 0
	for i := 0; i < gearLMotherBits; i++ {
		if gearLCodedKept[i] {
			kept++
		}
	}
	if kept != 1155 {
		t.Fatalf("kept mother bits %d, want 1155", kept)
	}
	want := make([]int, 21)
	for i := 0; i < 21; i++ {
		want[i] = 13 + i*28
	}
	got := gearLPuncturedPositions()
	if len(got) != 21 {
		t.Fatalf("punctured count %d, want 21", len(got))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("punctured[%d] = %d, want %d", i, got[i], want[i])
		}
	}
	keepG12 := [gearLG12Bits]bool{}
	for j := 0; j < gearLKeptG12Bits; j++ {
		pos := (j*gearLG12Bits + gearLMotherSteps) / gearLKeptG12Bits
		if pos < 0 || pos >= gearLG12Bits {
			t.Fatalf("keep pos %d out of range", pos)
		}
		keepG12[pos] = true
	}
	nKeep := 0
	var punc []int
	for pos := 0; pos < gearLG12Bits; pos++ {
		if keepG12[pos] {
			nKeep++
		} else {
			punc = append(punc, pos)
		}
	}
	if nKeep != 567 {
		t.Fatalf("kept g1/g2 %d, want 567", nKeep)
	}
	if len(punc) != 21 {
		t.Fatalf("punctured g1/g2 %d, want 21", len(punc))
	}
	for i := range want {
		if punc[i] != want[i] {
			t.Fatalf("derived punctured[%d] = %d, want %d", i, punc[i], want[i])
		}
	}
}

func TestGearLPackUnpackRoundTrip(t *testing.T) {
	pay := []byte{1, 2, 3, 4, 5}
	h := GearLHeader{Comp: true, Type: GearLDataType, Session: 0xA5, Seq: 0x3C, Length: len(pay)}
	block, err := gearLPackBlock(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	if len(block) != gearLBlockBytes {
		t.Fatalf("block %d", len(block))
	}
	u := gearLUnpackBlock(block)
	if !u.ok || u.reserved || !gearLBytesEqual(u.payload, pay) {
		t.Fatalf("unpack %+v", u)
	}
	if !u.header.Comp || u.header.Session != 0xA5 || u.header.Seq != 0x3C {
		t.Fatalf("header %+v", u.header)
	}
}

func TestGearLReservedAndBadLength(t *testing.T) {
	pay := []byte{9}
	h := GearLHeader{Type: GearLDataType, Session: 1, Seq: 2, Length: 1}
	block, err := gearLPackBlock(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	block[0] = 0x02
	crc := fec.CRC32C(block[:6])
	block[6] = byte(crc >> 24)
	block[7] = byte(crc >> 16)
	block[8] = byte(crc >> 8)
	block[9] = byte(crc)
	u := gearLUnpackBlock(block)
	if !u.ok || !u.reserved || u.payload != nil {
		t.Fatalf("reserved unpack %+v", u)
	}

	block, err = gearLPackBlock(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	block[3] = 28
	u = gearLUnpackBlock(block)
	if u.ok {
		t.Fatal("length 28 should fail CRC path")
	}
}

func TestGearLModulatorFixedTonesAndPhase(t *testing.T) {
	pay := []byte{0x11, 0x22, 0x33, 0x44}
	h := GearLHeader{Type: GearLDataType, Session: 0x5A, Seq: 0x17, Length: len(pay)}
	ch, err := gearLEncodeChain(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Tones) != gearLTotalSyms {
		t.Fatalf("tones %d, want %d", len(ch.Tones), gearLTotalSyms)
	}
	sync := gearLSyncTones()
	i := 0
	for g := 0; g < 5; g++ {
		for k := 0; k < gearLSyncGroupLen[g]; k++ {
			pos := gearLSyncGroupPos[g] + k
			if ch.Tones[pos] != sync[i] {
				t.Fatalf("sync tone at %d = %d, want %d", pos, ch.Tones[pos], sync[i])
			}
			i++
		}
	}
	wantData := map[int]int{
		12:  2,
		13:  6,
		65:  15,
		78:  28,
		138: 2,
		151: 11,
	}
	for pos, tone := range wantData {
		if ch.Tones[pos] != tone {
			t.Fatalf("encoded data tone at %d = %d, want %d", pos, ch.Tones[pos], tone)
		}
	}
	audio := gearLModulateTones(ch.Tones, 0)
	if len(audio) != GearLSamples {
		t.Fatalf("samples %d, want %d", len(audio), GearLSamples)
	}
	raw := gearLDemodSymbolEnergiesRaw(audio, 0, gearLTotalSyms, 0)
	hard := gearLHardTones(raw)
	for pos, tone := range wantData {
		if hard[pos] != tone {
			t.Fatalf("data tone at %d demod %d, want %d", pos, hard[pos], tone)
		}
	}
	for _, pos := range []int{0, 11, 66, 139, 212, 278, 288} {
		if hard[pos] != ch.Tones[pos] {
			t.Fatalf("tone at %d demod %d, want %d", pos, hard[pos], ch.Tones[pos])
		}
	}

	// Continuous phase: reconstruct every sample from the tone sequence.
	phase := 0.0
	recon := make([]float64, GearLSamples)
	for n := 0; n < GearLSamples; n++ {
		f := gearLInstFreq(ch.Tones, n, 0)
		recon[n] = gearLFadeGain(n, GearLSamples) * gearLPeakAmp * math.Sin(phase)
		phase += 2 * math.Pi * f / float64(gearLSampleRate)
	}
	for n := 0; n < GearLSamples; n++ {
		if math.Abs(recon[n]-audio[n]) > 1e-12 {
			t.Fatalf("modulator mismatch at sample %d", n)
		}
	}
	for _, bound := range []int{gearLSymSamp, 12 * gearLSymSamp, 66 * gearLSymSamp, 288 * gearLSymSamp} {
		if bound <= 0 || bound >= GearLSamples {
			continue
		}
		// Adjacent samples across a boundary stay within the CPFSK step.
		step := math.Abs(audio[bound] - audio[bound-1])
		if step > 0.35 {
			t.Fatalf("phase discontinuity at sample %d: step %.4f", bound, step)
		}
	}
	if math.Abs(audio[0]) > 1e-12 {
		t.Fatalf("fade-in did not start at 0: %g", audio[0])
	}
}

func TestGearLDataPositionsAndSyncCount(t *testing.T) {
	pos := gearLDataPositions()
	if len(pos) != gearLDataSyms {
		t.Fatalf("data positions %d", len(pos))
	}
	if pos[0] != 12 || pos[len(pos)-1] != 277 {
		t.Fatalf("data span %d..%d", pos[0], pos[len(pos)-1])
	}
	if len(gearLSyncTones()) != gearLSyncSyms {
		t.Fatal("sync count")
	}
}
