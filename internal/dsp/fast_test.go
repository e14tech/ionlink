package dsp

import (
	"math"
	"math/rand"
	"sort"
	"testing"
)

func TestFFTMatchesDFT(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	n := 64
	x := make([]complex128, n)
	for i := range x {
		x[i] = complex(rng.NormFloat64(), rng.NormFloat64())
	}
	got := append([]complex128(nil), x...)
	FFT(got)
	for k := 0; k < n; k++ {
		var want complex128
		for i, v := range x {
			want += v * Expj(-2*math.Pi*float64(k*i)/float64(n))
		}
		if Mag(got[k]-want) > 1e-9 {
			t.Fatalf("bin %d: got %v want %v", k, got[k], want)
		}
	}
}

func TestMedianMatchesSort(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	for _, n := range []int{1, 2, 63, 64, 65, 1000, 1001, 24001} {
		for trial := 0; trial < 3; trial++ {
			x := make([]float64, n)
			for i := range x {
				switch trial {
				case 0:
					x[i] = rng.ExpFloat64()
				case 1:
					x[i] = float64(rng.Intn(4))
				default:
					x[i] = 0
				}
			}
			cp := append([]float64(nil), x...)
			sort.Float64s(cp)
			want := cp[n/2]
			if n%2 == 0 {
				want = 0.5 * (cp[n/2-1] + cp[n/2])
			}
			if got := Median(x); got != want {
				t.Fatalf("n=%d trial=%d: got %g want %g", n, trial, got, want)
			}
		}
	}
}

func TestCZTMatchesDirect(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	x := make([]complex128, 3840)
	for i := range x {
		x[i] = complex(rng.NormFloat64(), rng.NormFloat64())
	}
	fs := 12000.0
	w0 := -2 * math.Pi * 37.5 / fs
	dw := 2 * math.Pi * 0.5 / fs
	got := CZT(x, 241, w0, dw)
	for _, k := range []int{0, 1, 120, 240} {
		var want complex128
		w := w0 + float64(k)*dw
		for i, v := range x {
			want += v * Expj(-w*float64(i))
		}
		if Mag(got[k]-want) > 1e-6*Mag(want)+1e-6 {
			t.Fatalf("k=%d: got %v want %v", k, got[k], want)
		}
	}
}
