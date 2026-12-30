package arq

import (
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestPackUnpackEngineControlFrames(t *testing.T) {
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, StartGear: 3})
	e.snr, e.snrValid = 6, true
	e.appSig = true
	cases := []ctrlFrame{
		{Type: proto.FrameCONNECT, Session: 9, To: "KE0BBB", From: "KE0AAA", Long: true},
		{Type: proto.FrameCONACK, Session: 9, To: "KE0AAA", From: "KE0BBB", Gear: 3, FirstGear: 3, Long: true},
		{Type: ctrlRefuse, Session: 9, To: "KE0AAA", From: "KE0BBB", Reason: refuseBandwidth, Long: true},
		{Type: proto.FrameACK, Session: 9, Seq: 4, SACK: 0x05, Gear: 3, APP: true},
		{Type: proto.FrameNAK, Session: 9, Seq: 7, SACK: 0x01, Gear: 2},
		{Type: proto.FrameBREAK, Session: 9, Seq: 8, SACK: 0x40, Gear: 4, APP: true},
		{Type: proto.FrameOVER, Session: 9, Seq: 3, Gear: 5},
		{Type: proto.FrameACKOVER, Session: 9, Seq: 3, Gear: 4},
		{Type: proto.FrameSTATUS, Session: 9, Seq: 2, Gear: 3},
		{Type: proto.FrameDISC, Session: 9, Seq: 11, Gear: 3, Echo: false, Long: true, From: "KE0AAA"},
	}
	for _, in := range cases {
		pcm, err := e.packAndModulate(in)
		if err != nil {
			t.Fatalf("modulate %+v: %v", in, err)
		}
		got, ok := decodeCtrlPCM(pcm)
		if !ok {
			t.Fatalf("decode %+v failed, pcm %d", in, len(pcm))
		}
		if got.Type != in.Type || got.Session != in.Session {
			t.Fatalf("type/session %+v -> %+v", in, got)
		}
		switch in.Type {
		case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK:
			if got.Seq != in.Seq || got.SACK != in.SACK || got.Gear != in.Gear {
				t.Fatalf("ack fields %+v -> %+v", in, got)
			}
			if in.Type != proto.FrameNAK && got.APP != e.appSig && in.APP {
				// APP is applied at queue time; packAndModulate uses the frame flag.
			}
			if got.APP != in.APP {
				t.Fatalf("APP %+v -> %+v", in, got)
			}
		case proto.FrameOVER, proto.FrameACKOVER, proto.FrameSTATUS:
			if got.Seq != in.Seq || got.Gear != in.Gear {
				t.Fatalf("turn fields %+v -> %+v", in, got)
			}
			if got.SNR != phy.FSKCtrlSNRDBFromCode(e.snrCode()) {
				t.Fatalf("SNR code %d, want %d", got.SNR, phy.FSKCtrlSNRDBFromCode(e.snrCode()))
			}
		case proto.FrameCONNECT, proto.FrameCONACK:
			if got.To != in.To || got.From != in.From || got.Version != proto.ProtoVersion {
				t.Fatalf("callsign %+v -> %+v", in, got)
			}
		case proto.FrameDISC:
			if got.Seq != in.Seq || got.Echo != in.Echo {
				t.Fatalf("DISC %+v -> %+v", in, got)
			}
		}
	}
}

func TestSACKBit0AndSeqWrap(t *testing.T) {
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, StartGear: 3, Session: 9, NoCompress: true})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnHolder)
	e.seq = 255
	e.burst = []txCodeword{
		{seq: 255, user: []byte("a"), air: []byte("a")},
		{seq: 0, user: []byte("b"), air: []byte("b")},
		{seq: 1, user: []byte("c"), air: []byte("c")},
	}
	e.awaitAck = true
	cf := ctrlFrame{Type: proto.FrameACK, Session: 9, Seq: 255, SACK: 0x01, Gear: 3} // bit 0 = seq 0 held
	if !e.applySACK(cf) {
		t.Fatal("SACK bit 0 rejected")
	}
	if e.burst[0].ack {
		t.Fatal("next_exp itself marked acked")
	}
	held := false
	for _, cw := range e.burst {
		if cw.seq == 0 && cw.ack {
			held = true
		}
	}
	if !held {
		t.Fatal("seq 0 (next_exp+1) was not held across wrap")
	}
}

func TestConnectCallsignsAndRefusals(t *testing.T) {
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 3})
	injectCONNECT(b, 9, "KE0AAA")
	if b.State() != StateConnected || b.peer != "KE0AAA" {
		t.Fatalf("answer state %s peer %s", b.State(), b.peer)
	}
	tx := b.PullTX()
	cf, ok := decodeCtrlPCM(tx)
	if !ok || cf.Type != proto.FrameCONACK || cf.To != "KE0AAA" || cf.From != "KE0BBB" {
		t.Fatalf("CONACK %+v ok=%v", cf, ok)
	}

	other := New(Config{MyCall: "KE0CCC", Bandwidth: 2300, Listen: true})
	other.handleControl(testCONNECT(9, "KE0AAA", "KE0BBB"))
	if other.State() != StateDisc {
		t.Fatal("call to another station was answered")
	}

	off := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: false})
	off.handleControl(testCONNECT(4, "KE0AAA", "KE0BBB"))
	if off.State() != StateDisc || len(off.PullTX()) != 0 {
		t.Fatal("LISTEN OFF was not silent")
	}

	bw := New(Config{MyCall: "KE0BBB", Bandwidth: 500, Listen: true})
	bw.handleControl(testCONNECT(4, "KE0AAA", "KE0BBB")) // default 2300
	pcm := bw.PullTX()
	ref, ok := decodeCtrlPCM(pcm)
	if !ok || ref.Type != ctrlRefuse || ref.Reason != refuseBandwidth {
		t.Fatalf("bandwidth refusal %+v ok=%v", ref, ok)
	}

	ver := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true})
	bad := testCONNECT(4, "KE0AAA", "KE0BBB")
	bad.Version = 8
	ver.handleControl(bad)
	pcm = ver.PullTX()
	ref, ok = decodeCtrlPCM(pcm)
	if !ok || ref.Type != ctrlRefuse || ref.Reason != refuseVersion {
		t.Fatalf("version refusal %+v ok=%v", ref, ok)
	}

	caller := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, Session: 9})
	var lines []string
	caller.cfg.OnEvent = func(ev Event) { lines = append(lines, ev.Line) }
	caller.Connect("KE0AAA", "KE0BBB")
	caller.handleControl(ctrlFrame{Type: ctrlRefuse, Session: 9, To: "KE0AAA", From: "KE0BBB", Reason: refuseBusy, Version: 8, Long: true})
	if caller.State() != StateDisc {
		t.Fatal("refusal did not end the call")
	}
	found := false
	for _, line := range lines {
		if line == "DISCONNECTED REFUSED busy" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing refusal event: %v", lines)
	}

	rep := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 3})
	injectCONNECT(rep, 9, "KE0AAA")
	rep.PullTX()
	rep.NoteTXDone()
	injectCONNECT(rep, 9, "KE0AAA")
	if len(rep.PullTX()) == 0 {
		t.Fatal("repeated CONNECT was not answered")
	}
}

func TestSessionFilterAndReservedIgnored(t *testing.T) {
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, Session: 9, StartGear: 3})
	e.Connect("KE0AAA", "KE0BBB")
	injectCONACK(e, 9, "KE0BBB")
	e.state, e.session = StateConnected, 9
	e.setTurn(turnHolder)
	e.awaitAck = true
	e.handleFSKFrame(phy.FSKCtrlEvent{
		Kind:   phy.FSKCtrlEventFrame,
		Length: phy.FSKCtrlLengthShort,
		Result: phy.FSKCtrlResult{Short: &phy.FSKCtrlShortFrame{Type: phy.FSKCtrlShortACK, Session: 8, NextExp: 1}},
	})
	if !e.awaitAck {
		t.Fatal("wrong-session ACK was accepted")
	}
	e.handleControl(ctrlFrame{Type: proto.FrameACK, Session: 0, Seq: 1, Gear: 3})
	if !e.awaitAck {
		t.Fatal("session 0 ACK was accepted")
	}
	if _, ok := decodeFSKEvent(phy.FSKCtrlEvent{Kind: phy.FSKCtrlEventFrame, Result: phy.FSKCtrlResult{Reserved: true}}); ok {
		t.Fatal("reserved frame decoded as usable")
	}
	if _, ok := decodeFSKEvent(phy.FSKCtrlEvent{Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthShort, Result: phy.FSKCtrlResult{}}); ok {
		t.Fatal("nil short payload accepted")
	}
}

func TestBothCRCDuplicateIgnoredUnlessFirstInvalid(t *testing.T) {
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true})
	short := phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthShort, Start: 100, Score: 0.20,
		Result: phy.FSKCtrlResult{Short: &phy.FSKCtrlShortFrame{Type: phy.FSKCtrlShortACK, Session: 9}},
	}
	e.handleFSKFrame(short)
	long := phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthLong, Start: 100, Score: 0.20, Duplicate: true,
		Result: phy.FSKCtrlResult{Long: &phy.FSKCtrlLongFrame{
			Version: 9, Purpose: phy.FSKCtrlPurposeCall, Session: 9, To: "KE0BBB", From: "KE0AAA", Bandwidth: 1,
		}},
	}
	e.handleFSKFrame(long)
	if e.State() != StateConnected {
		t.Fatal("valid long frame was hidden by a false short duplicate")
	}
}

func TestTimersAndLockHolds(t *testing.T) {
	if proto.ShortWaitMs != 6020 || proto.LongWaitMs != 7020 || proto.ConackWaitMs != 10600 {
		t.Fatalf("waits short=%d long=%d conack=%d", proto.ShortWaitMs, proto.LongWaitMs, proto.ConackWaitMs)
	}
	if proto.CallMaxRetry != 4 || proto.SilentSessionSec != 270 || proto.IdleStatusPeriodMs != 75000 {
		t.Fatal("retry/silence/idle constants")
	}
	if proto.ListenerNoLockMs != 7000 || proto.ProtoVersion != 9 {
		t.Fatal("listener wait or version")
	}
	if shortLockHoldSamples() != int64(phy.FSKCtrlShortSamples)+msSamples(500) {
		t.Fatalf("short lock %d", shortLockHoldSamples())
	}
	if longLockHoldSamples() != int64(phy.FSKCtrlLongSamples)+msSamples(500) {
		t.Fatalf("long lock %d", longLockHoldSamples())
	}
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, LiveTiming: true, Session: 9})
	e.armWait(waitShort)
	if e.waitNeed != int64(phy.FSKCtrlShortSamples)+msSamples(proto.ShortWaitExtraMs) {
		t.Fatalf("short wait %d", e.waitNeed)
	}
	e.armWait(waitLong)
	if e.waitNeed != msSamples(proto.LongWaitMs) {
		t.Fatalf("long wait %d", e.waitNeed)
	}
}

func TestRXLockArrivingAndCancel(t *testing.T) {
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, LiveTiming: true})
	e.handleFSKEvents()
	e.fskEvents = []phy.FSKCtrlEvent{{
		Kind: phy.FSKCtrlEventArriving, Length: phy.FSKCtrlLengthShort, Start: 10, ExpectedEnd: 10 + phy.FSKCtrlShortSamples,
	}}
	e.handleFSKEvents()
	if !e.rxLockHolding() {
		t.Fatal("arriving event did not hold RX lock")
	}
	e.fskEvents = []phy.FSKCtrlEvent{{
		Kind: phy.FSKCtrlEventCancelled, Length: phy.FSKCtrlLengthShort, Start: 10,
	}}
	e.handleFSKEvents()
	if e.fskLock {
		t.Fatal("cancel did not release FSK lock")
	}
}

func TestDISCPlusIDEcho(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, Session: 9, StartGear: 3})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, Session: 9, StartGear: 3})
	a.Connect("KE0AAA", "KE0BBB")
	b.PushRX(a.PullTX())
	a.PushRX(b.PullTX())
	if a.State() != StateConnected || b.State() != StateConnected {
		t.Fatalf("setup %s %s", a.State(), b.State())
	}
	a.Disconnect()
	disc := a.PullTX()
	cf, ok := decodeCtrlPCM(disc)
	if !ok || cf.Type != proto.FrameDISC || cf.Echo {
		t.Fatalf("DISC %+v ok=%v", cf, ok)
	}
	b.PushRX(disc)
	if b.State() != StateDisc {
		t.Fatal("DISC did not end the session")
	}
	echo := b.PullTX()
	ef, ok := decodeCtrlPCM(echo)
	if !ok || ef.Type != proto.FrameDISC || !ef.Echo {
		t.Fatalf("echo %+v ok=%v", ef, ok)
	}
	a.PushRX(echo)
	if len(a.PullTX()) != 0 {
		t.Fatal("echo was answered")
	}
}

func TestDataThreeSecondsAfterControlIsDelivered(t *testing.T) {
	now := time.Unix(1000, 0)
	rx := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 3, Session: 9, LiveTiming: true, Now: func() time.Time { return now }, NoCompress: true, IdleLimit: -1})
	rx.state, rx.session = StateConnected, 9
	rx.gear, rx.txGear = 1, 1
	rx.setTurn(turnListener)
	p := []byte("01234567890123456789")
	ctl := encodeCtrlPCM(ctrlFrame{Type: proto.FrameACK, Session: 71, Seq: 2, Gear: 3})
	gap := make([]float64, 3*proto.SampleRate)
	data := phy.EncodeDataFrame(0, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1}, p)
	audio := append(append(append([]float64(nil), ctl...), gap...), data...)
	audio = append(audio, make([]float64, proto.SampleRate)...)
	var got []byte
	maxPCM := 0
	for off := 0; off < len(audio); off += 360 {
		end := off + 360
		if end > len(audio) {
			end = len(audio)
		}
		rx.PushRX(audio[off:end])
		now = now.Add(30 * time.Millisecond)
		if len(rx.rxPCM) > maxPCM {
			maxPCM = len(rx.rxPCM)
		}
		if n := rx.RxAvailable(); n > 0 {
			buf := make([]byte, n)
			got = append(got, buf[:rx.Read(buf)]...)
		}
	}
	if string(got) != string(p) {
		t.Fatalf("got %d bytes, want the 20 sent", len(got))
	}
	// The short control frame itself is 61440 samples, and the 2 s search
	// window may still hold the tail after it. The buffer must not keep the
	// whole 3 s gap plus the data frame.
	if maxPCM > 8*proto.SampleRate {
		t.Fatalf("receive buffer grew to %d samples", maxPCM)
	}
	if len(rx.rxPCM) > 2*proto.SampleRate {
		t.Fatalf("receive buffer stayed at %d samples", len(rx.rxPCM))
	}
}

func TestNoteTXDoneRearmsTimedReply(t *testing.T) {
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, Session: 9, LiveTiming: true})
	if err := e.Connect("KE0AAA", "KE0BBB"); err != nil {
		t.Fatal(err)
	}
	e.PullTX()
	e.disarmTimedReply()
	if e.timedArmed {
		t.Fatal("timed reply stayed armed")
	}
	e.rxSamples = 5000
	e.NoteTXDone()
	if !e.timedArmed {
		t.Fatal("NoteTXDone did not re-arm the timed reply")
	}
}

func TestFSKLockExpiryReleasesHold(t *testing.T) {
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, LiveTiming: true})
	e.holdFSKLock(phy.FSKCtrlEvent{Kind: phy.FSKCtrlEventArriving, Length: phy.FSKCtrlLengthShort, Start: 10, ExpectedEnd: 10 + phy.FSKCtrlShortSamples})
	if !e.fskLock || !e.rxLock {
		t.Fatal("FSK lock was not held")
	}
	e.rxSamples = e.fskLockUntil
	if e.fskLockHolding() {
		t.Fatal("expired FSK lock still holding")
	}
	if e.fskLock || e.fskLockUntil != 0 || e.fskFrameEnd != 0 || e.rxLock {
		t.Fatalf("expiry left lock state fsk=%v until=%d end=%d rx=%v", e.fskLock, e.fskLockUntil, e.fskFrameEnd, e.rxLock)
	}
}

func TestFSKNoticeDuringDataLockKeepsChirp(t *testing.T) {
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, LiveTiming: true, Session: 9})
	e.state, e.session = StateConnected, 9
	e.setRXLock(true)
	e.rxLockChirp = true
	e.rxLockOff = 100
	e.handleFSKEvents()
	e.fskEvents = []phy.FSKCtrlEvent{{Kind: phy.FSKCtrlEventArriving, Length: phy.FSKCtrlLengthShort, Start: 40, ExpectedEnd: 40 + phy.FSKCtrlShortSamples}}
	e.handleFSKEvents()
	if !e.fskLock {
		t.Fatal("FSK notice during a data lock was not recorded")
	}
	if !e.rxLockChirp || e.rxLockOff != 100 {
		t.Fatal("FSK notice disturbed the data chirp lock")
	}
	e.setRXLock(false)
	if !e.rxLock || e.rxLockChirp {
		t.Fatal("ending the data lock dropped rxLock while the FSK lock was held")
	}
}

func TestIgnoredConnectDoesNotDisarmOrChangeSNR(t *testing.T) {
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, Session: 9, LiveTiming: true})
	if err := e.Connect("KE0AAA", "KE0BBB"); err != nil {
		t.Fatal(err)
	}
	e.armTimedReply()
	e.ctrlSNR, e.ctrlSNRValid = 11, true
	e.handleFSKFrame(phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthLong, Start: 8, SNRValid: true, SNRDB: -3,
		Result: phy.FSKCtrlResult{Long: &phy.FSKCtrlLongFrame{Version: 9, Purpose: phy.FSKCtrlPurposeCall, Session: 4, To: "KE0AAA", From: "KE0CCC", Bandwidth: 1}},
	})
	if !e.timedArmed {
		t.Fatal("ignored CONNECT disarmed the timed reply")
	}
	if !e.ctrlSNRValid || e.ctrlSNR != 11 {
		t.Fatalf("ignored CONNECT changed ctrlSNR to %.1f valid=%v", e.ctrlSNR, e.ctrlSNRValid)
	}
	e.handleFSKFrame(phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthLong, Start: 20, SNRValid: true, SNRDB: 2,
		Result: phy.FSKCtrlResult{Long: &phy.FSKCtrlLongFrame{Version: 9, Purpose: phy.FSKCtrlPurposeRefusal, Session: 3, To: "KE0AAA", From: "KE0BBB", Reason: 0}},
	})
	if !e.timedArmed {
		t.Fatal("wrong-session refusal disarmed the timed reply")
	}
	if e.ctrlSNR != 11 {
		t.Fatalf("wrong-session refusal changed ctrlSNR to %.1f", e.ctrlSNR)
	}
}

func TestBothCRCValidEarlierIgnoresLaterDuplicate(t *testing.T) {
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true})
	e.handleFSKFrame(phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthLong, Start: 50, Score: 0.12,
		Result: phy.FSKCtrlResult{Long: &phy.FSKCtrlLongFrame{Version: 9, Purpose: phy.FSKCtrlPurposeCall, Session: 9, To: "KE0BBB", From: "KE0AAA", Bandwidth: 1}},
	})
	if e.State() != StateConnected {
		t.Fatal("first valid CONNECT was not accepted")
	}
	e.peerSig = false
	e.handleFSKFrame(phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthShort, Start: 50, Score: 0.90, Duplicate: true,
		Result: phy.FSKCtrlResult{Short: &phy.FSKCtrlShortFrame{Type: phy.FSKCtrlShortACK, Session: 9, NextExp: 1, APP: true}},
	})
	if e.peerSig {
		t.Fatal("duplicate ACK after accepted CONNECT changed peer signal")
	}
	if e.State() != StateConnected || e.session != 9 {
		t.Fatal("later duplicate changed the session")
	}

	s := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, Session: 9, StartGear: 3})
	s.state, s.session, s.peer = StateConnected, 9, "KE0AAA"
	s.setTurn(turnListener)
	s.handleFSKFrame(phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthShort, Start: 80, Score: 0.15,
		Result: phy.FSKCtrlResult{Short: &phy.FSKCtrlShortFrame{Type: phy.FSKCtrlShortACK, Session: 9, NextExp: 1}},
	})
	s.handleFSKFrame(phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthLong, Start: 80, Score: 0.90, Duplicate: true,
		Result: phy.FSKCtrlResult{Long: &phy.FSKCtrlLongFrame{
			Version: 9, Purpose: phy.FSKCtrlPurposeStationID, Session: 9, From: "KE0AAA",
			Kind:  phy.FSKCtrlIDKindACKID,
			Inner: phy.FSKCtrlAckIDInner{Type: phy.FSKCtrlShortDISC, NextExp: 1},
		}},
	})
	if s.State() != StateConnected {
		t.Fatal("higher-scoring duplicate DISC ended the session")
	}
}

func TestSessionEndClearsPeerSigAndFSK(t *testing.T) {
	var lines []string
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, Session: 9, OnEvent: func(ev Event) { lines = append(lines, ev.Line) }})
	injectCONNECT(e, 9, "KE0AAA")
	e.peerSig = true
	e.snrValid, e.peerSNRValid, e.ctrlSNRValid = true, true, true
	e.fskHeard = []fskHeard{{start: 1, valid: true}}
	e.lastFSKEnd = 99
	e.Abort()
	if e.peerSig || e.snrValid || e.peerSNRValid || e.ctrlSNRValid || e.lastFSKEnd != 0 || len(e.fskHeard) != 0 {
		t.Fatal("session end left peer signal, SNR validity, or FSK state")
	}
	found := false
	for _, line := range lines {
		if line == "PEER_SIG OFF" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing PEER_SIG OFF: %v", lines)
	}
}

func dataListener(now *time.Time) *Engine {
	rx := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 3, Session: 9, LiveTiming: true, Now: func() time.Time { return *now }, NoCompress: true, IdleLimit: -1})
	rx.state, rx.session = StateConnected, 9
	rx.gear, rx.txGear = 3, 3
	rx.setTurn(turnListener)
	return rx
}

func pushListenerAudio(rx *Engine, now *time.Time, audio []float64) []byte {
	var got []byte
	for off := 0; off < len(audio); off += 360 {
		end := off + 360
		if end > len(audio) {
			end = len(audio)
		}
		rx.PushRX(audio[off:end])
		*now = now.Add(30 * time.Millisecond)
		if n := rx.RxAvailable(); n > 0 {
			buf := make([]byte, n)
			got = append(got, buf[:rx.Read(buf)]...)
		}
	}
	return got
}

func feedBurst(rx *Engine, now *time.Time, frames ...[]float64) []byte {
	audio := make([]float64, 1440)
	for _, frame := range frames {
		audio = append(audio, frame...)
	}
	// Trailing audio covers a missing next frame, the burst end, and ReplyDelayMs.
	audio = append(audio, make([]float64, 3*proto.SampleRate)...)
	return pushListenerAudio(rx, now, audio)
}

func replyAPP(t *testing.T, rx *Engine, wantType byte) ctrlFrame {
	t.Helper()
	cf, ok := decodeCtrlPCM(rx.txPCM)
	if !ok {
		t.Fatalf("no control reply, tx %d samples", len(rx.txPCM))
	}
	if cf.Type != wantType {
		t.Fatalf("reply type %d, want %d", cf.Type, wantType)
	}
	return cf
}

func TestRepeatReplyKeepsOriginalAPP(t *testing.T) {
	now := time.Unix(1000, 0)
	rx := dataListener(&now)
	p1 := []byte("app-burst-one")
	f1 := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1, FramesLeft: 0}, p1)
	rx.appSig = true
	if got := feedBurst(rx, &now, f1); string(got) != string(p1) {
		t.Fatalf("first burst got %q", got)
	}
	first := replyAPP(t, rx, proto.FrameACK)
	if !first.APP {
		t.Fatal("original reply APP was off")
	}

	rx.txPCM = nil
	rx.appSig = false
	if got := feedBurst(rx, &now, f1); len(got) != 0 {
		t.Fatalf("resent burst delivered again: %q", got)
	}
	again := replyAPP(t, rx, proto.FrameACK)
	if !again.APP {
		t.Fatal("resent burst reply dropped the original APP")
	}

	rx.txPCM = nil
	rx.appSig = false
	p2 := []byte("app-burst-two")
	f2 := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 2, FramesLeft: 0}, p2)
	if got := feedBurst(rx, &now, f2); string(got) != string(p2) {
		t.Fatalf("new burst got %q", got)
	}
	fresh := replyAPP(t, rx, proto.FrameACK)
	if fresh.APP {
		t.Fatal("new burst reply kept the earlier APP")
	}

	rx.txPCM = nil
	rx.appSig = true
	rx.handleFSKFrame(phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthShort, Start: 4000, Score: 0.2,
		Result: phy.FSKCtrlResult{Short: &phy.FSKCtrlShortFrame{Type: phy.FSKCtrlShortSTATUS, Session: 9, Turn: int(rx.turnN), Gear: 3}},
	})
	st := replyAPP(t, rx, proto.FrameACK)
	if !st.APP {
		t.Fatal("STATUS answer did not use the current APP")
	}

	now = time.Unix(2000, 0)
	nakRX := dataListener(&now)
	held := []byte("app-nak-held")
	missing := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1, FramesLeft: 1}, held)
	nakRX.appSig = true
	if got := feedBurst(nakRX, &now, missing); string(got) != string(held) {
		t.Fatalf("partial burst got %q", got)
	}
	nak := replyAPP(t, nakRX, proto.FrameNAK)
	if !nak.APP {
		t.Fatal("NAK reply APP was off")
	}
	nakRX.txPCM = nil
	nakRX.appSig = false
	feedBurst(nakRX, &now, missing)
	nakAgain := replyAPP(t, nakRX, proto.FrameNAK)
	if nakAgain.APP {
		t.Fatal("resend after a NAK kept the original APP")
	}

	now = time.Unix(3000, 0)
	turnRX := dataListener(&now)
	turnRX.appSig = true
	if got := feedBurst(turnRX, &now, f1); string(got) != string(p1) {
		t.Fatalf("turn-change setup got %q", got)
	}
	if cf := replyAPP(t, turnRX, proto.FrameACK); !cf.APP {
		t.Fatal("turn-change setup APP was off")
	}
	turnRX.setTurn(turnHolder)
	turnRX.setTurn(turnListener)
	turnRX.txPCM = nil
	turnRX.appSig = false
	feedBurst(turnRX, &now, f1)
	afterTurn := replyAPP(t, turnRX, proto.FrameACK)
	if afterTurn.APP {
		t.Fatal("resend after a turn change kept the original APP")
	}
}

func TestConnectRejectsCQ(t *testing.T) {
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true})
	if err := e.Connect("KE0AAA", "CQ"); err == nil {
		t.Fatal("CONNECT to CQ was accepted")
	}
}

func TestSecondArrivingNoticeReleasedOnDecode(t *testing.T) {
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, LiveTiming: true, Session: 9})
	e.state, e.session = StateConnected, 9
	e.holdFSKLock(phy.FSKCtrlEvent{Kind: phy.FSKCtrlEventArriving, Length: phy.FSKCtrlLengthShort, Start: 1000, ExpectedEnd: 1000 + phy.FSKCtrlShortSamples})
	e.holdFSKLock(phy.FSKCtrlEvent{Kind: phy.FSKCtrlEventArriving, Length: phy.FSKCtrlLengthShort, Start: 20000, ExpectedEnd: 20000 + phy.FSKCtrlShortSamples})
	if e.fskLockStart != 20000 {
		t.Fatalf("second notice did not move lock start to %d", e.fskLockStart)
	}
	e.handleFSKFrame(phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthShort, Start: 1000, Score: 0.2,
		Result: phy.FSKCtrlResult{Short: &phy.FSKCtrlShortFrame{Type: phy.FSKCtrlShortACK, Session: 71, NextExp: 1}},
	})
	if e.fskLock {
		t.Fatal("decode of the real frame left the later arriving lock held")
	}

	d := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, LiveTiming: true, Session: 9, StartGear: 3})
	d.state, d.session = StateConnected, 9
	d.setTurn(turnHolder)
	d.awaitAck = true
	d.handleFSKFrame(phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthShort, Start: 1000, Score: 0.2,
		Result: phy.FSKCtrlResult{Short: &phy.FSKCtrlShortFrame{Type: phy.FSKCtrlShortACK, Session: 9, NextExp: 1}},
	})
	d.holdFSKLock(phy.FSKCtrlEvent{Kind: phy.FSKCtrlEventArriving, Length: phy.FSKCtrlLengthShort, Start: 1000, ExpectedEnd: 1000 + phy.FSKCtrlShortSamples})
	d.holdFSKLock(phy.FSKCtrlEvent{Kind: phy.FSKCtrlEventArriving, Length: phy.FSKCtrlLengthShort, Start: 20000, ExpectedEnd: 20000 + phy.FSKCtrlShortSamples})
	if d.fskLockStart != 20000 {
		t.Fatalf("duplicate path: second notice did not move lock start to %d", d.fskLockStart)
	}
	d.handleFSKFrame(phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthLong, Start: 1000, Score: 0.9, Duplicate: true,
		Result: phy.FSKCtrlResult{Long: &phy.FSKCtrlLongFrame{
			Version: 9, Purpose: phy.FSKCtrlPurposeStationID, Session: 9, From: "KE0AAA",
			Kind:  phy.FSKCtrlIDKindACKID,
			Inner: phy.FSKCtrlAckIDInner{Type: phy.FSKCtrlShortDISC, NextExp: 1},
		}},
	})
	if d.fskLock {
		t.Fatal("duplicate of the earlier frame left the later arriving lock held")
	}
	if d.State() != StateConnected {
		t.Fatal("ignored duplicate DISC ended the session")
	}
}

func TestRejectedControlDoesNotSuppressLaterDuplicate(t *testing.T) {
	e := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, Session: 9, StartGear: 3})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnHolder)
	e.awaitAck = false
	e.awaitStatus = false
	brk := ctrlFrame{Type: proto.FrameBREAK, Session: 9, Seq: 1, Gear: 3}
	if !e.framePassesEngineChecks(brk) {
		t.Fatal("BREAK did not pass engine checks")
	}
	if e.handleControl(brk) {
		t.Fatal("BREAK while holder with no wait was accepted")
	}
	e.handleFSKFrame(phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthShort, Start: 3000, Score: 0.2,
		Result: phy.FSKCtrlResult{Short: &phy.FSKCtrlShortFrame{Type: phy.FSKCtrlShortBREAK, Session: 9, NextExp: 1, Gear: 3}},
	})
	if e.State() != StateConnected {
		t.Fatal("rejected BREAK changed the session")
	}
	e.handleFSKFrame(phy.FSKCtrlEvent{
		Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthLong, Start: 3000, Score: 0.9, Duplicate: true,
		Result: phy.FSKCtrlResult{Long: &phy.FSKCtrlLongFrame{
			Version: 9, Purpose: phy.FSKCtrlPurposeStationID, Session: 9, From: "KE0AAA",
			Kind:  phy.FSKCtrlIDKindACKID,
			Inner: phy.FSKCtrlAckIDInner{Type: phy.FSKCtrlShortDISC, NextExp: 1},
		}},
	})
	if e.State() == StateConnected {
		t.Fatal("valid later duplicate was suppressed by the rejected BREAK")
	}
}

func TestFSKLockAfterDataFrameKeptWhenTXPending(t *testing.T) {
	now := time.Unix(1000, 0)
	rx := dataListener(&now)
	rx.txSamples = 48000
	p := []byte("tx-pending-data")
	frame := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1}, p)
	prefix := 4000
	audio := append(make([]float64, prefix), frame...)
	audio = append(audio, make([]float64, proto.SampleRate/2)...)
	planted := false
	var lockStart int
	var got []byte
	for off := 0; off < len(audio); off += 360 {
		end := off + 360
		if end > len(audio) {
			end = len(audio)
		}
		rx.PushRX(audio[off:end])
		now = now.Add(30 * time.Millisecond)
		if !planted && rx.rxLockChirp && rx.rxLockAbs > 0 {
			// Past the real frame end, but inside the overshoot of rxLockAbs+need
			// and far inside a samplesNow end that includes txSamples.
			frameEnd := rx.rxLockAbs + int64(len(frame))
			lockStart = int(rx.rxToFSK(frameEnd + 800))
			rx.holdFSKLock(phy.FSKCtrlEvent{Kind: phy.FSKCtrlEventArriving, Length: phy.FSKCtrlLengthShort, Start: lockStart, ExpectedEnd: lockStart + phy.FSKCtrlShortSamples})
			planted = true
		}
		if n := rx.RxAvailable(); n > 0 {
			buf := make([]byte, n)
			got = append(got, buf[:rx.Read(buf)]...)
		}
	}
	if string(got) != string(p) {
		t.Fatalf("got %q, want the data frame", got)
	}
	if !planted {
		t.Fatal("data chirp never locked")
	}
	if !rx.fskLock || rx.fskLockStart != lockStart {
		t.Fatalf("FSK lock after the data frame was cleared: held=%v start=%d want %d", rx.fskLock, rx.fskLockStart, lockStart)
	}
}

func TestDataFoundWhileFalseFSKLockHeld(t *testing.T) {
	now := time.Unix(1000, 0)
	rx := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 3, Session: 9, LiveTiming: true, Now: func() time.Time { return now }, NoCompress: true, IdleLimit: -1})
	rx.state, rx.session = StateConnected, 9
	rx.gear, rx.txGear = 3, 3
	rx.setTurn(turnListener)
	rx.holdFSKLock(phy.FSKCtrlEvent{Kind: phy.FSKCtrlEventArriving, Length: phy.FSKCtrlLengthShort, Start: 10, ExpectedEnd: 10 + phy.FSKCtrlShortSamples})
	rx.fskLockUntil = rx.rxSamples + int64(20*proto.SampleRate)
	p := []byte("lock-held-data-frame")
	frame := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1}, p)
	// The false lock guards one short-frame span. Data after that span must
	// still be found while the uncancelled lock remains held.
	audio := append(make([]float64, phy.FSKCtrlShortSamples+1440), frame...)
	audio = append(audio, make([]float64, proto.SampleRate/2)...)
	var got []byte
	for off := 0; off < len(audio); off += 360 {
		end := off + 360
		if end > len(audio) {
			end = len(audio)
		}
		rx.PushRX(audio[off:end])
		now = now.Add(30 * time.Millisecond)
		if n := rx.RxAvailable(); n > 0 {
			buf := make([]byte, n)
			got = append(got, buf[:rx.Read(buf)]...)
		}
	}
	if string(got) != string(p) {
		t.Fatalf("got %q, want data while a false FSK lock stayed held", got)
	}
}

func TestFalseFSKNoticeInsideBurstKeepsSecondFrame(t *testing.T) {
	now := time.Unix(1000, 0)
	rx := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 3, Session: 9, LiveTiming: true, Now: func() time.Time { return now }, NoCompress: true, IdleLimit: -1})
	rx.state, rx.session = StateConnected, 9
	rx.gear, rx.txGear = 3, 3
	rx.setTurn(turnListener)
	p1 := []byte("burst-frame-one")
	p2 := []byte("burst-frame-two")
	f1 := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1, FramesLeft: 1}, p1)
	f2 := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 2, FramesLeft: 0}, p2)
	audio := append(make([]float64, 1440), f1...)
	audio = append(audio, f2...)
	audio = append(audio, make([]float64, proto.SampleRate)...)
	noted := false
	var got []byte
	for off := 0; off < len(audio); off += 360 {
		end := off + 360
		if end > len(audio) {
			end = len(audio)
		}
		rx.PushRX(audio[off:end])
		now = now.Add(30 * time.Millisecond)
		if !noted && rx.rxLockChirp && rx.rxSamples > 4000 {
			rx.holdFSKLock(phy.FSKCtrlEvent{Kind: phy.FSKCtrlEventArriving, Length: phy.FSKCtrlLengthShort, Start: int(rx.rxToFSK(rx.rxSamples - 1000)), ExpectedEnd: int(rx.rxToFSK(rx.rxSamples-1000)) + phy.FSKCtrlShortSamples})
			noted = true
		}
		if n := rx.RxAvailable(); n > 0 {
			buf := make([]byte, n)
			got = append(got, buf[:rx.Read(buf)]...)
		}
	}
	if !noted {
		t.Fatal("false FSK notice was never raised inside the first frame")
	}
	if string(got) != string(p1)+string(p2) {
		t.Fatalf("got %q, want both burst frames", got)
	}
}

func TestCallMaxRetryFiveTries(t *testing.T) {
	now := time.Unix(1000, 0)
	a := liveEngine(&now, "KE0AAA", 9, nil)
	a.Connect("KE0AAA", "KE0BBB")
	tries := 0
	for i := 0; i < 20000 && a.State() == StateCalling; i++ {
		if tx := a.PullTX(); len(tx) > 0 {
			tries++
			now = now.Add(time.Duration(len(tx)) * time.Second / proto.SampleRate)
			a.NoteTXDone()
		}
		a.PushRX(make([]float64, 360))
		now = now.Add(30 * time.Millisecond)
	}
	if tries != 5 {
		t.Fatalf("CONNECT tries %d, want 5", tries)
	}
}
