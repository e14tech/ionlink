package dsp

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestFFTRoundTrip(t *testing.T) {
	for _, n := range []int{256, 1024} {
		x := make([]complex128, n)
		orig := make([]complex128, n)
		for i := 0; i < n; i++ {
			x[i] = complex(math.Sin(float64(i)*0.1), math.Cos(float64(i)*0.07))
			orig[i] = x[i]
		}
		FFT(x)
		IFFT(x)
		var err float64
		for i := 0; i < n; i++ {
			d := x[i] - orig[i]
			err += Mag2(d)
		}
		if err > 1e-18 {
			t.Fatalf("n=%d roundtrip err %g", n, err)
		}
	}
}

func TestWAVRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "t.wav")
	in := make([]float64, 1200)
	for i := range in {
		in[i] = 0.3 * math.Sin(2*math.Pi*1500*float64(i)/12000)
	}
	if err := WriteWAV(path, in); err != nil {
		t.Fatal(err)
	}
	out, sr, err := ReadWAV(path)
	if err != nil {
		t.Fatal(err)
	}
	if sr != 12000 {
		t.Fatalf("sample rate %d", sr)
	}
	if len(out) != len(in) {
		t.Fatalf("len %d", len(out))
	}
	var maxd float64
	for i := range in {
		d := math.Abs(in[i] - out[i])
		if d > maxd {
			maxd = d
		}
	}
	if maxd > 2.0/32767 {
		t.Fatalf("wav max diff %g", maxd)
	}
	_ = os.Remove(path)
}

func TestPAPRAndRMS(t *testing.T) {
	x := []float64{1, -1, 1, -1}
	if math.Abs(RMS(x)-1) > 1e-12 {
		t.Fatalf("rms %g", RMS(x))
	}
	if PAPR(x) > 0.01 {
		t.Fatalf("constant-envelope PAPR %g", PAPR(x))
	}
}
