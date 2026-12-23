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

func TestLoneChirpThenRumbleDoesNotLockIdle(t *testing.T) {
	eng := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, NoCompress: true})
	pre := sync.Preamble(0.25)
	n := proto.CtrlChirpSamples + proto.SampleRate/5
	tail := make([]float64, n)
	for i := range tail {
		tt := float64(i) / float64(proto.SampleRate)
		tail[i] = 0.22*math.Sin(2*math.Pi*80*tt) + 0.11*math.Sin(2*math.Pi*210*tt)
	}
	buf := append(append(make([]float64, 240), pre...), tail...)
	eng.PushRX(buf)
	if eng.rxLock {
		t.Fatal("lone chirp followed by 80 Hz + 210 Hz rumble took rxLock")
	}
}

func TestSurvivingSingleChirpWithControlBodyAccepted(t *testing.T) {
	eng := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, NoCompress: true, Session: 8})
	frame := phy.EncodeControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: 8, SNR: 8, Gear: 3})
	if len(frame) <= proto.ChirpSamples {
		t.Fatal("control frame shorter than one chirp")
	}
	// Drop copy #1 and keep the surviving copy plus the real control body.
	surviving := append([]float64{}, frame[proto.ChirpSamples:]...)
	surviving = append(surviving, make([]float64, proto.SampleRate/5)...)
	eng.PushRX(surviving)
	if eng.State() != StateConnected {
		t.Fatalf("surviving single control chirp with body was rejected, state=%s lock=%v", eng.State(), eng.rxLock)
	}
}

func TestCallingFalseSingleChirpReleasesThenAcceptsCONACK(t *testing.T) {
	caller := New(Config{
		MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: 4,
		ReplyWait: 25 * time.Millisecond, LiveTiming: true, Session: 11, NoCompress: true,
	})
	caller.Connect("KE0AAA", "KE0BBB")
	if tx := caller.PullTX(); len(tx) == 0 {
		t.Fatal("expected CONNECT burst")
	}
	caller.NoteTXDone()

	pre := sync.Preamble(0.25)
	burst := phy.EncodeDataFrame(7, phy.DataHeader{Type: proto.FrameDATA, Session: 99, Seq: 1}, []byte("other-station"))
	falseLock := append(append(make([]float64, 240), pre...), burst...)
	falseLock = append(falseLock, make([]float64, proto.SampleRate)...)
	held := false
	for off := 0; off < len(falseLock); off += 360 {
		end := off + 360
		if end > len(falseLock) {
			end = len(falseLock)
		}
		caller.PushRX(falseLock[off:end])
		if caller.rxLock {
			held = true
		}
	}
	if !held {
		t.Fatal("false single-chirp never took rxLock")
	}
	conack := phy.EncodeControl(phy.ControlFrame{Type: proto.FrameCONACK, Session: 11, SNR: 8, Gear: 3})
	if caller.rxLock {
		// A CONACK that arrives while the false lock is held is offered
		// here. The current engine stays on the false observation, so this
		// push is not expected to connect.
		caller.PushRX(conack)
	}
	if caller.State() != StateConnected {
		// Drain the false observation so the caller can talk again.
		for i := 0; i < 40 && caller.rxLock; i++ {
			caller.PushRX(make([]float64, 360))
		}
		time.Sleep(40 * time.Millisecond)
		if tx := caller.PullTX(); len(tx) == 0 {
			t.Fatal("calling engine did not recover to send CONREQ")
		}
		caller.NoteTXDone()
		caller.PushRX(conack)
		caller.PushRX(make([]float64, proto.SampleRate/5))
	}
	if caller.State() != StateConnected {
		t.Fatalf("real CONACK not accepted after false chirp, state=%s", caller.State())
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
