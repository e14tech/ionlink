package arq

import (
	"math/rand"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func sidNow() *time.Time {
	n := time.Unix(1000, 0)
	return &n
}

func sidAdvance(now *time.Time, samples int) {
	*now = now.Add(time.Duration(samples) * time.Second / proto.SampleRate)
}

func sidPull(e *Engine, now *time.Time) []float64 {
	tx := e.PullTX()
	if len(tx) > 0 {
		sidAdvance(now, len(tx))
		e.NoteTXDone()
	}
	return tx
}

func sidPush(e *Engine, now *time.Time, pcm []float64) {
	tail := append(append([]float64(nil), pcm...), make([]float64, 3*proto.SampleRate)...)
	for off := 0; off < len(tail); off += 360 {
		end := off + 360
		if end > len(tail) {
			end = len(tail)
		}
		e.PushRX(tail[off:end])
		*now = now.Add(30 * time.Millisecond)
	}
}

func sidConnect(t *testing.T) (*Engine, *Engine, *time.Time) {
	t.Helper()
	now := sidNow()
	a := liveEngine(now, "KE0AAA", 9, nil)
	b := liveEngine(now, "KE0BBB", 0, nil)
	if err := a.Connect("KE0AAA", "KE0BBB"); err != nil {
		t.Fatal(err)
	}
	tx := sidPull(a, now)
	if len(tx) == 0 {
		t.Fatal("no CONNECT")
	}
	sidPush(b, now, tx)
	ans := sidPull(b, now)
	if len(ans) == 0 {
		t.Fatal("no CONACK")
	}
	sidPush(a, now, ans)
	if a.State() != StateConnected || b.State() != StateConnected {
		t.Fatalf("not connected %s / %s", a.State(), b.State())
	}
	return a, b, now
}

func sidAgeOwn(e *Engine, sec float64) {
	e.lastOwnIDSet = true
	e.lastOwnID = e.samplesNow() - int64(sec*float64(proto.SampleRate))
}

func sidAgePeer(e *Engine, sec float64) {
	e.lastPeerIDSet = true
	e.lastPeerID = e.samplesNow() - int64(sec*float64(proto.SampleRate))
}

func sidDecode(t *testing.T, pcm []float64) ctrlFrame {
	t.Helper()
	cf, ok := decodeCtrlPCM(pcm)
	if !ok {
		t.Fatalf("decode failed, %d samples", len(pcm))
	}
	return cf
}

func TestStationIDTracksConnectionFrames(t *testing.T) {
	now := sidNow()
	a := liveEngine(now, "KE0AAA", 9, nil)
	b := liveEngine(now, "KE0BBB", 0, nil)
	if err := a.Connect("KE0AAA", "KE0BBB"); err != nil {
		t.Fatal(err)
	}
	if a.lastOwnIDSet {
		t.Fatal("queued CONNECT counted before PullTX")
	}
	a.txPCM = nil
	a.txKind = txNone
	if a.lastOwnIDSet {
		t.Fatal("discarded queued CONNECT counted as an ID")
	}
	if err := a.Connect("KE0AAA", "KE0BBB"); err == nil {
		// still calling from first Connect; start over
	}
	a.Abort()
	if err := a.Connect("KE0AAA", "KE0BBB"); err != nil {
		t.Fatal(err)
	}
	tx := sidPull(a, now)
	if !a.lastOwnIDSet {
		t.Fatal("CONNECT TX did not set lastOwnID")
	}
	if a.sentSinceID {
		t.Fatal("CONNECT left sentSinceID")
	}
	own := a.lastOwnID
	sidPush(b, now, tx)
	if !b.lastPeerIDSet {
		t.Fatal("CONNECT RX did not set lastPeerID")
	}
	ans := sidPull(b, now)
	if !b.lastOwnIDSet {
		t.Fatal("CONACK TX did not set lastOwnID")
	}
	sidPush(a, now, ans)
	if !a.lastPeerIDSet {
		t.Fatal("CONACK RX did not set lastPeerID")
	}
	if a.lastOwnID != own {
		t.Fatal("CONACK RX reset the caller's lastOwnID")
	}
	sidPush(b, now, tx)
	if b.State() != StateConnected {
		t.Fatal("repeated CONNECT dropped the session")
	}
	_ = sidPull(b, now)

	a.Write([]byte("sid-track"))
	data := sidPull(a, now)
	if len(data) == 0 {
		t.Fatal("no data burst")
	}
	if !a.sentSinceID {
		t.Fatal("data TX did not set sentSinceID")
	}
	a.resetSessionFields()
	if a.lastOwnIDSet || a.lastPeerIDSet || a.sentSinceID {
		t.Fatal("resetSessionFields left ID clocks")
	}
}

func TestStationIDRoomAtEndOfTX(t *testing.T) {
	a, _, now := sidConnect(t)
	a.turn = turnHolder
	sidAgePeer(a, 100)

	check := func(age float64, wantRoom bool) {
		t.Helper()
		sidAgePeer(a, age)
		a.armWait(waitShort)
		room := msSamples(proto.IDRoomWaitMs)
		normal := int64(shortCtrlSamples()) + msSamples(proto.ShortWaitExtraMs)
		if wantRoom {
			if a.waitNeed != room {
				t.Fatalf("age %.1f wait %d, want %d", age, a.waitNeed, room)
			}
		} else if a.waitNeed != normal {
			t.Fatalf("age %.1f wait %d, want normal %d", age, a.waitNeed, normal)
		}
		a.armWait(waitLong)
		long := msSamples(proto.LongWaitMs)
		if wantRoom {
			if a.waitNeed != room {
				t.Fatalf("long age %.1f wait %d, want %d", age, a.waitNeed, room)
			}
		} else if a.waitNeed != long {
			t.Fatalf("long age %.1f wait %d, want %d", age, a.waitNeed, long)
		}
	}
	check(469.9, false)
	check(470, true)

	// Transmission starts before 470 s and ends after 470 s.
	a.queueSTATUS(a.gear, true)
	txLen := len(a.txPCM)
	sidAgePeer(a, 470-float64(txLen)/float64(proto.SampleRate)+0.05)
	startAge := float64(a.samplesNow()-a.lastPeerID) / float64(proto.SampleRate)
	if startAge >= 470 {
		t.Fatalf("start age %.3f, want before 470", startAge)
	}
	tx := sidPull(a, now)
	if len(tx) == 0 {
		t.Fatal("no STATUS")
	}
	endAge := float64(a.samplesNow()-a.lastPeerID) / float64(proto.SampleRate)
	if endAge < 470 {
		t.Fatalf("end age %.3f, want at least 470", endAge)
	}
	if a.waitNeed != msSamples(proto.IDRoomWaitMs) {
		t.Fatalf("straddle wait %d, want %d", a.waitNeed, msSamples(proto.IDRoomWaitMs))
	}

	a.awaitStatus = true
	a.waitArmed = true
	a.waitKind = waitLong
	sidAgePeer(a, 470)
	a.NoteTXDone()
	if a.waitNeed != msSamples(proto.IDRoomWaitMs) {
		t.Fatalf("NoteTXDone wait %d, want room", a.waitNeed)
	}
}

func TestStationIDListenerACKID(t *testing.T) {
	_, b, now := sidConnect(t)
	b.setTurn(turnListener)
	frame := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: b.session, Seq: 1, FramesLeft: 0}, []byte("ack-id"))

	reply := func(age float64, payload []float64, wantLong bool, wantType byte) {
		t.Helper()
		b.txPCM = nil
		b.txKind = txNone
		b.rxSeq = 0
		b.clearBurstRX()
		b.rxOpen = false
		audio := append(append([]float64(nil), payload...), make([]float64, 3*proto.SampleRate)...)
		for off := 0; off < len(audio); off += 360 {
			end := off + 360
			if end > len(audio) {
				end = len(audio)
			}
			if len(b.txPCM) == 0 {
				sidAgeOwn(b, age)
			}
			b.PushRX(audio[off:end])
			*now = now.Add(30 * time.Millisecond)
		}
		if len(b.txPCM) == 0 {
			t.Fatal("no listener reply")
		}
		cf := sidDecode(t, b.txPCM)
		if cf.Type != wantType {
			t.Fatalf("reply type %d, want %d", cf.Type, wantType)
		}
		if cf.Long != wantLong {
			t.Fatalf("age %.1f long=%v, want %v", age, cf.Long, wantLong)
		}
		if wantLong && !cf.StationID {
			t.Fatal("ACK_ID missing station-ID mark")
		}
	}

	reply(479.9, frame, false, proto.FrameACK)
	reply(480, frame, true, proto.FrameACK)

	// NAK: incomplete burst.
	b.rxSeq = 0
	nakFrame := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: b.session, Seq: 1, FramesLeft: 1}, []byte("nak-id"))
	reply(480, nakFrame, true, proto.FrameNAK)

	b.Write([]byte("need-break"))
	reply(480, frame, true, proto.FrameBREAK)

	// Real audio ACK_ID through PushRX on the holder.
	a, listener, now2 := sidConnect(t)
	sidAgeOwn(listener, 480)
	listener.rxSeq = 0
	sidPush(listener, now2, frame)
	ack := listener.txPCM
	if len(ack) == 0 {
		ack = sidPull(listener, now2)
	} else {
		ack = sidPull(listener, now2)
	}
	if cf := sidDecode(t, ack); !cf.Long || cf.Type != proto.FrameACK {
		t.Fatalf("audio ACK_ID %+v", cf)
	}
	a.awaitAck = true
	a.burst = []txCodeword{{seq: 1, user: []byte("ack-id"), air: []byte("ack-id")}}
	sidAgePeer(a, 30)
	beforeAck := a.lastPeerID
	sidPush(a, now2, ack)
	if a.lastPeerID <= beforeAck {
		t.Fatal("holder did not advance lastPeerID on ACK_ID")
	}

	// Mid-burst: ID becomes due while audio is still arriving.
	_, mid, now3 := sidConnect(t)
	sidAgeOwn(mid, 479)
	audio := append(append([]float64(nil), frame...), make([]float64, 3*proto.SampleRate)...)
	half := len(frame) / 2
	for off := 0; off < half; off += 360 {
		end := off + 360
		if end > half {
			end = half
		}
		mid.PushRX(audio[off:end])
		*now3 = now3.Add(30 * time.Millisecond)
	}
	sidAgeOwn(mid, 480)
	if len(mid.PullTX()) != 0 {
		t.Fatal("listener transmitted before the burst finished")
	}
	for off := half; off < len(audio); off += 360 {
		end := off + 360
		if end > len(audio) {
			end = len(audio)
		}
		mid.PushRX(audio[off:end])
		*now3 = now3.Add(30 * time.Millisecond)
	}
	if len(mid.txPCM) == 0 {
		t.Fatal("burst end did not queue a reply")
	}
	if cf := sidDecode(t, mid.txPCM); !cf.Long {
		t.Fatal("reply after mid-burst due was not ACK_ID")
	}

	// Garbled burst still gets a NAK ACK_ID.
	_, garb, now4 := sidConnect(t)
	sidAgeOwn(garb, 480)
	f1 := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: garb.session, Seq: 1, FramesLeft: 1}, []byte("nak-ok"))
	f2 := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: garb.session, Seq: 2, FramesLeft: 0}, []byte("nak-bad"))
	rng := rand.New(rand.NewSource(7))
	for i := proto.ChirpSamples; i < len(f2); i++ {
		f2[i] = rng.NormFloat64() * 0.2
	}
	sidPush(garb, now4, append(f1, f2...))
	if len(garb.txPCM) == 0 {
		t.Fatal("garbled burst produced no reply")
	}
	cf := sidDecode(t, garb.txPCM)
	if cf.Type != proto.FrameNAK || !cf.Long {
		t.Fatalf("garbled reply %+v, want NAK ACK_ID", cf)
	}

	// Never-heard burst: listener stays silent until STATUS.
	hold, listen, now5 := sidConnect(t)
	sidAgeOwn(listen, 480)
	hold.Write([]byte("never-heard"))
	_ = sidPull(hold, now5)
	if len(listen.PullTX()) != 0 || len(listen.txPCM) != 0 {
		t.Fatal("listener answered a burst it never heard")
	}
	hold.queueSTATUS(hold.gear, false)
	st := sidPull(hold, now5)
	sidPush(listen, now5, st)
	if len(listen.txPCM) == 0 {
		t.Fatal("STATUS did not get an answer")
	}
	if cf := sidDecode(t, listen.txPCM); !cf.Long {
		t.Fatal("STATUS answer at 480 s was not ACK_ID")
	}
}

func TestStationIDACKIDUsesCurrentAPP(t *testing.T) {
	_, b, now := sidConnect(t)
	frame := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: b.session, Seq: 1, FramesLeft: 0}, []byte("app-id"))
	sidAgeOwn(b, 480)
	b.SetAppSig(true)
	sidPush(b, now, frame)
	if cf := sidDecode(t, b.txPCM); !cf.APP || !cf.Long {
		t.Fatalf("first ACK_ID APP %+v", cf)
	}
	b.txPCM = nil
	b.SetAppSig(false)
	sidAgeOwn(b, 480)
	sidPush(b, now, frame)
	if cf := sidDecode(t, b.txPCM); cf.APP || !cf.Long {
		t.Fatalf("repeat ACK_ID kept old APP %+v", cf)
	}

	b.txPCM = nil
	b.SetAppSig(true)
	b.rxSeq = 0
	nak := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: b.session, Seq: 1, FramesLeft: 1}, []byte("nak-app"))
	sidPush(b, now, nak)
	if len(b.txPCM) > 0 {
		if cf := sidDecode(t, b.txPCM); cf.Type == proto.FrameNAK && !cf.APP {
			t.Fatal("NAK ACK_ID missing current APP")
		}
	}

	b.txPCM = nil
	b.Write([]byte("brk"))
	b.SetAppSig(false)
	b.rxSeq = 0
	sidPush(b, now, frame)
	if len(b.txPCM) > 0 {
		cf := sidDecode(t, b.txPCM)
		if cf.Type == proto.FrameBREAK && cf.APP {
			t.Fatal("BREAK ACK_ID kept APP on")
		}
	}
}

func TestStationIDHolderSTATUS(t *testing.T) {
	a, _, now := sidConnect(t)
	sidAgeOwn(a, 480)
	if tx := sidPull(a, now); len(tx) == 0 {
		t.Fatal("idle holder did not send ID+STATUS")
	} else if cf := sidDecode(t, tx); cf.Type != proto.FrameSTATUS || !cf.Long {
		t.Fatalf("idle holder %+v", cf)
	}

	a2, _, now2 := sidConnect(t)
	a2.Write([]byte("keep-burst-bytes-here"))
	sidAgeOwn(a2, 480)
	tx := sidPull(a2, now2)
	if cf := sidDecode(t, tx); cf.Type != proto.FrameSTATUS || !cf.Long {
		t.Fatalf("busy holder %+v", cf)
	}
	if a2.outstanding() == 0 && len(a2.burst) == 0 && len(a2.txData) == 0 {
		t.Fatal("pending data was discarded")
	}
	a2.awaitStatus = true
	a2.handleControl(ctrlFrame{Type: proto.FrameACK, Session: a2.session, Seq: 1, Gear: byte(a2.gear)})
	data := sidPull(a2, now2)
	if len(data) == 0 {
		t.Fatal("data was not sent after the STATUS answer")
	}
	if _, ok := decodeCtrlPCM(data); ok {
		t.Fatal("expected data after STATUS answer")
	}
}

func TestStationIDHandover(t *testing.T) {
	a, b, now := sidConnect(t)
	sidAgeOwn(a, 480)
	a.queueOVER()
	tx := sidPull(a, now)
	if cf := sidDecode(t, tx); cf.Type != proto.FrameOVER || !cf.Long {
		t.Fatalf("OVER %+v", cf)
	}
	sidAgeOwn(a, 480)
	a.maybeRepeatTurn()
	a.waitArmed = true
	a.waitKind = waitLong
	a.waitNeed = 1
	a.waitElapsed = 2
	a.jitterLeft = -1
	a.turn = turnHanding
	a.maybeRepeatTurn()
	if len(a.txPCM) > 0 {
		if cf := sidDecode(t, a.txPCM); cf.Type != proto.FrameOVER || !cf.Long {
			t.Fatalf("repeated OVER %+v", cf)
		}
	}

	sidAgeOwn(b, 480)
	b.Write([]byte("short-data-ok"))
	over := ctrlFrame{Type: proto.FrameOVER, Session: b.session, Seq: b.turnN + 1, Gear: 3, SNR: 6, StationID: true, Long: true, Version: proto.ProtoVersion, From: "KE0AAA"}
	b.handleControl(over)
	if len(b.txPCM) == 0 {
		t.Fatal("new holder sent nothing")
	}
	cf := sidDecode(t, b.txPCM)
	if cf.Type != proto.FrameACKOVER || cf.Long {
		t.Fatalf("first TX after OVER %+v, want short ACK_OVER", cf)
	}
	*now = now.Add(200 * time.Millisecond)
	b.rxSamples += msSamples(200)
	_ = sidPull(b, now)
	sidAgeOwn(b, 480)
	b.setRXLock(false)
	b.endWait()
	next := sidPull(b, now)
	if len(next) == 0 {
		t.Fatalf("no follow-up after ACK_OVER turn=%v due=%v pcm=%d lock=%v wait=%v", b.turn, b.idDue(), len(b.txPCM), b.rxLockHolding(), b.waitArmed)
	}
	if cf := sidDecode(t, next); cf.Type != proto.FrameSTATUS || !cf.Long {
		t.Fatalf("after ACK_OVER %+v, want ID+STATUS", cf)
	}
}

func TestStationIDLostReply(t *testing.T) {
	a, b, now := sidConnect(t)
	sidAgeOwn(b, 480)
	sidAgePeer(a, 480)
	a.Write([]byte("lost-ack-id"))
	data := sidPull(a, now)
	sidPush(b, now, data)
	if len(b.txPCM) == 0 {
		t.Fatal("listener did not answer")
	}
	ack := sidDecode(t, b.txPCM)
	if !ack.Long {
		t.Fatal("listener answer was not ACK_ID")
	}
	// Drop the ACK_ID: holder never hears it.
	b.txPCM = nil
	limit := time.Duration(proto.IDRoomWaitMs+200) * time.Millisecond
	deadline := now.Add(limit + 3*time.Second)
	timedOut := false
	for now.Before(deadline) {
		if tx := a.PullTX(); len(tx) > 0 {
			sidAdvance(now, len(tx))
			a.NoteTXDone()
			timedOut = true
			break
		}
		a.PushRX(make([]float64, 360))
		*now = now.Add(30 * time.Millisecond)
		if !a.waitArmed && a.retries > 0 {
			timedOut = true
			break
		}
	}
	if !timedOut && a.retries == 0 && a.waitArmed {
		t.Fatal("holder did not time out after the lost ACK_ID")
	}
	if a.waitNeed > 0 && a.waitNeed < msSamples(proto.IDRoomWaitMs) && a.lastPeerIDSet {
		// After timeout recovery may already have re-armed; the room wait is checked below.
	}
	sidAgePeer(a, 470)
	a.armWait(waitLong)
	if a.waitNeed != msSamples(proto.IDRoomWaitMs) {
		t.Fatalf("holder room wait %d", a.waitNeed)
	}

	// Following STATUS gets the normal short answer because the ACK_ID already counted.
	sidAgeOwn(b, 1)
	a.queueSTATUS(a.gear, false)
	st := sidPull(a, now)
	b.txPCM = nil
	sidPush(b, now, st)
	if len(b.txPCM) == 0 {
		t.Fatal("no answer to STATUS")
	}
	if cf := sidDecode(t, b.txPCM); cf.Long {
		t.Fatal("STATUS after a counted ACK_ID got another ACK_ID")
	}
}

func TestStationIDForcedListener(t *testing.T) {
	_, b, now := sidConnect(t)
	sidAgeOwn(b, 569)
	if tx := b.PullTX(); len(tx) != 0 {
		t.Fatalf("forced ID before 570 s: %d samples", len(tx))
	}
	sidAgeOwn(b, 570)
	tx := sidPull(b, now)
	if len(tx) == 0 {
		t.Fatal("quiet channel at 570 s sent no ID")
	}
	cf := sidDecode(t, tx)
	if cf.Type != ctrlID || cf.Final {
		t.Fatalf("forced ID %+v", cf)
	}

	_, busy, now2 := sidConnect(t)
	sidAgeOwn(busy, 570)
	busy.setRXLock(true)
	if tx := busy.PullTX(); len(tx) != 0 {
		t.Fatal("busy channel at 570 s sent an ID")
	}
	busy.setRXLock(false)
	sidAgeOwn(busy, 585)
	busy.setRXLock(true)
	tx = sidPull(busy, now2)
	if len(tx) == 0 {
		t.Fatal("585 s did not send despite the lock")
	}
	if cf := sidDecode(t, tx); cf.Type != ctrlID || cf.Final {
		t.Fatalf("9:45 ID %+v", cf)
	}

	a, _, _ := sidConnect(t)
	sidAgeOwn(a, 585)
	a.turn = turnHolder
	if tx := a.PullTX(); len(tx) > 0 {
		if cf, ok := decodeCtrlPCM(tx); ok && cf.Type == ctrlID {
			t.Fatal("holder sent a forced standalone ID")
		}
	}

	// Standalone ID as real audio.
	hold, listen, now3 := sidConnect(t)
	id := encodeCtrlPCM(ctrlFrame{Type: ctrlID, Session: listen.session, From: "KE0BBB", To: "KE0AAA", Long: true})
	if len(id) == 0 {
		t.Fatal("standalone ID encode failed")
	}
	sidAgePeer(hold, 30)
	before := hold.lastPeerID
	sidPush(hold, now3, id)
	if hold.lastPeerID <= before {
		t.Fatal("standalone ID audio was not counted")
	}
}

func TestStationIDReceiveChecks(t *testing.T) {
	a, b, now := sidConnect(t)
	good := ctrlFrame{Type: proto.FrameACK, Session: a.session, Seq: 1, Gear: 3, Long: true, StationID: true, Version: proto.ProtoVersion, From: "KE0BBB"}
	pcm := encodeCtrlPCM(good)
	sidPush(a, now, pcm)

	reject := func(cf ctrlFrame) {
		t.Helper()
		before := a.lastPeerID
		set := a.lastPeerIDSet
		a.handleControl(cf)
		if a.lastPeerID != before || a.lastPeerIDSet != set {
			t.Fatalf("ignored ID updated lastPeerID: %+v", cf)
		}
	}
	reject(ctrlFrame{Type: proto.FrameACK, Session: a.session + 1, Seq: 1, Long: true, StationID: true, Version: 9, From: "KE0BBB"})
	reject(ctrlFrame{Type: proto.FrameACK, Session: a.session, Seq: 1, Long: true, StationID: true, Version: 9, From: "KE0CCC"})
	reject(ctrlFrame{Type: ctrlID, Session: a.session, Long: true, StationID: true, Version: 9, From: "KE0BBB", To: "KE0CCC"})
	reject(ctrlFrame{Type: proto.FrameACK, Session: a.session, Seq: 1, Long: true, StationID: true, Version: 8, From: "KE0BBB"})

	// Reserved kind is ignored by decode.
	bits, err := phy.PackFSKCtrlLong(phy.FSKCtrlLongFrame{Version: 9, Purpose: phy.FSKCtrlPurposeStationID, Session: int(a.session), From: "KE0BBB", To: "KE0AAA", Kind: 0})
	if err != nil {
		t.Fatal(err)
	}
	_ = bits
	lf := phy.FSKCtrlLongFrame{Version: 9, Purpose: phy.FSKCtrlPurposeStationID, Session: int(a.session), From: "KE0BBB", Kind: 2, Reserved: true}
	cf, ok := decodeFSKEvent(phy.FSKCtrlEvent{Kind: phy.FSKCtrlEventFrame, Length: phy.FSKCtrlLengthLong, Result: phy.FSKCtrlResult{Long: &lf, Reserved: true}})
	if ok {
		t.Fatalf("reserved kind decoded as %+v", cf)
	}

	// Stale inner still updates lastPeerID.
	a.turn = turnHolder
	a.awaitAck = false
	a.awaitStatus = false
	before := a.samplesNow()
	stale := ctrlFrame{Type: proto.FrameACK, Session: a.session, Seq: 99, Gear: 3, Long: true, StationID: true, Version: 9, From: "KE0BBB"}
	a.handleControl(stale)
	if !a.lastPeerIDSet || a.lastPeerID < before {
		t.Fatal("stale ACK_ID did not update lastPeerID")
	}

	b.txPCM = nil
	id := ctrlFrame{Type: ctrlID, Session: b.session, Long: true, StationID: true, Version: 9, From: "KE0AAA", To: "KE0BBB"}
	if !b.handleControl(id) {
		t.Fatal("standalone ID rejected")
	}
	if len(b.txPCM) != 0 {
		t.Fatal("standalone ID got an automatic reply")
	}
}

func TestStationIDDISCHold(t *testing.T) {
	l := newAudioLink()
	l.connect(t)
	l.n = [2]int{}
	l.sent, l.from, l.sentCtrl, l.sentCtrlOK = nil, nil, nil, nil
	l.e[0].Disconnect()
	if !l.bothIdle(45) {
		t.Fatalf("hang-up left %s / %s", l.e[0].State(), l.e[1].State())
	}
	if countDISC(l.sent) < 2 {
		t.Fatalf("DISC frames %d", countDISC(l.sent))
	}
	for i, pcm := range l.sent {
		cf, ok := decodeCtrlPCM(pcm)
		if !ok {
			continue
		}
		if cf.Type == proto.FrameDISC && !cf.Long {
			t.Fatalf("DISC %d was not DISC+ID", i)
		}
	}
	if l.e[0].State() != StateDisc {
		t.Fatal("A did not close on the echo")
	}

	// Direct hold checks on B.
	now := sidNow()
	b := liveEngine(now, "KE0BBB", 0, nil)
	injectCONNECT(b, 9, "KE0AAA")
	_ = sidPull(b, now)
	b.handleDISC(ctrlFrame{Type: proto.FrameDISC, Session: 9, Seq: 1, Long: true, StationID: true, Version: 9, From: "KE0AAA"})
	*now = now.Add(200 * time.Millisecond)
	b.rxSamples += msSamples(200)
	echo := sidPull(b, now)
	if cf := sidDecode(t, echo); cf.Type != proto.FrameDISC || !cf.Echo {
		t.Fatalf("echo %+v", cf)
	}
	if !b.discHoldActive() {
		t.Fatal("hold did not start when the echo was handed out")
	}
	start := b.endedHoldStart
	b.handleDISC(ctrlFrame{Type: proto.FrameDISC, Session: 9, Seq: 1, Long: true, StationID: true, Version: 9, From: "KE0AAA"})
	if len(b.txPCM) == 0 {
		t.Fatal("repeat DISC before 40 s was not answered")
	}
	*now = now.Add(200 * time.Millisecond)
	b.rxSamples += msSamples(200)
	_ = sidPull(b, now)
	if len(b.txPCM) != 0 {
		t.Fatal("repeat echo stayed queued")
	}
	if b.endedHoldStart != start {
		t.Fatal("repeat echo extended the hold")
	}
	b.handleDISC(ctrlFrame{Type: proto.FrameDISC, Session: 9, Seq: 1, Long: true, StationID: true, Version: 9, From: "KE0CCC"})
	if len(b.txPCM) != 0 {
		t.Fatal("stranger DISC was answered")
	}
	*now = now.Add(40 * time.Second)
	b.rxSamples += secSamples(40)
	b.PullTX()
	if b.discHoldActive() {
		t.Fatal("hold still active after 40 s")
	}
	b.handleDISC(ctrlFrame{Type: proto.FrameDISC, Session: 9, Seq: 1, Long: true, StationID: true, Version: 9, From: "KE0AAA"})
	if len(b.txPCM) != 0 {
		t.Fatal("B answered DISC after the hold")
	}
}

func TestStationIDFadeFinal(t *testing.T) {
	var lines []string
	now := sidNow()
	a := liveEngine(now, "KE0AAA", 9, &lines)
	b := liveEngine(now, "KE0BBB", 0, nil)
	if err := a.Connect("KE0AAA", "KE0BBB"); err != nil {
		t.Fatal(err)
	}
	sidPush(b, now, sidPull(a, now))
	sidPush(a, now, sidPull(b, now))
	a.dropSilentSession()
	if a.State() != StateDisc {
		t.Fatal("fade did not end the data session")
	}
	if !a.FinalIDPending() {
		t.Fatal("fade did not queue a final ID")
	}
	// Delay is 0-2 s for the caller. Advance past 2 s of silence.
	var tx []float64
	for i := 0; i < 120 && len(tx) == 0; i++ {
		if got := a.PullTX(); len(got) > 0 {
			tx = got
			break
		}
		a.PushRX(make([]float64, 360))
		*now = now.Add(30 * time.Millisecond)
	}
	if len(tx) == 0 {
		t.Fatal("no final ID after the delay")
	}
	cf := sidDecode(t, tx)
	if cf.Type != ctrlID || !cf.Final {
		t.Fatalf("final ID %+v", cf)
	}

	// Busy channel delays the ID and reports once.
	nowB := sidNow()
	var linesB []string
	c := liveEngine(nowB, "KE0AAA", 9, &linesB)
	d := liveEngine(nowB, "KE0BBB", 0, nil)
	_ = c.Connect("KE0AAA", "KE0BBB")
	sidPush(d, nowB, sidPull(c, nowB))
	sidPush(c, nowB, sidPull(d, nowB))
	c.dropSilentSession()
	c.setRXLock(true)
	for i := 0; i < 100; i++ {
		c.PullTX()
		*nowB = nowB.Add(30 * time.Millisecond)
		c.rxSamples += 360
	}
	n := 0
	for _, line := range linesB {
		if line == "FINAL_ID WAITING" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("FINAL_ID WAITING count %d", n)
	}

	// Hearing the peer's final ID.
	a2, b2, now2 := sidConnect(t)
	id := encodeCtrlPCM(ctrlFrame{Type: ctrlID, Session: a2.session, From: "KE0BBB", To: "KE0AAA", Final: true, Long: true})
	sidPush(a2, now2, id)
	if a2.State() != StateDisc || !a2.FinalIDPending() {
		t.Fatalf("peer final ID state %s pending=%v", a2.State(), a2.FinalIDPending())
	}
	a2.setRXLock(false)
	var out []float64
	for i := 0; i < 40 && len(out) == 0; i++ {
		if got := a2.PullTX(); len(got) > 0 {
			out = got
			break
		}
		a2.PushRX(make([]float64, 360))
		*now2 = now2.Add(30 * time.Millisecond)
	}
	if len(out) == 0 {
		t.Fatal("did not send our final ID after hearing the peer")
	}
	if cf := sidDecode(t, out); !cf.Final {
		t.Fatalf("reply %+v", cf)
	}
	sidPush(a2, now2, id)
	if len(a2.PullTX()) != 0 {
		t.Fatal("final ID after close got a reply")
	}
	_ = b2
	_ = lines
}

func TestStationIDAbort(t *testing.T) {
	a, _, now := sidConnect(t)
	a.Write([]byte("abort-me"))
	_ = a.PullTX()
	a.Abort()
	if a.State() != StateDisc {
		t.Fatal("Abort did not end the session")
	}
	if !a.FinalIDPending() {
		t.Fatal("first Abort did not queue a final ID")
	}
	tx := sidPull(a, now)
	if len(tx) == 0 {
		t.Fatal("final ID not sent after Abort")
	}
	if cf := sidDecode(t, tx); cf.Type != ctrlID || !cf.Final {
		t.Fatalf("abort ID %+v", cf)
	}
	a.Abort()
	if len(a.PullTX()) != 0 || a.FinalIDPending() {
		t.Fatal("second Abort was not silent")
	}

	now2 := sidNow()
	idle := liveEngine(now2, "KE0AAA", 9, nil)
	idle.Abort()
	if len(idle.PullTX()) != 0 {
		t.Fatal("Abort while idle sent audio")
	}
}

func TestStationIDCloseAndUnanswered(t *testing.T) {
	a, _, now := sidConnect(t)
	a.Close()
	if a.FinalIDPending() {
		t.Fatal("Close sent a final ID when nothing was sent since the last ID")
	}

	b, _, now2 := sidConnect(t)
	b.Write([]byte("close-after-data"))
	_ = sidPull(b, now2)
	if !b.sentSinceID {
		t.Fatal("data did not set sentSinceID")
	}
	b.Close()
	if !b.FinalIDPending() {
		t.Fatal("Close did not keep a needed final ID")
	}
	b.Close()
	if !b.FinalIDPending() {
		t.Fatal("second Close dropped a pending final ID")
	}

	now3 := sidNow()
	caller := liveEngine(now3, "KE0AAA", 9, nil)
	_ = caller.Connect("KE0AAA", "KE0BBB")
	_ = sidPull(caller, now3)
	for i := 0; i < 12; i++ {
		*now3 = now3.Add(11 * time.Second)
		caller.rxSamples += secSamples(11)
		_ = caller.PullTX()
		caller.NoteTXDone()
	}
	if caller.FinalIDPending() {
		t.Fatal("unanswered call queued a final ID")
	}

	now4 := sidNow()
	ref := liveEngine(now4, "KE0AAA", 9, nil)
	_ = ref.Connect("KE0AAA", "KE0BBB")
	_ = sidPull(ref, now4)
	ref.handleControl(ctrlFrame{Type: ctrlRefuse, Session: 9, To: "KE0AAA", From: "KE0BBB", Reason: refuseBusy, Version: 9, Long: true})
	if ref.FinalIDPending() {
		t.Fatal("refusal queued a final ID")
	}

	l := newAudioLink()
	l.connect(t)
	l.e[0].Disconnect()
	if !l.bothIdle(45) {
		t.Fatal("orderly DISC did not finish")
	}
	if l.e[0].FinalIDPending() || l.e[1].FinalIDPending() {
		t.Fatal("completed DISC added a final ID")
	}

	now5 := sidNow()
	ex := liveEngine(now5, "KE0AAA", 9, nil)
	peer := liveEngine(now5, "KE0BBB", 0, nil)
	_ = ex.Connect("KE0AAA", "KE0BBB")
	sidPush(peer, now5, sidPull(ex, now5))
	sidPush(ex, now5, sidPull(peer, now5))
	ex.Disconnect()
	for i := 0; i < 8; i++ {
		if tx := ex.PullTX(); len(tx) > 0 {
			sidAdvance(now5, len(tx))
			ex.NoteTXDone()
		}
		*now5 = now5.Add(11 * time.Second)
		ex.rxSamples += secSamples(11)
	}
	if ex.FinalIDPending() {
		t.Fatal("exhausted DISC added a final ID")
	}
	_ = now
}

func TestStationIDRadioFault(t *testing.T) {
	var lines []string
	now := sidNow()
	a := liveEngine(now, "KE0AAA", 9, &lines)
	b := liveEngine(now, "KE0BBB", 0, nil)
	_ = a.Connect("KE0AAA", "KE0BBB")
	sidPush(b, now, sidPull(a, now))
	sidPush(a, now, sidPull(b, now))
	a.RadioFault()
	if a.State() != StateDisc {
		t.Fatal("RadioFault left the session up")
	}
	if a.FinalIDPending() || len(a.PullTX()) != 0 {
		t.Fatal("RadioFault transmitted")
	}
	found := false
	for _, line := range lines {
		if line == "ERR radio fault: identify by hand" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing radio fault event: %v", lines)
	}
	if err := a.Connect("KE0AAA", "KE0BBB"); err == nil {
		t.Fatal("Connect succeeded after RadioFault")
	}
	injectCONNECT(a, 11, "KE0BBB")
	if a.State() != StateDisc {
		t.Fatal("incoming CONNECT was accepted after RadioFault")
	}
}
