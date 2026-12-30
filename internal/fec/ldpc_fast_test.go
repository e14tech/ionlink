package fec

import (
	"bytes"
	"math"
	"math/rand"
	"sync"
	"testing"
)

func TestDecodeMatchesRef(t *testing.T) {
	for _, c := range []*Code{ShortCode(), LongCode()} {
		n, good, fail, diff := 0, 0, 0, 0
		check := func(llr []float64, maxIter int) {
			t.Helper()
			wantInfo, wantOK := c.decodeRef(llr, maxIter)
			gotInfo, gotOK := c.Decode(llr, maxIter)
			n++
			if wantOK {
				good++
			} else {
				fail++
			}
			if gotOK != wantOK || !bytes.Equal(gotInfo, wantInfo) {
				diff++
				if diff <= 3 {
					t.Errorf("N=%d maxIter=%d: Decode ok=%v ref ok=%v bits equal=%v",
						c.N, maxIter, gotOK, wantOK, bytes.Equal(gotInfo, wantInfo))
				}
			}
			if len(gotInfo) != c.K {
				t.Errorf("N=%d: Decode returned %d bits, want %d", c.N, len(gotInfo), c.K)
			}
		}

		r := rand.New(rand.NewSource(7))
		iters := []int{0, 10, 25, 40, 100}

		// Clean and low-noise words so successful decodes are well represented.
		for w := 0; w < 40; w++ {
			u := randomInfo(r, c.K)
			cw := c.Encode(u)
			check(BitsToLLR(cw, 6), 40)
			check(awgnLLR(r, cw, 0.3, false), 40)
			tx := c.Puncture(cw, true)
			check(c.DepunctureLLR(BitsToLLR(tx, 6), true), 40)
		}

		// Draft-style AWGN words, with puncturing chosen independently of maxIter
		// so every puncture/iteration combination occurs. Extra words sit near
		// the decoding threshold (0.7-0.9).
		type awgnCase struct {
			sigma float64
			words int
		}
		awgn := []awgnCase{
			{0.3, 8},
			{0.7, 16},
			{0.75, 16},
			{0.8, 16},
			{0.85, 16},
			{0.9, 16},
			{1.0, 8},
			{1.1, 8},
			{1.3, 8},
			{2, 8},
			{1e9, 8}, // all-zero / erasure input
		}
		k := 0
		for _, ac := range awgn {
			for w := 0; w < ac.words; w++ {
				u := randomInfo(r, c.K)
				cw := c.Encode(u)
				for _, punct := range []bool{false, true} {
					llr := awgnLLR(r, cw, ac.sigma, punct)
					check(llr, iters[k%len(iters)])
					k++
				}
			}
		}

		// Rate 3/4: puncture the codeword, add noise on transmitted bits only,
		// then DepunctureLLR so unsent parity positions are exactly 0.
		for _, sigma := range []float64{0.3, 0.7, 0.8, 0.9, 1.1, 2} {
			words := 6
			if sigma >= 0.7 && sigma <= 0.9 {
				words = 10
			}
			for w := 0; w < words; w++ {
				u := randomInfo(r, c.K)
				cw := c.Encode(u)
				tx := c.Puncture(cw, true)
				txLLR := make([]float64, len(tx))
				for i, b := range tx {
					x := 1 - 2*float64(b)
					txLLR[i] = 2 * (x + r.NormFloat64()*sigma) / (sigma * sigma)
				}
				mother := c.DepunctureLLR(txLLR, true)
				for i := c.K + c.M/3; i < c.N; i++ {
					if mother[i] != 0 {
						t.Fatalf("N=%d rate 3/4 depuncture: mother[%d]=%g, want 0", c.N, i, mother[i])
					}
				}
				check(mother, iters[w%len(iters)])
			}
		}

		// Tie-heavy inputs: LLRs from a small set that includes 0.
		tieVals := []float64{0, 1, -1, 2, -2, 0.5, -0.5}
		for w := 0; w < 40; w++ {
			llr := make([]float64, c.N)
			for i := range llr {
				llr[i] = tieVals[r.Intn(len(tieVals))]
			}
			check(llr, iters[w%len(iters)])
		}

		// Non-finite values and negative zero, mixed into otherwise ordinary LLRs.
		specials := []float64{math.Inf(1), math.Inf(-1), math.NaN(), math.Copysign(0, -1)}
		for w := 0; w < 24; w++ {
			u := randomInfo(r, c.K)
			cw := c.Encode(u)
			llr := awgnLLR(r, cw, 0.8, w%2 == 0)
			for s, v := range specials {
				llr[(w*17+s*13)%c.N] = v
			}
			if w%3 == 0 {
				for i := 0; i < c.N; i += 11 {
					llr[i] = specials[i%len(specials)]
				}
			}
			check(llr, iters[w%len(iters)])
		}

		// Unusual maxIter values, including the defaulting path.
		for w := 0; w < 16; w++ {
			u := randomInfo(r, c.K)
			cw := c.Encode(u)
			sigma := []float64{0.3, 0.8, 1.3, 2}[w%4]
			llr := awgnLLR(r, cw, sigma, w%2 == 0)
			check(llr, -1)
			check(llr, 1)
		}

		// Longer llr: extra values must be ignored, matching decodeRef.
		{
			u := randomInfo(r, c.K)
			cw := c.Encode(u)
			llr := awgnLLR(r, cw, 0.8, false)
			long := append(append([]float64(nil), llr...), 99, -99, math.NaN())
			check(long, 25)
		}

		t.Logf("N=%d K=%d: %d words, %d decoded, %d failed, %d differ", c.N, c.K, n, good, fail, diff)
		if diff != 0 {
			t.Fatalf("N=%d: %d/%d Decode results differed from decodeRef", c.N, diff, n)
		}
		if good*4 < n || fail*4 < n {
			t.Fatalf("N=%d: need at least 25%% successful and 25%% failed decodes, got %d decoded and %d failed of %d",
				c.N, good, fail, n)
		}
	}
}

func TestDecodeConcurrent(t *testing.T) {
	codes := []*Code{ShortCode(), LongCode(), newQC(24, 12, 24), newQC(48, 12, 24)}
	r := rand.New(rand.NewSource(11))
	type job struct {
		c    *Code
		llr  []float64
		iter int
		info []byte
		ok   bool
	}
	var jobs []job
	for _, c := range codes {
		for w := 0; w < 8; w++ {
			u := randomInfo(r, c.K)
			cw := c.Encode(u)
			sigma := []float64{0.3, 0.8, 1.2}[w%3]
			llr := awgnLLR(r, cw, sigma, w%2 == 0)
			iter := []int{0, 10, 40, 100}[w%4]
			info, ok := c.decodeRef(llr, iter)
			jobs = append(jobs, job{c: c, llr: llr, iter: iter, info: info, ok: ok})
		}
	}

	const goroutines = 8
	var wg sync.WaitGroup
	errCh := make(chan string, goroutines)
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(g int) {
			defer wg.Done()
			for i := g; i < len(jobs); i += goroutines {
				j := jobs[i]
				info, ok := j.c.Decode(j.llr, j.iter)
				if ok != j.ok || !bytes.Equal(info, j.info) {
					errCh <- "concurrent Decode differed from decodeRef"
					return
				}
			}
			// Also hammer the shared ShortCode/LongCode tables after they exist.
			for _, c := range []*Code{ShortCode(), LongCode()} {
				llr := jobs[g%len(jobs)].llr
				if len(llr) != c.N {
					llr = make([]float64, c.N)
				}
				_, _ = c.Decode(llr, 10)
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for msg := range errCh {
		t.Fatal(msg)
	}
}

func TestDecodeShortLLRPanics(t *testing.T) {
	c := ShortCode()
	llr := make([]float64, c.N-1)
	assertPanics(t, func() { c.decodeRef(llr, 1) })
	assertPanics(t, func() { c.Decode(llr, 1) })
}

func randomInfo(r *rand.Rand, k int) []byte {
	u := make([]byte, k)
	for i := range u {
		u[i] = byte(r.Intn(2))
	}
	return u
}

func awgnLLR(r *rand.Rand, cw []byte, sigma float64, punct bool) []float64 {
	llr := make([]float64, len(cw))
	for i := range llr {
		x := 1 - 2*float64(cw[i])
		s := sigma
		if sigma > 1e6 {
			x = 0
			s = 1
		}
		llr[i] = 2 * (x + r.NormFloat64()*s) / (s * s)
		if punct && i%4 == 3 {
			llr[i] = 0
		}
	}
	return llr
}

func assertPanics(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on short llr")
		}
	}()
	fn()
}

func BenchmarkDecodeShort(b *testing.B) {
	benchmarkDecode(b, ShortCode())
}

func BenchmarkDecodeLong(b *testing.B) {
	benchmarkDecode(b, LongCode())
}

func BenchmarkDecodeRefShort(b *testing.B) {
	benchmarkDecodeRef(b, ShortCode())
}

func BenchmarkDecodeRefLong(b *testing.B) {
	benchmarkDecodeRef(b, LongCode())
}

func benchmarkDecode(b *testing.B, c *Code) {
	llr := benchLLR(c)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Decode(llr, 40)
	}
}

func benchmarkDecodeRef(b *testing.B, c *Code) {
	llr := benchLLR(c)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.decodeRef(llr, 40)
	}
}

func benchLLR(c *Code) []float64 {
	r := rand.New(rand.NewSource(1))
	u := randomInfo(r, c.K)
	cw := c.Encode(u)
	// Strong noise so the decoder runs all 40 rounds.
	return awgnLLR(r, cw, 2, false)
}
