package gearl

import (
	"testing"

	"github.com/e14tech/ionlink/internal/fec"
)

func TestScramblerCheckVector(t *testing.T) {
	bits := scramblerBits(64)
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
	gotBytes := bitsToBytes(bits)
	if !bytesEqual(gotBytes, wantBytes) {
		t.Fatalf("scrambler bytes %x, want %x", gotBytes, wantBytes)
	}
}

func TestCRC32CCheckValue(t *testing.T) {
	got := fec.CRC32C([]byte("123456789"))
	if got != 0xE3069283 {
		t.Fatalf("CRC-32C(123456789) = 0x%08X, want 0xE3069283", got)
	}
}

func TestPunctureList(t *testing.T) {
	if CodedBits != 1155 {
		t.Fatalf("coded bits %d, want 1155", CodedBits)
	}
	kept := 0
	for i := 0; i < MotherBits; i++ {
		if codedKept[i] {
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
	got := PuncturedPositions()
	if len(got) != 21 {
		t.Fatalf("punctured count %d, want 21", len(got))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("punctured[%d] = %d, want %d", i, got[i], want[i])
		}
	}
	keepG12 := [G12Bits]bool{}
	for j := 0; j < KeptG12Bits; j++ {
		pos := (j*G12Bits + MotherSteps) / KeptG12Bits
		if pos < 0 || pos >= G12Bits {
			t.Fatalf("keep pos %d out of range", pos)
		}
		keepG12[pos] = true
	}
	nKeep := 0
	var punc []int
	for pos := 0; pos < G12Bits; pos++ {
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

func TestPackUnpackRoundTrip(t *testing.T) {
	pay := []byte{1, 2, 3, 4, 5}
	h := Header{Comp: true, Type: DataType, Session: 0xA5, Seq: 0x3C, Length: len(pay)}
	block, err := PackBlock(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	if len(block) != BlockBytes {
		t.Fatalf("block %d", len(block))
	}
	u := unpackBlock(block)
	if !u.ok || u.reserved || !bytesEqual(u.payload, pay) {
		t.Fatalf("unpack %+v", u)
	}
	if !u.header.Comp || u.header.Session != 0xA5 || u.header.Seq != 0x3C {
		t.Fatalf("header %+v", u.header)
	}
}

func TestReservedAndBadLength(t *testing.T) {
	pay := []byte{9}
	h := Header{Type: DataType, Session: 1, Seq: 2, Length: 1}
	block, err := PackBlock(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	block[0] = 0x02
	crc := fec.CRC32C(block[:6])
	block[6] = byte(crc >> 24)
	block[7] = byte(crc >> 16)
	block[8] = byte(crc >> 8)
	block[9] = byte(crc)
	u := unpackBlock(block)
	if !u.ok || !u.reserved || u.payload != nil {
		t.Fatalf("reserved unpack %+v", u)
	}

	block, err = PackBlock(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	block[3] = 28
	u = unpackBlock(block)
	if u.ok {
		t.Fatal("length 28 should fail CRC path")
	}
}
