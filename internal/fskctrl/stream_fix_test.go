package fskctrl

import (
	"math/rand"
	"testing"
	"time"
)

func cpuMeasureClip(snr float64, seed int64) []float64 {
	pay := goldenLongPayload()
	audio, err := Modulate(LengthLong, pay)
	if err != nil {
		panic(err)
	}
	buf := make([]float64, 24*SampleRate)
	copy(buf[2*SampleRate:], audio)
	var p float64
	for _, x := range audio {
		p += x * x
	}
	p /= float64(len(audio))
	addNoiseFromPower(buf, p, snr, rand.New(rand.NewSource(seed)))
	return buf
}

func TestStreamingCPUStrongFrame(t *testing.T) {
	const seed int64 = 1
	buf := cpuMeasureClip(10, seed)
	rx := NewReceiver()
	t0 := time.Now()
	var worst time.Duration
	over := 0
	var frames []Event
	for i := 0; i < len(buf); i += 360 {
		j := i + 360
		if j > len(buf) {
			j = len(buf)
		}
		t1 := time.Now()
		ev := rx.Feed(buf[i:j])
		d := time.Since(t1)
		if d > worst {
			worst = d
		}
		if d > 20*time.Millisecond {
			over++
		}
		for _, e := range ev {
			if e.Kind == EventFrame {
				frames = append(frames, e)
			}
		}
	}
	tFlush := time.Now()
	ev := rx.Flush()
	if d := time.Since(tFlush); d > worst {
		worst = d
	}
	for _, e := range ev {
		if e.Kind == EventFrame {
			frames = append(frames, e)
		}
	}
	total := time.Since(t0)
	t.Logf("24 s +10 dB seed %d: CPU %s, worst Feed %s, Feed calls over 20 ms: %d", seed, total, worst, over)
	found := false
	for _, e := range frames {
		if e.Length == LengthLong && bitsEqual(e.Result.Payload, goldenLongPayload()) {
			found = true
		}
	}
	if !found {
		t.Fatalf("required long frame missing, frames=%+v", frames)
	}
}

func pairClip(first, second Length, gap int) ([]float64, int, int, []byte, []byte) {
	pay1 := goldenShortPayload()
	if first == LengthLong {
		pay1 = goldenLongPayload()
	}
	pay2 := goldenShortPayload()
	if second == LengthLong {
		pay2 = goldenLongPayload()
	}
	a, err := Modulate(first, pay1)
	if err != nil {
		panic(err)
	}
	b, err := Modulate(second, pay2)
	if err != nil {
		panic(err)
	}
	lead := 1008
	buf := make([]float64, lead+len(a)+gap+len(b)+64)
	copy(buf[lead:], a)
	copy(buf[lead+len(a)+gap:], b)
	return buf, lead, lead + len(a) + gap, pay1, pay2
}

func requireExactFrames(t *testing.T, ev []Event, want []Event) {
	t.Helper()
	got := frameEvents(ev)
	if len(got) != len(want) {
		t.Fatalf("got %d frames, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Length != want[i].Length || absInt(got[i].Start-want[i].Start) > 2 || !bitsEqual(got[i].Result.Payload, want[i].Result.Payload) {
			t.Fatalf("frame %d: got %s start %d, want %s start %d", i, got[i].Length, got[i].Start, want[i].Length, want[i].Start)
		}
	}
}

func TestGhostLongThenShortNoGap(t *testing.T) {
	buf, longStart, shortStart, longPay, shortPay := pairClip(LengthLong, LengthShort, 0)
	if shortStart != 105456 {
		t.Fatalf("short start %d, want 105456", shortStart)
	}
	rx := NewReceiver()
	ev := feedStream(rx, buf, []int{360})
	requireExactFrames(t, ev, []Event{
		{Length: LengthLong, Start: longStart, Result: Result{Payload: longPay}},
		{Length: LengthShort, Start: shortStart, Result: Result{Payload: shortPay}},
	})
	for _, e := range frameEvents(ev) {
		if e.Length == LengthShort && absInt(e.Start-83931) <= 2 {
			t.Fatalf("ghost short frame still reported at %d score %.4f", e.Start, e.Score)
		}
	}
}

func TestGhostFramePairings(t *testing.T) {
	lengths := []Length{LengthShort, LengthLong}
	for _, first := range lengths {
		for _, second := range lengths {
			for _, gap := range []int{0, 2400} {
				buf, s1, s2, p1, p2 := pairClip(first, second, gap)
				rx := NewReceiver()
				ev := feedStream(rx, buf, []int{360})
				requireExactFrames(t, ev, []Event{
					{Length: first, Start: s1, Result: Result{Payload: p1}},
					{Length: second, Start: s2, Result: Result{Payload: p2}},
				})
			}
		}
	}
}

func TestCopyAlignmentRejectsShiftedDecode(t *testing.T) {
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		trueStart := 20000
		shifts := copyShiftSymbols(length)
		need := trueStart + length.Samples() + 158*SymSamp + 64
		buf := make([]float64, need)
		copy(buf[trueStart:], audio)
		for _, shift := range shifts {
			ghost := trueStart - shift*SymSamp
			if ghost < 0 || ghost+length.Samples() > len(buf) {
				continue
			}
			if !copyAlignmentRejectsAt(buf, ghost, 0, length, pay) {
				adv, _ := copyAlignmentAdvantage(buf, ghost, 0, length, pay)
				t.Fatalf("%s shift %d: decode at %d was kept, advantage %.4f", length, shift, ghost, adv)
			}
			if copyAlignmentRejectsAt(buf, trueStart, 0, length, pay) {
				adv, _ := copyAlignmentAdvantage(buf, trueStart, 0, length, pay)
				t.Fatalf("%s real decode rejected, advantage %.4f", length, adv)
			}
		}
	}
}

func feedThrough(rx *Receiver, samples []float64) {
	const chunk = 360
	for i := 0; i < len(samples); i += chunk {
		j := i + chunk
		if j > len(samples) {
			j = len(samples)
		}
		rx.Feed(samples[i:j])
	}
}

func longResult(start int, pay []byte) Result {
	return Result{
		Detection: Detection{Length: LengthLong, Start: start, FreqHz: 0, Score: 0.2},
		Payload:   pay,
	}
}

func TestReceiverCopyAlignmentLateLongFrame(t *testing.T) {
	pay := goldenLongPayload()
	audio, err := Modulate(LengthLong, pay)
	if err != nil {
		t.Fatal(err)
	}
	trueStart := 16 * SampleRate
	if trueStart <= 15*SampleRate {
		t.Fatal("true start must be more than 15 s into the stream")
	}
	need := LengthLong.Samples()

	check := func(t *testing.T, decodeStart int, wantReject bool) {
		t.Helper()
		// Feed only through this decode so the 12 s retain window still
		// holds the frame. The true-frame audio that overlaps it is already
		// in the buffer.
		end := decodeStart + need
		buf := make([]float64, end)
		if trueStart < end {
			n := len(audio)
			if trueStart+n > end {
				n = end - trueStart
			}
			if n > 0 {
				copy(buf[trueStart:], audio[:n])
			}
		}
		rx := NewReceiver()
		feedThrough(rx, buf)
		got := rx.copyAlignmentRejects(longResult(decodeStart, pay))
		if got != wantReject {
			t.Fatalf("start %d reject=%v, want %v", decodeStart, got, wantReject)
		}
	}

	check(t, trueStart, false)
	for _, shift := range copyShiftSymbols(LengthLong) {
		ghost := trueStart - shift*SymSamp
		if ghost < 0 {
			t.Fatalf("shift %d produced a negative ghost start", shift)
		}
		check(t, ghost, true)
	}

	// A decode near the start of the stream has negative copy-shift starts.
	// Those shifts must still be scored from the overlapping audio.
	earlyStart := 8000
	earlyBuf := make([]float64, earlyStart+need+158*SymSamp)
	copy(earlyBuf[earlyStart:], audio)
	rx := NewReceiver()
	feedThrough(rx, earlyBuf[:earlyStart+need])
	if rx.copyAlignmentRejects(longResult(earlyStart, pay)) {
		t.Fatal("true long alignment near sample 0 was rejected")
	}
	if earlyStart-158*SymSamp >= 0 {
		t.Fatal("expected a negative shifted start for the early true frame")
	}
	negGhost := earlyStart + 158*SymSamp
	rx = NewReceiver()
	feedThrough(rx, earlyBuf[:negGhost+need])
	if !rx.copyAlignmentRejects(longResult(negGhost, pay)) {
		t.Fatalf("ghost at %d with negative shift back to %d was kept", negGhost, earlyStart)
	}
}

func TestCopyAlignmentKeepsWeakRealFrames(t *testing.T) {
	maxAdv := -1.0
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		seeds := []int64{1, 2, 3, 4, 5, 6, 8, 9}
		if length == LengthLong {
			seeds = []int64{1, 2, 7, 9, 12, 17, 24, 26}
		}
		for _, seed := range seeds {
			lead := 1008
			pad := 160 * SymSamp
			buf := make([]float64, lead+len(audio)+pad)
			copy(buf[lead:], audio)
			rng := rand.New(rand.NewSource(seed))
			addAWGN2500(buf, -15, rng)
			res, err := DecodeAt(buf, Detection{Length: length, Start: lead, FreqHz: 0})
			if err != nil || !bitsEqual(res.Payload, pay) {
				t.Fatalf("%s seed %d: real frame did not decode: %v", length, seed, err)
			}
			if copyAlignmentRejectsAt(buf, res.Start, res.FreqHz, length, res.Payload) {
				adv, _ := copyAlignmentAdvantage(buf, res.Start, res.FreqHz, length, res.Payload)
				t.Fatalf("%s seed %d: alignment check dropped a real decode, advantage %.4f", length, seed, adv)
			}
			adv, ok := copyAlignmentAdvantage(buf, res.Start, res.FreqHz, length, res.Payload)
			if ok && adv > maxAdv {
				maxAdv = adv
			}
		}
	}
	t.Logf("largest copy-alignment advantage on real -15 dB frames: %.4f", maxAdv)
}

func TestCancelSuppressedWhenFrameReported(t *testing.T) {
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for seed := int64(1); seed <= 40; seed++ {
			lead := 1008
			buf := concatLead(make([]float64, lead), audio)
			buf = buf[:lead+len(audio)]
			rng := rand.New(rand.NewSource(seed + int64(length)*50))
			addAWGN2500(buf, -8, rng)
			rx := NewReceiver()
			var candStart int
			sawArrive := false
			i := 0
			for i < len(buf) {
				j := i + 360
				if j > len(buf) {
					j = len(buf)
				}
				for _, e := range rx.Feed(buf[i:j]) {
					if e.Kind == EventArriving && !sawArrive {
						sawArrive = true
						candStart = e.Start
					}
				}
				i = j
			}
			if !sawArrive || candStart <= lead {
				continue
			}
			ev := rx.Flush()
			var frames, cancels int
			for _, e := range ev {
				if e.Kind == EventFrame && e.Length == length && bitsEqual(e.Result.Payload, pay) {
					frames++
				}
				if e.Kind == EventCancelled && absInt(e.Start-candStart) <= sameFrameSamples {
					cancels++
				}
			}
			// The frame may already have been emitted during Feed.
			if frames == 0 {
				// Flush is the only remaining chance; if Feed already reported it,
				// check heard state instead.
				for _, h := range rx.heard {
					if h.length == length && absInt(h.start-lead) <= 4 {
						frames++
					}
				}
			}
			if frames == 0 {
				continue
			}
			if cancels != 0 {
				t.Fatalf("%s seed %d: candidate start %d frame start %d cancelled after the frame was reported", length, seed, candStart, lead)
			}
			found = true
			t.Logf("%s seed %d: late candidate start %d, frame kept, no cancel", length, seed, candStart)
			break
		}
		if !found {
			t.Fatalf("%s: no noisy clip ended with a late candidate start", length)
		}
	}
}
