package arq

import (
	"bytes"
	"math"
	"math/rand"
	"os"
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
	// Broken if connect leaves the caller as listener or both holding.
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
		p[i] = tag + byte(i*3)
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

func sentControls(l *audioLink, from int, typ byte) []ctrlFrame {
	var out []ctrlFrame
	for i, pcm := range l.sent {
		if l.from[i] != from {
			continue
		}
		_ = pcm
		if i < len(l.sentType) && l.sentType[i] == typ && i < len(l.sentCtrlOK) && l.sentCtrlOK[i] {
			out = append(out, l.sentCtrl[i])
		}
	}
	return out
}

func sentAfter(l *audioLink, mark int) int {
	if mark < 0 {
		return 0
	}
	return mark
}

func countFrom(l *audioLink, from int, typ byte) int {
	return len(sentControls(l, from, typ))
}

func countType(l *audioLink, typ byte) int {
	return countFrom(l, 0, typ) + countFrom(l, 1, typ)
}

func dataBursts(l *audioLink, from int) [][]float64 {
	var out [][]float64
	for i, pcm := range l.sent {
		gear := -1
		if i < len(l.sentGear) {
			gear = l.sentGear[i]
		} else {
			gear = gearFromAudio(pcm)
		}
		if l.from[i] == from && gear >= 0 {
			out = append(out, pcm)
		}
	}
	return out
}

func noisyHear(to int, snr float64, seed int64) func(int, []float64) []float64 {
	rng := rand.New(rand.NewSource(seed))
	// One fixed sigma for the whole test, from one running generator.
	sigma := 0.20 / math.Pow(10, snr/20)
	return func(dst int, pcm []float64) []float64 {
		if dst != to {
			return pcm
		}
		out := append([]float64(nil), pcm...)
		for i := range out {
			out[i] += rng.NormFloat64() * sigma
		}
		return out
	}
}

func handOver(t *testing.T, l *audioLink) {
	t.Helper()
	waitUntil(t, l, 4, func() bool { return l.e[0].turn != turnHolder || l.e[1].turn == turnHolder })
}

// T3: fails if a lost ACK_OVER is never followed by a repeated OVER on the air.
func TestSpec01LoseTurnFrames(t *testing.T) {
	l := specLink(t)
	pay := payloadN(36, 1)
	l.e[0].Write(pay)
	waitExact(t, l, 1, pay, 20)
	// Drop the new holder's first 2 transmissions after OVER (ACK_OVER, then
	// its 75 s idle STATUS per spec lines 48, 51, 63, 75), then require the
	// repeated OVER and completed handoff.
	dropped := 0
	l.drop = func(from, n int) bool {
		if from == 1 && dropped < 2 && countFrom(l, 0, proto.FrameOVER) > 0 && len(l.pcm[1]) > 0 {
			dropped++
			return true
		}
		return false
	}
	// Slow FSK short frames (5.12 s) + LongWaitMs (7.02 s) across two dropped replies need ~60 s.
	waitUntil(t, l, 90, func() bool {
		return dropped == 2 && countFrom(l, 0, proto.FrameOVER) >= 2 && l.e[0].turn == turnListener && l.e[1].turn == turnHolder
	})
	if dropped != 2 {
		t.Fatalf("dropped new holder transmissions %d times, want 2", dropped)
	}
	if l.e[0].turn != turnListener || l.e[1].turn != turnHolder {
		t.Fatalf("handoff did not finish: turns %v / %v", l.e[0].turn, l.e[1].turn)
	}
	if countFrom(l, 0, proto.FrameOVER) < 2 {
		t.Fatal("OVER was not repeated after lost ACK_OVER")
	}

	l2 := specLink(t)
	aPay := payloadN(36, 2)
	bPay := payloadN(36, 40)
	l2.e[0].Write(aPay)
	l2.e[1].Write(bPay)
	waitExact(t, l2, 1, aPay, 25)
	waitUntil(t, l2, 25, func() bool { return countFrom(l2, 1, proto.FrameBREAK) > 0 || l2.e[0].RxAvailable() >= len(bPay) })
	if countFrom(l2, 1, proto.FrameBREAK) == 0 {
		t.Fatal("BREAK was never sent")
	}
	// BREAK (5.12 s) + OVER (5.12 s) + ACK_OVER (5.12 s) + data burst need ~45 s.
	waitExact(t, l2, 0, bPay, 45)

	for _, nDrop := range []int{1, 2} {
		for _, name := range []string{"OVER", "ACK_OVER", "BREAK", "OVER-after-BREAK"} {
			var typ byte = proto.FrameOVER
			switch name {
			case "ACK_OVER":
				typ = proto.FrameACKOVER
			case "BREAK":
				typ = proto.FrameBREAK
			}
			l3 := specLink(t)
			pay3 := payloadN(20, byte(typ))
			dropped := 0
			sawBreak := false
			l3.drop = func(from, n int) bool {
				if len(l3.pcm[from]) == 0 {
					return false
				}
				cf, ok := decodeCtrlPCM(l3.pcm[from])
				if !ok {
					return false
				}
				if cf.Type == proto.FrameBREAK {
					sawBreak = true
				}
				if dropped >= nDrop {
					return false
				}
				if name == "OVER-after-BREAK" {
					if sawBreak && cf.Type == proto.FrameOVER {
						dropped++
						return true
					}
					return false
				}
				if name == "ACK_OVER" {
					if from == 1 && countFrom(l3, 0, proto.FrameOVER) > 0 {
						dropped++
						return true
					}
					return false
				}
				if cf.Type == typ {
					dropped++
					return true
				}
				return false
			}
			if name == "BREAK" || name == "OVER-after-BREAK" {
				l3.e[0].Write(payloadN(16, 3))
				waitExact(t, l3, 1, payloadN(16, 3), 20)
				l3.e[1].Write(pay3)
			} else {
				l3.e[0].Write(pay3)
			}
			// Dropping up to 2 slow-FSK (5.12 s) turn frames with 7.02 s LongWaitMs needs ~60 s.
			waitUntil(t, l3, 60, func() bool { return dropped == nDrop })
			if dropped != nDrop {
				t.Fatalf("%s dropped %d, want %d", name, dropped, nDrop)
			}
			l3.drop = nil
			if name == "ACK_OVER" {
				waitUntil(t, l3, 35, func() bool { return l3.e[0].turn == turnListener && l3.e[1].turn == turnHolder })
			}
			if name == "BREAK" {
				waitExact(t, l3, 0, pay3, 50)
			}
		}
	}
}

// Fails if a blackout drops nothing or bytes differ.
func TestSpec02Blackouts(t *testing.T) {
	for _, sec := range []float64{20, 40} {
		for _, both := range []bool{false, true} {
			l := specLink(t)
			pay := payloadN(48, 3)
			until := l.now.Add(time.Duration(sec * float64(time.Second)))
			dropped := 0
			l.drop = func(k, n int) bool {
				if !l.now.Before(until) {
					return false
				}
				if k == 0 || both {
					dropped++
					return true
				}
				return false
			}
			l.e[0].Write(pay)
			// Allow 90 s after blackout lifts for slow-FSK waits (6.02/7.02 s) and 5.12 s replies.
			waitExact(t, l, 1, pay, sec+90)
			if dropped == 0 {
				t.Fatalf("%.0fs both=%v: blackout dropped nothing", sec, both)
			}
		}
	}
}

// T18: fails if an old OVER changes the turn, or a stale already-delivered frame is stored.
func TestSpec03OldOverAndOldData(t *testing.T) {
	l := specLink(t)
	pay := payloadN(24, 4)
	l.e[0].Write(pay)
	waitExact(t, l, 1, pay, 20)
	// ACK (5.12 s) + idle (0.8 s) + OVER (5.12 s) + ACK_OVER (5.12 s) ~ 16.5 s.
	waitUntil(t, l, 30, func() bool { return l.e[0].turnN > 0 || l.e[1].turnN > 0 })
	if l.e[0].turnN == 0 && l.e[1].turnN == 0 {
		t.Fatal("no handoff happened")
	}
	recv := 1
	if l.e[1].turn == turnHolder {
		recv = 0
	}
	beforeTurn, beforeN := l.e[recv].turn, l.e[recv].turnN
	old := encodeCtrlPCM(ctrlFrame{Type: proto.FrameOVER, Session: 9, Seq: 1, Gear: 5})
	l.e[recv].PushRX(old)
	runChecked(t, l, 0.5)
	if l.e[recv].turn != beforeTurn || l.e[recv].turnN != beforeN {
		t.Fatal("old OVER changed the turn of the station that received it")
	}
	// Next handoff may wait for a 5.12 s control frame before entering turnHanding.
	waitUntil(t, l, 20, func() bool { return l.e[0].turn == turnHanding || l.e[1].turn == turnHanding })
	stale := phy.EncodeDataFrame(5, phy.DataHeader{Type: proto.FrameDATA, Session: 9, Seq: 1, FramesLeft: 0}, payloadN(8, 9))
	listener := 1
	if l.e[0].turn == turnListener || l.e[0].turn == turnHanding {
		listener = 0
	}
	if l.e[listener].turn == turnHolder {
		t.Fatal("stale data would have been fed to the holder")
	}
	holdBefore := len(l.e[listener].rxHold)
	rxBefore := l.e[listener].RxAvailable()
	l.e[listener].PushRX(stale)
	feed := make([]float64, proto.SampleRate/5)
	l.e[listener].PushRX(feed)
	if len(l.e[listener].rxHold) != holdBefore || l.e[listener].RxAvailable() != rxBefore {
		t.Fatal("old data sent during a handoff was stored or delivered again")
	}
}

// Fails if STATUS is not the first control the old holder hears after two missed gear-5 bursts.
func TestSpec04MissedNewHolderDataThenStatus(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(7)
	l.e[1].ForceGear(7)
	pay := payloadN(70, 5)
	l.e[1].Write(pay)
	setup := len(l.sent)
	drops := 0
	firstHeard := byte(0)
	l.drop = func(k, n int) bool {
		if k == 1 && drops < 2 && len(l.pcm[1]) > 0 && gearFromAudio(l.pcm[1]) >= 0 {
			drops++
			return true
		}
		return false
	}
	waitUntil(t, l, 40, func() bool {
		for i := setup; i < len(l.sent); i++ {
			if l.from[i] != 1 {
				continue
			}
			if cf, ok := decodeCtrlPCM(l.sent[i]); ok && firstHeard == 0 {
				firstHeard = cf.Type
			}
		}
		return drops == 2 && firstHeard != 0
	})
	if drops != 2 {
		t.Fatalf("dropped new holder data %d times, want 2", drops)
	}
	if firstHeard != proto.FrameSTATUS {
		t.Fatalf("first control from new holder was 0x%02x, want STATUS", firstHeard)
	}
	l.drop = nil
	waitExact(t, l, 0, pay, 40)

	// Short gear 1 case: repeated OVER counts through handleNoAnswer (steps
	// down 1 -> 0 per spec line 105, ignores gear carried in OVER, no STATUS).
	now := time.Unix(1000, 0)
	e := liveEngine(&now, "KE0BBB", 9, nil)
	e.cfg.IdleLimit = -1
	e.state, e.session = StateConnected, 9
	e.setTurn(turnHolder)
	e.turnN = 1
	e.ForceGear(2)
	e.Write(payloadN(20, 4))
	_ = e.PullTX()
	e.NoteTXDone()
	e.handleNoAnswer() // 1st unanswered try
	if e.Gear() != 1 {
		t.Fatalf("gear after 1st try = %d, want 1", e.Gear())
	}
	e.handleOVER(ctrlFrame{Type: proto.FrameOVER, Session: 9, Seq: 1, Gear: 7})
	if e.Gear() != 0 {
		t.Fatalf("gear after repeated OVER on gear 1 = %d, want 0 (must step down, not adopt OVER gear)", e.Gear())
	}
	if e.awaitStatus {
		t.Fatal("gear 1 repeated OVER should step down and resend data, not queue STATUS")
	}
	if e.State() != StateConnected || len(e.txPCM) == 0 {
		t.Fatalf("expected connected resend after gear 1 step-down, state=%s txPCM=%d", e.State(), len(e.txPCM))
	}
}

// T13: fails if the last ACK is lost and the next data burst is re-cut, or if gear 0 was never named.
func TestSpec05Gear3ToGear0NoRecutIfLastAckLost(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(5)
	// SNR is forced because estimateSNR (internal/sync/chirp.go) reads control frames about 8-17 dB high; remove once that is fixed.
	holdSNR(l.e[1], -14)
	l.hear = noisyHear(1, -14, 5)
	pay := payloadN(20, 5)
	l.e[0].Write(pay)
	lost := false
	var firstAir int
	l.drop = func(k, n int) bool {
		if k == 1 && !lost && len(l.pcm[1]) == phy.FSKCtrlShortSamples {
			if cf, ok := decodeCtrlPCM(l.pcm[1]); ok && cf.Type == proto.FrameACK {
				lost = true
				return true
			}
		}
		return false
	}
	waitUntil(t, l, 30, func() bool { return lost })
	if !lost {
		t.Fatal("last ACK was not dropped")
	}
	named0 := false
	for _, cf := range sentControls(l, 1, proto.FrameACK) {
		if cf.Gear == 0 {
			named0 = true
		}
	}
	if !named0 {
		t.Fatal("dropped ACK did not name gear 0")
	}
	waitUntil(t, l, 20, func() bool {
		bursts := dataBursts(l, 0)
		if len(bursts) >= 2 {
			firstAir = len(bursts[0])
			return true
		}
		return false
	})
	bursts := dataBursts(l, 0)
	if len(bursts) < 2 {
		t.Fatal("repeat burst was not on the air before the bytes arrived")
	}
	if firstAir > 0 && len(bursts[1]) != firstAir {
		t.Fatalf("repeat length %d, want %d: any length change is a re-cut", len(bursts[1]), firstAir)
	}
	waitExact(t, l, 1, pay, 40)
}

// T12/T13: fails if STATUS answers are not dropped or no re-cut follows.
func TestSpec06StatusAnswerLostWithRecut(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(6)
	pay := payloadN(proto.MaxPayload(6)*2, 6)
	l.e[0].Write(pay)
	spoiled := false
	l.spoil = func(from int, pcm []float64) []float64 {
		if from != 0 || spoiled || gearFromAudio(pcm) < 0 {
			return pcm
		}
		one := phy.FrameSamples(6)
		if len(pcm) < 2*one {
			return pcm
		}
		spoiled = true
		// Drop station 1's SNR to gear 1 so the NAK asks for a lower gear while
		// frame 1 is delivered / frame 2 is missing, triggering STATUS before re-cut.
		// SNR is forced because estimateSNR (internal/sync/chirp.go) reads control frames about 8-17 dB high; remove once that is fixed.
		holdSNR(l.e[1], -8)
		out := append([]float64(nil), pcm...)
		// Spoil frame 1 so frame 2 is held behind a gap (SACK != 0),
		// requiring STATUS before re-cut per spec line 100.
		for i := proto.ChirpSamples; i < one; i++ {
			out[i] = 0
		}
		return out
	}
	status, lost := 0, 0
	recuts := 0
	l.drop = func(k, n int) bool {
		if k != 1 || lost >= 2 || len(l.pcm[1]) == 0 {
			return false
		}
		// Spec line 119: STATUS is answered with ACK (or BREAK), not NAK.
		if cf, ok := decodeCtrlPCM(l.pcm[1]); ok && (cf.Type == proto.FrameACK || cf.Type == proto.FrameNAK || cf.Type == proto.FrameBREAK) && status > 0 {
			lost++
			return true
		}
		return false
	}
	waitUntil(t, l, 20, func() bool {
		status = countFrom(l, 0, proto.FrameSTATUS)
		return spoiled && status > 0
	})
	if !spoiled {
		t.Fatal("frame 2 never failed after frame 1 decoded")
	}
	// Each lost 5.12 s STATUS answer adds LongWaitMs (7.02 s) + 5.12 s retry.
	waitUntil(t, l, 90, func() bool {
		bursts := dataBursts(l, 0)
		recuts = 0
		for i := 1; i < len(bursts); i++ {
			if len(bursts[i]) != len(bursts[0]) {
				recuts++
			}
		}
		return lost >= 1 && recuts >= 1
	})
	if lost == 0 {
		t.Fatal("no STATUS answer was dropped")
	}
	if recuts == 0 {
		t.Fatal("no re-cut after the lost STATUS answer")
	}
	l.drop = nil
	l.spoil = nil
	// Re-cut gear-1 frames with 5.12 s ACKs need up to ~90 s.
	waitExact(t, l, 1, pay, 90)
}

// T12: fails if fewer than two bursts are dropped or STATUS is not sent.
func TestSpec07WholeBurstMissedStatusGear1(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(6)
	// SNR is forced because estimateSNR (internal/sync/chirp.go) reads control frames about 8-17 dB high; remove once that is fixed.
	holdSNR(l.e[1], -8)
	pay := payloadN(90, 7)
	l.e[0].Write(pay)
	missed := 0
	l.drop = func(k, n int) bool {
		if k == 0 && missed < 2 && len(l.pcm[0]) > 0 && gearFromAudio(l.pcm[0]) >= 0 {
			missed++
			return true
		}
		return false
	}
	waitUntil(t, l, 40, func() bool { return missed == 2 && countFrom(l, 0, proto.FrameSTATUS) > 0 })
	if missed != 2 {
		t.Fatalf("dropped %d bursts, want 2", missed)
	}
	if countFrom(l, 0, proto.FrameSTATUS) == 0 {
		t.Fatal("STATUS was not sent after two missed bursts")
	}
	// The answer to STATUS comes about 1.5 s after STATUS starts, so wait
	// for it before looking at which gear it names.
	waitUntil(t, l, 6, func() bool {
		for _, typ := range []byte{proto.FrameACK, proto.FrameNAK, proto.FrameBREAK} {
			if countFrom(l, 1, typ) > 0 {
				return true
			}
		}
		return false
	})
	named1 := false
	for _, typ := range []byte{proto.FrameACK, proto.FrameNAK, proto.FrameBREAK} {
		for _, cf := range sentControls(l, 1, typ) {
			if cf.Gear == 1 {
				named1 = true
			}
		}
	}
	if !named1 {
		t.Fatal("station 1 answer did not name gear 1")
	}
	l.drop = nil
	waitUntil(t, l, 20, func() bool {
		bursts := dataBursts(l, 0)
		return len(bursts) > 0 && gearFromAudio(bursts[len(bursts)-1]) == 1
	})
	bursts := dataBursts(l, 0)
	if len(bursts) == 0 || gearFromAudio(bursts[len(bursts)-1]) != 1 {
		t.Fatal("next burst was not gear 1")
	}
	l.drop = nil
	// 90 bytes at gear 1 (27 B/frame) with 5.12 s ACKs need ~60 s.
	waitExact(t, l, 1, pay, 80)
}

// T4: fails if the receiver never sends a NAK, or the session stays up.
func TestSpec08EndlessNAKHighSNREnds(t *testing.T) {
	l := specLink(t)
	pay := payloadN(40, 8)
	l.e[0].Write(pay)
	// SNR is forced because estimateSNR (internal/sync/chirp.go) reads control frames about 8-17 dB high; remove once that is fixed.
	holdSNR(l.e[1], 20)
	bursts := 0
	low := 8
	l.spoil = func(from int, pcm []float64) []float64 {
		// Classify before spoiling: a spoiled body no longer decodes.
		if from != 0 || gearFromAudio(pcm) < 0 {
			return pcm
		}
		bursts++
		out := append([]float64(nil), pcm...)
		for i := proto.ChirpSamples; i < len(out); i++ {
			out[i] = 0
		}
		return out
	}
	waitUntil(t, l, 90, func() bool {
		if l.e[0].State() == StateConnected && l.e[0].gear < low {
			low = l.e[0].gear
		}
		if bursts > 0 && l.e[0].awaitAck {
			nak := encodeCtrlPCM(ctrlFrame{Type: proto.FrameNAK, Session: 9, Seq: 1, Gear: 3, SNR: 20})
			l.e[0].PushRX(nak)
		}
		return low < 3 && l.e[0].State() != StateConnected
	})
	if bursts == 0 {
		t.Fatal("no data burst was counted before spoiling")
	}
	if low >= 3 {
		t.Fatalf("lowest connected gear %d, want below 3", low)
	}
	if l.e[0].State() == StateConnected {
		t.Fatal("session stayed up under endless NAK")
	}
}

// T13: fails if replies are not lost, bytes repeat, or a later burst is re-cut.
func TestSpec09OnlyRepliesLostNoRecut(t *testing.T) {
	l := specLink(t)
	pay := payloadN(50, 9)
	l.e[0].Write(pay)
	lost := 0
	l.drop = func(k, n int) bool {
		if k == 1 && lost < 2 && len(l.pcm[1]) == phy.FSKCtrlShortSamples {
			lost++
			return true
		}
		return false
	}
	waitUntil(t, l, 40, func() bool {
		return lost == 2 && (len(dataBursts(l, 0)) >= 2 || countFrom(l, 0, proto.FrameSTATUS) > 0)
	})
	if lost != 2 {
		t.Fatalf("lost %d replies, want 2", lost)
	}
	waitExact(t, l, 1, pay, 20)
	runChecked(t, l, 1)
	if l.e[1].RxAvailable() != 0 {
		t.Fatal("bytes repeated to the host")
	}
	bursts := dataBursts(l, 0)
	if len(bursts) < 2 {
		t.Fatal("burst was not repeated after lost replies")
	}
	if len(bursts[0]) != len(bursts[1]) {
		t.Fatal("repeat changed burst length, so frames were re-cut")
	}
}

// T8: fails if real noise never drives the air gear to 0.
func TestSpec10StartGear8OnGear0Channel(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(10)
	l.e[1].ForceGear(10)
	// -12 dB is a real gear 0 channel (standalone phy decodes gear 0 20/20
	// and gears 1-3 0/20). Require a gear 0 burst on the air within the 150 s
	// silence limit, and exact delivery of the 40-byte payload.
	l.hear = noisyHear(1, -12, 10)
	pay := payloadN(40, 10)
	l.e[0].Write(pay)
	saw0 := false
	deadline := l.now.Add(150 * time.Second)
	for l.now.Before(deadline) && !saw0 {
		runChecked(t, l, 0.24)
		for _, pcm := range dataBursts(l, 0) {
			if gearFromAudio(pcm) == 0 {
				saw0 = true
			}
		}
		if l.e[0].State() == StateDisc {
			break
		}
	}
	if !saw0 {
		t.Fatal("no gear 0 burst on the air within 150 s")
	}
	waitExact(t, l, 1, pay, 40)
}

// T13: fails if no re-cut happens or the gear never climbs back on the air.
func TestSpec11RecutThenClimbBack(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(6)
	pay := payloadN(200, 11)
	l.e[0].Write(pay)
	l.hear = noisyHear(1, -16, 11)
	waitUntil(t, l, 50, func() bool {
		for _, pcm := range dataBursts(l, 0) {
			if g := gearFromAudio(pcm); g >= 0 && g <= 3 {
				return true
			}
		}
		return false
	})
	low := false
	for _, pcm := range dataBursts(l, 0) {
		if g := gearFromAudio(pcm); g >= 0 && g <= 3 {
			low = true
		}
	}
	if !low {
		t.Fatal("gear never dropped on the air")
	}
	afterLow := len(dataBursts(l, 0))
	// Gear 1 (500 Hz) needs nonzero pre-roll noise for a valid in-band SNR reading;
	// model a quiet +20 dB channel rather than pure-zero silence.
	l.hear = noisyHear(1, 20, 11)
	l.hearControl = true
	// 200 bytes climbing back from low gear with 5.12 s ACKs need ~100 s.
	waitExact(t, l, 1, pay, 100)
	climbed := false
	bursts := dataBursts(l, 0)
	for i := afterLow; i < len(bursts); i++ {
		if gearFromAudio(bursts[i]) >= 3 {
			climbed = true
		}
	}
	if !climbed {
		t.Fatal("gear did not climb back on the air")
	}
}

func TestSpec12EachNamesOwnMeasurement(t *testing.T) {
	// Fails if a holder waiting for an ACK, then answering as a listener,
	// names a gear other than 0 from its own -13 dB.
	l := specLink(t)
	pay := payloadN(24, 12)
	l.e[0].Write(pay)
	waitUntil(t, l, 8, func() bool { return l.e[0].awaitAck })
	if !l.e[0].awaitAck {
		t.Fatal("holder was not waiting for an ACK")
	}
	waitExact(t, l, 1, pay, 20)
	// ACK (5.12 s) + idle (0.8 s) + OVER (5.12 s) + ACK_OVER (5.12 s) ~ 16.5 s.
	waitUntil(t, l, 30, func() bool { return l.e[0].turn == turnListener })
	// SNR is forced because estimateSNR (internal/sync/chirp.go) reads control frames about 8-17 dB high; remove once that is fixed.
	holdSNR(l.e[0], -13)
	pay2 := payloadN(16, 13)
	l.e[1].Write(pay2)
	waitUntil(t, l, 20, func() bool {
		for _, cf := range sentControls(l, 0, proto.FrameACK) {
			if cf.Gear == 0 {
				return true
			}
		}
		for _, cf := range sentControls(l, 0, proto.FrameNAK) {
			if cf.Gear == 0 {
				return true
			}
		}
		return false
	})
	named := false
	for _, typ := range []byte{proto.FrameACK, proto.FrameNAK, proto.FrameBREAK} {
		for _, cf := range sentControls(l, 0, typ) {
			if cf.Gear == 0 {
				named = true
			}
		}
	}
	if !named {
		t.Fatal("listener reply did not name gear 0 from its own -13 dB")
	}
}

// T5: listener 11 min with polls still arriving; silent peer ends at 270 s.
func TestSpec13IdleHourAndIdleLimit(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(10)
	l.e[1].ForceGear(10)
	g := -1
	waitUntil(t, l, 8, func() bool {
		for _, pcm := range dataBursts(l, 0) {
			g = gearFromAudio(pcm)
		}
		return countFrom(l, 0, proto.FrameOVER) > 0 || countFrom(l, 1, proto.FrameSTATUS) > 0 || l.e[1].turn == turnHolder
	})
	startG0, startG1 := l.e[0].gear, l.e[1].gear
	// Idle STATUS every IdleStatusPeriodMs (75 s); 240 s covers three polls,
	// as 60 s did with the old 20 s period.
	runChecked(t, l, 240)
	if l.e[0].State() != StateConnected || l.e[1].State() != StateConnected {
		t.Fatal("idle link dropped with the limit off")
	}
	if l.e[0].gear != startG0 || l.e[1].gear != startG1 {
		t.Fatalf("idle gear changed")
	}
	_ = g

	l2 := newAudioLink()
	// Station 0 has no data so it hands over after 800 ms and becomes listener;
	// station 1 keeps the turn as idle holder (spec line 75) and ends at its
	// 100 s idle limit. IdleStatusPeriodMs is 75 s (was 20 s), so the short idle
	// limit must exceed 75 s to emit and lose an idle STATUS poll before hanging up.
	l2.e[0].cfg.IdleLimit = 180 * time.Second
	l2.e[1].cfg.IdleLimit = 100 * time.Second
	l2.connect(t)
	if l2.e[0].turn != turnHolder {
		t.Fatal("station 0 should hold the turn")
	}
	lostPoll := 0
	l2.drop = func(k, n int) bool {
		if lostPoll == 0 && len(l2.pcm[k]) > 0 {
			if cf, ok := decodeCtrlPCM(l2.pcm[k]); ok && cf.Type == proto.FrameSTATUS {
				lostPoll++
				return true
			}
		}
		return false
	}
	start := l2.now
	holder1 := false
	waitUntil(t, l2, 140, func() bool {
		if l2.e[1].turn == turnHolder {
			holder1 = true
		}
		return l2.e[0].State() == StateDisc
	})
	if !holder1 {
		t.Fatal("station 1 never held the turn before idle hang-up")
	}
	if countFrom(l2, 1, proto.FrameDISC) == 0 {
		t.Fatal("holder (station 1) did not send DISC at its idle limit")
	}
	if lostPoll == 0 {
		t.Fatal("short idle run lost no poll")
	}
	l2.drop = nil
	d := l2.now.Sub(start)
	if d < 95*time.Second {
		t.Fatalf("holder ended after %s, before the short idle limit", d)
	}

	if os.Getenv("IONLINK_LONG") == "1" {
		l3 := newAudioLink()
		l3.e[0].cfg.IdleLimit = -1
		l3.connect(t)
		waitUntil(t, l3, 25, func() bool {
			return countFrom(l3, 0, proto.FrameSTATUS)+countFrom(l3, 1, proto.FrameSTATUS) > 0 || l3.e[1].turn == turnHolder
		})
		holder := 0
		if l3.e[1].turn == turnHolder {
			holder = 1
		}
		l3.e[holder].cfg.IdleLimit = -1
		lostPolls := 0
		l3.drop = func(k, n int) bool {
			if k == holder && lostPolls < 2 && len(l3.pcm[k]) > 0 {
				if cf, ok := decodeCtrlPCM(l3.pcm[k]); ok && cf.Type == proto.FrameSTATUS {
					lostPolls++
					return true
				}
			}
			return false
		}
		start = l3.now
		waitUntil(t, l3, 12*60, func() bool { return l3.e[1-holder].State() == StateDisc })
		d = l3.now.Sub(start)
		if d < 10*time.Minute {
			t.Fatalf("listener ended after %s, before 11 minutes", d)
		}
		if countFrom(l3, holder, proto.FrameSTATUS) == 0 {
			t.Fatal("no polls arrived during the listener idle limit")
		}
		if lostPolls == 0 {
			t.Fatal("no poll was lost")
		}
	}

	l4 := specLink(t)
	l4.drop = func(k, n int) bool { return true }
	start = l4.now
	// SilentSessionSec is 270 s in v0.7.0 (was 150 s).
	waitUntil(t, l4, 290, func() bool { return l4.e[0].State() == StateDisc || l4.e[1].State() == StateDisc })
	if d := l4.now.Sub(start); d < 260*time.Second || d > 290*time.Second {
		t.Fatalf("silent peer ended after %s, want about 270 s", d)
	}
	if l4.e[0].State() == StateConnected && l4.e[1].State() == StateConnected {
		t.Fatal("silent link stayed connected")
	}
}

// T6: both holders, no one-holder check, both must end by 270 s.
func TestSpec14OutOfStepEndsAt270s(t *testing.T) {
	l := specLink(t)
	l.e[0].setTurn(turnHolder)
	l.e[1].setTurn(turnHolder)
	// SilentSessionSec is 270 s in v0.7.0 (was 150 s).
	deadline := l.now.Add(290 * time.Second)
	for l.now.Before(deadline) {
		l.run(0.03)
		if l.e[0].State() != StateConnected && l.e[1].State() != StateConnected {
			return
		}
	}
	if l.e[0].State() == StateConnected || l.e[1].State() == StateConnected {
		t.Fatalf("still connected: %s / %s", l.e[0].State(), l.e[1].State())
	}
}

// T11: fails if DELIVERED/UNKNOWN/UNSENT do not match bytes the far host read.
func TestSpec15HangupEveryStateCounts(t *testing.T) {
	for _, st := range []string{"holder-data", "listener-idle", "handing", "listener-data", "holder-idle"} {
		t.Run(st, func(t *testing.T) {
			var lines0, lines1 []string
			l := newAudioLink()
			l.e[0].cfg.IdleLimit = -1
			l.e[1].cfg.IdleLimit = -1
			l.e[0].cfg.OnEvent = func(ev Event) { lines0 = append(lines0, ev.Line) }
			l.e[1].cfg.OnEvent = func(ev Event) { lines1 = append(lines1, ev.Line) }
			l.connect(t)
			// writtenBytes is cleared when the session ends, so count the bytes
			// this test writes itself.
			wrote0, wrote1 := 0, 0
			if l.e[0].turn != turnHolder {
				t.Fatal("station 0 should hold the turn")
			}
			pay := payloadN(32, 15)
			switch st {
			case "holder-data":
				l.e[0].Write(pay)
				wrote0 += len(pay)
				runChecked(t, l, 0.2)
				if l.e[0].turn != turnHolder || l.e[0].Buffer() == 0 {
					t.Fatal("holder with data was not reached")
				}
				l.e[0].Disconnect()
			case "listener-idle":
				waitUntil(t, l, 8, func() bool { return l.e[1].turn == turnListener && l.e[0].turn != turnHolder })
				if l.e[1].turn != turnListener {
					t.Fatal("idle listener was not reached")
				}
				l.e[1].Disconnect()
			case "handing":
				l.e[0].Write(pay)
				wrote0 += len(pay)
				// Data (~1.1 s) + 5.12 s ACK + 0.8 s idle > 8 s.
				waitUntil(t, l, 15, func() bool { return l.e[0].turn == turnHanding })
				if l.e[0].turn != turnHanding {
					t.Fatal("handing-over state was not reached")
				}
				l.e[0].Disconnect()
			case "listener-data":
				waitUntil(t, l, 8, func() bool { return l.e[1].turn == turnListener })
				if l.e[1].turn != turnListener {
					t.Fatal("listener with data was not reached")
				}
				l.e[1].Write(pay)
				wrote1 += len(pay)
				runChecked(t, l, 0.2)
				if l.e[1].Buffer() == 0 {
					t.Fatal("listener data was already delivered")
				}
				l.e[1].Disconnect()
			default:
				waitUntil(t, l, 8, func() bool { return l.e[0].turn == turnHolder && l.e[0].Buffer() == 0 })
				l.e[0].Disconnect()
			}
			waitUntil(t, l, 70, func() bool { return l.e[0].State() == StateDisc && l.e[1].State() == StateDisc })
			if !hasCount(lines0) || !hasCount(lines1) {
				t.Fatalf("missing end counts: %v / %v", lines0, lines1)
			}
			d0, u0, n0 := parseCounts(lines0)
			d1, u1, n1 := parseCounts(lines1)
			if d0 < 0 || u0 < 0 || n0 < 0 || d1 < 0 || u1 < 0 || n1 < 0 {
				t.Fatal("DELIVERED, UNKNOWN, or UNSENT missing")
			}
			if d0+u0+n0 != wrote0 {
				t.Fatalf("%s station 0 counts %d+%d+%d, want written %d", st, d0, u0, n0, wrote0)
			}
			if d1+u1+n1 != wrote1 {
				t.Fatalf("%s station 1 counts %d+%d+%d, want written %d", st, d1, u1, n1, wrote1)
			}
		})
	}
}

func parseCounts(lines []string) (delivered, unknown, unsent int) {
	delivered, unknown, unsent = -1, -1, -1
	atoi := func(s string) int {
		n := 0
		for i := 0; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				break
			}
			n = n*10 + int(s[i]-'0')
		}
		return n
	}
	for _, s := range lines {
		if len(s) > 10 && s[:10] == "DELIVERED " {
			delivered = atoi(s[10:])
		}
		if len(s) > 8 && s[:8] == "UNKNOWN " {
			unknown = atoi(s[8:])
		}
		if len(s) > 7 && s[:7] == "UNSENT " {
			unsent = atoi(s[7:])
		}
	}
	return delivered, unknown, unsent
}

func hasCount(lines []string) bool {
	var d, u, n bool
	for _, s := range lines {
		if len(s) >= 9 && s[:9] == "DELIVERED" {
			d = true
		}
		if len(s) >= 7 && s[:7] == "UNKNOWN" {
			u = true
		}
		if len(s) >= 6 && s[:6] == "UNSENT" {
			n = true
		}
	}
	return d && u && n
}

// T18: fails if the turn never wraps, or CONNECT is answered after data.
func TestSpec16TurnWrapAndRepeatedCONNECT(t *testing.T) {
	l := specLink(t)
	cf, ok := wireControl(ctrlFrame{Type: proto.FrameCONNECT, Session: 9, Gear: 5})
	if !ok {
		t.Fatal("CONNECT did not decode")
	}
	before := countFrom(l, 1, proto.FrameCONACK)
	l.e[1].txPCM = nil
	l.e[1].handleControl(cf)
	if cf2, ok := decodeCtrlPCM(l.e[1].txPCM); !ok || cf2.Type != proto.FrameCONACK {
		t.Fatal("CONNECT before data did not repeat CONACK")
	}
	l.e[1].txPCM = nil
	runChecked(t, l, 0.4)
	_ = before
	l.e[0].turnN, l.e[1].turnN = 255, 255
	pay := payloadN(18, 16)
	l.e[0].Write(pay)
	waitExact(t, l, 1, pay, 20)
	// ACK (5.12 s) + idle (0.8 s) + OVER (5.12 s) + ACK_OVER (5.12 s) ~ 16.5 s.
	waitUntil(t, l, 30, func() bool { return l.e[0].turnN != 255 || l.e[1].turnN != 255 })
	if l.e[0].turnN == 255 && l.e[1].turnN == 255 {
		t.Fatal("turn never wrapped past 255")
	}
	l.e[1].txPCM = nil
	l.e[1].handleControl(cf)
	if len(l.e[1].txPCM) != 0 {
		t.Fatal("CONNECT after data was answered")
	}
}

// T18: fails if the replacement answer is not queued after OVER or STATUS.
func TestSpec17NAKCancelledByOverOrStatus(t *testing.T) {
	for _, typ := range []byte{proto.FrameOVER, proto.FrameSTATUS} {
		now := time.Unix(1000, 0)
		b := liveEngine(&now, "KE0BBB", 9, nil)
		b.cfg.IdleLimit = -1
		b.state, b.session = StateConnected, 9
		b.setTurn(turnListener)
		b.rxOpen, b.rxBurstKnown, b.rxBurstDecoded, b.rxLastLeft = true, true, true, 1
		b.closeRXBurst()
		if cf, ok := decodeCtrlPCM(b.txPCM); !ok || cf.Type != proto.FrameNAK {
			t.Fatal("expected a NAK waiting")
		}
		seq := byte(1)
		if typ == proto.FrameSTATUS {
			seq = 0
		}
		in, ok := wireControl(ctrlFrame{Type: typ, Session: 9, Seq: seq, Gear: 5})
		if !ok {
			t.Fatal("control did not decode")
		}
		b.handleControl(in)
		if len(b.txPCM) == 0 {
			t.Fatalf("no replacement answer after type 0x%02x", typ)
		}
		got, ok := decodeCtrlPCM(b.txPCM)
		if !ok || (got.Type != proto.FrameACKOVER && got.Type != proto.FrameACK && got.Type != proto.FrameBREAK) {
			t.Fatalf("replacement was not ACK_OVER or ACK: %+v", got)
		}
	}
}

// T12/T13: fails if no gap is held, STATUS is not sent, or the air gear is not 2.
func TestSpec18HoldBehindGapDrop4To2(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(6)
	pay := payloadN(180, 18)
	l.e[0].Write(pay)
	spoiled := false
	l.spoil = func(from int, pcm []float64) []float64 {
		if from != 0 || spoiled || gearFromAudio(pcm) < 0 {
			return pcm
		}
		one := phy.FrameSamples(6)
		if len(pcm) < 2*one {
			return pcm
		}
		spoiled = true
		out := append([]float64(nil), pcm...)
		for i := proto.ChirpSamples; i < one; i++ {
			out[i] = 0
		}
		return out
	}
	waitUntil(t, l, 8, func() bool { return spoiled && len(l.e[1].rxHold) > 0 })
	if !spoiled || len(l.e[1].rxHold) == 0 {
		t.Fatal("receiver never held a frame behind a gap")
	}
	l.spoil = nil
	// SNR is forced because estimateSNR (internal/sync/chirp.go) reads control frames about 8-17 dB high; remove once that is fixed.
	holdSNR(l.e[1], -5)
	l.hear = noisyHear(1, -3, 18)
	waitUntil(t, l, 30, func() bool { return countFrom(l, 0, proto.FrameSTATUS) > 0 })
	if countFrom(l, 0, proto.FrameSTATUS) == 0 {
		t.Fatal("STATUS was not sent")
	}
	// 180 bytes at gear 2 in -3 dB noise with 5.12 s replies need ~90 s.
	waitExact(t, l, 1, pay, 100)
	saw2 := false
	for _, pcm := range dataBursts(l, 0) {
		if gearFromAudio(pcm) == 2 {
			saw2 = true
		}
	}
	if !saw2 {
		t.Fatal("no gear 2 burst on the air")
	}
}

func TestSpec19CompressibleDropToGear0to2OneFrame(t *testing.T) {
	// Fails if a drop to gears 0-2 still sends more than one frame.
	for _, g := range []int{2, 1, 0} {
		e := New(Config{MyCall: "A", Compress: true, Session: 9})
		e.state, e.session = StateConnected, 9
		e.setTurn(turnHolder)
		e.gear, e.txGear = 7, 7
		e.txData = payloadN(2000, 1)
		e.fillBurst()
		e.awaitAck = true
		nak, ok := wireControl(ctrlFrame{Type: proto.FrameNAK, Session: 9, Seq: e.burst[0].seq, Gear: byte(g), SNR: -14})
		if !ok {
			t.Fatal("NAK did not decode")
		}
		e.handleControl(nak)
		pcm := e.encodeBurst()
		if e.LastBurst != 1 || len(pcm) == 0 {
			t.Fatalf("gear %d sent %d frames", g, e.LastBurst)
		}
	}
}

func TestSpec20FirstNAKGear1FollowedAtOnce(t *testing.T) {
	// Fails if the first NAK naming gear 1 is not followed at once.
	e := New(Config{MyCall: "A", Session: 9, StartGear: 5, NoCompress: true})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnHolder)
	e.gear, e.txGear = 3, 3
	e.Write(payloadN(40, 20))
	e.fillBurst()
	e.awaitAck = true
	nak, ok := wireControl(ctrlFrame{Type: proto.FrameNAK, Session: 9, Seq: e.burst[0].seq, Gear: 2, SNR: -8})
	if !ok {
		t.Fatal("NAK did not decode")
	}
	e.handleControl(nak)
	if e.gear != 1 {
		t.Fatalf("gear %d after first NAK naming 1", e.gear)
	}
}

// T14: fails if a second, not-yet-delivered frame left in the buffer is decoded after the reply.
func TestSpec21LeftoverListenerFrameNotDecodedLater(t *testing.T) {
	now := time.Unix(1000, 0)
	clk := func() time.Time { return now }
	tx := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 7, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	rx := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 7, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
	tx.state, rx.state = StateConnected, StateConnected
	tx.setTurn(turnHolder)
	rx.setTurn(turnListener)
	tx.session, rx.session = 7, 7
	pay := payloadN(proto.MaxPayload(7)*2, 21)
	tx.Write(pay)
	burst := tx.PullTX()
	one := phy.FrameSamples(7)
	if len(burst) < 2*one {
		t.Fatal("expected two frames")
	}
	// Frame 2 must be partly in the listener's buffer when the reply goes
	// out, so feed its first part right after frame 1. Pushing all of frame 2
	// only after the reply is a new arrival, not a leftover.
	rx.PushRX(burst[:one])
	rx.PushRX(burst[one : one+1500])
	for i := 0; i < 40 && rx.RxAvailable() == 0; i++ {
		rx.PushRX(make([]float64, 360))
		now = now.Add(30 * time.Millisecond)
	}
	if rx.RxAvailable() == 0 {
		t.Fatal("first frame was not delivered")
	}
	for i := 0; i < 20 && len(rx.PullTX()) == 0; i++ {
		rx.PushRX(make([]float64, 360))
		now = now.Add(30 * time.Millisecond)
	}
	if len(rx.rxPCM) != 0 {
		t.Fatalf("listener kept %d receive samples after reply", len(rx.rxPCM))
	}
	before := rx.RxAvailable()
	rx.PushRX(burst[one+1500:])
	rx.PushRX(make([]float64, proto.SampleRate/5))
	if rx.RxAvailable() != before {
		t.Fatal("leftover second frame decoded after the reply cleared the buffer")
	}
}

// T7: gear is read from audio toward the quiet receiver. Fails if the good direction drops or never reaches 7.
func TestSpec22TenHandoffsKeepGoodGear(t *testing.T) {
	l := specLink(t)
	// Station 1 receives badly, so bursts toward station 1 may be low.
	// Station 0 receives well, so bursts toward station 0 are the good direction.
	// Station 0 gets a quiet +20 dB noise floor: with pure-zero gaps the chirp
	// SNR is invalid, so the good direction can never be told to climb.
	h22bad, h22good := noisyHear(1, -4, 22), noisyHear(0, 20, 23)
	l.hear = func(dst int, pcm []float64) []float64 { return h22good(dst, h22bad(dst, pcm)) }
	var good []int
	handoffs := 0
	var noisy []int
	for turn := 0; turn < 12; turn++ {
		before := l.e[0].turnN + l.e[1].turnN
		// One handoff: ACK (5.12 s) + idle (0.8 s) + OVER (5.12 s) + ACK_OVER (5.12 s) ~ 16 s.
		waitUntil(t, l, 30, func() bool {
			return l.e[0].turnN+l.e[1].turnN > before || turn == 0 && (l.e[0].turn == turnHolder || l.e[1].turn == turnHolder)
		})
		if l.e[0].turnN+l.e[1].turnN > before {
			handoffs++
		}
		pay := payloadN(24, byte(turn+1))
		if l.e[1].turn == turnHolder {
			l.e[1].Write(pay)
			waitExact(t, l, 0, pay, 30)
			bursts := dataBursts(l, 1)
			if len(bursts) == 0 {
				t.Fatal("no burst toward the quiet end")
			}
			good = append(good, gearFromAudio(bursts[len(bursts)-1]))
		} else {
			l.e[0].Write(pay)
			// 24 bytes toward the -4 dB end can take several retries with 5.12 s replies.
			waitExact(t, l, 1, pay, 60)
			bursts := dataBursts(l, 0)
			if len(bursts) > 0 {
				noisy = append(noisy, gearFromAudio(bursts[len(bursts)-1]))
			}
		}
	}
	if handoffs < 10 {
		t.Fatalf("only %d handoffs, want 10", handoffs)
	}
	for _, g := range noisy {
		if g > 4 {
			t.Fatalf("noisy direction climbed to gear %d", g)
		}
	}
	if len(good) < 4 {
		t.Fatalf("only %d good-direction turns", len(good))
	}
	for i := 1; i < len(good); i++ {
		if good[i] < good[i-1] {
			t.Fatalf("good direction dropped from %d to %d", good[i-1], good[i])
		}
		if good[i] > good[i-1]+1 {
			t.Fatalf("good direction jumped from %d to %d", good[i-1], good[i])
		}
	}
	if good[len(good)-1] < 7 {
		t.Fatalf("good direction ended at gear %d", good[len(good)-1])
	}
}

// Test 23: fade the answering station's reception, wait for a poll answered after the fade, read the next burst gear from audio.
func TestSpec23DeepFadeThenNewDataUsesPollGear(t *testing.T) {
	l := specLink(t)
	beforeTurn := l.e[0].turnN
	waitUntil(t, l, 12, func() bool { return l.e[0].turnN != beforeTurn || l.e[1].turn == turnHolder })
	holder := 0
	if l.e[1].turn == turnHolder {
		holder = 1
	}
	l.e[holder].ForceGear(10)
	answerer := 1 - holder
	l.hear = noisyHear(0, -12, 23)
	// IdleStatusPeriodMs is 75 s (was 20 s).
	waitUntil(t, l, 95, func() bool { return countFrom(l, holder, proto.FrameSTATUS) > 0 })
	if countFrom(l, holder, proto.FrameSTATUS) == 0 {
		t.Fatal("no poll before the fade")
	}
	l.hearControl = true
	// SNR is forced because estimateSNR (internal/sync/chirp.go) reads control frames about 8-17 dB high; remove once that is fixed.
	holdSNR(l.e[answerer], -12)
	l.hear = noisyHear(answerer, -12, 23)
	fadeAt := len(l.sent)
	var named int = -1
	// Wait for the next 75 s idle STATUS poll + 5.12 s answer after the fade.
	waitUntil(t, l, 100, func() bool {
		for i := fadeAt; i < len(l.sent); i++ {
			if l.from[i] != answerer {
				continue
			}
			if cf, ok := decodeCtrlPCM(l.sent[i]); ok && (cf.Type == proto.FrameACK || cf.Type == proto.FrameBREAK) {
				named = int(cf.Gear)
				return true
			}
		}
		return false
	})
	if named < 0 {
		t.Fatal("no poll answer after the fade")
	}
	if named > 3 {
		t.Fatalf("poll answer named gear %d, want 3 or lower", named)
	}
	pay := payloadN(20, 23)
	l.e[holder].Write(pay)
	// Gear 0 frame (4.77 s) + 5.12 s ACK with -12 dB retries need up to ~60 s.
	waitExact(t, l, answerer, pay, 60)
	got := -1
	for i := fadeAt; i < len(l.sent); i++ {
		if l.from[i] == holder {
			if g := gearFromAudio(l.sent[i]); g >= 0 {
				got = g
				break
			}
		}
	}
	if got != named {
		t.Fatalf("first new burst gear %d, poll answer named %d", got, named)
	}
}

func TestSpec24BadDataDoesNotChangeReceiverGear(t *testing.T) {
	e := New(Config{MyCall: "B", Session: 9, StartGear: 10})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnListener)
	e.gear, e.txGear, e.incomingG = 8, 8, 3
	// SNR is forced because estimateSNR (internal/sync/chirp.go) reads control frames about 8-17 dB high; remove once that is fixed.
	holdSNR(e, 20)
	for i := 0; i < 4; i++ {
		e.rxOpen, e.rxBurstKnown, e.rxBurstDecoded, e.rxLastLeft = true, true, true, 1
		e.closeRXBurst()
		if e.gear != 8 {
			t.Fatalf("NAK changed receiver gear to %d", e.gear)
		}
	}
}

// T9: fails if false locks do not delay the resend, or delay it by more than the 20 s pause cap plus jitter.
func TestFalseLocksPauseWaitAtMost20s(t *testing.T) {
	now := time.Unix(1000, 0)
	a := liveEngine(&now, "KE0AAA", 9, nil)
	a.cfg.IdleLimit = -1
	a.state, a.session = StateConnected, 9
	a.setTurn(turnHolder)
	a.Write(payloadN(40, 1))
	var burst []float64
	for i := 0; i < 40 && len(burst) == 0; i++ {
		burst = a.PullTX()
		now = now.Add(30 * time.Millisecond)
	}
	if len(burst) == 0 {
		t.Fatal("no burst")
	}
	a.NoteTXDone()
	if !a.waitArmed || a.waitNeed <= 0 {
		t.Fatal("no wait armed after the first burst")
	}
	actualWait := time.Duration(a.waitNeed) * time.Second / time.Duration(proto.SampleRate)
	maxJitter := time.Duration(proto.RetryJitterPeerMaxMs) * time.Millisecond
	if a.caller {
		maxJitter = time.Duration(proto.RetryJitterCallerMaxMs) * time.Millisecond
	}
	// Add one 15-step lock/gap cycle (0.45 s) of slack: the wait can end
	// during a lock, and the resend then waits for the next gap.
	cycle := 15 * 30 * time.Millisecond
	// Alternate active false locks (~0.36 s) with brief quiet gaps (~0.09 s):
	// an active lock still blocks sending (fix1 line 12), while the wait pause
	// so the resend fires in a gap once the reply wait plus jitter elapses.
	start := now
	resent := time.Duration(0)
	// The pause cap is 20 s (was 6 s) and ShortWaitMs is 6.02 s; 1100 steps = 33 s.
	for i := 0; i < 1100; i++ {
		inLock := (i % 15) < 12
		a.setRXLock(inLock)
		a.PushRX(make([]float64, 360))
		now = now.Add(30 * time.Millisecond)
		tx := a.PullTX()
		if inLock && a.rxLockHolding() && len(tx) > 0 {
			t.Fatalf("transmitted during an active lock at %s", now.Sub(start))
		}
		if len(tx) > 0 {
			resent = now.Sub(start)
			break
		}
	}
	if resent == 0 {
		t.Fatal("sender never resent while locks kept coming")
	}
	// Literal 20 s, not maxPauseSamples, so a wrong constant fails here.
	capDur := 20 * time.Second
	if resent < capDur {
		t.Fatalf("resend after %s, the %s pause cap was not reached", resent, capDur)
	}
	limit := actualWait + capDur + maxJitter + cycle
	t.Logf("resend after %s; wait %s + %s cap + max jitter %s + cycle %s = %s", resent, actualWait, capDur, maxJitter, cycle, limit)
	if resent > limit {
		t.Fatalf("resend after %s, pause exceeded the %s cap plus wait, jitter and one cycle (%s)", resent, capDur, limit)
	}
}

// T15: real sender, lost NAK, second copy combines. Fails if either copy alone would have been enough, or bytes never arrive.
func TestSoftCombineGear5LostNAK(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(7)
	l.e[1].ForceGear(7)
	pay := payloadN(proto.MaxPayload(7)*2, 5)
	l.e[0].Write(pay)
	copies := 0
	nakLost := false
	one := phy.FrameSamples(7)
	// Impair only frame 2 of each gear 5 burst with independent noise so frame 1
	// decodes (triggering a real NAK per spec line 138) while frame 2 fails alone
	// on each copy and recovers via HARQ soft combining.
	var pair [2][]float64
	spoilIdx := 0
	l.spoil = func(from int, pcm []float64) []float64 {
		if from != 0 || len(pcm) < 2*one || gearFromAudio(pcm) != 5 {
			return pcm
		}
		if pair[0] == nil {
			pair[0], pair[1] = findCombinePair(t, pcm[one:2*one], 5)
		}
		out := append([]float64(nil), pcm...)
		copy(out[one:2*one], pair[spoilIdx%2])
		spoilIdx++
		return out
	}
	l.drop = func(k, n int) bool {
		if k == 1 && !nakLost && len(l.pcm[1]) == phy.FSKCtrlShortSamples {
			if cf, ok := decodeCtrlPCM(l.pcm[1]); ok && cf.Type == proto.FrameNAK {
				nakLost = true
				return true
			}
		}
		return false
	}
	waitUntil(t, l, 20, func() bool {
		copies = len(dataBursts(l, 0))
		return l.e[1].RxAvailable() >= len(pay) || (nakLost && copies >= 2)
	})
	if !nakLost {
		t.Fatal("NAK was not lost")
	}
	if copies < 2 {
		t.Fatal("sender did not repeat the frame")
	}
	waitExact(t, l, 1, pay, 20)
	if l.e[1].HARQCombines == 0 {
		t.Fatal("no HARQ combine happened")
	}
}

// Fails if a whole repeated burst with its first frame lost does not deliver exact bytes.
func TestRepeatedBurstFirstFrameLost(t *testing.T) {
	l := specLink(t)
	l.e[0].ForceGear(7)
	l.e[1].ForceGear(7)
	pay := payloadN(proto.MaxPayload(7)*2, 6)
	l.e[0].Write(pay)
	acks := 0
	l.drop = func(k, n int) bool {
		if k == 1 && len(l.pcm[1]) == phy.FSKCtrlShortSamples {
			acks++
			return acks == 1
		}
		return false
	}
	repeats := 0
	l.spoil = func(from int, pcm []float64) []float64 {
		if from != 0 || gearFromAudio(pcm) < 0 {
			return pcm
		}
		repeats++
		if repeats != 2 {
			return pcm
		}
		one := phy.FrameSamples(7)
		out := append([]float64(nil), pcm...)
		if len(out) > one {
			for i := 0; i < one; i++ {
				out[i] = 0
			}
		}
		return out
	}
	waitUntil(t, l, 30, func() bool { return repeats >= 2 })
	if repeats < 2 {
		t.Fatal("burst was not repeated")
	}
	bursts := dataBursts(l, 0)
	if len(bursts) < 2 || len(bursts[1]) != len(bursts[0]) {
		t.Fatal("repeat was not the whole burst")
	}
	waitExact(t, l, 1, pay, 20)
}

// T16: holder hang-up must put DISC on the air before the rest of a big queue.
func TestHangupMidBigQueue(t *testing.T) {
	l := specLink(t)
	pay := payloadN(800, 3)
	l.e[0].Write(pay)
	waitUntil(t, l, 5, func() bool { return len(dataBursts(l, 0)) > 0 })
	before := len(dataBursts(l, 0))
	l.e[0].Disconnect()
	waitUntil(t, l, 20, func() bool { return countFrom(l, 0, proto.FrameDISC) > 0 })
	if countFrom(l, 0, proto.FrameDISC) == 0 {
		t.Fatal("DISC never went out")
	}
	after := len(dataBursts(l, 0))
	if after > before+1 {
		t.Fatalf("holder sent %d more data bursts after hang-up", after-before)
	}
}

// T17: fails if a second CONNECT is not spaced like a normal retry. Drop the first CONNECT so a retry must happen.
func TestSecondCallConnectSpacing(t *testing.T) {
	l := specLink(t)
	l.drop = func(k, n int) bool { return true }
	l.e[0].dropSilentSession()
	l.e[1].dropSilentSession()
	waitUntil(t, l, 30, func() bool {
		return !l.e[0].FinalIDPending() && !l.e[1].FinalIDPending() && l.pcm[0] == nil && l.pcm[1] == nil
	})
	l.sent, l.from, l.sentType, l.sentGear = nil, nil, nil, nil
	l.sentAt, l.sentCtrl, l.sentCtrlOK = nil, nil, nil
	l.e[0].cfg.Session = 11
	dropped := false
	l.drop = func(k, n int) bool {
		if k == 0 && !dropped && len(l.pcm[0]) > 0 {
			if cf, ok := decodeCtrlPCM(l.pcm[0]); ok && cf.Type == proto.FrameCONNECT {
				dropped = true
				return true
			}
		}
		return false
	}
	if err := l.e[0].Connect("KE0AAA", "KE0BBB"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, l, 20, func() bool { return dropped })
	if !dropped {
		t.Fatal("first CONNECT was not dropped")
	}
	var stamps []time.Time
	// Long CONNECT (8.704 s) + ConackWaitMs (10.6 s) = 19.3 s before retry.
	waitUntil(t, l, 30, func() bool {
		stamps = stamps[:0]
		for i := range l.sent {
			if l.from[i] == 0 && i < len(l.sentType) && l.sentType[i] == proto.FrameCONNECT && i < len(l.sentAt) {
				stamps = append(stamps, l.sentAt[i])
			}
		}
		return len(stamps) >= 2
	})
	if len(stamps) < 2 {
		t.Fatal("CONNECT retry was not seen")
	}
	if stamps[1].Sub(stamps[0]) < 200*time.Millisecond {
		t.Fatalf("CONNECT retry spacing %s, want a normal retry gap", stamps[1].Sub(stamps[0]))
	}
}

// T20 M2: idle at gear 3, then a long transfer must climb past 3 on the air.
func TestIdleThenClimbPastGear3(t *testing.T) {
	l := specLink(t)
	// Quiet +20 dB noise floor on both ends: with pure-zero gaps the chirp SNR
	// is invalid, so neither station can be told to climb past gear 3.
	h20a, h20b := noisyHear(0, 20, 31), noisyHear(1, 20, 32)
	l.hear = func(dst int, pcm []float64) []float64 { return h20b(dst, h20a(dst, pcm)) }
	// Handoff (~16 s), then the idle STATUS after IdleStatusPeriodMs (75 s), plus its ACK.
	waitUntil(t, l, 115, func() bool { return countFrom(l, 1, proto.FrameSTATUS) > 0 && countFrom(l, 0, proto.FrameACK) > 0 })
	pay := payloadN(400, 8)
	// 400 bytes from gear 3 with 5.12 s ACKs, after the idle STATUS exchange.
	// The 30 s limit was sized for 1.33 s control frames.
	if l.e[0].turn == turnHolder {
		l.e[0].Write(pay)
		waitExact(t, l, 1, pay, 60)
	} else {
		l.e[1].Write(pay)
		waitExact(t, l, 0, pay, 60)
	}
	high := false
	for _, from := range []int{0, 1} {
		for _, pcm := range dataBursts(l, from) {
			if gearFromAudio(pcm) > 3 {
				high = true
			}
		}
	}
	if !high {
		t.Fatal("transfer never climbed past gear 3 on the air")
	}
}

// T20 M4: Disconnect while STATUS answers are lost must still put DISC on the air.
func TestDisconnectWhileStatusLost(t *testing.T) {
	l := specLink(t)
	waitUntil(t, l, 8, func() bool { return l.e[0].turn == turnHolder })
	// IdleStatusPeriodMs is 75 s (was 20 s).
	waitUntil(t, l, 100, func() bool { return countFrom(l, 0, proto.FrameSTATUS) > 0 || countFrom(l, 1, proto.FrameSTATUS) > 0 })
	holder := 0
	if l.e[1].turn == turnHolder {
		holder = 1
	}
	l.drop = func(k, n int) bool { return k != holder }
	l.e[holder].Disconnect()
	waitUntil(t, l, 20, func() bool { return countFrom(l, holder, proto.FrameDISC) > 0 || l.e[holder].State() == StateDisc })
	if countFrom(l, holder, proto.FrameDISC) == 0 && l.e[holder].State() != StateDisc {
		t.Fatal("hang-up stuck while STATUS answers were lost")
	}
}

// T20 M5: a quiet listener hang-up must not send DISC immediately.
func TestQuietListenerHangupDelay(t *testing.T) {
	l := specLink(t)
	handOver(t, l)
	// Idle STATUS comes after IdleStatusPeriodMs (75 s).
	waitUntil(t, l, 100, func() bool {
		return (l.e[0].turn == turnListener || l.e[1].turn == turnListener) && (countFrom(l, 0, proto.FrameSTATUS) > 0 || countFrom(l, 1, proto.FrameSTATUS) > 0)
	})
	listener := 0
	if l.e[1].turn == turnListener {
		listener = 1
	}
	// Let the holder's idle STATUS and its answer finish first. If the
	// listener hangs up while that STATUS is arriving, it sends DISC in the
	// reply slot after the other station's burst (spec section 8), which is
	// not the quiet-link delay this test measures.
	runChecked(t, l, 12) // 5.12 s idle STATUS + 5.12 s ACK, was 2.5 s for 1.33 s frames
	if l.e[listener].turn != turnListener {
		t.Fatal("no listener")
	}
	start := l.now
	l.e[listener].Disconnect()
	runChecked(t, l, 1)
	if countFrom(l, listener, proto.FrameDISC) > 0 {
		t.Fatal("quiet listener sent DISC immediately")
	}
	waitUntil(t, l, 12, func() bool { return countFrom(l, listener, proto.FrameDISC) > 0 })
	d := l.now.Sub(start)
	if d < 6*time.Second || d > 9*time.Second {
		t.Fatalf("listener DISC after %s, want about 7 s plus jitter and below 9 s", d)
	}
}

// T20 M7: hang-up just after a gap fills must count the held frame as delivered.
func TestHangupAfterGapFills(t *testing.T) {
	l := specLink(t)
	var lines []string
	l.e[0].cfg.OnEvent = func(ev Event) { lines = append(lines, ev.Line) }
	pay := payloadN(proto.MaxPayload(5)*2, 4)
	l.e[0].ForceGear(5)
	l.e[0].Write(pay)
	spoiled := false
	l.spoil = func(from int, pcm []float64) []float64 {
		if from != 0 || spoiled || gearFromAudio(pcm) != 3 {
			return pcm
		}
		one := phy.FrameSamples(5)
		if len(pcm) < 2*one {
			return pcm
		}
		spoiled = true
		out := append([]float64(nil), pcm...)
		for i := proto.ChirpSamples; i < one; i++ {
			out[i] = 0
		}
		return out
	}
	waitExact(t, l, 1, pay, 25)
	if !spoiled {
		t.Fatal("gap was never created")
	}
	l.e[0].Disconnect()
	// Pending 5.12 s ACK + 8.704 s DISC + 8.704 s DISC echo ~ 23 s.
	waitUntil(t, l, 40, func() bool { return l.e[0].State() == StateDisc })
	if !hasCount(lines) {
		t.Fatalf("no end counts: %v", lines)
	}
	if countFrom(l, 1, proto.FrameDISC) == 0 {
		t.Fatal("station 1 did not answer with DISC")
	}
	delivered := -1
	for _, s := range lines {
		if len(s) > 10 && s[:10] == "DELIVERED " {
			delivered = 0
			for i := 10; i < len(s); i++ {
				delivered = delivered*10 + int(s[i]-'0')
			}
		}
	}
	if delivered != len(pay) {
		t.Fatalf("DELIVERED %d, want %d", delivered, len(pay))
	}
}

func TestTwoHandoffsEachWayWithStatus(t *testing.T) {
	l := specLink(t)
	statusAfter := 0
	for i := 0; i < 2; i++ {
		beforeN := l.e[0].turnN
		aPay := payloadN(16, byte(10+i))
		l.e[0].Write(aPay)
		waitExact(t, l, 1, aPay, 25)
		// One handoff ~ 16 s with 5.12 s ACK, OVER and ACK_OVER.
		waitUntil(t, l, 30, func() bool { return l.e[0].turnN == beforeN+1 || l.e[1].turnN == beforeN+1 })
		if l.e[0].turnN != beforeN+1 && l.e[1].turnN != beforeN+1 {
			t.Fatalf("turn number did not rise by one from %d", beforeN)
		}
		before := countFrom(l, 0, proto.FrameSTATUS) + countFrom(l, 1, proto.FrameSTATUS)
		// Idle STATUS comes after IdleStatusPeriodMs (75 s).
		waitUntil(t, l, 95, func() bool {
			return countFrom(l, 0, proto.FrameSTATUS)+countFrom(l, 1, proto.FrameSTATUS) > before
		})
		statusAfter++
		bPay := payloadN(16, byte(40+i))
		l.e[1].Write(bPay)
		// BREAK + handoff (~16 s) + data with 5.12 s replies.
		waitExact(t, l, 0, bPay, 45)
	}
	if statusAfter < 2 {
		t.Fatal("STATUS did not follow the handoffs")
	}
	if countFrom(l, 1, proto.FrameSTATUS) == 0 {
		t.Fatal("STATUS did not come from station 1")
	}
}

func TestTimingReplyAfterBurstEnd(t *testing.T) {
	for _, gear := range []int{1, 2, 3, 5, 6, 7, 8, 9, 10} {
		now := time.Unix(1_700_000_000, 0)
		clk := func() time.Time { return now }
		n := proto.DefaultBurst(gear)
		bw := 2300
		if gear <= 3 {
			bw = 500
		}
		tx := New(Config{MyCall: "KE0AAA", Bandwidth: bw, Listen: true, StartGear: gear, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
		rx := New(Config{MyCall: "KE0BBB", Bandwidth: bw, Listen: true, StartGear: gear, Session: 7, LiveTiming: true, Now: clk, NoCompress: true, IdleLimit: -1})
		tx.state, rx.state = StateConnected, StateConnected
		tx.setTurn(turnHolder)
		rx.setTurn(turnListener)
		tx.session, rx.session = 7, 7
		tx.ForceGear(gear)
		rx.ForceGear(gear)
		payload := payloadN(proto.MaxPayload(gear)*n, 3)
		tx.Write(payload)
		burst := tx.PullTX()
		if len(burst) == 0 {
			t.Fatalf("gear %d: no burst", gear)
		}
		tx.NoteTXDone()
		replyAt := -1.0
		for off := 0; off < len(burst)+proto.SampleRate*3; off += 360 {
			chunk := make([]float64, 360)
			if off < len(burst) {
				copy(chunk, burst[off:min(off+360, len(burst))])
			}
			rx.PushRX(chunk)
			if rep := rx.PullTX(); len(rep) > 0 {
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
	tx.Write(payloadN(proto.MaxPayload(gear)*n, 4))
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
			copy(chunk, corrupted[off:min(off+360, len(corrupted))])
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
	l.e[0].ForceGear(7)
	pay := payloadN(proto.MaxPayload(7)*2, 1)
	l.e[0].Write(pay)
	spoiled := false
	l.spoil = func(from int, pcm []float64) []float64 {
		if from != 0 || spoiled || gearFromAudio(pcm) < 0 {
			return pcm
		}
		one := phy.FrameSamples(7)
		if len(pcm) < 2*one {
			return pcm
		}
		spoiled = true
		out := append([]float64(nil), pcm...)
		for i := proto.ChirpSamples; i < one; i++ {
			out[i] = 0
		}
		return out
	}
	lost := false
	l.drop = func(k, n int) bool {
		if k == 1 && !lost && len(l.pcm[1]) == phy.FSKCtrlShortSamples {
			if cf, ok := decodeCtrlPCM(l.pcm[1]); ok && cf.Type == proto.FrameNAK {
				lost = true
				return true
			}
		}
		return false
	}
	waitUntil(t, l, 40, func() bool { return lost && len(dataBursts(l, 0)) >= 2 })
	if !lost {
		t.Fatal("NAK was not dropped")
	}
	bursts := dataBursts(l, 0)
	if len(bursts) < 2 || len(bursts[1]) != len(bursts[0]) {
		t.Fatal("lost NAK did not repeat the whole burst")
	}
	waitExact(t, l, 1, pay, 20)
}

func TestGear8SendsEightFrames(t *testing.T) {
	e := New(Config{MyCall: "A", Session: 9, StartGear: 10, NoCompress: true, IdleLimit: -1})
	e.state, e.session = StateConnected, 9
	e.setTurn(turnHolder)
	e.gear, e.txGear = 8, 8
	e.Write(payloadN(proto.MaxPayload(10)*8, 8))
	e.maybeSendData()
	if e.LastBurst != 8 {
		t.Fatalf("LastBurst %d, want 8", e.LastBurst)
	}
}

func TestIdleNoOverPingPong(t *testing.T) {
	l := specLink(t)
	aPay := payloadN(12, 1)
	bPay := payloadN(12, 2)
	l.e[0].Write(aPay)
	waitExact(t, l, 1, aPay, 25)
	l.e[1].Write(bPay)
	// Handoff + 5.12 s control frames before station 1's data burst.
	waitExact(t, l, 0, bPay, 45)
	before := countType(l, proto.FrameOVER)
	// One handoff takes ~16 s now; 40 s covers two, as 12 s did before.
	runChecked(t, l, 40)
	after := countType(l, proto.FrameOVER)
	if after-before > 1 {
		t.Fatalf("OVER ping-pong: %d extra OVER frames", after-before)
	}
}
