package arq

import (
	"testing"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestConnectedDataRXNaksWithoutControlWindow(t *testing.T) {
	// Per spec line 138, multi-frame gears stay silent when nothing decodes and
	// reply ~110 ms after burst end. Use a 2-frame gear 8 burst (frame 1 clean,
	// frame 2 spoiled) so the whole burst plus trailing silence is still shorter
	// than a 1.58 s control window.
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 10, Session: 6, NoCompress: true})
	injectCONNECT(b, 6, "KE0AAA")
	_ = b.PullTX()
	b.gear = 8
	b.awaitAck = false

	f1 := phy.EncodeDataFrame(10, phy.DataHeader{Type: proto.FrameDATA, Session: 6, Seq: 1}, []byte("nak-fast-1"))
	f2 := phy.EncodeDataFrame(10, phy.DataHeader{Type: proto.FrameDATA, Session: 6, Seq: 2}, []byte("nak-fast-2"))
	// Replace frame 2's OFDM body with noise so decode fails, leaving its chirp intact.
	for i := proto.ChirpSamples; i < len(f2); i++ {
		f2[i] = 0.02 * float64((i%7)-3)
	}
	frame := append(f1, f2...)
	for off := 0; off < len(frame); off += 360 {
		end := off + 360
		if end > len(frame) {
			end = len(frame)
		}
		b.PushRX(frame[off:end])
	}
	// 120 ms of trailing silence is enough to close the failed data burst
	// (spec reply delay ~110 ms) without waiting for a full 1.58 s control frame.
	b.PushRX(make([]float64, proto.SampleRate*120/1000))
	nak := b.PullTX()
	if len(nak) != phy.FSKCtrlShortSamples {
		t.Fatalf("expected timely NAK, got %d samples (lock=%v pcm=%d)", len(nak), b.rxLock, len(b.rxPCM))
	}
	if len(frame)+proto.SampleRate*120/1000 >= phy.FSKCtrlShortSamples {
		t.Fatal("test frame plus tail must stay shorter than a control frame")
	}
}
