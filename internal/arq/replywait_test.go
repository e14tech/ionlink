package arq

import (
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/proto"
)

func TestNoteTXDoneResetsReplyWait(t *testing.T) {
	eng := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: 4, ReplyWait: 30 * time.Millisecond})
	eng.Connect("KE0AAA", "KE0BBB")
	if tx := eng.PullTX(); len(tx) == 0 {
		t.Fatal("expected CONNECT burst")
	}
	// ReplyWait is measured on the live sample clock (rxSamples + txSamples),
	// so feed silence instead of sleeping on the wall clock.
	silence := func(ms int) {
		for i := 0; i < ms/10; i++ {
			eng.PushRX(make([]float64, proto.SampleRate/100))
		}
	}
	silence(10)
	eng.NoteTXDone()
	silence(10)
	if tx := eng.PullTX(); len(tx) != 0 {
		t.Fatal("retry fired before ReplyWait elapsed after NoteTXDone")
	}
	silence(40)
	if tx := eng.PullTX(); len(tx) == 0 {
		t.Fatal("expected CONNECT retry after ReplyWait from NoteTXDone")
	}
}

func TestRxLockDefersPullTXRetry(t *testing.T) {
	eng := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: 4, ReplyWait: 20 * time.Millisecond})
	eng.Connect("KE0AAA", "KE0BBB")
	if tx := eng.PullTX(); len(tx) == 0 {
		t.Fatal("expected CONNECT burst")
	}
	eng.mu.Lock()
	eng.setRXLock(true)
	eng.mu.Unlock()
	// ReplyWait runs on the live sample clock, so feed silence instead of
	// sleeping. The lock is refreshed so it is still held while time passes.
	for i := 0; i < 3; i++ {
		eng.mu.Lock()
		eng.rxLockSince = time.Now()
		eng.lockStartSamp = eng.samplesNow()
		eng.mu.Unlock()
		eng.PushRX(make([]float64, proto.SampleRate/100))
	}
	if tx := eng.PullTX(); len(tx) != 0 {
		t.Fatal("PullTX retried while rxLock was active")
	}
	eng.mu.Lock()
	eng.setRXLock(false)
	eng.mu.Unlock()
	// The retry is due once ReplyWait has passed; give it that audio time.
	for i := 0; i < 4; i++ {
		eng.PushRX(make([]float64, proto.SampleRate/100))
	}
	if tx := eng.PullTX(); len(tx) == 0 {
		t.Fatal("expected retry after rxLock released")
	}
}
