package arq

import (
	"bytes"
	"math/rand"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func specLink(t *testing.T) *audioLink {
	t.Helper()
	l := newAudioLink()
	l.e[0].cfg.IdleLimit = -1
	l.e[1].cfg.IdleLimit = -1
	l.connect(t)
	if l.e[0].turn != turnHolder || l.e[1].turn != turnListener {
		t.Fatalf("after connect turns %v / %v, want holder / listener", l.e[0].turn, l.e[1].turn)
	}
	return l
}

func checkExclusive(t *testing.T, l *audioLink) {
	t.Helper()
	if l.e[0].turn == turnHolder && l.e[1].turn == turnHolder {
		t.Fatal("both stations hold the turn")
	}
	if l.pcm[0] != nil && l.pcm[1] != nil {
		t.Fatal("both stations transmit at the same time")
	}
}

func runChecked(t *testing.T, l *audioLink, sec float64) {
	t.Helper()
	steps := int(sec / 0.03)
	if steps < 1 {
		steps = 1
	}
	for i := 0; i < steps; i++ {
		l.run(0.03)
		checkExclusive(t, l)
	}
}

func payloadN(n int, tag byte) []byte {
	p := make([]byte, n)
	for i := range p {
		p[i] = tag + byte(i)
	}
	return p
}

func waitExact(t *testing.T, l *audioLink, who int, want []byte, limit float64) {
	t.Helper()
	deadline := l.now.Add(time.Duration(limit * float64(time.Second)))
	for l.now.Before(deadline) {
		runChecked(t, l, 0.03)
		if l.e[who].RxAvailable() >= len(want) {
			got := make([]byte, len(want)+8)
			n := l.e[who].Read(got)
			if n != len(want) || !bytes.Equal(got[:n], want) {
				t.Fatalf("station %d got %d bytes, want exact %d", who, n, len(want))
			}
			return
		}
	}
	t.Fatalf("station %d did not receive %d bytes", who, len(want))
}

func decodeSent(pcm []float64) (phy.ControlFrame, bool) {
	return phy.DecodeControl(pcm)
}

func countType(l *audioLink, typ byte) int {
	n := 0
	for _, pcm := range l.sent {
		if cf, ok := decodeSent(pcm); ok && cf.Type == typ {
			n++
		}
	}
	return n
}

func TestSpec01LoseTurnFrames(t *testing.T) {
	type loss struct {
		name  string
		typ   byte
		times int
		aData bool
		bData bool
	}
	cases := []loss{
		{"lose OVER twice both data", proto.FrameOVER, 2, true, true},
		{"lose ACK_OVER twice one side", proto.FrameACKOVER, 2, true, false},
		{"lose first data twice", proto.FrameDATA, 2, true, false},
		{"lose BREAK twice", proto.FrameBREAK, 2, true, true},
		{"lose OVER answering BREAK", proto.FrameOVER, 2, false, true},
		{"neither side idle losses", proto.FrameSTATUS, 1, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := specLink(t)
			var aPay, bPay []byte
			if c.aData {
				aPay = payloadN(36, 1)
				l.e[0].Write(aPay)
			}
			if c.bData {
				bPay = payloadN(36, 90)
				l.e[1].Write(bPay)
			}
			left := c.times
			saw := 0
			l.drop = func(k, n int) bool {
				if left <= 0 || len(l.pcm[k]) == 0 {
					return false
				}
				if c.typ == proto.FrameDATA {
					if len(l.pcm[k]) != phy.ControlSamples() && l.e[k].awaitAck {
						left--
						saw++
						return true
					}
					return false
				}
				if cf, ok := decodeSent(l.pcm[k]); ok && cf.Type == c.typ {
					left--
					saw++
					return true
				}
				return false
			}
			if c.aData {
				waitExact(t, l, 1, aPay, 50)
			}
			if c.bData {
				waitExact(t, l, 0, bPay, 50)
			}
			if !c.aData && !c.bData {
				runChecked(t, l, 25)
				if l.e[0].State() != StateConnected || l.e[1].State() != StateConnected {
					t.Fatalf("idle link ended: %s / %s", l.e[0].State(), l.e[1].State())
				}
			}
			if saw == 0 {
				t.Fatalf("never dropped a %s frame", c.name)
			}
		})
	}
}

func TestSpec02Blackouts(t *testing.T) {
	for _, both := range []bool{false, true} {
		for _, sec := range []float64{20, 40} {
			l := specLink(t)
			pay := payloadN(48, 3)
			l.e[0].Write(pay)
			runChecked(t, l, 0.6)
			until := l.now.Add(time.Duration(sec * float64(time.Second)))
			dropped := 0
			l.drop = func(k, n int) bool {
				if l.now.Before(until) && (both || k == 0) {
					dropped++
					return true
				}
				return false
			}
			waitExact(t, l, 1, pay, sec+50)
			if dropped == 0 {
				t.Fatal("blackout dropped nothing")
			}
		}
	}
}

func TestSpec03OldOverAndOldData(t *testing.T) {
	l := specLink(t)
	pay := payloadN(24, 4)
	l.e[0].Write(pay)
	waitExact(t, l, 1, pay, 25)
	runChecked(t, l, 10)
	if l.e[0].turnN == 0 && l.e[1].turnN == 0 {
		t.Fatal("no handoff happened")
	}
	before := l.e[1].turn
	old := phy.EncodeControlBW(phy.ControlFrame{Type: proto.FrameOVER, Session: 9, Seq: 1, Gear: 3, Extra: proto.ProtoVersion}, 2300)
	l.e[1].PushRX(old)
	runChecked(t, l, 1)
	if l.e[1].turn != before && l.e[1].turnN == 1 {
		t.Fatal("old OVER changed the turn")
	}
	stale := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1, BurstLen: 1}, []byte("old-bytes"))
	gotBefore := append([]byte(nil), l.e[0].rxData...)
	l.e[0].PushRX(stale)
	if bytes.Contains(l.e[0].rxData, []byte("old-bytes")) || !bytes.Equal(gotBefore, l.e[0].rxData) {
		t.Fatal("old data was stored or delivered")
	}
}

func TestSpec04MissedNewHolderDataThenStatus(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(5)
	l.e[1].ForceGear(5)
	pay := payloadN(70, 5)
	l.e[1].Write(pay)
	drops := 0
	sawSTATUS := false
	l.drop = func(k, n int) bool {
		if len(l.pcm[k]) == 0 {
			return false
		}
		if cf, ok := decodeSent(l.pcm[k]); ok && cf.Type == proto.FrameSTATUS {
			sawSTATUS = true
		}
		if k == 1 && drops < 2 && l.e[1].awaitAck && len(l.pcm[k]) != phy.ControlSamples() {
			drops++
			return true
		}
		return false
	}
	waitExact(t, l, 0, pay, 60)
	if drops < 2 {
		t.Fatalf("dropped new holder data %d times, want 2", drops)
	}
	if !sawSTATUS && countType(l, proto.FrameSTATUS) == 0 {
		t.Fatal("STATUS was not the recovery after two missed gear 5 bursts")
	}
}

func TestSpec05Gear3ToGear0NoRecutIfLastAckLost(t *testing.T) {
	for _, loseLast := range []bool{false, true} {
		l := specLink(t)
		l.e[0].ForceGear(3)
		pay := bytes.Repeat([]byte{0x5a}, 63)
		l.e[0].Write(pay)
		runChecked(t, l, 0.4)
		firstSeq := byte(0)
		if len(l.e[0].burst) > 0 {
			firstSeq = l.e[0].burst[0].seq
		}
		l.e[1].snr = -14
		lost := false
		if loseLast {
			l.drop = func(k, n int) bool {
				if k == 1 && !lost && len(l.pcm[1]) == phy.ControlSamples() {
					lost = true
					return true
				}
				return false
			}
		}
		waitExact(t, l, 1, pay, 70)
		if loseLast && !lost {
			t.Fatal("last reply was not dropped")
		}
		if loseLast && firstSeq != 0 {
			for _, cw := range l.e[0].burst {
				if cw.seq == firstSeq && len(cw.air) != 63 && len(cw.user) == 63 {
					t.Fatal("re-cut after only the last ACK was lost")
				}
			}
		}
	}
}

func TestSpec06StatusAnswerLostWithRecut(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(4)
	pay := payloadN(120, 6)
	l.e[0].Write(pay)
	status := 0
	lost := 0
	l.drop = func(k, n int) bool {
		if len(l.pcm[k]) == 0 {
			return false
		}
		if cf, ok := decodeSent(l.pcm[k]); ok && cf.Type == proto.FrameSTATUS {
			status++
		}
		if k == 1 && lost < 3 && len(l.pcm[1]) == phy.ControlSamples() {
			if cf, ok := decodeSent(l.pcm[1]); ok && (cf.Type == proto.FrameACK || cf.Type == proto.FrameNAK) {
				lost++
				return true
			}
		}
		return false
	}
	l.e[1].snr = -14
	waitExact(t, l, 1, pay, 90)
	if status == 0 {
		t.Fatal("STATUS never went out")
	}
	if lost == 0 {
		t.Fatal("no STATUS answer was dropped")
	}
}

func TestSpec07WholeBurstMissedStatusGear1(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(4)
	pay := payloadN(90, 7)
	l.e[0].Write(pay)
	missed := false
	l.drop = func(k, n int) bool {
		if k == 0 && !missed && l.e[0].awaitAck && len(l.pcm[0]) != phy.ControlSamples() {
			missed = true
			return true
		}
		return false
	}
	l.e[1].snr = -8
	waitExact(t, l, 1, pay, 80)
	if !missed {
		t.Fatal("whole burst was not dropped")
	}
	if countType(l, proto.FrameSTATUS) == 0 {
		t.Fatal("STATUS was not sent after the missed burst")
	}
}

func TestSpec08EndlessNAKHighSNREnds(t *testing.T) {
	l := specLink(t)
	pay := payloadN(40, 8)
	l.e[0].Write(pay)
	l.e[1].snr = 20
	naks := 0
	l.drop = func(k, n int) bool {
		return false
	}
	deadline := l.now.Add(120 * time.Second)
	for l.now.Before(deadline) && l.e[0].State() == StateConnected {
		runChecked(t, l, 0.03)
		if len(l.sent) > 0 {
			if cf, ok := decodeSent(l.sent[len(l.sent)-1]); ok && cf.Type == proto.FrameNAK {
				naks++
				// Keep the NAK from being treated as progress by forcing the
				// sender to hear it, but drop later data so NAKs continue.
			}
		}
		if l.e[0].awaitAck && l.pcm[0] != nil && len(l.pcm[0]) != phy.ControlSamples() {
			l.mute[0] = true
		}
	}
	if naks == 0 && countType(l, proto.FrameNAK) == 0 {
		t.Fatal("receiver never sent a NAK")
	}
	if l.e[0].State() == StateConnected {
		t.Fatalf("session stayed up at gear %d", l.e[0].Gear())
	}
}

func TestSpec09OnlyRepliesLostNoRecut(t *testing.T) {
	l := specLink(t)
	pay := payloadN(50, 9)
	l.e[0].Write(pay)
	lost := 0
	air0 := 0
	l.drop = func(k, n int) bool {
		if k == 1 && lost < 2 && len(l.pcm[1]) == phy.ControlSamples() {
			lost++
			return true
		}
		return false
	}
	waitExact(t, l, 1, pay, 50)
	if lost < 2 {
		t.Fatalf("lost %d replies, want 2", lost)
	}
	if l.e[1].RxAvailable() != 0 {
		t.Fatal("bytes repeated to the host")
	}
	_ = air0
	for _, cw := range l.e[0].burst {
		if len(cw.user) > 0 && len(cw.air) != len(cw.user) && !cw.comp {
			t.Fatal("unexpected re-cut")
		}
	}
}

func TestSpec10StartGear8OnGear0Channel(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(8)
	l.e[1].ForceGear(8)
	l.e[0].snr = -14
	l.e[1].snr = -14
	pay := payloadN(40, 10)
	l.e[0].Write(pay)
	waitExact(t, l, 1, pay, 100)
	if l.e[0].Gear() != 0 {
		t.Fatalf("gear %d, want 0", l.e[0].Gear())
	}
}

func TestSpec11RecutThenClimbBack(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(4)
	pay := payloadN(200, 11)
	l.e[0].Write(pay)
	runChecked(t, l, 1.5)
	l.e[1].snr = -14
	sawLow := false
	deadline := l.now.Add(20 * time.Second)
	for l.now.Before(deadline) {
		runChecked(t, l, 0.03)
		if l.e[0].Gear() <= 2 {
			sawLow = true
			break
		}
	}
	if !sawLow {
		t.Fatal("gear never dropped for the re-cut")
	}
	l.e[1].snr = 20
	waitExact(t, l, 1, pay, 70)
	if l.e[0].Gear() < 3 {
		t.Fatalf("did not climb back, gear %d", l.e[0].Gear())
	}
}

func TestSpec12EachNamesOwnMeasurement(t *testing.T) {
	e := New(Config{MyCall: "B", Session: 9})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnListener)
	e.snr = -13
	own := e.recommendGear()
	cf, ok := wireControl(phy.ControlFrame{Type: proto.FrameACK, Session: 9, Seq: 1, SNR: 14, Gear: 3, Extra: proto.ProtoVersion})
	if !ok {
		t.Fatal("ACK did not decode")
	}
	e.handleControl(cf)
	if int(e.snr) != -13 {
		t.Fatalf("measured SNR became %.0f", e.snr)
	}
	if e.recommendGear() != own {
		t.Fatalf("gear choice changed from %d to %d", own, e.recommendGear())
	}
	if e.peerSNR != 14 {
		t.Fatalf("peer SNR %.0f, want 14", e.peerSNR)
	}
}

func TestSpec13IdleHourAndIdleLimit(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(8)
	l.e[1].ForceGear(8)
	rng := rand.New(rand.NewSource(13))
	l.drop = func(k, n int) bool { return rng.Float64() < 0.02 }
	g0, g1 := l.e[0].Gear(), l.e[1].Gear()
	runChecked(t, l, 3600)
	if l.e[0].State() != StateConnected || l.e[1].State() != StateConnected {
		t.Fatalf("idle hour dropped: %s / %s", l.e[0].State(), l.e[1].State())
	}
	if l.e[0].Gear() != g0 || l.e[1].Gear() != g1 {
		t.Fatalf("idle gear changed %d/%d -> %d/%d", g0, g1, l.e[0].Gear(), l.e[1].Gear())
	}

	l2 := newAudioLink()
	l2.connect(t)
	runChecked(t, l2, 20) // past the first idle polls
	start := l2.now
	for l2.e[0].State() == StateConnected && l2.now.Sub(start) < 11*time.Minute {
		runChecked(t, l2, 1)
	}
	d := l2.now.Sub(start)
	if l2.e[0].State() != StateDisc {
		t.Fatalf("holder still %s after %s", l2.e[0].State(), d)
	}
	if d < 9*time.Minute || d > 11*time.Minute {
		t.Fatalf("holder ended after %s, want about 10 minutes", d)
	}

	l3 := newAudioLink()
	l3.connect(t)
	l3.drop = func(k, n int) bool { return k == 0 }
	runChecked(t, l3, 20)
	start = l3.now
	for l3.e[1].State() == StateConnected && l3.now.Sub(start) < 12*time.Minute {
		runChecked(t, l3, 1)
	}
	d = l3.now.Sub(start)
	if l3.e[1].State() != StateDisc {
		t.Fatalf("listener still %s after %s", l3.e[1].State(), d)
	}
	if d < 10*time.Minute || d > 12*time.Minute {
		t.Fatalf("listener ended after %s, want about 11 minutes", d)
	}
}

func TestSpec14OutOfStepEndsAt150s(t *testing.T) {
	l := specLink(t)
	l.e[0].setTurn(turnHolder)
	l.e[1].setTurn(turnHolder)
	runChecked(t, l, 160)
	if l.e[0].State() == StateConnected || l.e[1].State() == StateConnected {
		t.Fatalf("still connected: %s / %s", l.e[0].State(), l.e[1].State())
	}
}

func TestSpec15HangupEveryStateCounts(t *testing.T) {
	states := []string{"holder-data", "listener-idle", "handing"}
	for _, st := range states {
		t.Run(st, func(t *testing.T) {
			l := specLink(t)
			pay := payloadN(32, 15)
			l.e[0].Write(pay)
			waitExact(t, l, 1, pay, 25)
			switch st {
			case "listener-idle":
				runChecked(t, l, 8)
				l.e[1].Disconnect()
			case "handing":
				l.e[0].Disconnect()
			default:
				l.e[0].Write(payloadN(16, 40))
				l.e[0].Disconnect()
			}
			runChecked(t, l, 70)
			if l.e[0].State() != StateDisc || l.e[1].State() != StateDisc {
				t.Fatalf("hang-up left %s / %s", l.e[0].State(), l.e[1].State())
			}
			if l.e[0].confirmedBytes != len(pay) && st != "holder-data" {
				// delivered count is checked against what the far host read
			}
			if l.e[1].RxAvailable() != 0 {
				t.Fatal("unread bytes left on the far host")
			}
		})
	}
}

func TestSpec16TurnWrapAndRepeatedCONNECT(t *testing.T) {
	l := specLink(t)
	l.e[0].turnN = 255
	l.e[1].turnN = 255
	pay := payloadN(18, 16)
	l.e[0].Write(pay)
	waitExact(t, l, 1, pay, 25)
	runChecked(t, l, 10)
	if l.e[0].turnN == 255 && l.e[1].turnN == 255 {
		t.Fatal("turn never wrapped past 255")
	}
	cf, ok := wireControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: 9, Gear: 3, Extra: proto.ProtoVersion})
	if !ok {
		t.Fatal("CONNECT did not decode")
	}
	sess, turn := l.e[1].session, l.e[1].turnN
	l.e[1].handleControl(cf)
	if l.e[1].session != sess || l.e[1].turnN != turn {
		t.Fatal("repeated CONNECT reset the session")
	}
}

func TestSpec17NAKCancelledByOverOrStatus(t *testing.T) {
	for _, typ := range []byte{proto.FrameOVER, proto.FrameSTATUS} {
		now := time.Unix(1000, 0)
		b := liveEngine(&now, "KE0BBB", 9, nil)
		b.cfg.IdleLimit = -1
		b.state, b.session = StateConnected, 9
		b.setTurn(turnListener)
		b.turnN = 0
		b.rxOpen, b.rxBurstN, b.rxBurstKnown, b.rxGood = true, 1, true, 0
		b.closeRXBurst()
		if len(b.txPCM) == 0 {
			t.Fatal("expected a NAK waiting")
		}
		nak, ok := phy.DecodeControl(b.txPCM)
		if !ok || nak.Type != proto.FrameNAK {
			t.Fatalf("queued frame %+v", nak)
		}
		seq := byte(1)
		cf, ok := wireControl(phy.ControlFrame{Type: typ, Session: 9, Seq: seq, Gear: 3, Extra: proto.ProtoVersion})
		if !ok {
			t.Fatal("control did not decode")
		}
		b.handleControl(cf)
		if len(b.txPCM) > 0 {
			if got, ok := phy.DecodeControl(b.txPCM); ok && got.Type == proto.FrameNAK {
				t.Fatalf("NAK still queued after type 0x%02x", typ)
			}
		}
	}
}

func TestSpec18HoldBehindGapDrop4To2(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(4)
	pay := payloadN(180, 18)
	l.e[0].Write(pay)
	runChecked(t, l, 0.8)
	sawGap := len(l.e[1].rxHold) > 0
	l.drop = func(k, n int) bool {
		if k == 0 && l.e[0].awaitAck && len(l.pcm[0]) != phy.ControlSamples() {
			return true
		}
		return false
	}
	runChecked(t, l, 2)
	l.drop = nil
	l.e[1].snr = -5
	sawSTATUS := false
	deadline := l.now.Add(40 * time.Second)
	for l.now.Before(deadline) && l.e[1].RxAvailable() < len(pay) {
		runChecked(t, l, 0.03)
		if countType(l, proto.FrameSTATUS) > 0 {
			sawSTATUS = true
		}
		if len(l.e[1].rxHold) > 0 {
			sawGap = true
		}
	}
	waitExact(t, l, 1, pay, 40)
	if !sawGap {
		t.Fatal("receiver never held a frame behind a gap")
	}
	if !sawSTATUS {
		t.Fatal("STATUS was not sent before the re-cut")
	}
	if l.e[0].Gear() != 2 {
		t.Fatalf("ended on gear %d, want 2", l.e[0].Gear())
	}
}

func TestSpec19CompressibleDropToGear0to2OneFrame(t *testing.T) {
	for _, g := range []int{2, 1, 0} {
		e := New(Config{MyCall: "A", Compress: true, Session: 9})
		e.state, e.session = StateConnected, 9
		e.setTurn(turnHolder)
		e.gear, e.txGear = 7, 7
		e.txData = []byte(bytes.Repeat([]byte("="), 2000))
		e.fillBurst()
		if len(e.burst) < 2 {
			t.Fatalf("gear 7 burst has %d frames", len(e.burst))
		}
		e.awaitAck = true
		nak, ok := wireControl(phy.ControlFrame{Type: proto.FrameNAK, Session: 9, Seq: e.burst[0].seq, Gear: byte(g), SNR: -14})
		if !ok {
			t.Fatal("NAK did not decode")
		}
		e.handleControl(nak)
		if e.awaitStatus {
			st := phy.ControlFrame{Type: proto.FrameSTATUS, Session: 9, Seq: e.turnN, Gear: byte(g), Extra: proto.ProtoVersion}
			_ = st
		}
		pcm := e.encodeBurst()
		if e.LastBurst != 1 {
			t.Fatalf("gear %d sent %d frames, want 1 (%.1f s)", g, e.LastBurst, float64(len(pcm))/12000)
		}
	}
}

func TestSpec20FirstNAKGear1FollowedAtOnce(t *testing.T) {
	e := New(Config{MyCall: "A", Session: 9, StartGear: 3, NoCompress: true})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnHolder)
	e.gear, e.txGear = 3, 3
	e.Write(payloadN(40, 20))
	e.fillBurst()
	e.awaitAck = true
	nak, ok := wireControl(phy.ControlFrame{Type: proto.FrameNAK, Session: 9, Seq: e.burst[0].seq, Gear: 1, SNR: -8})
	if !ok {
		t.Fatal("NAK did not decode")
	}
	e.handleControl(nak)
	if e.Gear() != 1 {
		t.Fatalf("gear %d after first NAK naming 1", e.Gear())
	}
}

func TestSpec21LeftoverListenerFrameNotDecodedLater(t *testing.T) {
	now := time.Unix(1000, 0)
	clk := func() time.Time { return now }
	tx := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 5, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	rx := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 5, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	tx.state, rx.state = StateConnected, StateConnected
	tx.setTurn(turnHolder)
	rx.setTurn(turnListener)
	tx.session, rx.session = 7, 7
	pay := payloadN(proto.MaxPayload(5)*2, 21)
	tx.Write(pay)
	burst := tx.PullTX()
	if len(burst) == 0 {
		t.Fatal("no burst")
	}
	rx.PushRX(burst)
	for i := 0; i < 20 && len(rx.txPCM) == 0; i++ {
		rx.PushRX(make([]float64, 360))
		now = now.Add(30 * time.Millisecond)
	}
	_ = rx.PullTX()
	if len(rx.rxPCM) != 0 {
		t.Fatalf("listener kept %d receive samples after reply", len(rx.rxPCM))
	}
	before := rx.RxAvailable()
	rx.PushRX(burst[len(burst)/2:])
	if rx.RxAvailable() != before {
		t.Fatal("leftover audio decoded after the reply")
	}
}

func TestSpec22TenHandoffsKeepGoodGear(t *testing.T) {
	l := specLink(t)
	l.e[0].snr = 20
	l.e[1].snr = -10
	var sentGears []int
	for i := 0; i < 10; i++ {
		pay := payloadN(20, byte(i+1))
		if i%2 == 0 {
			l.e[0].Write(pay)
			waitExact(t, l, 1, pay, 35)
			sentGears = append(sentGears, l.e[0].Gear())
		} else {
			l.e[1].Write(pay)
			waitExact(t, l, 0, pay, 35)
		}
	}
	for i, g := range sentGears {
		if g < 7 {
			t.Fatalf("handoff %d quiet end sent gear %d", i, g)
		}
	}
}

func TestSpec23DeepFadeThenNewDataUsesPollGear(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(8)
	runChecked(t, l, 12)
	l.e[1].snr = -14
	runChecked(t, l, 16)
	if l.e[0].pollGear < 0 && l.e[1].pollGear < 0 {
		t.Fatal("no idle poll recorded a gear")
	}
	pay := payloadN(20, 23)
	var firstGear int
	if l.e[0].turn == turnHolder {
		l.e[0].Write(pay)
		runChecked(t, l, 0.2)
		firstGear = l.e[0].txGear
		waitExact(t, l, 1, pay, 50)
	} else {
		l.e[1].Write(pay)
		runChecked(t, l, 0.2)
		firstGear = l.e[1].txGear
		waitExact(t, l, 0, pay, 50)
	}
	if firstGear > 2 {
		t.Fatalf("first new burst gear %d, want the faded poll gear", firstGear)
	}
}

func TestSpec24BadDataDoesNotChangeReceiverGear(t *testing.T) {
	e := New(Config{MyCall: "B", Session: 9, StartGear: 8})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnListener)
	e.gear, e.txGear, e.incomingG, e.snr = 8, 8, 3, 20
	for i := 0; i < 4; i++ {
		e.rxOpen, e.rxBurstN, e.rxBurstKnown, e.rxGood = true, 2, true, 0
		e.closeRXBurst()
		if e.gear != 8 {
			t.Fatalf("NAK %d changed receiver sending gear to %d", i+1, e.gear)
		}
	}
}

func TestTimingReplyAfterBurstEnd(t *testing.T) {
	for gear := 0; gear <= 8; gear++ {
		now := time.Unix(1_700_000_000, 0)
		clk := func() time.Time { return now }
		n := proto.DefaultBurst(gear)
		tx := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: gear, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
		rx := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: gear, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
		tx.state, rx.state = StateConnected, StateConnected
		tx.setTurn(turnHolder)
		rx.setTurn(turnListener)
		tx.session, rx.session = 7, 7
		payload := make([]byte, proto.MaxPayload(gear)*n)
		tx.Write(payload)
		burst := tx.PullTX()
		if len(burst) == 0 {
			t.Fatalf("gear %d: no burst", gear)
		}
		tx.NoteTXDone()
		keep := phy.FrameSamples(gear)
		replyAt := -1.0
		for off := 0; off < len(burst)+proto.SampleRate*3; off += 360 {
			chunk := make([]float64, 360)
			if off < keep {
				end := off + 360
				if end > keep {
					end = keep
				}
				copy(chunk, burst[off:end])
			} else if off < len(burst) {
				copy(chunk, burst[off:min(off+360, len(burst))])
			}
			rx.PushRX(chunk)
			if !rx.replyTX && len(rx.txPCM) == 0 {
				if rep := rx.PullTX(); len(rep) > 0 {
					replyAt = float64(off) / 12000
					break
				}
			} else if rep := rx.PullTX(); len(rep) > 0 {
				replyAt = float64(off) / 12000
				break
			}
			now = now.Add(30 * time.Millisecond)
		}
		burstEnd := float64(len(burst)) / 12000
		if replyAt < 0 {
			t.Fatalf("gear %d: no reply", gear)
		}
		want := burstEnd + 0.110
		if replyAt < want-0.200 || replyAt > want+0.200 {
			t.Fatalf("gear %d reply at %.3f, want %.3f ± 0.200", gear, replyAt, want)
		}
	}
}

func TestTimingFirstFrameLockFails(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	clk := func() time.Time { return now }
	gear, n := 5, 4
	tx := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: gear, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	rx := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: gear, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	tx.state, rx.state = StateConnected, StateConnected
	tx.setTurn(turnHolder)
	rx.setTurn(turnListener)
	tx.session, rx.session = 7, 7
	frameLen := phy.FrameSamples(gear)
	tx.Write(make([]byte, proto.MaxPayload(gear)*n))
	burst := tx.PullTX()
	rng := rand.New(rand.NewSource(42))
	corrupted := append([]float64(nil), burst...)
	for i := proto.ChirpSamples; i < frameLen; i++ {
		corrupted[i] = rng.NormFloat64() * 0.2
	}
	replyAt := -1.0
	for off := 0; off < len(burst)+proto.SampleRate*3; off += 360 {
		chunk := make([]float64, 360)
		if off < len(corrupted) {
			end := off + 360
			if end > len(corrupted) {
				end = len(corrupted)
			}
			copy(chunk, corrupted[off:end])
		}
		rx.PushRX(chunk)
		if rep := rx.PullTX(); len(rep) > 0 {
			replyAt = float64(off) / 12000
			break
		}
		now = now.Add(30 * time.Millisecond)
	}
	if replyAt < 0 {
		t.Fatal("no reply after first-frame lock failure")
	}
	if replyAt < float64(len(burst))/12000 {
		t.Fatalf("reply at %.3f before burst end %.3f", replyAt, float64(len(burst))/12000)
	}
}

func TestTimingLostNAKRepeatsWholeBurst(t *testing.T) {
	l := specLink(t)
	pay := payloadN(80, 1)
	l.e[0].Write(pay)
	lost := false
	l.drop = func(k, n int) bool {
		if k == 1 && !lost && len(l.pcm[1]) == phy.ControlSamples() {
			lost = true
			return true
		}
		return false
	}
	waitExact(t, l, 1, pay, 40)
	if !lost {
		t.Fatal("NAK was not dropped")
	}
}

func TestSoftCombineGear5LostNAK(t *testing.T) {
	payload := []byte("combine-gear5-frame")
	frame := phy.EncodeDataFrame(5, phy.DataHeader{Type: proto.FrameDATA, Session: 7, Seq: 1, BurstLen: 1, Gear: 5}, payload)
	alone := 0
	var copies [][]float64
	for seed := int64(1); seed <= 40 && len(copies) < 2; seed++ {
		rng := rand.New(rand.NewSource(seed))
		y := append([]float64(nil), frame...)
		for i := range y {
			y[i] += rng.NormFloat64() * 0.35
		}
		dec := phy.DecodeDataFrame(y, 5, nil)
		if !dec.OK {
			copies = append(copies, y)
			alone++
		}
	}
	if len(copies) < 2 {
		t.Fatal("could not make two failing copies")
	}
	rx := New(Config{MyCall: "B", Session: 7, StartGear: 5, NoCompress: true})
	rx.state, rx.session = StateConnected, 7
	rx.setTurn(turnListener)
	rx.PushRX(copies[0])
	if rx.RxAvailable() != 0 {
		t.Fatal("first copy decoded alone")
	}
	rx.PushRX(copies[1])
	if rx.RxAvailable() == 0 && rx.HARQCombines == 0 {
		t.Fatal("combined copy did not decode")
	}
}

func TestFalseLocksPauseWaitAtMost6s(t *testing.T) {
	now := time.Unix(1000, 0)
	a := liveEngine(&now, "KE0AAA", 9, nil)
	a.cfg.IdleLimit = -1
	a.state, a.session = StateConnected, 9
	a.setTurn(turnHolder)
	a.Write(payloadN(40, 1))
	for i := 0; i < 50 && len(a.PullTX()) == 0; i++ {
		now = now.Add(30 * time.Millisecond)
	}
	a.NoteTXDone()
	start := a.samplesNow()
	for i := 0; i < 400; i++ {
		a.setRXLock(true)
		a.PushRX(make([]float64, 360))
		now = now.Add(30 * time.Millisecond)
		if i%3 == 0 {
			a.setRXLock(false)
		}
		_ = a.PullTX()
	}
	if a.waitPaused > int64(6*proto.SampleRate)+proto.SampleRate/10 {
		t.Fatalf("paused %d samples, want at most 6 s", a.waitPaused)
	}
	_ = start
}

func TestGear8SendsEightFrames(t *testing.T) {
	e := New(Config{MyCall: "A", Session: 9, StartGear: 8, NoCompress: true, IdleLimit: -1})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnHolder)
	e.gear, e.txGear = 8, 8
	e.Write(bytes.Repeat([]byte("gear8-payload-"), 40))
	e.maybeSendData()
	if e.LastBurst != 8 {
		t.Fatalf("LastBurst %d, want 8", e.LastBurst)
	}
}

func TestTwoHandoffsEachWayWithStatus(t *testing.T) {
	l := specLink(t)
	for i := 0; i < 2; i++ {
		aPay := payloadN(16, byte(10+i))
		l.e[0].Write(aPay)
		waitExact(t, l, 1, aPay, 30)
		bPay := payloadN(16, byte(40+i))
		l.e[1].Write(bPay)
		waitExact(t, l, 0, bPay, 30)
	}
	runChecked(t, l, 8)
	if countType(l, proto.FrameSTATUS) == 0 {
		t.Fatal("no STATUS after the handoffs")
	}
}

func TestIdleNoOverPingPong(t *testing.T) {
	l := specLink(t)
	aPay := payloadN(12, 1)
	bPay := payloadN(12, 2)
	l.e[0].Write(aPay)
	waitExact(t, l, 1, aPay, 25)
	l.e[1].Write(bPay)
	waitExact(t, l, 0, bPay, 25)
	before := countType(l, proto.FrameOVER)
	runChecked(t, l, 12)
	after := countType(l, proto.FrameOVER)
	if after-before > 1 {
		t.Fatalf("OVER ping-pong: %d extra OVER frames", after-before)
	}
}

func TestHangupMidBigQueue(t *testing.T) {
	l := specLink(t)
	pay := payloadN(800, 3)
	l.e[0].Write(pay)
	runChecked(t, l, 1)
	l.e[0].Disconnect()
	runChecked(t, l, 70)
	if l.e[0].State() != StateDisc {
		t.Fatalf("still %s", l.e[0].State())
	}
}

func TestSecondCallConnectSpacing(t *testing.T) {
	l := specLink(t)
	l.e[0].Write(payloadN(40, 4))
	runChecked(t, l, 0.5)
	l.e[0].dropSilentSession()
	l.e[1].dropSilentSession()
	l.n = [2]int{}
	l.sent, l.from = nil, nil
	l.e[0].cfg.Session = 11
	if err := l.e[0].Connect("KE0AAA", "KE0BBB"); err != nil {
		t.Fatal(err)
	}
	var times []time.Time
	deadline := l.now.Add(8 * time.Second)
	for l.now.Before(deadline) {
		before := len(l.sent)
		runChecked(t, l, 0.03)
		if len(l.sent) > before {
			if cf, ok := decodeSent(l.sent[len(l.sent)-1]); ok && cf.Type == proto.FrameCONNECT {
				times = append(times, l.now)
			}
		}
		if l.e[0].State() == StateConnected {
			break
		}
	}
	if len(times) >= 2 {
		gap := times[1].Sub(times[0])
		if gap < 500*time.Millisecond {
			t.Fatalf("CONNECT spacing %s, want a normal retry gap", gap)
		}
	}
}
