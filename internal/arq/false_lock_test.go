package arq

import (
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

func TestSingleChirpDoesNotLockIdleOrCalling(t *testing.T) {
	var lines []string
	eng := New(Config{
		MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, NoCompress: true,
		OnEvent: func(ev Event) { lines = append(lines, ev.Line) },
	})
	pre := sync.Preamble(0.25)
	buf := append(make([]float64, 240), pre...)
	buf = append(buf, make([]float64, proto.CtrlChirpSamples)...)
	eng.PushRX(buf)
	if eng.rxLock {
		t.Fatal("idle listener took rxLock on a single-chirp (Double=false) detect")
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "SNR ") || line == "BUSY ON" {
			t.Fatalf("idle single-chirp emitted %q; lines=%v", line, lines)
		}
	}

	caller := New(Config{
		MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: 4,
		ReplyWait: 25 * time.Millisecond, LiveTiming: true,
	})
	caller.Connect("KE0AAA", "KE0BBB")
	if tx := caller.PullTX(); len(tx) == 0 {
		t.Fatal("expected CONNECT burst")
	}
	caller.NoteTXDone()
	caller.PushRX(buf)
	if caller.rxLock {
		t.Fatal("StateCalling took rxLock on a single-chirp detect")
	}
	time.Sleep(40 * time.Millisecond)
	if tx := caller.PullTX(); len(tx) == 0 {
		t.Fatal("single-chirp lock starved outgoing CONNECT/CONREQ")
	}
}

func TestIdleDoubleChirpConnectStillLocks(t *testing.T) {
	eng := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, NoCompress: true, Session: 6})
	wav := phy.EncodeControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: 6, SNR: 8, Gear: 3})
	eng.PushRX(wav)
	if eng.State() != StateConnected {
		t.Fatalf("double-chirp CONNECT not accepted, state %s lock=%v", eng.State(), eng.rxLock)
	}
}

func TestPushRXRumbleDoesNotChirpLock(t *testing.T) {
	eng := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, NoCompress: true})
	n := proto.SampleRate
	rumble := make([]float64, n)
	for i := range rumble {
		tt := float64(i) / float64(proto.SampleRate)
		rumble[i] = 0.22*math.Sin(2*math.Pi*80*tt) + 0.11*math.Sin(2*math.Pi*210*tt)
	}
	eng.PushRX(rumble)
	if eng.rxLock {
		t.Fatal("sub-300 Hz rumble took rxLock")
	}
}

func TestPushRXQuietClicksDoNotChirpLock(t *testing.T) {
	eng := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, NoCompress: true})
	rng := rand.New(rand.NewSource(17))
	n := proto.SampleRate
	buf := make([]float64, n)
	for i := range buf {
		buf[i] = rng.NormFloat64() * 0.00115
	}
	tick := proto.SampleRate * 8 / 1000
	for t0 := 800; t0+tick < n; t0 += proto.SampleRate / 5 {
		for i := 0; i < tick; i++ {
			buf[t0+i] += 0.07 * (1 - float64(i)/float64(tick)) * rng.NormFloat64()
		}
	}
	eng.PushRX(buf)
	if eng.rxLock {
		t.Fatal("quiet-room clicks took rxLock")
	}
}
