package arq

import (
	"math/rand"
	"testing"

	"github.com/e14tech/ionlink/internal/sync"
)

func TestPushRXLiveAudioChunksNoPanic(t *testing.T) {
	eng := New(Config{MyCall: "NOCALL", Bandwidth: 2300, Listen: true, NoCompress: true})
	rng := rand.New(rand.NewSource(19))

	defer func() {
		if rec := recover(); rec != nil {
			t.Fatalf("PushRX panicked: %v", rec)
		}
	}()

	// 30 ms live-audio reads, matching DefaultPeriodMs at 12 kHz.
	for i := 0; i < 40; i++ {
		chunk := make([]float64, 360)
		for j := range chunk {
			chunk[j] = rng.NormFloat64() * 0.08
		}
		if i == 12 {
			chunk[len(chunk)-1] = 0.9
		}
		eng.PushRX(chunk)
	}

	// Single 9120-sample buffer: the length that crashed live capture.
	live := make([]float64, 9120)
	for i := range live {
		live[i] = rng.NormFloat64() * 0.08
	}
	up := sync.UpChirp(0.4)
	copy(live[8440:], up)
	eng.PushRX(live)

	pre := sync.Preamble(0.25)
	tail := make([]float64, 4096)
	copy(tail[len(tail)-len(pre):], pre)
	eng.PushRX(tail)
}
