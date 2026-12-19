package fec

import "testing"

func TestLDPCRoundTripRates(t *testing.T) {
	for _, n := range []int{576, 1152} {
		c := CodeForN(n)
		info := make([]byte, c.K)
		for i := range info {
			info[i] = byte((i * 5) % 2)
		}
		cw := c.Encode(info)
		if !c.SyndromeOK(cw) {
			t.Fatalf("N=%d syndrome", n)
		}
		for _, rate34 := range []bool{false, true} {
			tx := c.Puncture(cw, rate34)
			llr := BitsToLLR(tx, 6)
			dep := c.DepunctureLLR(llr, rate34)
			got, ok := c.Decode(dep, 30)
			if !ok {
				t.Fatalf("N=%d rate34=%v decode failed", n, rate34)
			}
			for i := range info {
				if got[i] != info[i] {
					t.Fatalf("N=%d rate34=%v bit %d", n, rate34, i)
				}
			}
		}
	}
}

func TestCRC32CAndInterleaver(t *testing.T) {
	msg := []byte("ionlink")
	framed := AppendCRC32C(msg)
	if !CheckCRC32C(framed) {
		t.Fatal("crc check")
	}
	framed[0] ^= 1
	if CheckCRC32C(framed) {
		t.Fatal("crc should fail")
	}
	bits := BytesToBits([]byte{0xA5, 0x3C, 0x11})
	ilv := Interleave(bits, 5)
	back := Deinterleave(ilv, 5, len(bits))
	for i := range bits {
		if back[i] != bits[i] {
			t.Fatalf("interleaver bit %d", i)
		}
	}
}

func TestConvControlFEC(t *testing.T) {
	bits := make([]byte, 64)
	for i := range bits {
		bits[i] = byte((i * 3) % 2)
	}
	coded := ConvEncode(bits)
	if len(coded) != 280 {
		t.Fatalf("coded len %d", len(coded))
	}
	got := ConvDecode(BitsToLLR(coded, 4), 64)
	for i := range bits {
		if got[i] != bits[i] {
			t.Fatalf("conv bit %d", i)
		}
	}
}
