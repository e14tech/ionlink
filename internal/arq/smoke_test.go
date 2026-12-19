package arq

import (
	"testing"
)

func exchangeOnce(a, b *Engine) bool {
	moved := false
	if tx := a.PullTX(); len(tx) > 0 {
		b.PushRX(tx)
		moved = true
	}
	if tx := b.PullTX(); len(tx) > 0 {
		a.PushRX(tx)
		moved = true
	}
	return moved
}

func TestSmokeARQClean(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: 6})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: 6})
	a.Connect("KE0AAA", "KE0BBB")
	payload := []byte("hello ionlink arq")
	wrote := false
	for i := 0; i < 80; i++ {
		exchangeOnce(a, b)
		if a.State() == StateConnected && b.State() == StateConnected && !wrote {
			a.Write(payload)
			wrote = true
		}
		if b.RxAvailable() >= len(payload) {
			break
		}
	}
	got := make([]byte, 64)
	n := b.Read(got)
	t.Logf("state a=%s b=%s gear=%d rx=%d wrote=%v", a.State(), b.State(), a.Gear(), n, wrote)
	if string(got[:n]) != string(payload) {
		t.Fatalf("payload %q", got[:n])
	}
}
