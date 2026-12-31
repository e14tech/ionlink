package arq

import (
	"bytes"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestGearLRoundTrip(t *testing.T) {
	tx, rx, now := pairEngines(0)
	payload := payloadN(20, 1)
	tx.Write(payload)
	burst := pullData(t, tx, now)
	if len(burst) != phy.GearLSamples {
		t.Fatalf("gear L burst %d samples, want %d", len(burst), phy.GearLSamples)
	}
	feedLive(rx, now, append(burst, make([]float64, proto.SampleRate)...))
	if !bytes.Equal(rx.rxData, payload) {
		t.Fatalf("delivered %q, want %q", rx.rxData, payload)
	}

	badSess, _, err := gearLFrame(9, 1, payload)
	if err != nil {
		t.Fatal(err)
	}
	rx2, _, now2 := pairEngines(0)
	rx2.setTurn(turnListener)
	feedLive(rx2, now2, append(badSess, make([]float64, proto.SampleRate)...))
	if len(rx2.rxData) != 0 {
		t.Fatal("wrong session was accepted")
	}

	reserved, err := phy.ModulateGearL(phy.GearLHeader{Type: 0x02, Session: 7, Seq: 1, Length: 4}, []byte("abcd"))
	if err != nil {
		t.Fatal(err)
	}
	rx3, _, now3 := pairEngines(0)
	rx3.setTurn(turnListener)
	feedLive(rx3, now3, append(reserved, make([]float64, proto.SampleRate)...))
	if len(rx3.rxData) != 0 {
		t.Fatal("reserved header was accepted")
	}

	good, _, err := gearLFrame(7, 1, payload)
	if err != nil {
		t.Fatal(err)
	}
	crcBad := spoilBody(good, 0, len(good))
	rx4, _, now4 := pairEngines(0)
	rx4.setTurn(turnListener)
	feedLive(rx4, now4, append(crcBad, make([]float64, proto.SampleRate)...))
	if len(rx4.rxData) != 0 {
		t.Fatal("bad CRC was accepted")
	}
}

func gearLFrame(session, seq byte, payload []byte) ([]float64, phy.GearLHeader, error) {
	h := phy.GearLHeader{Type: proto.FrameDATA, Session: session, Seq: seq, Length: len(payload)}
	pcm, err := phy.ModulateGearL(h, payload)
	return pcm, h, err
}

func TestGearLDetectWithoutChirp(t *testing.T) {
	tx, rx, now := pairEngines(0)
	payload := payloadN(16, 2)
	tx.Write(payload)
	burst := pullData(t, tx, now)
	held := false
	audio := append(burst, make([]float64, proto.SampleRate)...)
	for i := 0; i < len(audio); i += 360 {
		c := make([]float64, 360)
		copy(c, audio[i:min(i+360, len(audio))])
		rx.PushRX(c)
		*now = now.Add(30 * time.Millisecond)
		if rx.rxLock || rx.rxLockHolding() {
			held = true
		}
	}
	if !bytes.Equal(rx.rxData, payload) {
		t.Fatalf("delivered %q, want %q", rx.rxData, payload)
	}
	if !held {
		t.Fatal("RX lock never covered the gear L frame")
	}
	if rx.rxLock || rx.rxLockHolding() {
		t.Fatal("RX lock still held after gear L decode")
	}
}

func TestGearLSingleFrameRefill(t *testing.T) {
	tx, rx, now := pairEngines(0)
	want := payloadN(proto.MaxPayload(0)*3, 3)
	tx.Write(want)
	first := pullData(t, tx, now)
	if tx.LastBurst != 1 {
		t.Fatalf("gear L burst %d, want 1", tx.LastBurst)
	}
	lost := append([]float64(nil), first...)
	for _, span := range [][2]int{{12, 66}, {78, 139}, {151, 212}, {223, 278}} {
		lost = spoilBody(lost, span[0]*768, span[1]*768)
	}
	feedLive(rx, now, append(lost, make([]float64, proto.SampleRate)...))
	nak := rx.PullTX()
	if len(nak) == 0 {
		t.Fatal("no NAK after lost gear L frame")
	}
	feedLive(tx, now, append(nak, make([]float64, proto.SampleRate)...))
	retry := pullData(t, tx, now)
	if tx.LastBurst != 1 {
		t.Fatalf("retry burst %d, want 1", tx.LastBurst)
	}
	if len(tx.burst) > 0 && tx.burst[0].seq != 1 {
		t.Fatalf("retry seq %d, want missing codeword 1", tx.burst[0].seq)
	}
	feedLive(rx, now, append(retry, make([]float64, proto.SampleRate)...))
	ack := rx.PullTX()
	feedLive(tx, now, append(ack, make([]float64, proto.SampleRate)...))
	for len(rx.rxData) < len(want) {
		next := pullData(t, tx, now)
		if tx.LastBurst != 1 {
			t.Fatalf("follow-on burst %d, want 1", tx.LastBurst)
		}
		feedLive(rx, now, append(next, make([]float64, proto.SampleRate)...))
		ans := rx.PullTX()
		if len(ans) == 0 {
			t.Fatal("no reply")
		}
		feedLive(tx, now, append(ans, make([]float64, proto.SampleRate)...))
		if tx.outstanding() == 0 && len(tx.txData) == 0 {
			break
		}
	}
	if !bytes.Equal(rx.rxData, want) {
		t.Fatalf("delivered %d bytes, want %d", len(rx.rxData), len(want))
	}
}

func TestGearLHandoverACKOVERFirst(t *testing.T) {
	tx, rx, now := pairEngines(0)
	rx.Write(payloadN(12, 4))
	tx.takeOVERAsHolder(ctrlFrame{Type: proto.FrameOVER, Session: 7, Seq: 1, Gear: 0})
	if tx.gear != 0 {
		t.Fatalf("holder gear %d, want 0", tx.gear)
	}
	if len(tx.txPCM) == 0 {
		t.Fatal("no first transmission after OVER")
	}
	cf, ok := decodeCtrlPCM(tx.txPCM)
	if !ok || cf.Type != proto.FrameACKOVER {
		t.Fatalf("first TX after OVER was not ACK_OVER: %+v ok=%v", cf, ok)
	}

	caller := New(Config{MyCall: "A", Bandwidth: 2300, StartGear: 5, Session: 7, LiveTiming: true, Now: func() time.Time { return *now }, NoCompress: true, IdleLimit: -1})
	caller.state = StateCalling
	caller.session = 7
	caller.peer = "B"
	caller.Write(payloadN(12, 5))
	caller.handleCONACK(ctrlFrame{Type: proto.FrameCONACK, Session: 7, From: "B", To: "A", Version: proto.ProtoVersion, FirstGear: 0, Long: true})
	if caller.gear != 0 {
		t.Fatalf("caller gear %d after CONACK first_gear 0", caller.gear)
	}
	caller.maybeSendData()
	if len(caller.txPCM) != phy.GearLSamples {
		t.Fatalf("caller after CONACK sent %d samples, want gear L", len(caller.txPCM))
	}
}

func TestGearLIDRoomAtEndOfTX(t *testing.T) {
	now := time.Unix(1000, 0)
	tx, _, _ := pairEngines(0)
	tx.cfg.Now = func() time.Time { return now }
	tx.cfg.LiveTiming = true
	tx.lastPeerIDSet = true
	tx.lastPeerID = 0
	tx.txSamples = secSamples(proto.IDRoomSec) + int64(phy.GearLSamples) - 100
	tx.rxSamples = 0
	tx.armWait(waitShort)
	if tx.waitNeed != msSamples(proto.IDRoomWaitMs) {
		t.Fatalf("wait %d, want ID room %d", tx.waitNeed, msSamples(proto.IDRoomWaitMs))
	}
}

func TestGearLSilenceBudget(t *testing.T) {
	tx, _, now := pairEngines(0)
	tx.cfg.LiveTiming = true
	tx.Write(payloadN(10, 6))
	start := tx.samplesNow()
	for i := 0; i < 12 && tx.state == StateConnected; i++ {
		tx.maybeSendData()
		if len(tx.txPCM) > 0 {
			tx.NoteTXDone()
			tx.txPCM = nil
		}
		tx.awaitAck = true
		tx.handleNoAnswer()
		tx.handleNoAnswer()
		*now = now.Add(time.Duration(phy.GearLSamples+int(msSamples(proto.ShortWaitMs))) * time.Second / time.Duration(proto.SampleRate))
		tx.rxSamples += int64(phy.GearLSamples) + msSamples(proto.ShortWaitMs)
	}
	if tx.gear0Tries < 8 && tx.state == StateConnected {
		t.Fatalf("did not reach 8-try drop, tries=%d state=%v", tx.gear0Tries, tx.state)
	}
	elapsed := tx.samplesNow() - start
	if elapsed > secSamples(proto.SilentSessionSec) {
		t.Fatalf("elapsed %d samples exceeds %d s", elapsed, proto.SilentSessionSec)
	}
}

func TestGearRenumberHostAndCONACK(t *testing.T) {
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 5, Session: 9})
	e.ForceGear(0)
	if e.Gear() != 0 {
		t.Fatalf("ForceGear(0) = %d", e.Gear())
	}
	if proto.GearLabel(e.Gear()) != "L" {
		t.Fatalf("GEAR label %q, want L", proto.GearLabel(e.Gear()))
	}
	var lines []string
	e.SetOnEvent(func(ev Event) { lines = append(lines, ev.Line) })
	e.mu.Lock()
	e.emit("GEAR " + proto.GearLabel(e.gear))
	e.mu.Unlock()
	found := false
	for _, ln := range lines {
		if ln == "GEAR L" {
			found = true
		}
	}
	if !found {
		t.Fatalf("GEAR event %v, want GEAR L", lines)
	}

	tx, rx, _ := pairEngines(5)
	rx.peer = "A"
	rx.queueCONACK()
	cf, ok := decodeCtrlPCM(rx.txPCM)
	if !ok {
		t.Fatal("no CONACK")
	}
	if cf.FirstGear != 5 && cf.Gear != 5 {
		t.Fatalf("CONACK first_gear %d gear %d, want wire 5", cf.FirstGear, cf.Gear)
	}
	before := tx.gear
	tx.handleControl(ctrlFrame{Type: proto.FrameACK, Session: 7, Seq: 1, Gear: 4})
	if tx.gear != before {
		t.Fatalf("reserved code 4 changed gear from %d to %d", before, tx.gear)
	}
}

func TestGearStepDownSkipsReserved(t *testing.T) {
	if proto.PrevGear(5, 2300) != 3 {
		t.Fatalf("PrevGear(5) = %d, want 3", proto.PrevGear(5, 2300))
	}
	if proto.NextGear(3, 2300) != 5 {
		t.Fatalf("NextGear(3) = %d, want 5", proto.NextGear(3, 2300))
	}
	e := New(Config{MyCall: "A", Bandwidth: 2300, StartGear: 5, Session: 9})
	e.ForceGear(5)
	if e.stepDownValue() != 3 {
		t.Fatalf("step down from 5 = %d, want 3", e.stepDownValue())
	}
	e.ForceGear(3)
	if proto.NextGear(e.gear, 2300) != 5 {
		t.Fatalf("step up from 3 = %d, want 5", proto.NextGear(e.gear, 2300))
	}
}

func TestGearFirstChoiceUsesCtrlSNR(t *testing.T) {
	e := New(Config{MyCall: "B", Bandwidth: 2300, StartGear: 5, Session: 9})
	e.snrValid = false
	e.ctrlSNRValid = true
	e.ctrlSNR = 10
	e.maybeGear0()
	if e.gear < 3 || e.gear == 4 {
		t.Fatalf("valid ctrlSNR selected gear %d", e.gear)
	}
	want := e.recommendGearFromSNR(10)
	if e.gear != want {
		t.Fatalf("first gear %d, want recommendation %d", e.gear, want)
	}

	e2 := New(Config{MyCall: "B", Bandwidth: 2300, StartGear: 5, Session: 9})
	e2.snrValid = false
	e2.ctrlSNRValid = false
	e2.maybeGear0()
	if e2.gear != 5 {
		t.Fatalf("invalid ctrlSNR changed gear to %d", e2.gear)
	}

	if g := e.recommendGearFromSNR(-8); g != 0 {
		t.Fatalf("SNR -8 recommended %d, want wire 0", g)
	}
}
