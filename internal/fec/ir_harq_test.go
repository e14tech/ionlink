package fec

import (
	"math/rand"
	"testing"
)

func TestIRHARQImprovesOverChase(t *testing.T) {
	c := LongCode()
	info := make([]byte, c.K)
	for i := range info {
		info[i] = byte((i * 7) % 2)
	}
	cw := c.Encode(info)
	const trials = 80
	chaseOK, irOK := 0, 0
	chasePass, irPass := 0, 0

	for seed := int64(1); seed <= trials; seed++ {
		rng := rand.New(rand.NewSource(seed))
		obs := func(rv int, sigma float64) []float64 {
			tx := c.PunctureRV(cw, true, rv)
			llr := make([]float64, len(tx))
			for i, b := range tx {
				x := 1.0
				if b == 1 {
					x = -1
				}
				y := x + rng.NormFloat64()*sigma
				llr[i] = 2 * y / (sigma * sigma)
			}
			return llr
		}
		// SNR chosen so a single R=3/4 observation usually fails.
		sigma := 0.78
		a0 := obs(0, sigma)
		_, okA := c.Decode(c.MapRVLLR(a0, true, 0), 30)
		if !okA {
			chasePass++
			irPass++
		}

		// Chase: second observation is another RV0 copy.
		b0 := obs(0, sigma)
		var chase HARQBuffer
		chase.CombineMother(c.MapRVLLR(a0, true, 0))
		combChase := chase.CombineMother(c.MapRVLLR(b0, true, 0))
		gotC, okC := c.Decode(combChase, 40)

		// IR: second observation is RV1 (remaining parity + systematic prefix).
		b1 := obs(1, sigma)
		var ir HARQBuffer
		ir.CombineMother(c.MapRVLLR(a0, true, 0))
		combIR := ir.CombineMother(c.MapRVLLR(b1, true, 1))
		gotI, okI := c.Decode(combIR, 40)

		matchC, matchI := true, true
		for i := range info {
			if gotC[i] != info[i] {
				matchC = false
			}
			if gotI[i] != info[i] {
				matchI = false
			}
		}
		if okC && matchC {
			chaseOK++
		}
		if okI && matchI {
			irOK++
		}
	}
	t.Logf("trials=%d first-fail chase=%d/%d ir=%d/%d", trials, chaseOK, trials, irOK, trials)
	if irOK <= chaseOK {
		t.Fatalf("IR-HARQ should beat Chase combining: ir=%d chase=%d", irOK, chaseOK)
	}
	if irOK < trials*3/4 {
		t.Fatalf("IR-HARQ recovered only %d/%d", irOK, trials)
	}
}

func TestRVIndexCoversMother(t *testing.T) {
	c := LongCode()
	seen := make([]bool, c.N)
	for _, rv := range []int{0, 1} {
		for _, p := range c.RVIndex(true, rv) {
			seen[p] = true
		}
	}
	for i, ok := range seen {
		if !ok {
			t.Fatalf("mother bit %d not covered by RV0+RV1", i)
		}
	}
}
