package fec

import (
	"math/rand"
	"testing"
)

func TestChaseCombiningHARQ(t *testing.T) {
	c := ShortCode()
	info := make([]byte, c.K)
	for i := range info {
		info[i] = byte(i % 2)
	}
	cw := c.Encode(info)
	rng := rand.New(rand.NewSource(1))
	mk := func() []float64 {
		llr := make([]float64, c.N)
		for i, b := range cw {
			x := 1.0
			if b == 1 {
				x = -1
			}
			// Strong noise so a single pass fails.
			y := x + rng.NormFloat64()*1.05
			llr[i] = 2 * y / (1.05 * 1.05)
		}
		return llr
	}
	a := mk()
	_, ok1 := c.Decode(a, 30)
	b := mk()
	_, ok2 := c.Decode(b, 30)
	var h HARQBuffer
	h.Combine(a)
	comb := h.Combine(b)
	got, ok3 := c.Decode(comb, 40)
	match := true
	for i := range info {
		if got[i] != info[i] {
			match = false
			break
		}
	}
	t.Logf("pass1=%v pass2=%v combined=%v match=%v", ok1, ok2, ok3, match)
	if ok1 {
		t.Fatal("expected pass 1 to fail")
	}
	if !ok3 || !match {
		t.Fatal("expected combined decode to succeed")
	}
}
