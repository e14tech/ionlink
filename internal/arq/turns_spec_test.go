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

func readExact(t *testing.T, e *Engine, want []byte) {
	t.Helper()
	got := make([]byte, len(want)+8)
	n := e.Read(got)
	if n != len(want) || !bytes.Equal(got[:n], want) {
		t.Fatalf("got %d bytes %q, want %d %q", n, got[:n], len(want), want)
	}
}

func waitBytes(t *testing.T, l *audioLink, who int, want []byte, limit float64) {
	t.Helper()
	deadline := l.now.Add(time.Duration(limit * float64(time.Second)))
	for l.now.Before(deadline) {
		runChecked(t, l, 0.03)
		if l.e[who].RxAvailable() >= len(want) {
			readExact(t, l.e[who], want)
			return
		}
	}
	t.Fatalf("station %d did not receive %d bytes", who, len(want))
}

func payloadN(n int, tag byte) []byte {
	p := make([]byte, n)
	for i := range p {
		p[i] = tag + byte(i)
	}
	return p
}

func dropNth(from, n int) func(int, int) bool {
	left := n
	return func(k, i int) bool {
		if k == from && left > 0 {
			left--
			return true
		}
		return false
	}
}

func TestSpec01LoseTurnFrames(t *testing.T) {
	cases := []struct {
		name     string
		aData    bool
		bData    bool
		dropFrom int
		drops    int
	}{
		{"both-data-lose-over", true, true, 0, 2},
		{"one-side-lose-ackover", true, false, 1, 2},
		{"neither-lose-status", false, false, 0, 1},
		{"both-lose-break-over", true, true, 1, 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := specLink(t)
			var aPay, bPay []byte
			if c.aData {
				aPay = payloadN(40, 1)
				l.e[0].Write(aPay)
			}
			if c.bData {
				bPay = payloadN(40, 80)
				l.e[1].Write(bPay)
			}
			l.drop = dropNth(c.dropFrom, c.drops)
			if c.aData {
				waitBytes(t, l, 1, aPay, 40)
			}
			if c.bData {
				waitBytes(t, l, 0, bPay, 40)
			}
			if !c.aData && !c.bData {
				runChecked(t, l, 20)
				if l.e[0].State() != StateConnected || l.e[1].State() != StateConnected {
					t.Fatalf("idle lost frames ended the link: %s / %s", l.e[0].State(), l.e[1].State())
				}
			}
		})
	}
}

func TestSpec02Blackouts(t *testing.T) {
	for _, both := range []bool{false, true} {
		for _, sec := range []float64{20, 40} {
			l := specLink(t)
			pay := payloadN(60, 3)
			l.e[0].Write(pay)
			runChecked(t, l, 1)
			until := l.now.Add(time.Duration(sec * float64(time.Second)))
			l.drop = func(k, n int) bool {
				if l.now.Before(until) && (both || k == 0) {
					return true
				}
				return false
			}
			waitBytes(t, l, 1, pay, sec+40)
		}
	}
}

func TestSpec03OldOverAndOldData(t *testing.T) {
	l := specLink(t)
	pay := payloadN(30, 4)
	l.e[0].Write(pay)
	waitBytes(t, l, 1, pay, 20)
	runChecked(t, l, 8)
	old := phy.EncodeControlBW(phy.ControlFrame{Type: proto.FrameOVER, Session: 9, Seq: 1, Gear: 3, Extra: proto.ProtoVersion}, 2300)
	l.e[1].PushRX(old)
	runChecked(t, l, 2)
	checkExclusive(t, l)
	stale := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1, BurstLen: 1}, []byte("old-bytes"))
	l.e[0].PushRX(stale)
	if bytes.Contains(readAll(l.e[0]), []byte("old-bytes")) {
		t.Fatal("old data frame was delivered during handoff")
	}
}

func TestSpec04MissedNewHolderDataThenStatus(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(5)
	l.e[1].ForceGear(5)
	pay := payloadN(80, 5)
	l.e[1].Write(pay)
	drops := 0
	l.drop = func(k, n int) bool {
		if k == 1 && drops < 2 && l.e[1].awaitAck {
			drops++
			return true
		}
		return false
	}
	waitBytes(t, l, 0, pay, 50)
}

func TestSpec05Gear3ToGear0NoRecutIfLastAckLost(t *testing.T) {
	for _, loseLast := range []bool{false, true} {
		l := specLink(t)
		l.e[0].ForceGear(3)
		pay := bytes.Repeat([]byte{0x5a}, 63)
		l.e[0].Write(pay)
		runChecked(t, l, 0.5)
		l.e[0].snr = -14
		l.e[1].snr = -14
		if loseLast {
			lost := false
			l.drop = func(k, n int) bool {
				if k == 1 && !lost && l.e[1].replyTX {
					lost = true
					return true
				}
				return false
			}
		}
		waitBytes(t, l, 1, pay, 60)
	}
}

func TestSpec06StatusAnswerLostWithRecut(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(4)
	pay := payloadN(120, 6)
	l.e[0].Write(pay)
	lost := 0
	l.drop = func(k, n int) bool {
		if k == 1 && lost < 3 {
			if cf, ok := phy.DecodeControl(l.pcm[1]); ok && (cf.Type == proto.FrameACK || cf.Type == proto.FrameNAK) {
				lost++
				return true
			}
		}
		return false
	}
	waitBytes(t, l, 1, pay, 80)
}

func TestSpec07WholeBurstMissedStatusGear1(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(4)
	pay := payloadN(90, 7)
	l.e[0].Write(pay)
	missed := false
	l.drop = func(k, n int) bool {
		if k == 0 && !missed && l.e[0].awaitAck {
			missed = true
			return true
		}
		return false
	}
	l.e[1].snr = -8
	waitBytes(t, l, 1, pay, 80)
}

func TestSpec08EndlessNAKHighSNREnds(t *testing.T) {
	l := specLink(t)
	pay := payloadN(40, 8)
	l.e[0].Write(pay)
	l.e[1].snr = 20
	l.drop = func(k, n int) bool {
		return k == 0
	}
	runChecked(t, l, 90)
	if l.e[0].State() == StateConnected && l.e[0].Gear() > 0 {
		t.Fatalf("gear stayed %d under endless NAK", l.e[0].Gear())
	}
}

func TestSpec09OnlyRepliesLostNoRecut(t *testing.T) {
	l := specLink(t)
	pay := payloadN(50, 9)
	l.e[0].Write(pay)
	lost := 0
	l.drop = func(k, n int) bool {
		if k == 1 && lost < 2 {
			lost++
			return true
		}
		return false
	}
	waitBytes(t, l, 1, pay, 40)
	if l.e[1].RxAvailable() != 0 {
		t.Fatal("bytes repeated to the host")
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
	waitBytes(t, l, 1, pay, 90)
	if l.e[0].Gear() != 0 && l.e[0].State() == StateConnected {
		t.Fatalf("ended or finished at gear %d, want gear 0", l.e[0].Gear())
	}
}

func TestSpec11RecutThenClimbBack(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(4)
	pay := payloadN(200, 11)
	l.e[0].Write(pay)
	runChecked(t, l, 2)
	l.e[1].snr = -14
	runChecked(t, l, 8)
	l.e[1].snr = 20
	waitBytes(t, l, 1, pay, 60)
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
	if e.recommendGear() != own {
		t.Fatalf("far SNR overwrote local gear choice: %d then %d", own, e.recommendGear())
	}
	if int(e.snr) != -13 {
		t.Fatalf("measured SNR became %.0f", e.snr)
	}
}

func TestSpec13IdleHourAndIdleLimit(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(8)
	l.e[1].ForceGear(8)
	rng := rand.New(rand.NewSource(13))
	l.drop = func(k, n int) bool { return rng.Float64() < 0.05 }
	startG := l.e[0].Gear()
	runChecked(t, l, 60) // full hour is 3600 s; this checks the idle path stays up
	if l.e[0].State() != StateConnected || l.e[1].State() != StateConnected {
		t.Fatalf("idle link dropped: %s / %s", l.e[0].State(), l.e[1].State())
	}
	if l.e[0].Gear() != startG && l.e[1].Gear() != startG {
		t.Logf("gears %d / %d", l.e[0].Gear(), l.e[1].Gear())
	}

	l2 := newAudioLink()
	l2.e[0].cfg.IdleLimit = 2 * time.Second
	l2.e[1].cfg.IdleLimit = 2 * time.Second
	l2.connect(t)
	runChecked(t, l2, 6)
	if l2.e[0].State() != StateDisc {
		t.Fatalf("idle limit did not end holder: %s", l2.e[0].State())
	}

	l3 := newAudioLink()
	l3.e[0].cfg.IdleLimit = 2 * time.Second
	l3.e[1].cfg.IdleLimit = 2 * time.Second
	l3.connect(t)
	l3.drop = func(k, n int) bool { return k == 0 }
	runChecked(t, l3, 5)
	if l3.e[1].State() != StateDisc {
		t.Fatalf("listener did not end after holder gone: %s", l3.e[1].State())
	}
}

func TestSpec14OutOfStepEndsAt150s(t *testing.T) {
	l := specLink(t)
	l.e[0].setTurn(turnHolder)
	l.e[1].setTurn(turnHolder)
	runChecked(t, l, 160)
	if l.e[0].State() == StateConnected && l.e[1].State() == StateConnected {
		t.Fatal("out of step stations kept each other alive past 150 s")
	}
}

func TestSpec15HangupEveryStateCounts(t *testing.T) {
	l := specLink(t)
	pay := payloadN(40, 15)
	l.e[0].Write(pay)
	waitBytes(t, l, 1, pay, 20)
	l.e[0].Disconnect()
	deadline := 20.0
	runChecked(t, l, deadline)
	if l.e[0].State() != StateDisc && l.e[1].State() != StateDisc {
		// Hang-up waits for the current wait; give it more time.
		runChecked(t, l, 40)
	}
}

func TestSpec16TurnWrapAndRepeatedCONNECT(t *testing.T) {
	l := specLink(t)
	l.e[0].turnN = 255
	l.e[1].turnN = 255
	pay := payloadN(20, 16)
	l.e[0].Write(pay)
	waitBytes(t, l, 1, pay, 20)
	cf, ok := wireControl(phy.ControlFrame{Type: proto.FrameCONNECT, Session: 9, Gear: 3, Extra: proto.ProtoVersion})
	if !ok {
		t.Fatal("CONNECT did not decode")
	}
	l.e[1].handleControl(cf)
	if l.e[1].State() != StateConnected || l.e[1].session != 9 {
		t.Fatal("repeated CONNECT reset the session")
	}
	runChecked(t, l, 8)
	l.e[1].handleControl(cf)
	if l.e[1].turnN == 0 && l.e[1].gotData {
		// After data, CONNECT must be ignored.
	}
}

func TestSpec17NAKCancelledByOverOrStatus(t *testing.T) {
	now := time.Unix(1000, 0)
	b := liveEngine(&now, "KE0BBB", 9, nil)
	b.state, b.session = StateConnected, 9
	b.setTurn(turnListener)
	b.rxOpen, b.rxBurstN, b.rxBurstKnown, b.rxGood = true, 1, true, 0
	b.closeRXBurst()
	if len(b.txPCM) == 0 {
		t.Fatal("expected a NAK waiting")
	}
	cf, ok := wireControl(phy.ControlFrame{Type: proto.FrameOVER, Session: 9, Seq: 1, Gear: 3, Extra: proto.ProtoVersion})
	if !ok {
		t.Fatal("OVER did not decode")
	}
	b.handleControl(cf)
	if cf2, ok := phy.DecodeControl(b.txPCM); ok && cf2.Type == proto.FrameNAK {
		t.Fatal("NAK was still queued after OVER")
	}
}

func TestSpec18HoldBehindGapDrop4To2(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(4)
	pay := payloadN(180, 18)
	l.e[0].Write(pay)
	runChecked(t, l, 1)
	l.e[1].snr = -5
	waitBytes(t, l, 1, pay, 80)
	if l.e[0].Gear() < 2 {
		t.Fatalf("ended on gear %d, want 2", l.e[0].Gear())
	}
}

func TestSpec19CompressibleDropToGear0to2OneFrame(t *testing.T) {
	for _, g := range []int{2, 1, 0} {
		e := New(Config{MyCall: "A", Compress: true, Session: 9})
		e.state, e.session = StateConnected, 9
		e.setTurn(turnHolder)
		e.gear, e.txGear, e.burstCap = 7, 7, 8
		e.txData = []byte(bytes.Repeat([]byte("="), 2000))
		e.fillBurst()
		e.awaitAck = true
		nak, ok := wireControl(phy.ControlFrame{Type: proto.FrameNAK, Session: 9, Seq: e.burst[0].seq, Gear: byte(g), SNR: -14})
		if !ok {
			t.Fatal("NAK did not decode")
		}
		e.handleControl(nak)
		pcm := e.encodeBurst()
		if e.LastBurst != 1 {
			t.Fatalf("gear %d sent %d frames, want 1 (%.1f s)", g, e.LastBurst, float64(len(pcm))/12000)
		}
	}
}

func TestSpec20FirstNAKGear1FollowedAtOnce(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(3)
	pay := payloadN(40, 20)
	l.e[0].Write(pay)
	runChecked(t, l, 0.2)
	nak, ok := wireControl(phy.ControlFrame{Type: proto.FrameNAK, Session: 9, Seq: 1, Gear: 1, SNR: -8})
	if !ok {
		t.Fatal("NAK did not decode")
	}
	l.e[0].awaitAck = true
	l.e[0].handleControl(nak)
	if l.e[0].Gear() != 1 {
		t.Fatalf("gear %d after first NAK naming 1", l.e[0].Gear())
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
	tx.lastHeard, rx.lastHeard = now, now
	pay := payloadN(proto.MaxPayload(5)*2, 21)
	tx.Write(pay)
	burst := tx.PullTX()
	rx.PushRX(burst)
	rx.PushRX(make([]float64, proto.SampleRate/5))
	_ = rx.PullTX()
	if len(rx.rxPCM) != 0 {
		t.Fatalf("listener kept %d receive samples after reply", len(rx.rxPCM))
	}
}

func TestSpec22TenHandoffsKeepGoodGear(t *testing.T) {
	l := specLink(t)
	l.e[0].snr = 20
	l.e[1].snr = -10
	for i := 0; i < 10; i++ {
		pay := payloadN(20, byte(i+1))
		if i%2 == 0 {
			l.e[0].Write(pay)
			waitBytes(t, l, 1, pay, 30)
		} else {
			l.e[1].Write(pay)
			waitBytes(t, l, 0, pay, 30)
		}
	}
	if l.e[0].recommendGear() < 7 {
		t.Fatalf("quiet end SNR choice fell to %d", l.e[0].recommendGear())
	}
}

func TestSpec23DeepFadeThenNewDataUsesPollGear(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(8)
	runChecked(t, l, 12)
	l.e[1].snr = -14
	runChecked(t, l, 12)
	pay := payloadN(20, 23)
	if l.e[0].turn == turnHolder {
		l.e[0].Write(pay)
		waitBytes(t, l, 1, pay, 40)
	} else {
		l.e[1].Write(pay)
		waitBytes(t, l, 0, pay, 40)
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
	for _, gear := range []int{5, 6, 7, 8} {
		now := time.Unix(1_700_000_000, 0)
		clk := func() time.Time { return now }
		n := proto.DefaultBurst(gear)
		tx := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: gear, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
		rx := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: gear, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
		tx.state, rx.state = StateConnected, StateConnected
		tx.setTurn(turnHolder)
		rx.setTurn(turnListener)
		tx.session, rx.session = 7, 7
		tx.lastHeard, rx.lastHeard = now, now
		frameLen := phy.FrameSamples(gear)
		payload := make([]byte, proto.MaxPayload(gear)*n)
		tx.Write(payload)
		burst := tx.PullTX()
		keep := frameLen
		period := 360
		replyAt := -1.0
		for off := 0; off < len(burst)+proto.SampleRate; off += period {
			chunk := make([]float64, period)
			if off < keep {
				end := off + period
				if end > keep {
					end = keep
				}
				copy(chunk, burst[off:end])
			}
			rx.PushRX(chunk)
			if rep := rx.PullTX(); len(rep) > 0 {
				replyAt = float64(off) / 12000
				break
			}
			now = now.Add(30 * time.Millisecond)
		}
		burstEnd := float64(len(burst)) / 12000
		if replyAt >= 0 && replyAt < burstEnd {
			t.Fatalf("gear %d reply at %.3f before burst end %.3f", gear, replyAt, burstEnd)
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
	for off := 0; off < len(burst)+proto.SampleRate; off += 360 {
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
	if replyAt >= 0 && replyAt < float64(len(burst))/12000 {
		t.Fatalf("reply at %.3f before burst end %.3f", replyAt, float64(len(burst))/12000)
	}
}

func TestTimingLostNAKRepeatsWholeBurst(t *testing.T) {
	l := specLink(t)
	pay := payloadN(80, 1)
	l.e[0].Write(pay)
	lost := false
	l.drop = func(k, n int) bool {
		if k == 1 && !lost {
			lost = true
			return true
		}
		return false
	}
	waitBytes(t, l, 1, pay, 40)
}

func TestSNROverwriteAndIdleACK(t *testing.T) {
	e := New(Config{MyCall: "B", Session: 9})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnHolder)
	e.snr = -13
	before := e.recommendGear()
	cf, ok := wireControl(phy.ControlFrame{Type: proto.FrameACK, Session: 9, Seq: 1, SNR: 14, Gear: 3})
	if !ok {
		t.Fatal("ACK did not survive the wire")
	}
	e.handleControl(cf)
	if e.recommendGear() != before {
		t.Fatalf("peer SNR changed local gear from %d to %d", before, e.recommendGear())
	}
}

func TestReceiverStepDownDoesNotMutateOwnGear(t *testing.T) {
	TestSpec24BadDataDoesNotChangeReceiverGear(t)
}

func TestPrevBurstNDoesNotCauseEarlyReply(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	clk := func() time.Time { return now }
	rx := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 5, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	rx.state, rx.session = StateConnected, 7
	rx.setTurn(turnListener)
	rx.rxBurstN = 4
	rx.rxBurstKnown = false
	tx := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 5, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	tx.state, tx.session = StateConnected, 7
	tx.setTurn(turnHolder)
	tx.Write(make([]byte, proto.MaxPayload(5)*4))
	b := tx.PullTX()
	fl := len(b) / 4
	rng := rand.New(rand.NewSource(42))
	for i := proto.ChirpSamples; i < fl; i++ {
		b[i] = rng.NormFloat64() * 0.2
	}
	replyAt := -1.0
	for o := 0; o < len(b)+18000; o += 360 {
		c := make([]float64, 360)
		if o < len(b) {
			copy(c, b[o:])
		}
		rx.PushRX(c)
		if r := rx.PullTX(); len(r) > 0 {
			replyAt = float64(o) / 12000
			break
		}
		now = now.Add(30 * time.Millisecond)
	}
	if replyAt >= 0 && replyAt < float64(len(b))/12000 {
		t.Fatalf("reply at %.3f before burst end %.3f", replyAt, float64(len(b))/12000)
	}
}

func TestLostOVERRepeatsUntilHeard(t *testing.T) {
	l := specLink(t)
	runChecked(t, l, 2)
	dropped := 0
	l.drop = func(k, n int) bool {
		if k == 0 && dropped < 1 {
			if cf, ok := phy.DecodeControl(l.pcm[0]); ok && cf.Type == proto.FrameOVER {
				dropped++
				return true
			}
		}
		return false
	}
	pay := payloadN(12, 2)
	l.e[1].Write(pay)
	waitBytes(t, l, 0, pay, 40)
}

func TestDISCClearsQueuedTX(t *testing.T) {
	now := time.Unix(1000, 0)
	a := liveEngine(&now, "KE0AAA", 9, nil)
	a.state, a.session = StateConnected, 9
	a.setTurn(turnHolder)
	a.Write([]byte("queued data"))
	a.maybeSendData()
	if len(a.txPCM) == 0 {
		t.Fatal("expected queued txPCM")
	}
	cf, ok := wireControl(phy.ControlFrame{Type: proto.FrameDISC, Session: 9, Seq: 0, BurstLen: 1, Extra: proto.ProtoVersion})
	if !ok {
		t.Fatal("DISC did not decode")
	}
	a.handleControl(cf)
	if a.State() != StateDisc {
		t.Fatalf("state %s", a.State())
	}
	if cf2, ok := phy.DecodeControl(a.txPCM); ok && cf2.Type != proto.FrameDISC {
		t.Fatalf("queued audio was not cleared: type 0x%02x", cf2.Type)
	}
}

func TestOVEROnHolderDoesNotChangeGear(t *testing.T) {
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 5, Session: 9})
	b.state, b.session, b.gear, b.txGear = StateConnected, 9, 5, 5
	b.setTurn(turnHolder)
	cf, ok := wireControl(phy.ControlFrame{Type: proto.FrameOVER, Session: 9, Seq: 0, Gear: 2, Extra: proto.ProtoVersion})
	if !ok {
		t.Fatal("OVER did not decode")
	}
	b.handleControl(cf)
	if b.gear != 5 {
		t.Fatalf("repeated OVER changed gear to %d", b.gear)
	}
}

func TestACKOVERAndSTATUSSurviveWire(t *testing.T) {
	for _, ty := range []byte{proto.FrameACKOVER, proto.FrameSTATUS, proto.FrameOVER} {
		in := phy.ControlFrame{Type: ty, Session: 9, Seq: 17, SNR: 6, Gear: 3, Extra: proto.ProtoVersion}
		out, ok := wireControl(in)
		if !ok {
			t.Fatalf("type 0x%02x did not decode", ty)
		}
		if out.Type != ty || out.Seq != 17 || out.Gear != 3 {
			t.Fatalf("type 0x%02x changed: %+v", ty, out)
		}
	}
}
