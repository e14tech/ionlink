package fec

import (
	"math"
	"math/rand"
	"testing"
)

func TestConvDecodeMAPMatchesViterbiR14(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	for trial := 0; trial < 20; trial++ {
		info := make([]byte, 50)
		for i := range info {
			info[i] = byte(rng.Intn(2))
		}
		coded := ConvEncode(info)
		clean := BitsToLLR(coded, 6)
		got, post := ConvDecodeMAP(clean, 50)
		want := ConvDecode(clean, 50)
		if !bytesEqual(got, want) || !bytesEqual(got, info) {
			t.Fatalf("clean trial %d MAP/Viterbi mismatch", trial)
		}
		checkPostSign(t, coded, post)

		noisy := append([]float64(nil), clean...)
		for i := range noisy {
			noisy[i] += rng.NormFloat64() * 1.5
		}
		got, post = ConvDecodeMAP(noisy, 50)
		want = ConvDecode(noisy, 50)
		if !bytesEqual(got, want) {
			t.Fatalf("noisy trial %d MAP/Viterbi mismatch", trial)
		}
		_ = post
	}
}

func TestConvDecodeMAPMatchesViterbiR12(t *testing.T) {
	rng := rand.New(rand.NewSource(12))
	for trial := 0; trial < 20; trial++ {
		info := make([]byte, 128)
		for i := range info {
			info[i] = byte(rng.Intn(2))
		}
		coded := ConvEncodeR12(info)
		clean := BitsToLLR(coded, 6)
		got, post := ConvDecodeMAPR12(clean, 128)
		want := ConvDecodeR12(clean, 128)
		if !bytesEqual(got, want) || !bytesEqual(got, info) {
			t.Fatalf("clean trial %d MAP/Viterbi mismatch", trial)
		}
		checkPostSign(t, coded, post)

		noisy := append([]float64(nil), clean...)
		for i := range noisy {
			noisy[i] += rng.NormFloat64() * 1.5
		}
		got, _ = ConvDecodeMAPR12(noisy, 128)
		want = ConvDecodeR12(noisy, 128)
		if !bytesEqual(got, want) {
			t.Fatalf("noisy trial %d MAP/Viterbi mismatch", trial)
		}
	}
}

func TestConvDecodeMAPClipsAndTerminates(t *testing.T) {
	info := make([]byte, 50)
	for i := range info {
		info[i] = byte(i % 2)
	}
	coded := ConvEncode(info)
	llr := BitsToLLR(coded, 40)
	_, post := ConvDecodeMAP(llr, 50)
	for i, v := range post {
		if math.Abs(v) > 50+1e-9 {
			t.Fatalf("posterior %d = %g exceeds clip", i, v)
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			t.Fatalf("posterior %d not finite", i)
		}
	}
	checkPostSign(t, coded, post)
}

func checkPostSign(t *testing.T, coded []byte, post []float64) {
	t.Helper()
	if len(post) != len(coded) {
		t.Fatalf("post length %d, want %d", len(post), len(coded))
	}
	for i, b := range coded {
		if b&1 == 0 && post[i] <= 0 {
			t.Fatalf("coded bit %d is 0 but posterior %g", i, post[i])
		}
		if b&1 == 1 && post[i] >= 0 {
			t.Fatalf("coded bit %d is 1 but posterior %g", i, post[i])
		}
	}
}

func TestMaxStarMatchesExact(t *testing.T) {
	for _, pair := range [][2]float64{{0, 0}, {1, 0.5}, {3, -2}, {-4, -4.2}, {10, 9.7}, {20, 0}} {
		got := maxStar(pair[0], pair[1])
		m := pair[0]
		if pair[1] > m {
			m = pair[1]
		}
		d := math.Abs(pair[0] - pair[1])
		want := m + math.Log1p(math.Exp(-d))
		if math.Abs(got-want) > 2e-5 {
			t.Fatalf("maxStar(%g,%g)=%.12g want %.12g", pair[0], pair[1], got, want)
		}
	}
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
