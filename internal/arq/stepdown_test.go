package arq

import (
	"bytes"
	"testing"

	"github.com/e14tech/ionlink/internal/phy"
)

// A later codeword is held, then the gear drops from 63-byte to 27-byte frames.
func TestStepDownAfterSelectiveACK(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 5, MaxRetry: 16, Session: 9, NoCompress: true})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 5, MaxRetry: 16, Session: 9, NoCompress: true})
	a.Connect("KE0AAA", "KE0BBB")
	for i := 0; i < 16 && (a.State() != StateConnected || b.State() != StateConnected); i++ {
		if tx := a.PullTX(); len(tx) > 0 {
			b.PushRX(tx)
		}
		if tx := b.PullTX(); len(tx) > 0 {
			a.PushRX(tx)
		}
	}
	if a.State() != StateConnected || b.State() != StateConnected {
		t.Fatalf("connect failed: %s / %s", a.State(), b.State())
	}
	payload := make([]byte, 400)
	for i := range payload {
		payload[i] = byte(i + 1)
	}
	if n := a.Write(payload); n != len(payload) {
		t.Fatalf("write accepted %d", n)
	}

	held := false
	dropped := false
	for turn := 0; turn < 80; turn++ {
		tx := a.PullTX()
		if len(tx) == 0 {
			tx = b.PullTX()
			if len(tx) > 0 {
				a.PushRX(tx)
			}
			continue
		}
		if _, ok := phy.DecodeControl(tx); ok {
			b.PushRX(tx)
			if reply := b.PullTX(); len(reply) > 0 {
				a.PushRX(reply)
			}
			continue
		}
		one := phy.FrameSamples(a.txGear)
		if !held && one > 0 && len(tx) > one+one/2 {
			// Deliver only the later codeword so the receiver holds it.
			b.PushRX(tx[one:])
			held = true
		} else {
			b.PushRX(tx)
		}
		reply := b.PullTX()
		if len(reply) == 0 {
			continue
		}
		if cf, ok := phy.DecodeControl(reply); ok && cf.Gear <= 2 {
			dropped = true
		}
		a.PushRX(reply)
		if a.Gear() <= 2 || b.Gear() <= 2 {
			dropped = true
		}
		got := readAll(b)
		if len(got) > 0 && !bytes.HasPrefix(payload, got) {
			t.Fatalf("delivered bytes differ: got %d", len(got))
		}
		if bytes.Equal(got, payload) {
			if !held {
				t.Fatal("later codeword was never held")
			}
			if !dropped {
				t.Fatal("gear never dropped to 27-byte frames")
			}
			return
		}
	}
	t.Fatalf("held=%v dropped=%v delivered %d of %d gear %d", held, dropped, len(readAll(b)), len(payload), a.Gear())
}

func readAll(e *Engine) []byte {
	var out []byte
	buf := make([]byte, 256)
	for {
		n := e.Read(buf)
		if n == 0 {
			return out
		}
		out = append(out, buf[:n]...)
	}
}
