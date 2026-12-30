package phy

import (
	"math"
	"testing"
)

func TestGearLCoarseCZTBinsExact(t *testing.T) {
	b := gearLNewSpecBank()
	if b.czt.l != 2048 {
		t.Fatalf("CZT FFT size %d, want 2048", b.czt.l)
	}
	if math.Abs(mfskGearL.cztDFHz-0.625) > 1e-12 || math.Abs(gearLCztDFHz-0.625) > 1e-12 {
		t.Fatalf("czt step mfsk=%.4f gearL=%.4f, want 0.625", mfskGearL.cztDFHz, gearLCztDFHz)
	}
	for ci, cfo := range b.cfos {
		for k := 0; k < b.p.nTones; k++ {
			f := mfskToneHz(b.p, k, cfo)
			idx := b.idx[ci*b.p.nTones+k]
			recon := b.f0 + float64(idx)*0.625
			if math.Abs(f-recon) >= 1e-9 {
				t.Fatalf("cfo %.2f tone %d: f=%.12f idx=%d recon=%.12f", cfo, k, f, idx, recon)
			}
		}
	}
}

func TestGearLSilentSyncScoreZero(t *testing.T) {
	samples := make([]float64, GearLSamples)
	cfos := gearLCfoGrid(gearLCoarseCFOStep)
	sp := gearLBuildSpectro(samples, gearLCoarseHop, cfos)
	sc := gearLSyncScore(sp, 0, 0)
	if sc != 0 {
		t.Fatalf("silent sync score %.5f, want 0", sc)
	}
}

func TestDetectGearLChunkBoundary(t *testing.T) {
	pay := gearLTestPayload(4, 21)
	h := gearLTestHeader(3, 1, 4)
	audio, err := ModulateGearL(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	n := 45 * gearLSampleRate
	for _, start := range []int{20 * gearLSampleRate, 20*gearLSampleRate - 16} {
		buf := make([]float64, n)
		copy(buf[start:], audio)
		dets := DetectGearL(buf)
		var hit *GearLDetection
		near := 0
		minDist := gearLNmsSymbols * gearLSymSamp
		for i := range dets {
			if gearLAbsInt(dets[i].Start-start) <= 8 {
				near++
				hit = &dets[i]
			}
		}
		if hit == nil {
			t.Fatalf("start %d: frame not found in %+v", start, dets)
		}
		if near != 1 {
			t.Fatalf("start %d: %d duplicate detections near the frame: %+v", start, near, dets)
		}
		if math.Abs(hit.FreqHz) > 1.5 {
			t.Fatalf("start %d: CFO %.2f", start, hit.FreqHz)
		}
		for i := 0; i < len(dets); i++ {
			for j := i + 1; j < len(dets); j++ {
				if gearLAbsInt(dets[i].Start-dets[j].Start) <= minDist {
					t.Fatalf("start %d: duplicate detections %+v", start, dets)
				}
			}
		}
	}
}
