package fskctrl

import (
	"math"
	"math/rand"
	"sync"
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
	tones := append([]int(nil), ch.Tones...)
	for i := 124; i < 148; i++ {
		tones[i] = 0
		if longSyncMiddle[i-124] == 0 {
			tones[i] = 8
		}
	}
	audio := ModulateTones(tones, 0)
	rng := rand.New(rand.NewSource(13))
	for i := 4 * SymSamp; i < 24*SymSamp; i++ {
		audio[i] = rng.NormFloat64() * 0.05
	}
	lead := 640
	buf := concatLead(make([]float64, lead), audio)
	if _, err := DecodeAt(buf, Detection{Length: LengthLong, Start: lead, FreqHz: 0}); err != nil {
		t.Fatalf("damaged long frame should still decode at the true start: %v", err)
	}
	rx := NewReceiver()
	ev := feedStream(rx, buf, []int{360})
	var frames, cancels, arrives int
	for _, e := range ev {
		near := absInt(e.Start-lead) <= sameFrameSamples
		if e.Kind == EventArriving && near {
			arrives++
		}
		if e.Kind == EventCancelled && near {
			cancels++
		}
		if e.Kind == EventFrame && e.Length == LengthLong && bitsEqual(e.Result.Payload, pay) {
			frames++
		}
	}
	if arrives == 0 || cancels == 0 || frames != 1 {
		t.Fatalf("cancelled-but-found: arrive=%d cancel=%d frame=%d events=%+v", arrives, cancels, frames, ev)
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
		rx.loadSamples(buf)
		if _, ok := rx.timedSearchOnly(length); ok {
			t.Fatalf("%s: streaming timed search reported a frame outside the window", length)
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

func TestConcurrentDecode(t *testing.T) {
	audio, err := Modulate(LengthShort, goldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errc := make(chan string, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got := Decode(audio)
			if len(got) == 0 || !bitsEqual(got[0].Payload, goldenShortPayload()) {
				errc <- "concurrent decode failed"
			}
			if _, err := DecodeAt(audio, Detection{Length: LengthShort, Start: 0}); err != nil {
				errc <- err.Error()
			}
		}()
	}
	wg.Wait()
	close(errc)
	for msg := range errc {
		t.Fatal(msg)
	}
}

func TestSNRCleanAndHighAWGN(t *testing.T) {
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
		if err != nil {
			t.Fatal(err)
		}
		if res.SNRDB <= 40 {
			t.Fatalf("%s clean SNR %.2f, want > 40", length, res.SNRDB)
		}
		for _, snr := range []float64{21, 25} {
			rng := rand.New(rand.NewSource(int64(snr) + int64(length)*31))
			noisy := append([]float64(nil), audio...)
			addAWGN2500(noisy, snr, rng)
			got, err := DecodeAt(noisy, Detection{Length: length, Start: 0})
			if err != nil {
				t.Fatalf("%s SNR %.0f: %v", length, snr, err)
			}
			if math.Abs(got.SNRDB-snr) > 2 {
				t.Fatalf("%s SNR %.0f estimate %.2f", length, snr, got.SNRDB)
			}
		}
	}
}

func TestFlushReportsFrameAtEnd(t *testing.T) {
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		lead := 96
		buf := append(make([]float64, lead), audio...)
		buf = append(buf, make([]float64, 4)...)
		rx := NewReceiver()
		rx.Feed(buf)
		found := false
		for _, e := range rx.Flush() {
			if e.Kind == EventFrame && e.Length == length && bitsEqual(e.Result.Payload, pay) {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: Flush missed a frame ending near the stream end", length)
		}

		// Damage the start group so no early notice is raised, but the frame still decodes.
		damaged := append([]float64(nil), audio...)
		rng := rand.New(rand.NewSource(21))
		for i := 8 * SymSamp; i < 24*SymSamp; i++ {
			damaged[i] = rng.NormFloat64() * 0.05
		}
		buf = append(make([]float64, lead), damaged...)
		if _, err := DecodeAt(buf, Detection{Length: length, Start: lead}); err != nil {
			t.Fatalf("%s damaged start still needs to decode: %v", length, err)
		}
		rx = NewReceiver()
		rx.Feed(buf)
		found = false
		arrive := false
		for _, e := range append([]Event{}, rx.Flush()...) {
			if e.Kind == EventArriving {
				arrive = true
			}
			if e.Kind == EventFrame && bitsEqual(e.Result.Payload, pay) {
				found = true
			}
		}
		if arrive {
			t.Fatalf("%s: damaged start should not raise an early notice", length)
		}
		if !found {
			t.Fatalf("%s: Flush missed a frame with no early notice", length)
		}
	}
}

func TestFlushRunsPendingTimedSearch(t *testing.T) {
	audio, err := Modulate(LengthShort, goldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	trueStart := 8000
	buf := append(make([]float64, trueStart), audio...)
	rx := NewReceiver()
	rx.ArmTimedReply(trueStart)
	rx.Feed(buf)
	if !rx.timed.active {
		t.Fatal("timed search should still be pending before Flush")
	}
	found := false
	for _, e := range rx.Flush() {
		if e.Kind == EventFrame && bitsEqual(e.Result.Payload, goldenShortPayload()) {
			found = true
		}
	}
	if !found {
		t.Fatal("Flush did not run the pending timed search")
	}
}

func TestEventHistoryTrimmedByAge(t *testing.T) {
	rx := NewReceiver()
	rx.nfed = rxRetainSamples + 5000
	for i := 0; i < 200; i++ {
		rx.heard = append(rx.heard, heardFrame{start: i * 10})
		rx.arriving = append(rx.arriving, heardFrame{start: i * 10})
		rx.cancels = append(rx.cancels, heardFrame{start: i * 10})
	}
	rx.trimHeard()
	if len(rx.heard) > 8 || len(rx.arriving) > 8 || len(rx.cancels) > 8 {
		t.Fatalf("history not trimmed: heard=%d arriving=%d cancels=%d", len(rx.heard), len(rx.arriving), len(rx.cancels))
	}
}

func TestCleanFrameSingleNotice(t *testing.T) {
	for _, tc := range []struct {
		length Length
		pay    []byte
	}{
		{LengthShort, goldenShortPayload()},
		{LengthLong, goldenLongPayload()},
	} {
		audio, err := Modulate(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		rx := NewReceiver()
		n := 0
		for _, e := range feedStream(rx, concatLead(make([]float64, 800), audio), []int{360}) {
			if e.Kind == EventArriving {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("%s raised %d notices, want 1", tc.length, n)
		}
	}
}

func TestStrongerFrameAfterWeakFalseStart(t *testing.T) {
	longPay := goldenLongPayload()
	ch, err := EncodeChain(LengthLong, longPay)
	if err != nil {
		t.Fatal(err)
	}
	weak := ModulateTones(ch.Tones[:24], 0)
	rng := rand.New(rand.NewSource(4))
	for i := 5 * SymSamp; i < len(weak); i++ {
		weak[i] = rng.NormFloat64() * 0.05
	}
	short, err := Modulate(LengthShort, goldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	var buf []float64
	buf = append(buf, make([]float64, 640)...)
	buf = append(buf, weak...)
	buf = append(buf, make([]float64, 2000)...)
	realStart := len(buf)
	buf = append(buf, short...)
	buf = append(buf, make([]float64, 800)...)
	rx := NewReceiver()
	ev := feedStream(rx, buf, []int{360})
	weakNotice, strongNotice, frame := false, false, false
	for _, e := range ev {
		if e.Kind == EventArriving && absInt(e.Start-640) < 2000 {
			weakNotice = true
		}
		if e.Kind == EventArriving && absInt(e.Start-realStart) <= 4 {
			strongNotice = true
		}
		if e.Kind == EventFrame && bitsEqual(e.Result.Payload, goldenShortPayload()) {
			frame = true
		}
	}
	if !weakNotice {
		t.Fatal("weak false start did not raise a notice")
	}
	if !strongNotice {
		t.Fatalf("stronger frame after a weak false start got no notice: %+v", ev)
	}
	if !frame {
		t.Fatal("stronger frame was not decoded")
	}
}
