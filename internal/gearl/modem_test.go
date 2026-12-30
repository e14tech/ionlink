package gearl

import (
	"math"
	"testing"
)

func TestModulatorFixedTonesAndPhase(t *testing.T) {
	pay := []byte{0x11, 0x22, 0x33, 0x44}
	h := Header{Type: DataType, Session: 0x5A, Seq: 0x17, Length: len(pay)}
	ch, err := EncodeChain(h, pay)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Tones) != TotalSyms {
		t.Fatalf("tones %d, want %d", len(ch.Tones), TotalSyms)
	}
	sync := SyncTones()
	i := 0
	for g := 0; g < 5; g++ {
		for k := 0; k < syncGroupLen[g]; k++ {
			pos := syncGroupPos[g] + k
			if ch.Tones[pos] != sync[i] {
				t.Fatalf("sync tone at %d = %d, want %d", pos, ch.Tones[pos], sync[i])
			}
			i++
		}
	}
	wantData := map[int]int{
		12:  2,
		13:  6,
		65:  15,
		78:  28,
		138: 2,
		151: 11,
	}
	for pos, tone := range wantData {
		if ch.Tones[pos] != tone {
			t.Fatalf("encoded data tone at %d = %d, want %d", pos, ch.Tones[pos], tone)
		}
	}
	audio := ModulateTones(ch.Tones, 0)
	if len(audio) != Samples {
		t.Fatalf("samples %d, want %d", len(audio), Samples)
	}
	raw := DemodSymbolEnergiesRaw(audio, 0, TotalSyms, 0)
	hard := HardTones(raw)
	for pos, tone := range wantData {
		if hard[pos] != tone {
			t.Fatalf("data tone at %d demod %d, want %d", pos, hard[pos], tone)
		}
	}
	for _, pos := range []int{0, 11, 66, 139, 212, 278, 288} {
		if hard[pos] != ch.Tones[pos] {
			t.Fatalf("tone at %d demod %d, want %d", pos, hard[pos], ch.Tones[pos])
		}
	}

	// Continuous phase: reconstruct every sample from the tone sequence.
	phase := 0.0
	recon := make([]float64, Samples)
	for n := 0; n < Samples; n++ {
		f := instFreq(ch.Tones, n, 0)
		recon[n] = fadeGain(n, Samples) * PeakAmp * math.Sin(phase)
		phase += 2 * math.Pi * f / float64(SampleRate)
	}
	for n := 0; n < Samples; n++ {
		if math.Abs(recon[n]-audio[n]) > 1e-12 {
			t.Fatalf("modulator mismatch at sample %d", n)
		}
	}
	for _, bound := range []int{SymSamp, 12 * SymSamp, 66 * SymSamp, 288 * SymSamp} {
		if bound <= 0 || bound >= Samples {
			continue
		}
		// Adjacent samples across a boundary stay within the CPFSK step.
		step := math.Abs(audio[bound] - audio[bound-1])
		if step > 0.35 {
			t.Fatalf("phase discontinuity at sample %d: step %.4f", bound, step)
		}
	}
	if math.Abs(audio[0]) > 1e-12 {
		t.Fatalf("fade-in did not start at 0: %g", audio[0])
	}
}

func TestDataPositionsAndSyncCount(t *testing.T) {
	pos := DataPositions()
	if len(pos) != DataSyms {
		t.Fatalf("data positions %d", len(pos))
	}
	if pos[0] != 12 || pos[len(pos)-1] != 277 {
		t.Fatalf("data span %d..%d", pos[0], pos[len(pos)-1])
	}
	if len(SyncTones()) != SyncSyms {
		t.Fatal("sync count")
	}
}
