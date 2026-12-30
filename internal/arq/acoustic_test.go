package arq

import (
	"bytes"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

func TestLivePullTXWaitsForReplyWindow(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, Session: 3, ReplyWait: 400 * time.Millisecond})
	a.Connect("KE0AAA", "KE0BBB")
	first := a.PullTX()
	if len(first) == 0 {
		t.Fatal("expected CONNECT burst")
	}
	// Mimic runAudio polling PullTX every 5 ms while the caller should listen.
	for i := 0; i < 20; i++ {
		if tx := a.PullTX(); len(tx) > 0 {
			t.Fatalf("retried CONNECT after %d live polls", i+1)
		}
	}
	if a.State() != StateCalling {
		t.Fatalf("state %s", a.State())
	}
}

func TestSNREmittedOnceWhileStreamingFrame(t *testing.T) {
	var lines []string
	eng := New(Config{
		MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, NoCompress: true,
		OnEvent: func(ev Event) { lines = append(lines, ev.Line) },
	})
	eng.state, eng.session = StateConnected, 8
	eng.gear, eng.txGear = 3, 3
	eng.setTurn(turnListener)
	// Slow FSK CONNECT has no chirp. SNR is measured on the data chirp.
	frame := phy.EncodeDataFrame(3, phy.DataHeader{Type: proto.FrameDATA, Session: 8, Seq: 1}, []byte("snr-once"))
	wav := append(make([]float64, 1440), frame...)
	rng := rand.New(rand.NewSource(8))
	// 30 ms live chunks with deterministic low-level noise.
	for off := 0; off < len(wav); off += 360 {
		end := off + 360
		if end > len(wav) {
			end = len(wav)
		}
		chunk := append([]float64(nil), wav[off:end]...)
		for i := range chunk {
			chunk[i] += rng.NormFloat64() * 0.002
		}
		eng.PushRX(chunk)
	}
	eng.PushRX(make([]float64, proto.SampleRate/5))
	snr := 0
	for _, line := range lines {
		if strings.HasPrefix(line, "SNR ") {
			snr++
		}
	}
	if snr != 1 {
		t.Fatalf("SNR events %d, want 1; lines=%v", snr, lines)
	}
}

func TestFalseChirpDoesNotDropFollowingConnect(t *testing.T) {
	eng := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, NoCompress: true, Session: 4})
	rng := rand.New(rand.NewSource(4))
	noise := make([]float64, 2400)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.05
	}
	// Weak false preamble-like spike, then a real CONNECT.
	copy(noise[200:], sync.Preamble(0.03))
	eng.PushRX(noise)
	wav := encodeCtrlPCM(ctrlFrame{Type: proto.FrameCONNECT, Session: 4, SNR: 5, Gear: 3})
	for off := 0; off < len(wav); off += 360 {
		end := off + 360
		if end > len(wav) {
			end = len(wav)
		}
		eng.PushRX(wav[off:end])
	}
	// Allow the decoder to finish the control body.
	eng.PushRX(make([]float64, 480))
	if eng.State() != StateConnected {
		t.Fatalf("real CONNECT lost after false lock, state %s", eng.State())
	}
}

func TestAcousticStreamingConnectDataGearshift(t *testing.T) {
	now := time.Unix(1000, 0)
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 6, MaxRetry: 64, Session: 17, NoCompress: true, LiveTiming: true, Now: func() time.Time { return now }})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 6, MaxRetry: 64, Session: 17, NoCompress: true, LiveTiming: true, Now: func() time.Time { return now }})
	a.Connect("KE0AAA", "KE0BBB")

	payload := bytes.Repeat([]byte("IonLink-air-modem-"), 58) // 1044 bytes
	if len(payload) < 1024 {
		t.Fatal("payload too small")
	}

	seed := int64(31)
	wrote := false
	startGear := 6
	sawDrop := false
	minGear := 8
	maxGear := 0
	chunk := proto.SampleRate * 30 / 1000 // 360 samples
	silence := make([]float64, chunk)

	impair := func(pcm []float64) []float64 {
		seed++
		// Indoor path: a few milliseconds of echo plus mild CFO/drift.
		// The 12 ms tap is kept, but weaker, so OFDM can still gear-shift
		// instead of spending the whole test on Gear 0.
		echoes := []channel.Echo{
			{DelayMs: 2.5, GainDb: -8},
			{DelayMs: 6, GainDb: -12},
			{DelayMs: 12, GainDb: -18},
		}
		return channel.ApplyAcoustic(pcm, echoes, 14, 8, 25, seed)
	}

	defer func() {
		if rec := recover(); rec != nil {
			t.Fatalf("panic: %v", rec)
		}
	}()

	var qa, qb []float64 // qa: a->b, qb: b->a
	var posa, posb int
	step := func() {
		if qa == nil {
			if tx := a.PullTX(); len(tx) > 0 {
				qa, posa = impair(tx), 0
			}
		}
		if qb == nil {
			if tx := b.PullTX(); len(tx) > 0 {
				qb, posb = impair(tx), 0
			}
		}
		ca, cb := silence, silence
		doneA, doneB := false, false
		if qa != nil {
			end := posa + chunk
			if end >= len(qa) {
				end = len(qa)
				doneA = true
			}
			cb = make([]float64, chunk)
			copy(cb, qa[posa:end])
			posa = end
		}
		if qb != nil {
			end := posb + chunk
			if end >= len(qb) {
				end = len(qb)
				doneB = true
			}
			ca = make([]float64, chunk)
			copy(ca, qb[posb:end])
			posb = end
		}
		now = now.Add(30 * time.Millisecond)
		a.PushRX(ca)
		b.PushRX(cb)
		if doneA {
			qa, posa = nil, 0
			a.NoteTXDone()
		}
		if doneB {
			qb, posb = nil, 0
			b.NoteTXDone()
		}
	}

	// Slow-FSK ACK/NAK frames are 5.12 s, so this 1044-byte gear-2 transfer
	// needs more than 400 s of sample time to finish. The payload check is unchanged.
	for i := 0; i < 800*34; i++ {
		step()
		if a.State() == StateConnected && b.State() == StateConnected && !wrote {
			a.Write(payload)
			wrote = true
			startGear = a.Gear()
			minGear, maxGear = startGear, startGear
		}
		if wrote {
			if g := a.Gear(); g < minGear {
				minGear = g
			}
			if g := a.Gear(); g > maxGear {
				maxGear = g
			}
			if a.Gear() < startGear {
				sawDrop = true
			}
		}
		if b.RxAvailable() >= len(payload) {
			break
		}
		if a.State() == StateDisc {
			break
		}
	}

	got := make([]byte, len(payload)+8)
	n := b.Read(got)
	t.Logf("t=%.1fs delivered=%d/%d state=%s/%s startGear=%d endGear=%d min=%d max=%d drop=%v",
		now.Sub(time.Unix(1000, 0)).Seconds(), n, len(payload), a.State(), b.State(), startGear, a.Gear(), minGear, maxGear, sawDrop)
	if n < len(payload) || !bytes.Equal(got[:len(payload)], payload) {
		t.Fatalf("acoustic transfer failed n=%d state=%s/%s gear=%d drop=%v", n, a.State(), b.State(), a.Gear(), sawDrop)
	}
	if !sawDrop {
		t.Fatalf("expected gear step-down on the room-echo path, gear %d", a.Gear())
	}
	if !wrote {
		t.Fatal("never connected")
	}

	a.Disconnect()
	for i := 0; i < 60*34; i++ {
		step()
		if a.State() == StateDisc && b.State() == StateDisc {
			return
		}
	}
	t.Fatalf("disconnect did not complete a=%s b=%s", a.State(), b.State())
}
func pushChunk(eng *Engine, q []float64, chunk int) []float64 {
	if len(q) == 0 {
		return q
	}
	n := chunk
	if n > len(q) {
		n = len(q)
	}
	eng.PushRX(q[:n])
	return q[n:]
}

func TestHFMultipathStreamingControl(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: 16, Session: 19, ReplyWait: 4 * time.Second})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: 16, Session: 19, ReplyWait: 4 * time.Second})
	a.Connect("KE0AAA", "KE0BBB")
	var toA, toB []float64
	seed := int64(41)
	chunk := 360
	for step := 0; step < 2000; step++ {
		for poll := 0; poll < 6; poll++ {
			if tx := a.PullTX(); len(tx) > 0 {
				seed++
				toB = append(toB, channel.Apply(tx, channel.Config{SNRDb: 10, CFOHz: 15, Seed: seed, Watterson: true, DelayMs: 5, Doppler: 0.5})...)
				a.NoteTXDone()
			}
			if tx := b.PullTX(); len(tx) > 0 {
				seed++
				toA = append(toA, channel.Apply(tx, channel.Config{SNRDb: 10, CFOHz: -12, Seed: seed, Watterson: true, DelayMs: 3, Doppler: 0.4})...)
				b.NoteTXDone()
			}
		}
		toA = pushChunk(a, toA, chunk)
		toB = pushChunk(b, toB, chunk)
		// Live sample clock: when nothing is on the air, keep feeding silence so
		// the delayed CONACK (ReplyWait 4 s) can go out.
		if len(toA) == 0 {
			a.PushRX(make([]float64, chunk))
		}
		if len(toB) == 0 {
			b.PushRX(make([]float64, chunk))
		}
		if a.State() == StateConnected && b.State() == StateConnected {
			return
		}
	}
	t.Fatalf("HF multipath CONNECT failed a=%s b=%s", a.State(), b.State())
}
