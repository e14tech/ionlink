package arq

import (
	"testing"
)

func connectPair(t *testing.T, maxRetry int) (*Engine, *Engine) {
	t.Helper()
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: maxRetry, Session: 21, NoCompress: true})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: maxRetry, Session: 21, NoCompress: true})
	a.Connect("KE0AAA", "KE0BBB")
	for i := 0; i < 16; i++ {
		exchangeOnce(a, b)
		if a.State() == StateConnected && b.State() == StateConnected {
			return a, b
		}
	}
	t.Fatalf("connect failed a=%s b=%s", a.State(), b.State())
	return nil, nil
}

func TestSilentPeerDisconnectsAfterMaxRetry(t *testing.T) {
	const maxRetry = 3
	a, b := connectPair(t, maxRetry)
	a.Write([]byte("silent-peer-payload"))

	tx := a.PullTX()
	if len(tx) == 0 {
		t.Fatal("expected data burst")
	}
	// Peer receives the burst and would ACK, but the ACK never comes back.
	b.PushRX(tx)
	if ack := b.PullTX(); len(ack) == 0 {
		t.Fatal("peer produced no ACK to withhold")
	}

	disconnected := false
	for i := 0; i < (maxRetry+3)*4; i++ {
		_ = a.PullTX()
		if a.State() == StateDisc {
			disconnected = true
			break
		}
	}
	if !disconnected {
		t.Fatalf("silent peer left session open state=%s retries=%d", a.State(), a.Retries())
	}
	if a.Retries() <= maxRetry {
		t.Fatalf("disconnect retries=%d, want > MaxRetry %d", a.Retries(), maxRetry)
	}
	if a.role != roleNone {
		t.Fatalf("role=%v, want none", a.role)
	}
}

func TestAckResetsRetriesAfterTimeout(t *testing.T) {
	a, b := connectPair(t, 4)
	payload := []byte("ack-reset-payload")
	a.Write(payload)

	tx := a.PullTX()
	if len(tx) == 0 {
		t.Fatal("expected data burst")
	}
	b.PushRX(tx)
	ack := b.PullTX()
	if len(ack) == 0 {
		t.Fatal("expected ACK")
	}
	// Miss the ACK long enough for one silence timeout, then deliver it.
	_ = a.PullTX()
	if retry := a.PullTX(); len(retry) == 0 {
		t.Fatal("expected retransmission after missed ACK")
	}
	if a.Retries() == 0 {
		t.Fatal("expected retry counter to advance after a missed ACK")
	}
	a.PushRX(ack)
	if a.State() != StateConnected {
		t.Fatalf("ACK dropped the session state=%s", a.State())
	}
	if a.Retries() != 0 {
		t.Fatalf("ACK left retries=%d, want 0", a.Retries())
	}
	if b.RxAvailable() < len(payload) {
		t.Fatalf("payload not delivered rx=%d", b.RxAvailable())
	}
}
