package arq

import (
	"math/rand"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestEngineAcceptsImpairedNAKAfterPrefix(t *testing.T) {
	a := New(Config{MyCall: "A", Bandwidth: 2300, Listen: true, Session: 9, StartGear: 3})
	a.state = StateConnected
	a.setTurn(turnHolder)
	a.session = 9
	a.awaitAck = true
	a.gear = 1
	a.burst = []txCodeword{{seq: 1, user: []byte("xxxx"), air: []byte("xxxx")}}

	rng := rand.New(rand.NewSource(2))
	prefix := make([]float64, 800)
	for i := range prefix {
		prefix[i] = rng.NormFloat64() * 0.02
	}
	a.PushRX(prefix)

	nak := phy.EncodeControl(phy.ControlFrame{Type: proto.FrameNAK, Session: 9, Seq: 1, SNR: 10, Gear: 1, BurstLen: 1})
	rx := channel.Apply(nak, channel.Config{SNRDb: 16, Seed: 4, QSB: true, Doppler: 0.4})
	a.PushRX(rx)
	if a.awaitAck {
		t.Fatalf("NAK not accepted, pcm=%d lock=%v off=%d", len(a.rxPCM), a.rxLock, a.rxLockOff)
	}
}
