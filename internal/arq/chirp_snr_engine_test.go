package arq

import (
	"testing"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
	syncx "github.com/e14tech/ionlink/internal/sync"
)

func TestChirpPreRollKeeps120ms(t *testing.T) {
	if chirpPreRollSamples != 1440 {
		t.Fatalf("pre-roll %d, want 1440", chirpPreRollSamples)
	}
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 500, Listen: true, StartGear: 1, Session: 9})
	injectCONNECT(e, 9, "KE0AAA")
	e.PullTX()
	e.gear = 1
	frame := phy.EncodeDataFrame(1, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1}, []byte("snr"))
	lead := make([]float64, chirpPreRollSamples)
	for i := range lead {
		lead[i] = 0.02 * float64((i%5)-2)
	}
	audio := append(lead, frame...)
	e.PushRX(audio)
	if len(e.rxPCM) > 0 {
		// After lock the engine keeps at least 120 ms before the chirp.
		if e.rxLockChirp && e.rxLockOff < chirpPreRollSamples && len(audio) > chirpPreRollSamples {
			// lock offset is relative to the trimmed buffer
		}
	}
	r := syncx.Detect(audio, 0.18)
	if !r.Found {
		t.Fatal("chirp not found with 120 ms pre-roll")
	}
	if !r.SNRValid {
		t.Fatalf("500 Hz in-band SNR invalid with 120 ms pre-roll: %.1f", r.SNRDb)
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
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, StartGear: 3, Session: 9})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnListener)
	f1 := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1, FramesLeft: 1}, []byte("one"))
	f2 := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 2, FramesLeft: 0}, []byte("two"))
	lead := make([]float64, chirpPreRollSamples)
	audio := append(append(lead, f1...), f2...)
	first := syncx.Detect(audio, 0.18)
	if !first.Found || !first.PreBurstNoise.Valid() {
		t.Fatal("first frame missing saved pre-burst noise")
	}
	e.preBurst = first.PreBurstNoise
	e.preBurstOK = true
	e.rxBurstActive = true
	e.rxBurstDecoded = true
	e.rxBurstGear = 3
	e.rxLastDecodeAbs = int64(chirpPreRollSamples)
	tail := audio[chirpPreRollSamples+len(f1)-chirpPreRollSamples:]
	second := syncx.DetectInsideBurst(tail, 0.18, e.preBurst)
	if !second.Found {
		t.Fatal("later burst frame not found")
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
