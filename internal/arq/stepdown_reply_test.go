package arq

import (
	"bytes"
	"math/rand"
	"testing"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

// Later codewords are held and acknowledged, then the link drops from 63-byte
// to 27-byte frames. Every byte must still arrive, once and in order.
func TestStepDownResendsHeldBytes(t *testing.T) {
	mk := func(call string) *Engine {
		return New(Config{MyCall: call, Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: 16, Session: 9, NoCompress: true})
	}
	a, b := mk("KE0AAA"), mk("KE0BBB")
	// reply takes the control frame waiting on e through the real encoder.
	reply := func(e *Engine) phy.ControlFrame {
		t.Helper()
		cf, ok := phy.DecodeControl(e.txPCM)
		if !ok {
			t.Fatal("no control frame waiting")
		}
		e.txPCM, e.replyTX = nil, false
		return cf
	}
	a.Connect("KE0AAA", "KE0BBB")
	b.handleControl(reply(a))
	a.handleControl(reply(b))
	if a.State() != StateConnected || b.State() != StateConnected {
		t.Fatalf("connect failed: %s / %s", a.State(), b.State())
	}
	a.gear, a.txGear, b.gear = 3, 3, 3
	b.snr = -3
	payload := make([]byte, 600)
	rand.New(rand.NewSource(1)).Read(payload)
	a.txData = append([]byte(nil), payload...)

	// send puts the unacknowledged codewords on the air. When loseFirst is set
	// the first one does not decode.
	send := func(loseFirst bool) phy.ControlFrame {
		t.Helper()
		if a.outstanding() == 0 {
			a.fillBurst()
		}
		if a.gear != a.txGear {
			a.keepBurst(a.gear)
		}
		var fr []txCodeword
		for _, w := range a.burst {
			if !w.ack {
				fr = append(fr, w)
			}
		}
		for i, w := range fr {
			if i == 0 && loseFirst {
				if len(fr) == 1 {
					b.noteRXBurst(phy.DecodeResult{Gear: a.txGear})
				}
				continue
			}
			if len(w.air) > proto.MaxPayload(a.txGear) {
				t.Fatalf("codeword of %d bytes at gear %d", len(w.air), a.txGear)
			}
			h := phy.DataHeader{Type: proto.FrameDATA, Session: a.session, Seq: w.seq, FramesLeft: byte(len(fr) - 1 - i), BurstIdx: byte(i), Gear: byte(a.txGear)}
			b.acceptData(phy.DecodeResult{OK: true, Gear: a.txGear, Header: h, Payload: w.air})
		}
		a.awaitAck = true
		b.closeRXBurst()
		cf := reply(b)
		a.handleControl(cf)
		return cf
	}

	if cf := send(true); cf.SACK == 0 || cf.Gear != 3 {
		t.Fatalf("first reply should hold later codewords at gear 3: %+v", cf)
	}
	if a.outstanding() != 1 || len(a.burst) < 2 {
		t.Fatalf("outstanding %d of %d", a.outstanding(), len(a.burst))
	}
	// First send made progress (SACK 0->1), resetting tries to 0 (spec line 90).
	// Two tries in a row without progress trigger step-down + STATUS (spec line 91).
	cf := send(true)
	if cf.Gear != 3 || cf.SACK == 0 {
		t.Fatalf("second reply should still name gear 3 and report held frames: %+v", cf)
	}
	cf = send(true)
	if cf.Gear != 3 || cf.SACK == 0 {
		t.Fatalf("third reply should still name gear 3 and report held frames: %+v", cf)
	}
	if !a.awaitStatus {
		t.Fatal("sender should send STATUS before a re-cut")
	}
	st, ok := phy.DecodeControl(a.txPCM)
	if !ok || st.Type != proto.FrameSTATUS {
		t.Fatalf("expected STATUS, got %+v ok=%v", st, ok)
	}
	a.txPCM = nil
	b.handleControl(st)
	ans := reply(b)
	a.handleControl(ans)
	for turn := 0; turn < 60 && (a.outstanding() > 0 || len(a.txData) > 0 || len(a.burst) > 0); turn++ {
		send(false)
		if !bytes.HasPrefix(payload, b.rxData) {
			t.Fatalf("turn %d: delivered bytes differ", turn)
		}
	}
	if !bytes.Equal(b.rxData, payload) {
		t.Fatalf("delivered %d of %d bytes", len(b.rxData), len(payload))
	}
}
