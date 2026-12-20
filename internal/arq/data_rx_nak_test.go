package arq

import (
	"testing"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestConnectedDataRXNaksWithoutControlWindow(t *testing.T) {
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 4, Session: 6, NoCompress: true})
	b.handleControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: 6, SNR: 8, Gear: 4})
	_ = b.PullTX()
	b.gear = 4
	b.awaitAck = false

	frame := phy.EncodeDataFrame(4, phy.DataHeader{Type: proto.FrameDATA, Session: 6, Seq: 1, BurstLen: 1}, []byte("nak-fast"))
	// Replace the OFDM body with noise so decode fails, but leave the chirp intact.
	for i := proto.ChirpSamples; i < len(frame); i++ {
		frame[i] = 0.02 * float64((i%7)-3)
	}
	for off := 0; off < len(frame); off += 360 {
		end := off + 360
		if end > len(frame) {
			end = len(frame)
		}
		b.PushRX(frame[off:end])
	}
	// 100 ms of trailing silence is enough to close the failed data burst.
	// The NAK must not wait for a full 1.58 s control frame.
	b.PushRX(make([]float64, proto.SampleRate/10))
	nak := b.PullTX()
	if len(nak) != phy.ControlSamples() {
		t.Fatalf("expected timely NAK, got %d samples (lock=%v pcm=%d)", len(nak), b.rxLock, len(b.rxPCM))
	}
	if len(frame)+proto.SampleRate/10 >= phy.ControlSamples() {
		t.Fatal("test frame plus tail must stay shorter than a control frame")
	}
}
