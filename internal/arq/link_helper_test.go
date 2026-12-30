package arq

import (
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

// liveEngine is one station with a shared simulated clock.
func liveEngine(now *time.Time, call string, sess byte, lines *[]string) *Engine {
	return New(Config{
		MyCall: call, Bandwidth: 2300, Listen: true, StartGear: 3, NoCompress: true,
		LiveTiming: true, Session: sess,
		Now: func() time.Time { return *now },
		OnEvent: func(ev Event) {
			if lines != nil {
				*lines = append(*lines, ev.Line)
			}
		},
	})
}

// audioLink runs two engines over encoded audio, half duplex, in 30 ms steps.
type audioLink struct {
	now  time.Time
	e    [2]*Engine
	pcm  [2][]float64
	pos  [2]int
	mute [2]bool
	n    [2]int
	// drop, when set, silences the nth transmission from station from.
	drop func(from, n int) bool
	// spoil, when set, changes the audio that goes on the air.
	spoil func(from int, pcm []float64) []float64
	// hear, when set, impairs audio arriving at station to.
	hear func(to int, pcm []float64) []float64
	// sent records each transmission so tests can decode what went on the air.
	sent        [][]float64
	from        []int
	sentType    []byte
	sentGear    []int
	sentAt      []time.Time
	sentCtrl    []phy.ControlFrame
	sentCtrlOK  []bool
	dataTX      [2]bool
	hearControl bool
}

func newAudioLink() *audioLink {
	l := &audioLink{now: time.Unix(1000, 0)}
	l.e[0] = liveEngine(&l.now, "KE0AAA", 9, nil)
	l.e[1] = liveEngine(&l.now, "KE0BBB", 0, nil)
	return l
}

func (l *audioLink) run(sec float64) {
	steps := int(sec / 0.03)
	if steps < 1 {
		steps = 1
	}
	for i := 0; i < steps; i++ {
		for k := range l.e {
			if l.pcm[k] == nil {
				if tx := l.e[k].PullTX(); len(tx) > 0 {
					// Classify before spoiling so a spoiled first frame still counts as data.
					typ, gear := byte(0), -1
					cf, ctrlOK := phy.DecodeControl(tx)
					if ctrlOK {
						typ = cf.Type
					} else {
						gear = gearFromAudio(tx)
					}
					if l.spoil != nil {
						tx = l.spoil(k, tx)
					}
					l.pcm[k], l.pos[k] = tx, 0
					l.n[k]++
					l.mute[k] = l.drop != nil && l.drop(k, l.n[k])
					cp := append([]float64(nil), tx...)
					l.sent = append(l.sent, cp)
					l.from = append(l.from, k)
					l.sentType = append(l.sentType, typ)
					l.sentGear = append(l.sentGear, gear)
					l.sentAt = append(l.sentAt, l.now)
					l.sentCtrl = append(l.sentCtrl, cf)
					l.sentCtrlOK = append(l.sentCtrlOK, ctrlOK)
					l.dataTX[k] = gear >= 0
				}
			}
		}
		var c [2][]float64
		var on, done [2]bool
		for k := range l.e {
			c[k] = make([]float64, 360)
			if l.pcm[k] != nil {
				on[k] = true
				m := copy(c[k], l.pcm[k][l.pos[k]:])
				l.pos[k] += m
				done[k] = l.pos[k] >= len(l.pcm[k])
				if l.mute[k] {
					c[k] = make([]float64, 360)
				}
			}
		}
		for k := range l.e {
			if !on[k] {
				in := c[1-k]
				if l.hear != nil && (l.dataTX[1-k] || l.hearControl) {
					in = l.hear(k, in)
				}
				l.e[k].PushRX(in)
			}
		}
		l.now = l.now.Add(30 * time.Millisecond)
		for k := range l.e {
			if done[k] {
				l.pcm[k] = nil
				l.dataTX[k] = false
				l.e[k].NoteTXDone()
			}
		}
	}
}

func (l *audioLink) connect(t *testing.T) {
	t.Helper()
	l.e[0].Connect("KE0AAA", "KE0BBB")
	for i := 0; i < 400; i++ {
		l.run(0.03)
		if l.e[0].State() == StateConnected && l.e[1].State() == StateConnected {
			return
		}
	}
	t.Fatalf("not connected: %s / %s", l.e[0].State(), l.e[1].State())
}

// holdSNR: SNR is forced because estimateSNR (internal/sync/chirp.go) reads control frames about 8-17 dB high; remove once that is fixed.
func holdSNR(e *Engine, snr float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.holdSNR = snr
	e.holdSNROn = true
	e.snr = snr
}

func gearFromAudio(pcm []float64) int {
	for g := 0; g <= proto.MaxGear; g++ {
		n := phy.FrameSamples(g)
		if len(pcm) < n {
			continue
		}
		if dec := phy.DecodeDataFrame(pcm[:n], g, nil); dec.OK {
			return g
		}
	}
	return -1
}

func waitUntil(t *testing.T, l *audioLink, limit float64, ok func() bool) {
	t.Helper()
	deadline := l.now.Add(time.Duration(limit * float64(time.Second)))
	for l.now.Before(deadline) {
		if ok() {
			return
		}
		runChecked(t, l, 0.03)
	}
	if !ok() {
		t.Fatalf("condition not reached within %.1f s", limit)
	}
}

func (l *audioLink) bothIdle(limit float64) bool {
	t0 := l.now
	for l.now.Sub(t0).Seconds() < limit {
		if l.e[0].State() == StateDisc && l.e[1].State() == StateDisc && l.pcm[0] == nil && l.pcm[1] == nil {
			return true
		}
		l.run(0.03)
	}
	return l.e[0].State() == StateDisc && l.e[1].State() == StateDisc
}

func countDISC(sent [][]float64) int {
	n := 0
	for _, pcm := range sent {
		if cf, ok := phy.DecodeControl(pcm); ok && cf.Type == proto.FrameDISC {
			n++
		}
	}
	return n
}

// wireControl packs and unpacks a control frame through the real encoder.
func wireControl(c phy.ControlFrame) (phy.ControlFrame, bool) {
	if c.Extra == 0 {
		c.Extra = proto.ProtoVersion
	}
	return phy.DecodeControl(phy.EncodeControlBW(c, 2300))
}
