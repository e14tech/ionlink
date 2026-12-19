package fec

import "testing"

func TestConvDecodeUsesZeroTailState(t *testing.T) {
	bits := make([]byte, 64)
	for i := range bits {
		bits[i] = byte((i * 7) % 2)
	}
	coded := ConvEncode(bits)
	llr := BitsToLLR(coded, 5)
	// Corrupt the last few coded bits so a free ending-state search can
	// prefer a non-zero state. Tail termination must still recover info.
	for i := len(llr) - 8; i < len(llr); i++ {
		llr[i] *= -0.4
	}
	got := ConvDecode(llr, 64)
	for i := range bits {
		if got[i] != bits[i] {
			t.Fatalf("tail-terminated decode bit %d", i)
		}
	}
}

func TestConvDecodeCleanTail(t *testing.T) {
	bits := make([]byte, 64)
	for i := range bits {
		bits[i] = byte(i % 2)
	}
	got := ConvDecode(BitsToLLR(ConvEncode(bits), 4), 64)
	for i := range bits {
		if got[i] != bits[i] {
			t.Fatalf("bit %d", i)
		}
	}
}
