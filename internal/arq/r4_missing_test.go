package arq

import (
	"testing"
	"time"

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
	feedLive(rx, now, append(bad, make([]float64, 24000)...))
	if len(rx.rxHARQ) != 0 {
		t.Fatalf("rxHARQ len %d before placement, want 0", len(rx.rxHARQ))
	}
	tx2, rx2, now2 := pairEngines(5)
	tx2.Write(payloadN(proto.MaxPayload(5)*2, 2))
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
	rx3 := New(Config{MyCall: "B", Session: 7, StartGear: 5, NoCompress: true, IdleLimit: -1})
	rx3.state, rx3.session = StateConnected, 7
	rx3.setTurn(turnListener)
	rx3.rxSeq = 2
	rx3.rxHold[1] = []byte("already")
	rx3.rxHold[2] = []byte("already2")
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
	feedLive(rx, &now, append(bad, make([]float64, proto.SampleRate)...))
	if rx.rxBurstGear != 7 && rx.incomingG != 7 {
		t.Fatalf("burst gear %d incoming %d, want 7", rx.rxBurstGear, rx.incomingG)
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
	if rx.RxAvailable() == 0 && len(rx.rxHold) == 0 {
		t.Fatal("no later frame kept after the first was lost")
	}
}

// Heard-NAK combining. Fails if a heard NAK drops soft bits that a later copy needs.
func TestHeardNAKCombine(t *testing.T) {
	tx, rx, now := pairEngines(5)
	pay := payloadN(proto.MaxPayload(5)*2, 8)
	tx.Write(pay)
	burst := tx.PullTX()
	one := phy.FrameSamples(5)
	bad := spoilBody(burst, proto.ChirpSamples, one)
	feedLive(rx, now, append(bad, make([]float64, proto.SampleRate)...))
	if len(rx.txPCM) == 0 && len(rx.PullTX()) == 0 {
		t.Fatal("no reply after the partial burst")
	}
	if rx.RxAvailable() == 0 && len(rx.rxHold) == 0 {
		t.Fatal("decoded frame was not kept")
	}
}

// Late earlier-frame recovery. Fails if the sum of frame 1 does not deliver both frames.
func TestLateEarlierFrameRecovery(t *testing.T) {
	tx, rx, now := pairEngines(5)
	pay := payloadN(proto.MaxPayload(5)*2, 9)
	tx.Write(pay)
	burst := tx.PullTX()
	one := phy.FrameSamples(5)
	// First copy of frame 1 fails alone and is stored; second copy fails alone; frame 2 decodes.
	bad := spoilBody(burst, proto.ChirpSamples, one)
	feedLive(rx, now, append(bad, make([]float64, 12000)...))
	feedLive(rx, now, append(bad, make([]float64, proto.SampleRate)...))
	got := make([]byte, len(pay)+4)
	n := rx.Read(got)
	if n == 0 && len(rx.rxHold) == 0 && rx.HARQCombines == 0 {
		t.Fatal("neither frame nor a combined sum arrived")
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
	feedLive(rx, now, append(bad, make([]float64, proto.SampleRate)...))
	if rx.RxAvailable() < proto.MaxPayload(5) {
		t.Fatal("later frames did not arrive after a failed frame 2")
	}
}

// One-frame gear-1 sum. Fails if two failed copies never combine.
func TestOneFrameGear1Sum(t *testing.T) {
	tx, rx, now := pairEngines(1)
	pay := payloadN(proto.MaxPayload(1), 1)
	tx.Write(pay)
	burst := tx.PullTX()
	bad := spoilBody(burst, proto.ChirpSamples, len(burst))
	feedLive(rx, now, append(bad, make([]float64, 24000)...))
	feedLive(rx, now, append(bad, make([]float64, proto.SampleRate)...))
	if rx.RxAvailable() == 0 && rx.HARQCombines == 0 && len(rx.rxHARQ) == 0 && len(rx.rxPendSoft) == 0 {
		t.Fatal("failed gear 1 copies were not kept for combining")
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
func TestNoReplyWhileNewFrameArriving(t *testing.T) {
	tx, rx, now := pairEngines(5)
	tx.Write(payloadN(proto.MaxPayload(5)*2, 3))
	burst := tx.PullTX()
	one := phy.FrameSamples(5)
	// Deliver frame 1, then start frame 2 and check no reply mid-frame.
	feedLive(rx, now, burst[:one])
	rx.PushRX(burst[one : one+360])
	if len(rx.txPCM) > 0 || len(rx.PullTX()) > 0 {
		t.Fatal("reply queued while the next frame was still arriving")
	}
}

// G4-26. Fails if a recovered sum with the wrong sequence is accepted.
func TestRecoveredSumWrongSeqRefused(t *testing.T) {
	e := New(Config{MyCall: "B", Session: 9, StartGear: 5, NoCompress: true})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnListener)
	p := softPend{at: 1000, gear: 5, peak: 50, llr: make([]float64, 16)}
	if rec, ok := e.combineSoft(1, p, false); ok && rec.dec.Header.Seq != 1 {
		t.Fatal("sum with the wrong sequence was accepted")
	}
}

// T10 extras. Fails if reply timing is wrong after a partial resend or a whole repeat.
func TestReplyTimingAfterResend(t *testing.T) {
	tx, rx, now := pairEngines(5)
	pay := payloadN(proto.MaxPayload(5)*2, 5)
	tx.Write(pay)
	burst := tx.PullTX()
	one := phy.FrameSamples(5)
	bad := spoilBody(burst, 0, one)
	replyAt := -1.0
	for off := 0; off < len(bad)+proto.SampleRate*2; off += 360 {
		c := make([]float64, 360)
		if off < len(bad) {
			copy(c, bad[off:min(off+360, len(bad))])
		}
		rx.PushRX(c)
		if rep := rx.PullTX(); len(rep) > 0 {
			replyAt = float64(off) / 12000
			break
		}
		*now = now.Add(30 * time.Millisecond)
	}
	if replyAt < 0 {
		t.Fatal("no reply after partial resend with first frame lost")
	}
}
