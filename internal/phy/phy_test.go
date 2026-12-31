package phy

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

func TestAllGearsWAVLoopbackAndPAPR(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("IonLink WAV loopback")
	for _, gear := range []int{1, 2, 3, 5, 6, 7, 8, 9, 10} {
		frame := EncodeDataFrame(gear, DataHeader{Type: proto.FrameDATA, Session: 3, Seq: 2}, payload)
		path := filepath.Join(dir, "g.wav")
		if err := dsp.WriteWAV(path, frame); err != nil {
			t.Fatal(err)
		}
		samples, sr, err := dsp.ReadWAV(path)
		if err != nil {
			t.Fatal(err)
		}
		if sr != proto.SampleRate {
			t.Fatalf("sr %d", sr)
		}
		r := sync.Detect(samples, 0.15)
		if !r.Found {
			t.Fatalf("gear %d preamble", gear)
		}
		dec := DecodeDataFrame(samples[r.Offset:], gear, nil)
		if !dec.OK || string(dec.Payload) != string(payload) {
			t.Fatalf("gear %d decode ok=%v payload=%q", gear, dec.OK, dec.Payload)
		}
		if gear > 0 {
			papr := PAPROf(frame)
			if papr > 7.5 {
				t.Fatalf("gear %d PAPR %.2f > 7.5", gear, papr)
			}
		}
	}
}

func TestOFDMSpectralMask(t *testing.T) {
	payload := []byte("IonLink WAV loopback")
	for _, gear := range []int{2, 3, 5, 6, 7, 8, 9, 10} {
		frame := EncodeDataFrame(gear, DataHeader{Type: proto.FrameDATA, Session: 3, Seq: 2}, payload)
		body := frame[proto.ChirpSamples:]
		if papr := dsp.PAPR(body); papr > 7.5 {
			t.Fatalf("gear %d PAPR %.2f > 7.5", gear, papr)
		}
		oob := outOfBandDBc(body, gear)
		if oob > -50 {
			t.Fatalf("gear %d out-of-band %.1f dBc, want <= -50 dBc", gear, oob)
		}
	}
}

// outOfBandDBc returns the strongest spectral component at least one
// subcarrier outside the occupied OFDM edges, relative to the in-band peak.
func outOfBandDBc(x []float64, gear int) float64 {
	mode := ModeForGear(gear)
	nfft := 8192
	for nfft > len(x) && nfft > 1024 {
		nfft /= 2
	}
	win := make([]float64, nfft)
	for i := 0; i < nfft; i++ {
		p := 2 * math.Pi * float64(i) / float64(nfft-1)
		win[i] = 0.35875 - 0.48829*math.Cos(p) + 0.14128*math.Cos(2*p) - 0.01168*math.Cos(3*p)
	}
	acc := make([]float64, nfft/2+1)
	hops := 0
	step := nfft / 2
	if step < 1 {
		step = 1
	}
	for off := 0; off+nfft <= len(x); off += step {
		buf := make([]complex128, nfft)
		for i := 0; i < nfft; i++ {
			buf[i] = complex(x[off+i]*win[i], 0)
		}
		dsp.FFT(buf)
		for k := 0; k <= nfft/2; k++ {
			acc[k] += dsp.Mag2(buf[k])
		}
		hops++
	}
	if hops == 0 {
		return 0
	}
	binHz := float64(proto.SampleRate) / float64(nfft)
	df := float64(proto.SampleRate) / float64(proto.FFTSize)
	lo := float64(mode.BinLo) * df
	hi := float64(mode.BinHi) * df
	var inPeak, outPeak float64
	for k := 1; k <= nfft/2; k++ {
		f := float64(k) * binHz
		p := acc[k] / float64(hops)
		if f >= lo-df && f <= hi+df {
			if p > inPeak {
				inPeak = p
			}
			continue
		}
		if f > 200 && f < 4000 && p > outPeak {
			outPeak = p
		}
	}
	if inPeak <= 0 || outPeak <= 0 {
		return -200
	}
	return 10 * math.Log10(outPeak/inPeak)
}

func TestControlFrameRoundTrip(t *testing.T) {
	in := ControlFrame{Type: proto.FrameNAK, Session: 11, Seq: 4, SNR: 3, Gear: 3}
	wav := EncodeControl(in)
	ms := float64(len(wav)) * 1000 / float64(proto.SampleRate)
	if ms < 1300 || ms > 1400 {
		t.Fatalf("control frame %.1f ms, want ~1333 ms", ms)
	}
	got, ok := DecodeControl(wav)
	if !ok {
		t.Fatal("control decode")
	}
	if got.Type != in.Type || got.Session != in.Session || got.Gear != in.Gear {
		t.Fatalf("got %+v", got)
	}
}

func TestGearCFORecovery(t *testing.T) {
	payload := []byte("cfo")
	for _, gear := range []int{1, 3, 6, 9, 10} {
		frame := EncodeDataFrame(gear, DataHeader{Type: proto.FrameDATA, Session: 1, Seq: 1}, payload)
		shifted := sync.ApplyCFOCorrection(frame, -150)
		r := sync.Detect(shifted, 0.12)
		if !r.Found {
			t.Fatalf("gear %d detect", gear)
		}
		corr := sync.ApplyCFOCorrection(shifted[r.Offset:], r.CFOHz)
		dec := DecodeDataFrame(corr, gear, nil)
		if !dec.OK || string(dec.Payload) != string(payload) {
			t.Fatalf("gear %d cfo decode failed est %.2f", gear, r.CFOHz)
		}
	}
}
