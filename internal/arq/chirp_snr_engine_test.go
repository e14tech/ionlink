package arq

import (
	"math/rand"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
	syncx "github.com/e14tech/ionlink/internal/sync"
)

func feedChunks(e *Engine, now *time.Time, audio []float64) {
	for off := 0; off < len(audio); off += 360 {
		end := off + 360
		if end > len(audio) {
			end = len(audio)
		}
		e.PushRX(audio[off:end])
		if now != nil {
			*now = now.Add(30 * time.Millisecond)
		}
	}
}

func TestChirpPreRollKeeps120ms(t *testing.T) {
	if chirpPreRollSamples != 1440 {
		t.Fatalf("pre-roll %d, want 1440", chirpPreRollSamples)
	}
	now := time.Unix(1000, 0)
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 500, Listen: true, StartGear: 1, Session: 9, LiveTiming: true, Now: func() time.Time { return now }, NoCompress: true})
	e.state, e.session = StateConnected, 9
	e.gear, e.txGear = 1, 1
	e.setTurn(turnListener)
	frame := phy.EncodeDataFrame(1, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1}, []byte("snr"))
	lead := make([]float64, chirpPreRollSamples)
	for i := range lead {
		lead[i] = 0.02 * float64((i%5)-2)
	}
	audio := append(append([]float64(nil), lead...), frame...)
	audio = append(audio, make([]float64, proto.SampleRate/5)...)
	locked := false
	lockOff := 0
	for off := 0; off < len(audio); off += 360 {
		end := off + 360
		if end > len(audio) {
			end = len(audio)
		}
		e.PushRX(audio[off:end])
		now = now.Add(30 * time.Millisecond)
		if e.rxLockChirp {
			locked = true
			lockOff = e.rxLockOff
		}
		if e.RxAvailable() > 0 {
			break
		}
	}
	if !locked {
		t.Fatal("engine never locked the data chirp")
	}
	if lockOff < chirpPreRollSamples-16 {
		t.Fatalf("lock offset %d, want the 120 ms pre-roll kept before the chirp", lockOff)
	}
	if !e.snrValid {
		t.Fatal("engine SNR stayed invalid after a chirp with 120 ms pre-roll")
	}
	if e.RxAvailable() == 0 {
		t.Fatal("data frame with 120 ms pre-roll was not delivered")
	}
}

func TestInvalidSNRKeepsPreviousAndGear(t *testing.T) {
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, StartGear: 5, Session: 9})
	e.snr, e.snrValid, e.gear = 12, true, 5
	e.applyChirpSNR(syncx.Result{Found: true, SNRDb: -30, SNRValid: false})
	if e.snr != 12 || !e.snrValid {
		t.Fatalf("invalid SNR replaced previous: snr=%.1f valid=%v", e.snr, e.snrValid)
	}
	e.snrValid = false
	e.snr = 0
	g := e.gear
	e.applyChirpSNR(syncx.Result{Found: true, SNRDb: -30, SNRValid: false})
	if e.recommendGear() != g {
		t.Fatalf("unknown SNR changed gear choice to %d", e.recommendGear())
	}
}

func TestBurstUsesSavedPreBurstNoise(t *testing.T) {
	now := time.Unix(1000, 0)
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 3, Session: 9, LiveTiming: true, Now: func() time.Time { return now }, NoCompress: true})
	e.state, e.session = StateConnected, 9
	e.gear, e.txGear = 3, 3
	e.setTurn(turnListener)
	f1 := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1, FramesLeft: 1}, []byte("one"))
	f2 := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 2, FramesLeft: 0}, []byte("two"))
	lead := make([]float64, chirpPreRollSamples)
	for i := range lead {
		lead[i] = 0.02 * float64((i%5)-2)
	}
	audio := append(append(append([]float64(nil), lead...), f1...), f2...)
	audio = append(audio, make([]float64, proto.SampleRate/2)...)
	saved := false
	for off := 0; off < len(audio); off += 360 {
		end := off + 360
		if end > len(audio) {
			end = len(audio)
		}
		e.PushRX(audio[off:end])
		now = now.Add(30 * time.Millisecond)
		if e.preBurstOK {
			saved = true
		}
	}
	if !saved {
		t.Fatal("first burst frame did not save pre-burst noise")
	}
	if e.RxAvailable() == 0 {
		t.Fatal("burst frames were not delivered")
	}
	e.clearBurstRX()
	if e.preBurstOK {
		t.Fatal("saved noise survived burst end")
	}
	e.preBurstOK = true
	e.resetSessionFields()
	if e.preBurstOK {
		t.Fatal("saved noise survived session reset")
	}
}

func TestIdleRetentionKeepsPreRoll(t *testing.T) {
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true})
	e.rxPCM = make([]float64, proto.SampleRate*2)
	e.trimIdleRX()
	if len(e.rxPCM) < chirpPreRollSamples {
		t.Fatalf("idle retention %d < 120 ms", len(e.rxPCM))
	}
}

func TestLaterBurstFrameWithoutPreBurstRejectsSNR(t *testing.T) {
	now := time.Unix(1000, 0)
	var lines []string
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 3, Session: 9, LiveTiming: true, Now: func() time.Time { return now }, NoCompress: true, OnEvent: func(ev Event) { lines = append(lines, ev.Line) }})
	e.state, e.session = StateConnected, 9
	e.gear, e.txGear = 3, 3
	e.setTurn(turnListener)
	f1 := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1, FramesLeft: 1}, []byte("one"))
	f2 := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 2, FramesLeft: 0}, []byte("two"))
	// Tail of the first frame, then the next frame. No saved pre-burst noise.
	tail := append([]float64(nil), f1[len(f1)/2:]...)
	audio := append(tail, f2...)
	audio = append(audio, make([]float64, proto.SampleRate/5)...)
	e.snr, e.snrValid = 15, true
	e.rxBurstActive = true
	e.rxBurstDecoded = true
	e.rxBurstGear = 3
	e.preBurstOK = false
	rng := rand.New(rand.NewSource(3))
	before := 0
	for _, line := range lines {
		if len(line) >= 4 && line[:4] == "SNR " {
			before++
		}
	}
	for off := 0; off < len(audio); off += 360 {
		end := off + 360
		if end > len(audio) {
			end = len(audio)
		}
		chunk := append([]float64(nil), audio[off:end]...)
		for i := range chunk {
			chunk[i] += rng.NormFloat64() * 0.002
		}
		e.PushRX(chunk)
		now = now.Add(30 * time.Millisecond)
	}
	if e.snr != 15 || !e.snrValid {
		t.Fatalf("stored SNR changed to %.1f valid=%v", e.snr, e.snrValid)
	}
	after := 0
	for _, line := range lines {
		if len(line) >= 4 && line[:4] == "SNR " {
			after++
		}
	}
	if after != before {
		t.Fatalf("SNR events %d, want none", after-before)
	}
}

func TestSNREventOncePerDataFrame(t *testing.T) {
	var lines []string
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, OnEvent: func(ev Event) { lines = append(lines, ev.Line) }})
	e.snrEventSent = false
	e.applyChirpSNR(syncx.Result{Found: true, SNRDb: 4, SNRValid: true})
	e.applyChirpSNR(syncx.Result{Found: true, SNRDb: 7, SNRValid: true})
	n := 0
	for _, line := range lines {
		if len(line) >= 4 && line[:4] == "SNR " {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("SNR events %d, want 1", n)
	}
	if e.snr != 7 {
		t.Fatalf("stored SNR %.1f, want refreshed 7", e.snr)
	}
}
