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
		MyCall: call, Bandwidth: 2300, Listen: true, StartGear: 5, NoCompress: true,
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
	now         time.Time
	e           [2]*Engine
	pcm         [2][]float64
	pos         [2]int
	mute        [2]bool
	n           [2]int
	drop        func(from, n int) bool
	spoil       func(from int, pcm []float64) []float64
	hear        func(to int, pcm []float64) []float64
	sent        [][]float64
	from        []int
	sentType    []byte
	sentGear    []int
	sentAt      []time.Time
	sentCtrl    []ctrlFrame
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
					typ, gear := byte(0), -1
					cf, ctrlOK := decodeCtrlPCM(tx)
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
	for i := 0; i < 1200; i++ {
		l.run(0.03)
		if l.e[0].State() == StateConnected && l.e[1].State() == StateConnected {
			return
		}
	}
	t.Fatalf("not connected: %s / %s", l.e[0].State(), l.e[1].State())
}

func holdSNR(e *Engine, snr float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.holdSNR = snr
	e.holdSNROn = true
	e.snr = snr
	e.snrValid = true
}

func gearFromAudio(pcm []float64) int {
	if len(pcm) >= phy.GearLSamples {
		for _, d := range phy.DetectGearL(pcm) {
			if res, err := phy.DecodeAtGearL(pcm, d); err == nil && !res.Reserved {
				return 0
			}
		}
	}
	for _, g := range proto.ActiveGears(2300) {
		if proto.IsGearL(g) {
			continue
		}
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
		if cf, ok := decodeCtrlPCM(pcm); ok && cf.Type == proto.FrameDISC {
			n++
		}
	}
	return n
}

func decodeCtrlPCM(pcm []float64) (ctrlFrame, bool) {
	rx := phy.NewFSKCtrlReceiver()
	ev := rx.Feed(pcm)
	ev = append(ev, rx.Flush()...)
	for _, e := range ev {
		if e.Kind != phy.FSKCtrlEventFrame {
			continue
		}
		cf, ok := decodeFSKEvent(e)
		if ok {
			return cf, true
		}
	}
	return ctrlFrame{}, false
}

func encodeCtrlPCM(c ctrlFrame) []float64 {
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 2300})
	switch c.Type {
	case proto.FrameCONNECT:
		if c.From == "" {
			c.From = "KE0AAA"
		}
		if c.To == "" {
			c.To = "KE0BBB"
		}
		c.Long = true
		c.Version = proto.ProtoVersion
	case proto.FrameCONACK, ctrlRefuse:
		if c.From == "" {
			c.From = "KE0BBB"
		}
		if c.To == "" {
			c.To = "KE0AAA"
		}
		c.Long = true
		c.Version = proto.ProtoVersion
	case proto.FrameDISC:
		if c.From == "" {
			c.From = "KE0AAA"
		}
		c.Long = true
		c.StationID = true
		c.Version = proto.ProtoVersion
	case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK, proto.FrameOVER, proto.FrameACKOVER, proto.FrameSTATUS:
		if c.Long {
			c.StationID = true
			c.Version = proto.ProtoVersion
			if c.From == "" {
				c.From = "KE0AAA"
			}
		}
	case ctrlID:
		c.Long = true
		c.StationID = true
		c.Version = proto.ProtoVersion
		if c.From == "" {
			c.From = "KE0AAA"
		}
		if c.To == "" {
			c.To = "KE0BBB"
		}
	}
	if c.From != "" {
		e.cfg.MyCall = c.From
	}
	if c.Session == 0 {
		c.Session = 9
	}
	pcm, err := e.packAndModulate(c)
	if err != nil {
		return nil
	}
	return pcm
}

func wireControl(c ctrlFrame) (ctrlFrame, bool) {
	// Round-trip the pack/unpack bit layout. Tests that need the air waveform
	// still call encodeCtrlPCM and decodeCtrlPCM.
	c = fillCtrlDefaults(c)
	e := New(Config{MyCall: "KE0AAA", Bandwidth: 2300})
	if c.From != "" {
		e.cfg.MyCall = c.From
	}
	e.snr, e.snrValid = 6, true
	var bits []byte
	var err error
	length := phy.FSKCtrlLengthShort
	if c.Long || longCtrlType(c.Type) {
		length = phy.FSKCtrlLengthLong
		bits, err = packLongBits(e, c)
	} else {
		bits, err = packShortBits(e, c)
	}
	if err != nil {
		return ctrlFrame{}, false
	}
	ev := phy.FSKCtrlEvent{Kind: phy.FSKCtrlEventFrame, Length: length}
	if length == phy.FSKCtrlLengthShort {
		sf, uerr := phy.UnpackFSKCtrlShort(bits)
		if uerr != nil {
			return ctrlFrame{}, false
		}
		ev.Result.Short = &sf
	} else {
		lf, uerr := phy.UnpackFSKCtrlLong(bits)
		if uerr != nil {
			return ctrlFrame{}, false
		}
		ev.Result.Long = &lf
	}
	return decodeFSKEvent(ev)
}

func fillCtrlDefaults(c ctrlFrame) ctrlFrame {
	switch c.Type {
	case proto.FrameCONNECT:
		if c.From == "" {
			c.From = "KE0AAA"
		}
		if c.To == "" {
			c.To = "KE0BBB"
		}
		c.Long = true
		if c.Version == 0 {
			c.Version = proto.ProtoVersion
		}
	case proto.FrameCONACK, ctrlRefuse:
		if c.From == "" {
			c.From = "KE0BBB"
		}
		if c.To == "" {
			c.To = "KE0AAA"
		}
		c.Long = true
		if c.Version == 0 {
			c.Version = proto.ProtoVersion
		}
	case proto.FrameDISC:
		if c.From == "" {
			c.From = "KE0AAA"
		}
		c.Long = true
		c.StationID = true
		if c.Version == 0 {
			c.Version = proto.ProtoVersion
		}
	case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK, proto.FrameOVER, proto.FrameACKOVER, proto.FrameSTATUS:
		if c.Long {
			c.StationID = true
			if c.From == "" {
				c.From = "KE0AAA"
			}
			if c.Version == 0 {
				c.Version = proto.ProtoVersion
			}
		}
	case ctrlID:
		c.Long = true
		c.StationID = true
		if c.From == "" {
			c.From = "KE0AAA"
		}
		if c.To == "" {
			c.To = "KE0BBB"
		}
		if c.Version == 0 {
			c.Version = proto.ProtoVersion
		}
	}
	if c.Session == 0 {
		c.Session = 9
	}
	return c
}

func packShortBits(e *Engine, c ctrlFrame) ([]byte, error) {
	return phy.PackFSKCtrlShort(phy.FSKCtrlShortFrame{
		Type: int(proto.TypeNibble(c.Type)), Session: int(c.Session), APP: c.APP,
		SACK: int(c.SACK & 0x7f), NextExp: int(c.Seq), Gear: int(c.Gear & 15),
		Turn: int(c.Seq), SNRCode: e.snrCode(),
	})
}

func packLongBits(e *Engine, c ctrlFrame) ([]byte, error) {
	ver := c.Version
	if ver == 0 {
		ver = proto.ProtoVersion
	}
	lf := phy.FSKCtrlLongFrame{Version: ver, Session: int(c.Session), To: c.To, From: c.From}
	switch c.Type {
	case proto.FrameCONNECT:
		lf.Purpose = phy.FSKCtrlPurposeCall
		if c.Bandwidth != 0 {
			lf.Bandwidth = c.Bandwidth
		} else {
			lf.Bandwidth = bandwidthCode(e.cfg.Bandwidth)
		}
	case proto.FrameCONACK:
		lf.Purpose = phy.FSKCtrlPurposeAnswer
		lf.FirstGear = int(c.Gear & 15)
	case ctrlRefuse:
		lf.Purpose = phy.FSKCtrlPurposeRefusal
		lf.Reason = c.Reason
	case proto.FrameDISC:
		lf.Purpose = phy.FSKCtrlPurposeStationID
		lf.Kind = phy.FSKCtrlIDKindACKID
		lf.Inner = phy.FSKCtrlAckIDInner{Type: phy.FSKCtrlShortDISC, Echo: c.Echo, NextExp: int(c.Seq), Gear: int(c.Gear & 15)}
	case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK:
		lf.Purpose = phy.FSKCtrlPurposeStationID
		lf.Kind = phy.FSKCtrlIDKindACKID
		lf.Inner = phy.FSKCtrlAckIDInner{Type: int(proto.TypeNibble(c.Type)), APP: c.APP, SACK: int(c.SACK & 0x7f), NextExp: int(c.Seq), Gear: int(c.Gear & 15)}
	case proto.FrameOVER, proto.FrameACKOVER, proto.FrameSTATUS:
		lf.Purpose = phy.FSKCtrlPurposeStationID
		lf.Kind = phy.FSKCtrlIDKindACKID
		lf.Inner = phy.FSKCtrlAckIDInner{Type: int(proto.TypeNibble(c.Type)), Turn: int(c.Seq), SNRCode: e.snrCode(), Gear: int(c.Gear & 15)}
	case ctrlID:
		lf.Purpose = phy.FSKCtrlPurposeStationID
		lf.Kind = phy.FSKCtrlIDKindStandalone
		lf.Final = c.Final
		if lf.To == "" {
			lf.To = c.To
		}
	}
	if lf.From == "" {
		lf.From = e.cfg.MyCall
	}
	return phy.PackFSKCtrlLong(lf)
}

func testCONNECT(session byte, from, to string) ctrlFrame {
	return ctrlFrame{Type: proto.FrameCONNECT, Session: session, From: from, To: to, Version: proto.ProtoVersion, Long: true, Bandwidth: bwCode2300}
}

func testCONACK(session byte, from, to string, gear int) ctrlFrame {
	return ctrlFrame{Type: proto.FrameCONACK, Session: session, From: from, To: to, Version: proto.ProtoVersion, Long: true, Gear: byte(gear), FirstGear: gear}
}

func injectCONNECT(e *Engine, session byte, from string) {
	e.handleControl(testCONNECT(session, from, e.cfg.MyCall))
}

func injectCONACK(e *Engine, session byte, from string) {
	e.handleControl(testCONACK(session, from, e.cfg.MyCall, e.gear))
}
