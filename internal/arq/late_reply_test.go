package arq

import (
	"bytes"
	"math/rand"
	"os"
	"testing"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

type lateCfg struct {
	pd, pr, pl     float64
	pin, markStale bool
	n, maxRetry    int
	sess           int
}

// lateTransfer runs a frame-level session. Every control frame is captured
// from the engine and passed through the real pack and unpack path.
func lateTransfer(seed int64, c lateCfg) string {
	rng := rand.New(rand.NewSource(seed))
	mk := func(call string) *Engine {
		return New(Config{MyCall: call, Bandwidth: 2300, Listen: true, StartGear: 3, MaxRetry: c.maxRetry, NoCompress: true})
	}
	a, b := mk("KE0AAA"), mk("KE0BBB")
	var cf phy.ControlFrame
	var got bool
	hook := func(x phy.ControlFrame) {
		out, ok := wireControl(x)
		if !ok {
			return
		}
		cf, got = out, true
	}
	a.onControl = hook
	b.onControl = hook
	for s := 0; s < c.sess; s++ {
		tx, rx := a, b
		if s%2 == 1 {
			tx, rx = b, a
		}
		caller, ans := a, b
		caller.cfg.Session = byte(10 + s)
		got = false
		caller.Connect("KE0AAA", "KE0BBB")
		if !got {
			return "noconnect"
		}
		ans.handleControl(cf)
		if !got {
			return "noconnect"
		}
		caller.handleControl(cf)
		tx.role, rx.role = roleISS, roleIRS
		// Turn-taking: the station sending data must hold the turn. On a
		// reverse session the caller is the receiver, so hand the turn over.
		tx.setTurn(turnHolder)
		rx.setTurn(turnListener)
		tx.gear, tx.txGear, rx.gear = 3, 3, 3
		payload := make([]byte, c.n)
		rng.Read(payload)
		tx.txData = append([]byte(nil), payload...)
		rx.rxData = nil
		rx.snr = 5
		var late *phy.ControlFrame
		for turn := 0; turn < 8000; turn++ {
			if tx.outstanding() == 0 {
				if len(tx.txData) == 0 {
					break
				}
				tx.fillBurst()
			}
			if tx.gear != tx.txGear && tx.outstanding() > 0 {
				tx.keepBurst(tx.gear)
			}
			tx.awaitAck = true
			var fr []txCodeword
			for _, w := range tx.burst {
				if !w.ack {
					fr = append(fr, w)
				}
			}
			for i, w := range fr {
				if x := rng.Float64(); x < c.pd {
					if x < c.pd/2 {
						rx.noteRXBurst(phy.DecodeResult{Gear: tx.txGear})
					}
					continue
				}
				if len(w.air) > proto.MaxPayload(tx.txGear) {
					return "TOOBIG"
				}
				h := phy.DataHeader{Type: proto.FrameDATA, Session: tx.session, Seq: w.seq, FramesLeft: byte(len(fr) - 1 - i), BurstIdx: byte(i), Gear: byte(tx.txGear)}
				rx.acceptData(phy.DecodeResult{OK: true, Gear: tx.txGear, Header: h, Payload: w.air})
			}
			if !c.pin {
				rx.gear = tx.txGear
				rx.snr += rng.Float64()*8 - 4
				if rx.snr > 14 {
					rx.snr = 14
				}
				if rx.snr < -10 {
					rx.snr = -10
				}
			}
			got = false
			if rx.rxOpen {
				rx.closeRXBurst()
			}
			now, have := cf, got
			if late != nil {
				tx.staleCtrl = c.markStale
				tx.handleControl(*late)
				late = nil
				if rng.Intn(2) == 0 {
					have = false
				}
			}
			switch x := rng.Float64(); {
			case have && x < c.pl:
				k := now
				late = &k
				fallthrough
			case !have || x < c.pl+c.pr:
				if tx.awaitAck {
					tx.retries++
				}
				if tx.retries > c.maxRetry {
					return "disc"
				}
			default:
				tx.handleControl(now)
			}
			tx.awaitAck = false
			if tx.state != StateConnected {
				return "disc"
			}
			if !bytes.HasPrefix(payload, rx.rxData) {
				return "WRONG"
			}
		}
		if !bytes.Equal(payload, rx.rxData) {
			if tx.outstanding() == 0 && len(tx.txData) == 0 {
				return "LOST"
			}
			return "stall"
		}
		a.handleControl(phy.ControlFrame{Type: proto.FrameDISC, Session: a.session})
		b.handleControl(phy.ControlFrame{Type: proto.FrameDISC, Session: b.session})
	}
	return "ok"
}

func TestLateReplyKeepsBytes(t *testing.T) {
	// IONLINK_LONG=1 runs the full set, which takes about 10 minutes.
	seeds := 5
	if os.Getenv("IONLINK_LONG") != "" {
		seeds = 200
	}
	check := func(name string, c lateCfg, n int, requireOK bool) {
		t.Helper()
		for s := 0; s < n; s++ {
			got := lateTransfer(int64(s+1), c)
			switch got {
			case "WRONG", "LOST", "TOOBIG", "noconnect":
				t.Fatalf("%s seed %d: %s", name, s+1, got)
			case "ok":
			case "disc", "stall":
				if requireOK {
					t.Fatalf("%s seed %d: %s at zero loss", name, s+1, got)
				}
			default:
				t.Fatalf("%s seed %d: unexpected %s", name, s+1, got)
			}
		}
	}
	for _, p := range [][3]float64{{.2, 0, .1}, {.2, .15, .1}, {.4, .3, .2}} {
		for _, pin := range []bool{true, false} {
			c := lateCfg{pd: p[0], pr: p[1], pl: p[2], pin: pin, markStale: true, n: 1024, maxRetry: 60, sess: 1}
			check("late", c, seeds, false)
		}
	}
	for _, mr := range []int{8, 16, 60} {
		for _, p := range [][3]float64{{0, 0, 0}, {.2, .15, 0}, {.4, .3, 0}, {.4, .3, .1}} {
			for _, k := range [][2]int{{1024, 3}, {20000, 1}} {
				n := seeds
				if k[0] > 5000 {
					n = seeds / 5
					if n < 1 {
						n = 1
					}
				}
				c := lateCfg{pd: p[0], pr: p[1], pl: p[2], markStale: true, n: k[0], maxRetry: mr, sess: k[1]}
				check("full", c, n, p[0] == 0 && p[1] == 0 && p[2] == 0)
			}
		}
	}
}
