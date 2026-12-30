package fskctrl

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

func feedStream(rx *Receiver, samples []float64, chunks []int) []Event {
	var out []Event
	i := 0
	ci := 0
	for i < len(samples) {
		n := chunks[ci%len(chunks)]
		ci++
		if n < 1 {
			n = 1
		}
		j := i + n
		if j > len(samples) {
			j = len(samples)
		}
		out = append(out, rx.Feed(samples[i:j])...)
		i = j
	}
	out = append(out, rx.Flush()...)
	return out
}

func frameEvents(ev []Event) []Event {
	var out []Event
	for _, e := range ev {
		if e.Kind == EventFrame {
			out = append(out, e)
		}
	}
	return out
}

func TestStreamingEqualsBatch(t *testing.T) {
	cases := []struct {
		length Length
		pay    []byte
		lead   int
	}{
		{LengthShort, goldenShortPayload(), 1008},
		{LengthLong, goldenLongPayload(), 1040},
	}
	chunkings := [][]int{{360}, {1, 127, 360, 1000}}
	for _, tc := range cases {
		audio, err := Modulate(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		buf := concatLead(make([]float64, tc.lead), audio)
		want := Decode(buf)
		if len(want) == 0 {
			t.Fatalf("%s: batch decode found nothing", tc.length)
		}
		for _, chunks := range chunkings {
			rx := NewReceiver()
			got := frameEvents(feedStream(rx, buf, chunks))
			if len(got) != len(want) {
				t.Fatalf("%s chunks %v: streaming %d frames, batch %d", tc.length, chunks, len(got), len(want))
			}
			for i := range want {
				if got[i].Length != want[i].Length || !bitsEqual(got[i].Result.Payload, want[i].Payload) {
					t.Fatalf("%s chunks %v: frame %d mismatch", tc.length, chunks, i)
				}
				if absInt(got[i].Start-want[i].Start) > 2 {
					t.Fatalf("%s chunks %v: start %d vs batch %d", tc.length, chunks, got[i].Start, want[i].Start)
				}
			}
		}
	}
}

func TestEarlyNoticeBeforeFrame(t *testing.T) {
	for _, tc := range []struct {
		length Length
		pay    []byte
		lead   int
	}{
		{LengthShort, goldenShortPayload(), 1008},
		{LengthLong, goldenLongPayload(), 1040},
	} {
		audio, err := Modulate(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		buf := concatLead(make([]float64, tc.lead), audio)
		rx := NewReceiver()
		var sawArrive, sawFrame bool
		var arrive Event
		i := 0
		for i < len(buf) {
			j := i + 360
			if j > len(buf) {
				j = len(buf)
			}
			for _, e := range rx.Feed(buf[i:j]) {
				if e.Kind == EventArriving && !sawArrive {
					sawArrive = true
					arrive = e
					if sawFrame {
						t.Fatal("arriving after frame")
					}
				}
				if e.Kind == EventFrame {
					sawFrame = true
				}
			}
			i = j
		}
		for _, e := range rx.Flush() {
			if e.Kind == EventFrame {
				sawFrame = true
			}
		}
		if !sawArrive || !sawFrame {
			t.Fatalf("%s: arriving=%v frame=%v", tc.length, sawArrive, sawFrame)
		}
		if arrive.Length != tc.length {
			t.Fatalf("%s: arriving length %s", tc.length, arrive.Length)
		}
		if absInt(arrive.Start-tc.lead) > 2 {
			t.Fatalf("%s: arriving start %d want %d", tc.length, arrive.Start, tc.lead)
		}
		if absInt(arrive.ExpectedEnd-(tc.lead+tc.length.Samples())) > 2 {
			t.Fatalf("%s: ExpectedEnd %d", tc.length, arrive.ExpectedEnd)
		}
	}
}

func TestArrivingThenCancelled(t *testing.T) {
	ch, err := EncodeChain(LengthShort, goldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	startOnly := ModulateTones(ch.Tones[:24], 0)
	rng := rand.New(rand.NewSource(3))
	noise := make([]float64, ShortSamples)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.05
	}
	buf := concatLead(make([]float64, 800), append(startOnly, noise...))
	rx := NewReceiver()
	ev := feedStream(rx, buf, []int{360})
	var arrive, cancel, frame int
	for _, e := range ev {
		switch e.Kind {
		case EventArriving:
			arrive++
		case EventCancelled:
			cancel++
		case EventFrame:
			frame++
		}
	}
	if arrive == 0 || cancel == 0 || frame != 0 {
		t.Fatalf("arrive=%d cancel=%d frame=%d events=%+v", arrive, cancel, frame, ev)
	}
}

func TestCancelledLongStillFound(t *testing.T) {
	pay := goldenLongPayload()
	ch, err := EncodeChain(LengthLong, pay)
	if err != nil {
		t.Fatal(err)
	}
	audio := ModulateTones(ch.Tones, 0)
	// Wipe the middle sync group so the checkpoint cancels, but leave data
	// and the other sync groups intact enough for a full-frame decode.
	mid0 := 124 * SymSamp
	mid1 := 148 * SymSamp
	rng := rand.New(rand.NewSource(9))
	for i := mid0; i < mid1; i++ {
		audio[i] = rng.NormFloat64() * 0.02
	}
	lead := 640
	buf := concatLead(make([]float64, lead), audio)
	batch, err := DecodeAt(buf, Detection{Length: LengthLong, Start: lead, FreqHz: 0})
	if err != nil {
		t.Fatalf("damaged long frame should still decode at the true start: %v", err)
	}
	rx := NewReceiver()
	ev := feedStream(rx, buf, []int{360})
	var frames, cancels int
	for _, e := range ev {
		if e.Kind == EventFrame && e.Length == LengthLong && bitsEqual(e.Result.Payload, pay) {
			frames++
		}
		if e.Kind == EventCancelled {
			cancels++
		}
	}
	if frames != 1 {
		t.Fatalf("cancelled-but-found: frames=%d cancels=%d batchStart=%d events=%d", frames, cancels, batch.Start, len(ev))
	}
}

func TestStreamingNoDuplicates(t *testing.T) {
	short, err := Modulate(LengthShort, goldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	long, err := Modulate(LengthLong, goldenLongPayload())
	if err != nil {
		t.Fatal(err)
	}
	gap := make([]float64, 2400)
	var buf []float64
	buf = append(buf, make([]float64, 500)...)
	buf = append(buf, short...)
	buf = append(buf, gap...)
	buf = append(buf, long...)
	buf = append(buf, gap...)
	buf = append(buf, short...)
	buf = append(buf, make([]float64, 800)...)
	for _, chunk := range []int{1, 360, 4096} {
		rx := NewReceiver()
		ev := feedStream(rx, buf, []int{chunk})
		frames := frameEvents(ev)
		if len(frames) != 3 {
			t.Fatalf("chunk %d: got %d frames", chunk, len(frames))
		}
		arr := map[int]int{}
		can := map[int]int{}
		for _, e := range ev {
			key := e.Start / sameFrameSamples
			if e.Kind == EventArriving {
				arr[key]++
				if arr[key] > 1 {
					t.Fatalf("chunk %d: duplicate arriving near %d", chunk, e.Start)
				}
			}
			if e.Kind == EventCancelled {
				can[key]++
				if can[key] > 1 {
					t.Fatalf("chunk %d: duplicate cancel near %d", chunk, e.Start)
				}
			}
		}
	}
}

func TestTimedReplyStreaming(t *testing.T) {
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		trueStart := 8000
		buf := concatLead(make([]float64, trueStart), audio)
		for _, delta := range []int{int(0.3 * float64(SampleRate)), -int(0.3 * float64(SampleRate))} {
			rx := NewReceiver()
			rx.ArmTimedReply(trueStart + delta)
			ev := feedStream(rx, buf, []int{360})
			frames := frameEvents(ev)
			ok := false
			for _, e := range frames {
				if e.Length == length && bitsEqual(e.Result.Payload, pay) && absInt(e.Start-trueStart) <= 2 {
					ok = true
				}
			}
			if !ok {
				t.Fatalf("%s delta %d: timed frames %+v", length, delta, frames)
			}
		}
		rx := NewReceiver()
		rx.ArmTimedReply(trueStart - int(0.7*float64(SampleRate)))
		// Idle detection may still find the frame; timed search must not be
		// the reason if the start is outside ±0.5 s. Disarm idle by checking
		// SearchTimed separately; here we only require no crash and that a
		// reported timed-window miss does not invent a wrong start.
		_ = feedStream(rx, buf, []int{360})
		if _, err := SearchTimed(buf, length, trueStart-int(0.7*float64(SampleRate))); err == nil {
			t.Fatalf("%s: timed search reported a frame outside the window", length)
		}
	}
}

func TestStreamingNoiseNoFrame(t *testing.T) {
	rng := rand.New(rand.NewSource(99))
	noise := make([]float64, 12*SampleRate)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.2
	}
	rx := NewReceiver()
	ev := feedStream(rx, noise, []int{360})
	frames := frameEvents(ev)
	arr := 0
	for _, e := range ev {
		if e.Kind == EventArriving {
			arr++
		}
	}
	t.Logf("12 s noise: EventArriving=%d EventFrame=%d", arr, len(frames))
	if len(frames) != 0 {
		t.Fatalf("noise produced frames: %+v", frames)
	}
}

func TestStreamingNoisyDecodeMinus15(t *testing.T) {
	cases := []struct {
		length Length
		pay    []byte
		seed   int64
		lead   int
	}{
		{LengthShort, goldenShortPayload(), 101, 1008},
		{LengthLong, goldenLongPayload(), 202, 1040},
	}
	for _, tc := range cases {
		audio, err := Modulate(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		buf := concatLead(make([]float64, tc.lead), audio)
		rng := rand.New(rand.NewSource(tc.seed))
		addAWGN2500(buf, -15, rng)
		rx := NewReceiver()
		frames := frameEvents(feedStream(rx, buf, []int{360}))
		ok := false
		for _, e := range frames {
			if e.Length == tc.length && bitsEqual(e.Result.Payload, tc.pay) {
				ok = true
			}
		}
		if !ok {
			t.Fatalf("%s -15 dB streaming decode failed, frames=%d batch=%d", tc.length, len(frames), len(Decode(buf)))
		}
	}
}

func TestSNRFixedSeeds(t *testing.T) {
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		for _, snr := range []float64{10, 0, -12} {
			rng := rand.New(rand.NewSource(int64(snr+20) + int64(length)*17))
			noisy := append([]float64(nil), audio...)
			addAWGN2500(noisy, snr, rng)
			res, err := DecodeAt(noisy, Detection{Length: length, Start: 0})
			if err != nil {
				dets := Detect(noisy)
				if len(dets) == 0 {
					t.Fatalf("%s SNR %.0f: not detected", length, snr)
				}
				res, err = DecodeAt(noisy, dets[0])
				if err != nil {
					t.Fatalf("%s SNR %.0f: %v", length, snr, err)
				}
			}
			if !res.SNRValid {
				t.Fatalf("%s SNR %.0f: SNRValid false", length, snr)
			}
			if math.Abs(res.SNRDB-snr) > 3 {
				t.Fatalf("%s SNR %.0f: estimate %.2f", length, snr, res.SNRDB)
			}
		}
	}
}

func TestSNRValidNearZero(t *testing.T) {
	audio, err := Modulate(LengthShort, goldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(44))
	addAWGN2500(audio, 0, rng)
	res, err := DecodeAt(audio, Detection{Length: LengthShort, Start: 0})
	if err != nil {
		t.Fatal(err)
	}
	if !res.SNRValid {
		t.Fatal("SNRValid should be true even near 0 dB")
	}
}

func TestLLRWeightingsRoundTrip(t *testing.T) {
	defer func() { decodeWeighting = llrOld }()
	if decodeWeighting != llrOld {
		t.Fatal("default weighting is not the original normalized energies")
	}
	for _, w := range []llrWeighting{llrOld, llrRaw, llrHybrid} {
		decodeWeighting = w
		for _, length := range []Length{LengthShort, LengthLong} {
			pay := goldenShortPayload()
			if length == LengthLong {
				pay = goldenLongPayload()
			}
			audio, err := Modulate(length, pay)
			if err != nil {
				t.Fatal(err)
			}
			res, err := DecodeAt(audio, Detection{Length: length, Start: 0})
			if err != nil || !bitsEqual(res.Payload, pay) {
				t.Fatalf("weight %d %s clean: %v", w, length, err)
			}
			rng := rand.New(rand.NewSource(8 + int64(w)))
			noisy := append([]float64(nil), audio...)
			addAWGN2500(noisy, -8, rng)
			res, err = DecodeAt(noisy, Detection{Length: length, Start: 0})
			if err != nil || !bitsEqual(res.Payload, pay) {
				t.Fatalf("weight %d %s -8 dB: %v", w, length, err)
			}
		}
	}
}

func TestHybridSoftBitsClipped(t *testing.T) {
	raw := make([][NTones]float64, ShortTotalSyms)
	for s := range raw {
		for k := 0; k < NTones; k++ {
			raw[s][k] = 1
		}
		raw[s][0] = 4
	}
	for k := 0; k < NTones; k++ {
		raw[30][k] = 1
	}
	raw[30][3] = 1e6
	decodeWeighting = llrHybrid
	defer func() { decodeWeighting = llrOld }()
	soft := dataSoftFromRaw(LengthShort, raw)
	for i, v := range soft {
		if v > hybridClip+1e-9 || v < -hybridClip-1e-9 {
			t.Fatalf("soft bit %d = %g exceeds clip", i, v)
		}
	}
}

func TestReceiverBoundedMemory(t *testing.T) {
	rx := NewReceiver()
	sampleCap := rx.sampleCap()
	specCap := rx.specCap()
	chunk := make([]float64, 360)
	rng := rand.New(rand.NewSource(1))
	n := 120 * SampleRate
	for i := 0; i < n; i += len(chunk) {
		for j := range chunk {
			chunk[j] = rng.NormFloat64() * 0.01
		}
		rx.Feed(chunk)
		if rx.sampleCap() != sampleCap || rx.specCap() != specCap {
			t.Fatalf("capacity grew: samples %d spec %d", rx.sampleCap(), rx.specCap())
		}
	}
	bytes := sampleCap*8 + specCap*rx.bank.nCFO*NTones*4
	t.Logf("retained sample cap=%d spec cap=%d approx bytes=%d", sampleCap, specCap, bytes)
	if bytes > 16*1024*1024 {
		t.Fatalf("retained buffers %d bytes exceed 16 MB", bytes)
	}
}

func TestReceiverCPUTiming(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	idle := make([]float64, 2*SampleRate)
	for i := range idle {
		idle[i] = rng.NormFloat64() * 0.05
	}
	rx := NewReceiver()
	t0 := time.Now()
	var worst time.Duration
	for i := 0; i < len(idle); i += 360 {
		j := i + 360
		if j > len(idle) {
			j = len(idle)
		}
		t1 := time.Now()
		rx.Feed(idle[i:j])
		if d := time.Since(t1); d > worst {
			worst = d
		}
	}
	idleDur := time.Since(t0)
	idlePct := 100 * idleDur.Seconds() / 2

	audio, err := Modulate(LengthShort, goldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	rx = NewReceiver()
	t0 = time.Now()
	for i := 0; i < len(audio); i += 360 {
		j := i + 360
		if j > len(audio) {
			j = len(audio)
		}
		t1 := time.Now()
		rx.Feed(audio[i:j])
		if d := time.Since(t1); d > worst {
			worst = d
		}
	}
	trackDur := time.Since(t0)
	trackPct := 100 * trackDur.Seconds() / (float64(len(audio)) / float64(SampleRate))
	t.Logf("CPU idle %.2f%% of real time, tracking %.2f%%, worst Feed %s", idlePct, trackPct, worst)
}
