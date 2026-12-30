package arq

import (
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/fec"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func pairEngines(gear int) (*Engine, *Engine, *time.Time) {
	now := time.Unix(1000, 0)
	clk := func() time.Time { return now }
	bw := 2300
	if gear <= 2 {
		bw = 500
	}
	tx := New(Config{MyCall: "A", Bandwidth: bw, StartGear: gear, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1, RandSeed: 1})
	rx := New(Config{MyCall: "B", Bandwidth: bw, StartGear: gear, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1, RandSeed: 2})
	tx.state, rx.state = StateConnected, StateConnected
	tx.setTurn(turnHolder)
	rx.setTurn(turnListener)
	tx.session, rx.session = 7, 7
	tx.ForceGear(gear)
	rx.ForceGear(gear)
	return tx, rx, &now
}

// Must-fix 1. Fails if a failed copy is combined twice or stored under the wrong number.
func TestMustFix1NoDoubleCount(t *testing.T) {
	tx, rx, now := pairEngines(5)
	tx.Write(payloadN(proto.MaxPayload(5), 1))
	burst := tx.PullTX()
	bad := spoilBody(burst, proto.ChirpSamples, len(burst))
	// Check while the failed copy is still pending (burst open, nothing decoded
	// yet). Once the burst closes, the copy is placed under seq 1 on purpose.
	audio := append(bad, make([]float64, 24000)...)
	pending := false
	for off := 0; off < len(audio); off += 360 {
		c := make([]float64, 360)
		copy(c, audio[off:min(off+360, len(audio))])
		rx.PushRX(c)
		*now = now.Add(30 * time.Millisecond)
		if rx.rxOpen && !rx.rxBurstKnown && len(rx.rxPendSoft) > 0 {
			pending = true
			if len(rx.rxHARQ) != 0 {
				t.Fatalf("rxHARQ len %d before placement, want 0", len(rx.rxHARQ))
			}
		}
	}
	if !pending {
		t.Fatal("failed copy was never pending, so the check before placement did not run")
	}
	tx2, rx2, now2 := pairEngines(5)
	// Four frames, so the burst stays open after frame 2 decodes and frame 1's
	// soft bits can be seen before the reply. With two frames, frame 2 is the
	// last one and is decoded only after the reply is due, so the NAK goes out
	// in the same step and keepNAKSoftBits drops frame 1's bits.
	tx2.Write(payloadN(proto.MaxPayload(5)*proto.DefaultBurst(5), 2))
	burst2 := tx2.PullTX()
	one := phy.FrameSamples(5)
	bad2 := spoilBody(burst2, proto.ChirpSamples, one)
	saw := false
	for off := 0; off < len(bad2)+24000; off += 360 {
		c := make([]float64, 360)
		if off < len(bad2) {
			copy(c, bad2[off:min(off+360, len(bad2))])
		}
		rx2.PushRX(c)
		*now2 = now2.Add(30 * time.Millisecond)
		if hb := rx2.rxHARQ[1]; hb != nil && len(rx2.txPCM) == 0 {
			if hb.Passes != 1 {
				t.Fatalf("Passes %d, want 1", hb.Passes)
			}
			saw = true
			break
		}
	}
	if !saw {
		t.Fatal("second frame never decoded, so Passes was not checked")
	}
	tx3, rx3, now3 := pairEngines(5)
	rx3.rxSeq = 2
	p1 := payloadN(proto.MaxPayload(5), 3)
	p2 := payloadN(proto.MaxPayload(5), 4)
	rx3.rxHold[1] = append([]byte(nil), p1...)
	rx3.rxHold[2] = append([]byte(nil), p2...)
	tx3.seq = 0
	tx3.Write(append(append([]byte(nil), p1...), p2...))
	burst3 := tx3.PullTX()
	one3 := phy.FrameSamples(5)
	bad3 := append(spoilBody(burst3, proto.ChirpSamples, one3), make([]float64, proto.SampleRate)...)
	// Frame 2 is the last frame and is already delivered, so it is decoded only
	// after the reply is due. The burst closes in the same step, which clears
	// rxBurstDecoded and rxLastDecodeSeq. gotData stays set once a data frame
	// is accepted, and frame 1 is spoiled, so it shows frame 2 decoded.
	rx3.gotData = false
	feedLive(rx3, now3, bad3)
	placed := rx3.gotData
	if !placed {
		t.Fatal("later frame was not stored or placed")
	}
	if _, ok := rx3.rxHARQ[3]; ok {
		t.Fatal("stored under 3")
	}
	if _, ok := rx3.rxHARQ[1]; ok {
		t.Fatal("stored under already delivered 1")
	}
}

// Sparky B. Fails if a repeated burst is filed under the wrong gear or list.
func TestSparkyBRepeatedBurstGear7(t *testing.T) {
	now := time.Unix(1000, 0)
	clk := func() time.Time { return now }
	tx := New(Config{MyCall: "A", Bandwidth: 2300, StartGear: 7, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	rx := New(Config{MyCall: "B", Bandwidth: 2300, StartGear: 7, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	tx.state, rx.state = StateConnected, StateConnected
	tx.setTurn(turnHolder)
	rx.setTurn(turnListener)
	tx.session, rx.session = 7, 7
	rx.rxSeq = 9
	tx.seq = 7
	pay := payloadN(proto.MaxPayload(7)*4, 7)
	tx.Write(pay)
	burst := tx.PullTX()
	one := phy.FrameSamples(7)
	if len(burst) < 4*one {
		t.Fatalf("burst frames short: %d", len(burst)/one)
	}
	bad := append([]float64(nil), burst...)
	for _, fr := range []int{0, 2} {
		for i := fr*one + proto.ChirpSamples; i < (fr+1)*one; i++ {
			bad[i] = 0
		}
	}
	filed := false
	later := false
	hear := func(audio []float64) {
		pcm := append(append([]float64(nil), audio...), make([]float64, proto.SampleRate)...)
		for off := 0; off < len(pcm); off += 360 {
			c := make([]float64, 360)
			copy(c, pcm[off:min(off+360, len(pcm))])
			rx.PushRX(c)
			now = now.Add(30 * time.Millisecond)
			for _, seq := range rx.rxBurstList {
				if seq >= 8 && seq <= 11 {
					filed = true
				}
			}
			if rx.rxLastDecodeSeq == 9 || rx.rxLastDecodeSeq == 11 {
				later = true
			}
			if _, ok := rx.rxHold[11]; ok {
				later = true
			}
		}
	}
	hear(bad)
	// Send the repeat after the first copy.
	hear(bad)
	if rx.rxBurstGear != 7 && rx.incomingG != 7 {
		t.Fatalf("burst gear %d incoming %d, want 7", rx.rxBurstGear, rx.incomingG)
	}
	if !filed {
		t.Fatal("repeat was not filed on list 8..11")
	}
	if !later {
		t.Fatal("later repeated frame was not stored or placed")
	}
	if _, ok := rx.rxHARQ[8]; ok {
		t.Fatal("soft bits stored under 8")
	}
	if _, ok := rx.rxHARQ[12]; ok {
		t.Fatal("soft bits stored under 12")
	}
}

// Sparky C / R7. Fails if the 100 ms grace is applied to the wrong lock.
func TestSparkyCReplyGrace(t *testing.T) {
	mk := func() *Engine {
		e := New(Config{MyCall: "B", Session: 9, StartGear: 5, LiveTiming: true, IdleLimit: -1})
		e.state, e.session = StateConnected, 9
		e.setTurn(turnListener)
		e.rxOpen, e.rxBurstKnown, e.rxBurstDecoded = true, true, true
		e.rxBurstGear = 5
		e.rxBurstEnd = 100000
		e.rxReplyAt = 100000
		e.rxSamples = 100000
		return e
	}
	a := mk()
	a.rxLastLeft = 0
	a.rxLock = true
	a.maybeCloseRXBurst(0)
	if len(a.txPCM) == 0 {
		t.Fatal("last frame with 0 left did not reply at once")
	}
	b := mk()
	b.rxLastLeft = 1
	b.rxLock = true
	frame := phy.FrameSamples(5)
	b.rxLockAbs = b.rxBurstEnd - int64(frame) - b.txSamples
	b.maybeCloseRXBurst(0)
	if len(b.txPCM) != 0 {
		t.Fatal("lock on the expected last frame replied before the 100 ms grace")
	}
	if !b.rxLock {
		t.Fatal("grace dropped the lock on the expected last frame")
	}
	c := mk()
	c.rxLastLeft = 1
	c.rxLock = true
	c.rxLockAbs = 1
	c.maybeCloseRXBurst(0)
	if len(c.txPCM) == 0 {
		t.Fatal("lock elsewhere did not reply at once")
	}
}

// MF-6. Fails if a partial resend with its first frame lost files later frames wrong.
func TestPartialResendFirstLost(t *testing.T) {
	tx, rx, now := pairEngines(5)
	pay := payloadN(proto.MaxPayload(5)*2, 6)
	tx.Write(pay)
	burst := tx.PullTX()
	one := phy.FrameSamples(5)
	feedLive(rx, now, append(spoilBody(burst, proto.ChirpSamples, one), make([]float64, proto.SampleRate)...))
	nak := rx.PullTX()
	if len(nak) == 0 {
		t.Fatal("no reply after the partial burst")
	}
	feedLive(tx, now, nak)
	tx.NoteTXDone()
	var resend []float64
	for i := 0; i < 40 && len(resend) == 0; i++ {
		resend = tx.PullTX()
		tx.PushRX(make([]float64, 360))
		*now = now.Add(30 * time.Millisecond)
	}
	if len(resend) == 0 {
		t.Fatal("partial resend never went out")
	}
	resendAudio := append(spoilBody(resend, proto.ChirpSamples, min(one, len(resend))), make([]float64, proto.SampleRate)...)
	filed := false
	for off := 0; off < len(resendAudio); off += 360 {
		c := make([]float64, 360)
		copy(c, resendAudio[off:min(off+360, len(resendAudio))])
		rx.PushRX(c)
		*now = now.Add(30 * time.Millisecond)
		for _, seq := range rx.rxBurstList {
			if seq == 1 || seq == 2 {
				filed = true
			}
		}
	}
	want := pay[proto.MaxPayload(5):]
	ok := false
	for _, v := range rx.rxHold {
		if bytesEqual(v, want) {
			ok = true
		}
	}
	got := make([]byte, rx.RxAvailable())
	n := rx.Read(got)
	if n >= len(pay) && bytesEqual(got[:len(pay)], pay) {
		ok = true
	}
	if !ok {
		t.Fatal("partial resend did not deliver the missing frame bytes")
	}
	if !filed {
		t.Fatal("resend frames were not filed on the burst list")
	}
	if _, wrong := rx.rxHARQ[3]; wrong {
		t.Fatal("resend frame was filed under the wrong number")
	}
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Heard-NAK combining. Fails if a heard NAK drops soft bits that a later copy needs.
func TestHeardNAKCombine(t *testing.T) {
	tx, rx, now := pairEngines(5)
	pay := payloadN(proto.MaxPayload(5)*2, 8)
	tx.Write(pay)
	burst := tx.PullTX()
	one := phy.FrameSamples(5)
	// Frame 1 decodes and frame 2 fails, so frame 2 is the missing tail and its
	// soft bits are kept at the NAK. 0.3 s of leading silence keeps the burst
	// away from absolute sample 0.
	bad := spoilBody(burst, one+proto.ChirpSamples, len(burst))
	lead := make([]float64, 3600)
	feedLive(rx, now, append(append(lead, bad...), make([]float64, proto.SampleRate)...))
	nak := rx.PullTX()
	if len(nak) == 0 {
		nak = append([]float64(nil), rx.txPCM...)
	}
	if len(nak) == 0 {
		t.Fatal("NAK was not sent, so it could not be heard")
	}
	feedLive(tx, now, nak)
	tx.NoteTXDone()
	var again []float64
	for i := 0; i < 80 && len(again) == 0; i++ {
		again = tx.PullTX()
		tx.PushRX(make([]float64, 360))
		*now = now.Add(30 * time.Millisecond)
	}
	if len(again) == 0 {
		t.Fatal("sender did not repeat after the heard NAK")
	}
	// 2 s of trailing silence lets the failed resend be placed when its burst ends.
	feedLive(rx, now, append(append(make([]float64, 3600), spoilBody(again, proto.ChirpSamples, len(again))...), make([]float64, 2*proto.SampleRate)...))
	combined := rx.HARQCombines > 0
	for _, hb := range rx.rxHARQ {
		if hb != nil && hb.Passes >= 2 {
			combined = true
		}
	}
	if !combined {
		t.Fatal("heard NAK did not produce a combine")
	}
}

// Late earlier-frame recovery. Fails if the sum of frame 1 does not deliver both frames.
func TestLateEarlierFrameRecovery(t *testing.T) {
	tx, rx, now := pairEngines(5)
	pay := payloadN(proto.MaxPayload(5)*2, 9)
	tx.Write(pay)
	burst := tx.PullTX()
	one := phy.FrameSamples(5)
	// Copy 1: both frames fail so keepNAKSoftBits keeps frame 1's soft bits.
	// Copy 2: frame 1 fails alone (independent noise, combines with copy 1 to
	// decode) and frame 2 decodes, recovering frame 1 and delivering both.
	// 0.3 s lead silence keeps each burst away from absolute sample 0.
	c1f, c2f := findCombinePair(t, burst[:one], 5)
	copy1 := append(make([]float64, 3600), spoilBody(burst, one+proto.ChirpSamples, len(burst))...)
	copy(copy1[3600:], c1f)
	copy2 := append(make([]float64, 3600), burst...)
	copy(copy2[3600:], c2f)
	feedLive(rx, now, append(copy1, make([]float64, 24000)...))
	feedLive(rx, now, append(copy2, make([]float64, proto.SampleRate)...))
	got := make([]byte, len(pay)+4)
	n := rx.Read(got)
	if rx.HARQCombines == 0 {
		t.Fatal("earlier frame was not recovered by combining")
	}
	if n < len(pay) || !bytesEqual(got[:len(pay)], pay) {
		t.Fatal("both frames' exact bytes did not arrive")
	}
}

// False chirp inside a burst. Fails if a failed lock inside frame 2 closes the burst.
func TestFalseChirpInsideBurst(t *testing.T) {
	tx, rx, now := pairEngines(5)
	pay := payloadN(proto.MaxPayload(5)*4, 4)
	tx.Write(pay)
	burst := tx.PullTX()
	one := phy.FrameSamples(5)
	if len(burst) < 4*one {
		t.Fatal("need four frames")
	}
	bad := spoilBody(burst, one+proto.ChirpSamples, 2*one)
	// False chirp 2000 samples into frame 2.
	copy(bad[one+2000:], burst[:proto.ChirpSamples])
	feedLive(rx, now, append(bad, make([]float64, proto.SampleRate)...))
	got := make([]byte, rx.RxAvailable()+8)
	n := rx.Read(got)
	got = got[:n]
	for i := 0; i < 4; i++ {
		if i == 1 {
			continue
		}
		want := pay[i*proto.MaxPayload(5) : (i+1)*proto.MaxPayload(5)]
		found := false
		for _, v := range rx.rxHold {
			if bytesEqual(v, want) {
				found = true
			}
		}
		if bytesContains(got, want) {
			found = true
		}
		if !found {
			t.Fatalf("frame %d bytes missing after the false chirp", i+1)
		}
	}
}

func bytesContains(hay, needle []byte) bool {
	if len(needle) == 0 || len(hay) < len(needle) {
		return false
	}
	for i := 0; i+len(needle) <= len(hay); i++ {
		if bytesEqual(hay[i:i+len(needle)], needle) {
			return true
		}
	}
	return false
}

// One-frame gear-1 sum. Fails if two failed copies never combine.
func TestOneFrameGear1Sum(t *testing.T) {
	tx, rx, now := pairEngines(1)
	pay := payloadN(proto.MaxPayload(1), 1)
	tx.Write(pay)
	burst := tx.PullTX()
	// Two independently noisy copies of the gear 1 frame: each fails alone,
	// their sum decodes. 0.3 s lead silence keeps each copy away from sample 0,
	// and 5 s trailing silence lets copy 1 close past longestInBandFrame (gear 0).
	c1, c2 := findCombinePair(t, burst, 1)
	feedLive(rx, now, append(append(make([]float64, 3600), c1...), make([]float64, 60000)...))
	feedLive(rx, now, append(append(make([]float64, 3600), c2...), make([]float64, 60000)...))
	if rx.HARQCombines == 0 {
		t.Fatal("gear 1 copies were not summed")
	}
}

// F2. Fails if a held frame decoding again in a whole repeat is treated as a new missing frame.
func TestHeldFrameWholeRepeat(t *testing.T) {
	rx := New(Config{MyCall: "B", Session: 9, StartGear: 5, NoCompress: true})
	rx.state, rx.session = StateConnected, 9
	rx.setTurn(turnListener)
	rx.rxSeq = 0
	rx.rxHold[2] = []byte("held")
	rx.startBurstRX()
	rx.rxBurstGear = 5
	rx.rxDecodeAbs = rx.rxFirstLock
	rx.chooseBurstList(2, 0)
	if !rx.rxWholeList {
		t.Fatal("held seq was not treated as a whole repeat")
	}
}

// Listener hang-up with random delay 0. Fails if DISC is not sent when the jitter is 0.
func TestListenerHangupDelayZero(t *testing.T) {
	now := time.Unix(1000, 0)
	b := liveEngine(&now, "KE0BBB", 9, nil)
	b.cfg.IdleLimit = -1
	b.cfg.RandSeed = 1
	b.state, b.session = StateConnected, 9
	b.setTurn(turnListener)
	b.Disconnect()
	b.discJitterOn = true
	b.discJitter = 0
	b.discQuietSamp = b.samplesNow() - msSamples(proto.LongWaitMs)
	sent := false
	for i := 0; i < 20; i++ {
		b.PushRX(make([]float64, 360))
		if tx := b.PullTX(); len(tx) > 0 {
			if cf, ok := phy.DecodeControl(tx); ok && cf.Type == proto.FrameDISC {
				sent = true
				break
			}
		}
		now = now.Add(30 * time.Millisecond)
	}
	if !sent {
		t.Fatal("DISC was not sent for random delay 0")
	}
}

// m1. Fails if the wait is armed before the burst samples are counted.
func TestWaitStartsAfterBurstLeaves(t *testing.T) {
	now := time.Unix(1000, 0)
	a := liveEngine(&now, "KE0AAA", 9, nil)
	a.state, a.session = StateConnected, 9
	a.setTurn(turnHolder)
	a.Write(payloadN(20, 1))
	a.maybeSendData()
	before := a.txSamples
	out := a.PullTX()
	if len(out) == 0 {
		t.Fatal("no burst")
	}
	if a.txSamples != before+int64(len(out)) {
		t.Fatalf("txSamples %d, want %d", a.txSamples, before+int64(len(out)))
	}
	if !a.waitArmed {
		t.Fatal("wait was not armed")
	}
	if a.waitLastSamp < a.txSamples {
		t.Fatal("wait started before the burst samples were counted")
	}
}

// G4-4. Fails if a reply is queued while a new frame is still arriving.
// Gear 7 carries 8-frame bursts, so after frame 1 the burst stays open for
// longer than newBurstGapSamp (2 s) and its reply is not due yet. A new burst
// that starts after that gap, while the old one is still open, must close the
// old burst without a reply.
func TestNoReplyWhileNewFrameArriving(t *testing.T) {
	tx, rx, now := pairEngines(7)
	tx.Write(payloadN(proto.MaxPayload(7)*proto.DefaultBurst(7), 3))
	burst := tx.PullTX()
	one := phy.FrameSamples(7)
	feedLive(rx, now, burst[:one])
	for g := 0; g < 25000; g += 360 {
		rx.PushRX(make([]float64, 360))
		*now = now.Add(30 * time.Millisecond)
	}
	if !rx.rxOpen {
		t.Fatal("old burst closed before the new burst started")
	}
	if len(rx.txPCM) != 0 {
		t.Fatal("reply queued before the new burst started")
	}
	oldList := append([]byte(nil), rx.rxBurstList...)
	tx2, _, now2 := pairEngines(7)
	*now2 = *now
	tx2.seq = 4
	tx2.Write(payloadN(proto.MaxPayload(7)*2, 11))
	burst2 := tx2.PullTX()
	if len(burst2) < proto.ChirpSamples {
		t.Fatal("new burst chirp was short")
	}
	newBurst := false
	for i := 0; i < one+proto.ChirpSamples; i += 360 {
		c := make([]float64, 360)
		if i < len(burst2) {
			copy(c, burst2[i:min(i+360, len(burst2))])
		}
		rx.PushRX(c)
		*now = now.Add(30 * time.Millisecond)
		if len(rx.txPCM) > 0 || len(rx.PullTX()) > 0 {
			t.Fatal("reply queued while the new frame was still arriving")
		}
		if rx.rxOpen && !bytesEqual(rx.rxBurstList, oldList) {
			newBurst = true
		}
	}
	if !newBurst {
		t.Fatal("the new burst was not recognised, so closeBurstBeforeNew was not exercised")
	}
}

// G4-26. Fails if a recovered sum with the wrong sequence is accepted.
func TestRecoveredSumWrongSeqRefused(t *testing.T) {
	e := New(Config{MyCall: "B", Session: 9, StartGear: 5, NoCompress: true})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnListener)
	pay := payloadN(20, 2)
	frame := phy.EncodeDataFrame(5, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 4, Gear: 5}, pay)
	dec := phy.DecodeDataFrame(frame, 5, nil)
	if !dec.OK || len(dec.LLR) == 0 {
		t.Fatal("could not make soft bits")
	}
	p := softPend{at: 1000, gear: 5, peak: 50, llr: dec.LLR}
	e.combineSoft(1, p, false)
	if rec, ok := e.combineSoft(1, p, false); ok {
		t.Fatalf("sum decoded as seq %d was accepted for slot 1", rec.dec.Header.Seq)
	}
	e2 := New(Config{MyCall: "B", Session: 9, StartGear: 5, NoCompress: true})
	e2.state, e2.session = StateConnected, 9
	e2.setTurn(turnListener)
	e2.combineSoft(4, p, false)
	if rec, ok := e2.combineSoft(4, p, false); !ok || rec.dec.Header.Seq != 4 {
		t.Fatal("sum with the right sequence was refused")
	}
}

// T10 extras. Fails if reply timing is wrong after a partial resend or a whole repeat.
func TestReplyTimingAfterResend(t *testing.T) {
	tx, rx, now := pairEngines(5)
	pay := payloadN(proto.MaxPayload(5)*2, 5)
	tx.Write(pay)
	burst := tx.PullTX()
	one := phy.FrameSamples(5)
	bad := spoilBody(burst, proto.ChirpSamples, one)
	feedLive(rx, now, append(bad, make([]float64, proto.SampleRate)...))
	nak := rx.PullTX()
	if len(nak) == 0 {
		t.Fatal("no NAK after the partial burst")
	}
	feedLive(tx, now, nak)
	tx.NoteTXDone()
	var resend []float64
	for i := 0; i < 80 && len(resend) == 0; i++ {
		resend = tx.PullTX()
		tx.PushRX(make([]float64, 360))
		*now = now.Add(30 * time.Millisecond)
	}
	if len(resend) == 0 {
		t.Fatal("partial resend never went out")
	}
	replyAt := -1.0
	for off := 0; off < len(resend)+proto.SampleRate*2; off += 360 {
		c := make([]float64, 360)
		if off < len(resend) {
			copy(c, resend[off:min(off+360, len(resend))])
		}
		rx.PushRX(c)
		if rep := rx.PullTX(); len(rep) > 0 {
			replyAt = float64(off) / 12000
			break
		}
		*now = now.Add(30 * time.Millisecond)
	}
	want := float64(len(resend))/12000 + 0.110
	if replyAt < 0 || replyAt < want-0.200 || replyAt > want+0.200 {
		t.Fatalf("partial resend reply at %.3f, want %.3f within 200 ms", replyAt, want)
	}
	tx2, rx2, now2 := pairEngines(5)
	tx2.Write(pay)
	burst2 := tx2.PullTX()
	feedLive(rx2, now2, append(burst2, make([]float64, proto.SampleRate)...))
	_ = rx2.PullTX() // lost reply
	tx2.NoteTXDone()
	var repeat []float64
	for i := 0; i < 400 && len(repeat) == 0; i++ {
		repeat = tx2.PullTX()
		tx2.PushRX(make([]float64, 360))
		*now2 = now2.Add(30 * time.Millisecond)
	}
	if len(repeat) == 0 {
		t.Fatal("whole burst was not repeated after the lost reply")
	}
	reply2 := -1.0
	for off := 0; off < len(repeat)+proto.SampleRate*2; off += 360 {
		c := make([]float64, 360)
		if off < len(repeat) {
			copy(c, repeat[off:min(off+360, len(repeat))])
		}
		rx2.PushRX(c)
		if rep := rx2.PullTX(); len(rep) > 0 {
			reply2 = float64(off) / 12000
			break
		}
		*now2 = now2.Add(30 * time.Millisecond)
	}
	want2 := float64(len(repeat))/12000 + 0.110
	if reply2 < 0 || reply2 < want2-0.200 || reply2 > want2+0.200 {
		t.Fatalf("whole repeated burst reply at %.3f, want %.3f within 200 ms", reply2, want2)
	}
}

// G4-2. Fails if a live lock does not restart the listener hang-up quiet timer,
// or if PullTX emits any samples while that lock is held.
func TestListenerHangupRestartsDuringLiveLock(t *testing.T) {
	now := time.Unix(1000, 0)
	b := liveEngine(&now, "KE0BBB", 9, nil)
	b.cfg.IdleLimit = -1
	b.state, b.session = StateConnected, 9
	b.setTurn(turnListener)
	b.Disconnect()
	lockStart := b.samplesNow()
	for b.samplesNow()-lockStart < int64(6.5*float64(proto.SampleRate)) {
		b.PushRX(make([]float64, 360))
		if tx := b.PullTX(); len(tx) != 0 {
			t.Fatal("TX before the lock")
		}
		now = now.Add(30 * time.Millisecond)
	}
	heldUntil := b.samplesNow() + int64(2*proto.SampleRate)
	for b.samplesNow() < heldUntil {
		b.rxLock = true
		b.rxLockSince = now
		b.lockStartSamp = b.samplesNow()
		b.PushRX(make([]float64, 360))
		b.rxLock = true
		b.rxLockSince = now
		b.lockStartSamp = b.samplesNow()
		if tx := b.PullTX(); len(tx) != 0 {
			t.Fatalf("PullTX returned %d samples during the lock", len(tx))
		}
		now = now.Add(30 * time.Millisecond)
	}
	if !b.rxLock || !b.rxLockHolding() {
		t.Fatal("lock was not still held at the end of the window")
	}
	b.rxLock = false
	ended := now
	found := false
	var discAt time.Duration
	for now.Sub(ended) < 10*time.Second {
		b.PushRX(make([]float64, 360))
		if tx := b.PullTX(); len(tx) > 0 {
			cf, ok := phy.DecodeControl(tx)
			if !ok || cf.Type != proto.FrameDISC {
				t.Fatal("TX after the lock was not a DISC")
			}
			found = true
			discAt = now.Sub(ended)
			break
		}
		now = now.Add(30 * time.Millisecond)
	}
	if !found {
		t.Fatal("DISC never went out after the lock")
	}
	if discAt < 6*time.Second || discAt > 8*time.Second {
		t.Fatalf("DISC %s after the lock ended, want 6 to 8 s", discAt)
	}
}

func noiseRangeSigma(pcm []float64, from, to int, sigma float64, seed int64) []float64 {
	out := append([]float64(nil), pcm...)
	if to > len(out) {
		to = len(out)
	}
	s := uint64(seed)*6364136223846793005 + 1442695040888963407
	next := func() float64 {
		s = s*6364136223846793005 + 1442695040888963407
		return float64(s>>11) / (1 << 53)
	}
	for i := from; i < to; i++ {
		u := next() + next() + next() + next() + next() + next() - 3.0
		out[i] += u * 1.41421356 * sigma
	}
	return out
}

func findCombinePair(t *testing.T, frame []float64, gear int) ([]float64, []float64) {
	t.Helper()
	code := fec.CodeForN(proto.Gears[gear].LDPCN)
	sigmas := []float64{0.10, 0.14, 0.18, 0.22, 0.28, 0.35, 0.45, 0.55, 0.70}
	if gear <= 2 {
		sigmas = []float64{0.42, 0.48, 0.55, 0.62, 0.70}
	}
	for _, sig := range sigmas {
		var c1 []float64
		var m1 []float64
		for seed := int64(1); seed <= 40; seed++ {
			c := noiseRangeSigma(frame, proto.ChirpSamples, len(frame), sig, seed)
			d := phy.DecodeDataFrame(c, gear, nil)
			if d.OK || len(d.LLR) == 0 {
				continue
			}
			// Ensure no timing delta (positive or negative) decodes this copy alone.
			padded := make([]float64, 24+len(c)+24)
			copy(padded[24:], c)
			decodedAlone := false
			for _, delta := range append([]int{-3, -1, 1, 3}, timingDeltas()...) {
				if delta == 0 {
					continue
				}
				off := 24 + delta
				if phy.DecodeDataFrame(padded[off:off+len(frame)], gear, nil).OK {
					decodedAlone = true
					break
				}
			}
			if decodedAlone {
				continue
			}
			m := code.MapRVLLR(d.LLR, proto.Rate34(gear), 0)
			if c1 == nil {
				c1, m1 = c, m
				continue
			}
			sum := make([]float64, len(m1))
			for i := range sum {
				sum[i] = m1[i] + m[i]
			}
			if phy.DecodeMother(gear, sum).OK {
				return c1, c
			}
		}
	}
	t.Fatalf("could not find a failing-alone / combining-OK pair for gear %d", gear)
	return nil, nil
}
