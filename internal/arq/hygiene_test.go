package arq

import (
	"testing"

	"github.com/e14tech/ionlink/internal/fec"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestHARQSeqZeroIsValid(t *testing.T) {
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Session: 3})
	e.state, e.session = StateConnected, 3
	e.setTurn(turnListener)
	e.rxSeq = 255
	e.startBurstRX()
	e.rxOpen = true
	llr := make([]float64, 64)
	e.rxPendSoft = []softPend{{at: 1000, gear: 3, llr: llr, peak: 80}}
	e.rxGuessGear = 3
	e.rxBurstEarliest = 1000
	e.finishSilentBurst()
	if _, ok := e.rxHARQ[0]; !ok {
		t.Fatal("seq 0 on wrap was not filed under 0")
	}
	if _, bad := e.rxHARQ[255]; bad {
		t.Fatal("failed copy was filed under the previous delivered number")
	}
}

func TestHARQSeqIgnoresOutOfWindowHeader(t *testing.T) {
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Session: 3})
	e.state, e.session = StateConnected, 3
	e.setTurn(turnListener)
	e.rxSeq = 4
	e.startBurstRX()
	e.rxOpen = true
	llr := make([]float64, 64)
	e.rxPendSoft = []softPend{{at: 2000, gear: 3, llr: llr, peak: 80}}
	e.rxGuessGear = 3
	e.rxBurstEarliest = 2000
	e.finishSilentBurst()
	if _, ok := e.rxHARQ[5]; !ok {
		t.Fatal("out-of-window failed copy was not filed under expected 5")
	}
	if _, bad := e.rxHARQ[40]; bad {
		t.Fatal("failed header number 40 was used as the HARQ key")
	}
}

func TestConnectResetsHARQMaps(t *testing.T) {
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, Session: 9})
	e.rxHARQ[7] = &fec.HARQBuffer{Passes: 2}
	e.rxHold[7] = []byte("stale")
	cf := phy.ControlFrame{Type: proto.FrameCONNECT, Session: 9, SNR: 4, Gear: 3}
	e.handleControl(cf)
	if len(e.rxHARQ) != 0 || len(e.rxHold) != 0 {
		t.Fatalf("HARQ maps not reset: harq=%d hold=%d", len(e.rxHARQ), len(e.rxHold))
	}
}

func TestStraySessionFramesIgnored(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, Session: 11, NoCompress: true})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 3, Session: 11, NoCompress: true})
	a.Connect("KE0AAA", "KE0BBB")
	for i := 0; i < 8; i++ {
		exchangeOnce(a, b)
		if a.State() == StateConnected && b.State() == StateConnected {
			break
		}
	}
	if a.State() != StateConnected || b.State() != StateConnected {
		t.Fatalf("setup state %s/%s", a.State(), b.State())
	}
	a.Write([]byte("session-guard"))
	if tx := a.PullTX(); len(tx) == 0 {
		t.Fatal("expected data burst")
	}
	if !a.awaitAck {
		t.Fatal("expected outstanding data")
	}
	a.handleControl(phy.ControlFrame{Type: proto.FrameACK, Session: 99, Seq: 1, SACK: 1, Gear: 3})
	if !a.awaitAck {
		t.Fatal("stray ACK from another session was accepted")
	}
	b.handleControl(phy.ControlFrame{Type: proto.FrameDISC, Session: 99})
	if b.State() != StateConnected {
		t.Fatal("stray DISC tore down the session")
	}

	foreign := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 42, Seq: 1, BurstLen: 1}, []byte("nope"))
	b.PushRX(foreign)
	if b.RxAvailable() != 0 {
		t.Fatal("DATA from another session was delivered")
	}
}

func TestDecodeAnyGearHonors500HzCap(t *testing.T) {
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 500, StartGear: 2, Listen: true})
	e.gear = 2
	payload := []byte("bw500")
	frame := phy.EncodeDataFrame(2, phy.DataHeader{Type: proto.FrameDATA, Session: 1, Seq: 1}, payload)
	dec, _, ok := e.decodeAnyGear(frame, 0)
	if !ok || !dec.OK {
		t.Fatal("gear 2 decode")
	}
	if e.gear > 2 {
		t.Fatalf("500 Hz station updated gear to %d", e.gear)
	}
	// A 2300 Hz frame must not pull a 500 Hz station above gear 2.
	wide := phy.EncodeDataFrame(4, phy.DataHeader{Type: proto.FrameDATA, Session: 1, Seq: 2}, payload)
	_, _, _ = e.decodeAnyGear(wide, 0)
	if e.gear > 2 {
		t.Fatalf("500 Hz station climbed to gear %d", e.gear)
	}
}
