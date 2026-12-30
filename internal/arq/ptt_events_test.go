package arq

import (
	"strings"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func lastPTT(lines []string) string {
	r := "none"
	for _, s := range lines {
		if strings.HasPrefix(s, "PTT ") {
			r = s
		}
	}
	return r
}

func TestPTTEventsBracketEveryTransmission(t *testing.T) {
	now := time.Unix(1000, 0)
	var lines []string
	a := liveEngine(&now, "KE0AAA", 9, &lines)
	burst := func(what string) {
		t.Helper()
		from := len(lines)
		n := 0
		for i := 0; i < 700 && n == 0; i++ {
			// Live waits run on the sample clock, so feed silence while waiting.
			a.PushRX(make([]float64, 240))
			n = len(a.PullTX())
			now = now.Add(20 * time.Millisecond)
		}
		on := lastPTT(lines)
		a.PullTX()
		mid := lastPTT(lines)
		now = now.Add(time.Duration(n) * time.Second / proto.SampleRate)
		a.NoteTXDone()
		off := lastPTT(lines)
		if n == 0 || on != "PTT ON" || mid != "PTT ON" || off != "PTT OFF" {
			t.Fatalf("%s: samples %d start %q mid %q end %q", what, n, on, mid, off)
		}
		var ptt []string
		for _, s := range lines[from:] {
			if strings.HasPrefix(s, "PTT ") {
				ptt = append(ptt, s)
			}
		}
		if len(ptt) != 2 {
			t.Fatalf("%s: want one ON and one OFF, got %q", what, ptt)
		}
	}
	a.Connect("KE0AAA", "KE0BBB")
	burst("CONNECT")
	burst("CONNECT retry")
	a.handleControl(phy.ControlFrame{Type: proto.FrameCONACK, Session: 9, Gear: 3})
	a.Write(make([]byte, 60))
	burst("data")
	burst("data resend")
	a.Disconnect()
	burst("DISC")
}

func TestAbortPTTFollowsAudio(t *testing.T) {
	now := time.Unix(1000, 0)
	var lines []string
	a := liveEngine(&now, "KE0AAA", 9, &lines)
	a.Connect("KE0AAA", "KE0BBB")
	if len(a.PullTX()) == 0 {
		t.Fatal("no CONNECT audio")
	}
	if lastPTT(lines) != "PTT ON" {
		t.Fatalf("before abort %q", lastPTT(lines))
	}
	a.Abort()
	if lastPTT(lines) != "PTT ON" {
		t.Fatalf("abort unkeyed while audio was still playing: %q", lastPTT(lines))
	}
	a.NoteTXDone()
	if lastPTT(lines) != "PTT OFF" {
		t.Fatalf("after playback %q", lastPTT(lines))
	}
}

func TestPTTAtSessionLimit(t *testing.T) {
	for _, teardown := range []bool{false, true} {
		now := time.Unix(1000, 0)
		var lines []string
		a := liveEngine(&now, "KE0AAA", 9, &lines)
		a.Connect("KE0AAA", "KE0BBB")
		a.PullTX()
		now = now.Add(1300 * time.Millisecond)
		a.NoteTXDone()
		a.PullTX()
		a.handleControl(phy.ControlFrame{Type: proto.FrameCONACK, Session: 9, Gear: 3})
		limit := 90 * time.Second
		if teardown {
			a.Disconnect()
			limit = 30 * time.Second
		} else {
			a.Write(make([]byte, 60))
		}
		now = now.Add(limit - 500*time.Millisecond)
		n := len(a.PullTX())
		for i := 0; n == 0 && i < 10; i++ {
			now = now.Add(20 * time.Millisecond)
			n = len(a.PullTX())
		}
		if n == 0 || lastPTT(lines) != "PTT ON" {
			t.Fatalf("teardown=%v no keyed burst", teardown)
		}
		now = now.Add(time.Duration(n) * time.Second / proto.SampleRate)
		a.NoteTXDone()
		if lastPTT(lines) != "PTT OFF" {
			t.Fatalf("teardown=%v PTT after audio %q", teardown, lastPTT(lines))
		}
	}
}
