package arq

import (
	"bytes"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/proto"
)

// TestAcousticShortTransferDisconnect reproduces the post-data DISCONNECT
// path with two Gear 0 frames so a failure does not require the 1 KB transfer.
func TestAcousticShortTransferDisconnect(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 0, MaxRetry: 16, Session: 17, NoCompress: true, ReplyWait: 150 * time.Millisecond})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 0, MaxRetry: 16, Session: 17, NoCompress: true, ReplyWait: 150 * time.Millisecond})
	a.Connect("KE0AAA", "KE0BBB")

	payload := bytes.Repeat([]byte("IonLink-air-modem-"), 3) // 54 bytes, two Gear 0 frames
	seed := int64(31)
	chunk := proto.SampleRate * 30 / 1000
	impair := func(pcm []float64) []float64 {
		seed++
		echoes := []channel.Echo{
			{DelayMs: 2.5, GainDb: -8},
			{DelayMs: 6, GainDb: -12},
			{DelayMs: 12, GainDb: -18},
		}
		return channel.ApplyAcoustic(pcm, echoes, 14, 8, 25, seed)
	}
	streamBurst := func(dst *Engine, pcm []float64) {
		pcm = impair(pcm)
		for off := 0; off < len(pcm); off += chunk {
			end := off + chunk
			if end > len(pcm) {
				end = len(pcm)
			}
			dst.PushRX(pcm[off:end])
		}
		dst.PushRX(make([]float64, proto.SampleRate/10))
	}

	wrote := false
	deadline := time.Now().Add(45 * time.Second)
	for step := 0; step < 80; step++ {
		if time.Now().After(deadline) {
			break
		}
		moved := false
		for poll := 0; poll < 6; poll++ {
			if tx := a.PullTX(); len(tx) > 0 {
				streamBurst(b, tx)
				a.NoteTXDone()
				moved = true
			}
			if tx := b.PullTX(); len(tx) > 0 {
				streamBurst(a, tx)
				b.NoteTXDone()
				moved = true
			}
		}
		if !moved {
			time.Sleep(20 * time.Millisecond)
			silence := make([]float64, proto.SampleRate/50)
			a.PushRX(silence)
			b.PushRX(silence)
			if tx := a.PullTX(); len(tx) > 0 {
				streamBurst(b, tx)
				a.NoteTXDone()
			}
			if tx := b.PullTX(); len(tx) > 0 {
				streamBurst(a, tx)
				b.NoteTXDone()
			}
		}
		if a.State() == StateConnected && b.State() == StateConnected && !wrote {
			a.Write(payload)
			wrote = true
		}
		if b.RxAvailable() >= len(payload) {
			break
		}
	}

	got := make([]byte, len(payload)+8)
	n := b.Read(got)
	if n < len(payload) || !bytes.Equal(got[:len(payload)], payload) {
		t.Fatalf("short acoustic transfer failed n=%d state=%s/%s gear=%d", n, a.State(), b.State(), a.Gear())
	}

	silence := make([]float64, proto.SampleRate/5)
	a.PushRX(silence)
	b.PushRX(silence)
	a.Disconnect()
	for step := 0; step < 40; step++ {
		for poll := 0; poll < 6; poll++ {
			if tx := a.PullTX(); len(tx) > 0 {
				streamBurst(b, tx)
				a.NoteTXDone()
			}
			if tx := b.PullTX(); len(tx) > 0 {
				streamBurst(a, tx)
				b.NoteTXDone()
			}
		}
		if a.State() == StateDisc && b.State() == StateDisc {
			return
		}
		time.Sleep(20 * time.Millisecond)
		silence := make([]float64, proto.SampleRate/50)
		a.PushRX(silence)
		b.PushRX(silence)
		if tx := a.PullTX(); len(tx) > 0 {
			streamBurst(b, tx)
			a.NoteTXDone()
		}
		if tx := b.PullTX(); len(tx) > 0 {
			streamBurst(a, tx)
			b.NoteTXDone()
		}
	}
	if a.State() == StateDisc && b.State() == StateDisc {
		return
	}
	t.Fatalf("disconnect did not complete a=%s b=%s lock=%v pcm=%d", a.State(), b.State(), b.rxLock, len(b.rxPCM))
}
