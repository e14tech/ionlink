package arq

import (
	"bytes"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
)

func TestARQOnITUGoodAndModerate(t *testing.T) {
	for _, name := range []string{"good", "moderate"} {
		payload := []byte("ITU-" + name + "-payload-0123456789")
		ok, gearMin, gearMax := runITU(payload, name, 20, 280)
		if !ok {
			t.Fatalf("%s: payload not delivered (gear %d..%d)", name, gearMin, gearMax)
		}
		t.Logf("%s delivered, gear range %d..%d", name, gearMin, gearMax)
	}
}

func TestARQPoorChannelGraceful(t *testing.T) {
	payload := []byte("ITU-poor-payload")
	// Poor may or may not deliver within the step budget. The engine must
	// not panic, must stay in a defined state, and if it drops gear it
	// should do so rather than hang in CALLING forever after connect.
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 5, MaxRetry: 24, Session: 4})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 5, MaxRetry: 24, Session: 4})
	a.Connect("KE0AAA", "KE0BBB")
	wrote := false
	seed := int64(21)
	startGear := 5
	minGear := 8
	for step := 0; step < 60; step++ {
		pump := func(src, dst *Engine) {
			tx := src.PullTX()
			if len(tx) == 0 {
				return
			}
			seed++
			dst.PushRX(channel.Apply(tx, channel.Config{ITU: "poor", SNRDb: 12, Seed: seed}))
		}
		pump(a, b)
		pump(b, a)
		if a.State() == StateConnected && b.State() == StateConnected && !wrote {
			a.Write(payload)
			wrote = true
			startGear = a.Gear()
		}
		if g := a.Gear(); g < minGear {
			minGear = g
		}
		if b.RxAvailable() >= len(payload) {
			break
		}
	}
	if a.State() != StateConnected && a.State() != StateDisc && a.State() != StateCalling {
		t.Fatalf("undefined state %s", a.State())
	}
	got := make([]byte, 64)
	n := b.Read(got)
	t.Logf("poor: state=%s/%s delivered=%d minGear=%d start=%d", a.State(), b.State(), n, minGear, startGear)
	if n >= len(payload) && !bytes.Equal(got[:len(payload)], payload) {
		t.Fatal("poor channel delivered corrupt payload")
	}
}

func runITU(payload []byte, name string, snr float64, steps int) (bool, int, int) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 4, MaxRetry: 24, Session: 5})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 4, MaxRetry: 24, Session: 5})
	a.Connect("KE0AAA", "KE0BBB")
	wrote := false
	seed := int64(3)
	minG, maxG := 8, 0
	for step := 0; step < steps; step++ {
		pump := func(src, dst *Engine) {
			tx := src.PullTX()
			if len(tx) == 0 {
				return
			}
			seed++
			dst.PushRX(channel.Apply(tx, channel.Config{ITU: name, SNRDb: snr, Seed: seed}))
		}
		pump(a, b)
		pump(b, a)
		if a.State() == StateConnected && b.State() == StateConnected && !wrote {
			a.Write(payload)
			wrote = true
		}
		if g := a.Gear(); wrote {
			if g < minG {
				minG = g
			}
			if g > maxG {
				maxG = g
			}
		}
		if b.RxAvailable() >= len(payload) {
			got := make([]byte, len(payload)+8)
			n := b.Read(got)
			return n >= len(payload) && bytes.Equal(got[:len(payload)], payload), minG, maxG
		}
		if a.State() == StateDisc {
			break
		}
	}
	return false, minG, maxG
}
