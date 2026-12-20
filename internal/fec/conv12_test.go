package fec

import "testing"

func TestConvR12RoundTrip(t *testing.T) {
	info := make([]byte, 64)
	for i := range info {
		info[i] = byte((i * 3) % 2)
	}
	coded := ConvEncodeR12(info)
	if len(coded) != 140 {
		t.Fatalf("coded bits %d, want 140", len(coded))
	}
	llr := BitsToLLR(coded, 6)
	got := ConvDecodeR12(llr, 64)
	for i := range info {
		if got[i] != info[i] {
			t.Fatalf("bit %d", i)
		}
	}
}
