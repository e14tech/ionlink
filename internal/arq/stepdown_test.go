package arq

import (
	"bytes"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
)

// A later codeword is held, then the gear drops from 63-byte to 27-byte frames.
func TestStepDownAfterSelectiveACK(t *testing.T) {
	l := newAudioLink()
	l.e[0] = New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 5, NoCompress: true, LiveTiming: true, Session: 9, Now: func() time.Time { return l.now }})
	l.e[1] = New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 5, NoCompress: true, LiveTiming: true, Now: func() time.Time { return l.now }})
	l.connect(t)
	payload := make([]byte, 400)
	for i := range payload {
		payload[i] = byte(i)
	}
	if n := l.e[0].Write(payload); n != len(payload) {
		// The caller may already have passed the token. Write from whoever is ISS.
		if n = l.e[1].Write(payload); n != len(payload) {
			t.Fatalf("write accepted %d", n)
		}
	}
	held := false
	dropped := false
	for step := 0; step < 4000; step++ {
		l.run(0.03)
		if !held && len(l.sent) > 0 {
			last := l.sent[len(l.sent)-1]
			if _, ok := phy.DecodeControl(last); !ok && len(last) > phy.FrameSamples(5) {
				held = true
			}
		}
		if l.e[0].Gear() <= 2 || l.e[1].Gear() <= 2 {
			dropped = true
		}
		got := append(readAll(l.e[0]), readAll(l.e[1])...)
		if bytes.Equal(got, payload) {
			if !dropped {
				t.Fatal("transfer finished without a drop to 27-byte frames")
			}
			return
		}
		if len(got) > 0 && !bytes.HasPrefix(payload, got) && !bytes.Equal(got, payload) {
			t.Fatalf("delivered bytes differ after %d steps", step)
		}
	}
	t.Fatalf("held=%v dropped=%v delivered %d of %d", held, dropped, len(readAll(l.e[0]))+len(readAll(l.e[1])), len(payload))
}

func readAll(e *Engine) []byte {
	var out []byte
	buf := make([]byte, 256)
	for {
		n := e.Read(buf)
		if n == 0 {
			return out
		}
		out = append(out, buf[:n]...)
	}
}
