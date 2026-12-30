package arq

import (
	"testing"

	"github.com/e14tech/ionlink/internal/proto"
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
	// Agreed check (spec lines 106-107 and 133-134): on live timing at gear 3
	// or higher, two unanswered tries switch the sender to STATUS, no more
	// data goes out, the session stays up until just before 150 s of silence,
	// ends soon after, and the end report names the bytes not delivered.
	l := specLink(t)
	var ev []string
	l.e[0].cfg.OnEvent = func(e Event) { ev = append(ev, e.Line) }
	pay := []byte("silent-peer-payload")
	l.e[0].Write(pay)
	silent := false
	l.drop = func(k, n int) bool { return silent && k == 1 }
	waitUntil(t, l, 30, func() bool { return len(dataBursts(l, 0)) > 0 })
	if len(dataBursts(l, 0)) == 0 {
		t.Fatal("expected data burst")
	}
	silent = true
	mark := len(l.sent)
	first := dataBursts(l, 0)[0]
	if g := gearFromAudio(first); g < 3 {
		t.Fatalf("data burst gear %d, want gear 3 or higher", g)
	}
	t0 := l.sentAt[mark-1]

	var upAt149 bool
	ended := -1.0
	for i := 0; i < 170*34; i++ {
		l.run(0.03)
		el := l.now.Sub(t0).Seconds()
		if el >= 148 && el < 149.5 && l.e[0].State() != StateDisc {
			upAt149 = true
		}
		if l.e[0].State() == StateDisc {
			ended = el
			break
		}
	}

	// Data tries from station 0 before its first STATUS, and no data after.
	dataTries, statusSeen, dataAfter := 0, false, 0
	for j := mark - 1; j < len(l.sent); j++ {
		if l.from[j] != 0 {
			continue
		}
		if l.sentType[j] == proto.FrameSTATUS {
			statusSeen = true
			continue
		}
		if l.sentGear[j] >= 0 {
			if statusSeen {
				dataAfter++
			} else {
				dataTries++
			}
		}
	}
	if !statusSeen {
		t.Fatal("STATUS was not sent while the peer stayed silent")
	}
	if dataTries != 2 {
		t.Fatalf("data tries before STATUS = %d, want 2", dataTries)
	}
	if dataAfter != 0 {
		t.Fatalf("%d data bursts went out after STATUS", dataAfter)
	}
	if !upAt149 {
		t.Fatal("session was not up just before 150 s of silence")
	}
	if ended < 0 {
		t.Fatalf("session still open at %.1f s, state %s", l.now.Sub(t0).Seconds(), l.e[0].State())
	}
	if ended > 156 {
		t.Fatalf("session ended at %.1f s, want soon after 150 s", ended)
	}
	reported := false
	for _, line := range ev {
		if line == "UNKNOWN "+itoa(len(pay)) || line == "UNSENT "+itoa(len(pay)) {
			reported = true
		}
	}
	if !reported {
		t.Fatalf("end report did not name the %d undelivered bytes: %q", len(pay), ev)
	}
	if l.e[0].role != roleNone {
		t.Fatalf("role=%v, want none", l.e[0].role)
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
