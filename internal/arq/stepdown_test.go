package arq

import (
	"bytes"
	"testing"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

// The first codeword is lost twice while the second is held. The second NAK
// drops the link from 63-byte to 27-byte frames, so the sender re-cuts bytes
// the receiver had already held at the old size.
func TestStepDownAfterSelectiveACK(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: 16, Session: 9, NoCompress: true})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: 16, Session: 9, NoCompress: true})
	a.Connect("KE0AAA", "KE0BBB")
	b.PushRX(a.PullTX())
	a.PushRX(b.PullTX())
	if a.State() != StateConnected || b.State() != StateConnected {
		t.Fatalf("connect failed: %s / %s", a.State(), b.State())
	}
	payload := make([]byte, 400)
	for i := range payload {
		payload[i] = byte(i%251 + 1)
	}
	if n := a.Write(payload); n != len(payload) {
		t.Fatalf("write accepted %d", n)
	}
	var got []byte
	held, dropped := false, false
	bursts := 0
	for turn := 0; turn < 120 && len(got) < len(payload); turn++ {
		tx := a.PullTX()
		if len(tx) == 0 {
			if r := b.PullTX(); len(r) > 0 {
				a.PushRX(r)
			}
			continue
		}
		if a.awaitAck {
			bursts++
			one := phy.FrameSamples(a.txGear)
			switch bursts {
			case 1:
				if len(a.burst) != 2 {
					t.Fatalf("first burst has %d codewords", len(a.burst))
				}
				copy(tx, make([]float64, one))
			case 2:
				tx = make([]float64, len(tx)) // the resend is lost as well
				b.noteRXBurst(phy.DecodeResult{Gear: a.txGear})
				b.closeRXBurst()
			}
		}
		b.PushRX(tx)
		if bursts == 1 {
			held = len(b.rxHold) == 1
			// Spec line 124: a NAK names only the receiver's SNR choice.
			// SNR is forced because estimateSNR (internal/sync/chirp.go) reads control frames about 8-17 dB high; remove once that is fixed.
			holdSNR(b, -8)
		}
		r := b.PullTX()
		if cf, ok := phy.DecodeControl(r); ok && proto.MaxPayload(int(cf.Gear)) == 27 {
			dropped = true
		}
		if len(r) > 0 {
			a.PushRX(r)
		}
		got = append(got, readAll(b)...)
		if !bytes.HasPrefix(payload, got) {
			t.Fatalf("delivered bytes differ within the first %d", len(got))
		}
	}
	if !held || !dropped {
		t.Fatalf("setup did not happen: held=%v dropped=%v", held, dropped)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("delivered %d of %d bytes", len(got), len(payload))
	}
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
