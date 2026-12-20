package arq

import (
	"testing"
	"time"
)

func TestNoteTXDoneResetsReplyWait(t *testing.T) {
	eng := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: 4, ReplyWait: 30 * time.Millisecond})
	eng.Connect("KE0AAA", "KE0BBB")
	if tx := eng.PullTX(); len(tx) == 0 {
		t.Fatal("expected CONNECT burst")
	}
	time.Sleep(12 * time.Millisecond)
	eng.NoteTXDone()
	time.Sleep(12 * time.Millisecond)
	if tx := eng.PullTX(); len(tx) != 0 {
		t.Fatal("retry fired before ReplyWait elapsed after NoteTXDone")
	}
	time.Sleep(35 * time.Millisecond)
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
	time.Sleep(28 * time.Millisecond)
	if tx := eng.PullTX(); len(tx) != 0 {
		t.Fatal("PullTX retried while rxLock was active")
	}
	eng.mu.Lock()
	eng.setRXLock(false)
	eng.mu.Unlock()
	if tx := eng.PullTX(); len(tx) == 0 {
		t.Fatal("expected retry after rxLock released")
	}
}
