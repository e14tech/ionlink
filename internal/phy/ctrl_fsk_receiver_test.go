package phy

import (
	"math"
	"math/rand"
	"sync"
	"testing"
	"time"
)

func fskCtrlFeedStream(rx *FSKCtrlReceiver, samples []float64, chunks []int) []FSKCtrlEvent {
	var out []FSKCtrlEvent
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

func fskCtrlFrameEvents(ev []FSKCtrlEvent) []FSKCtrlEvent {
	var out []FSKCtrlEvent
	for _, e := range ev {
		if e.Kind == FSKCtrlEventFrame {
			out = append(out, e)
		}
	}
	return out
}

func TestFSKCtrlStreamingEqualsBatch(t *testing.T) {
	cases := []struct {
		length FSKCtrlLength
		pay    []byte
		lead   int
	}{
		{FSKCtrlLengthShort, fskCtrlGoldenShortPayload(), 1008},
		{FSKCtrlLengthLong, fskCtrlGoldenLongPayload(), 1040},
	}
	chunkings := [][]int{{360}, {1, 127, 360, 1000}}
	for _, tc := range cases {
		audio, err := ModulateFSKCtrl(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		buf := fskCtrlConcatLead(make([]float64, tc.lead), audio)
		want := DecodeFSKCtrl(buf)
		if len(want) == 0 {
			t.Fatalf("%s: batch decode found nothing", tc.length)
		}
		for _, chunks := range chunkings {
			rx := NewFSKCtrlReceiver()
			got := fskCtrlFrameEvents(fskCtrlFeedStream(rx, buf, chunks))
			if len(got) != len(want) {
				t.Fatalf("%s chunks %v: streaming %d frames, batch %d", tc.length, chunks, len(got), len(want))
			}
			for i := range want {
				if got[i].Length != want[i].Length || !fskCtrlBitsEqual(got[i].Result.Payload, want[i].Payload) {
					t.Fatalf("%s chunks %v: frame %d mismatch", tc.length, chunks, i)
				}
				if fskCtrlAbsInt(got[i].Start-want[i].Start) > 2 {
					t.Fatalf("%s chunks %v: start %d vs batch %d", tc.length, chunks, got[i].Start, want[i].Start)
				}
			}
		}
	}
}

func TestFSKCtrlEarlyNoticeBeforeFrame(t *testing.T) {
	for _, tc := range []struct {
		length FSKCtrlLength
		pay    []byte
		lead   int
	}{
		{FSKCtrlLengthShort, fskCtrlGoldenShortPayload(), 1008},
		{FSKCtrlLengthLong, fskCtrlGoldenLongPayload(), 1040},
	} {
		audio, err := ModulateFSKCtrl(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		buf := fskCtrlConcatLead(make([]float64, tc.lead), audio)
		rx := NewFSKCtrlReceiver()
		var sawArrive, sawFrame bool
		var arrive FSKCtrlEvent
		i := 0
		for i < len(buf) {
			j := i + 360
			if j > len(buf) {
				j = len(buf)
			}
			for _, e := range rx.Feed(buf[i:j]) {
				if e.Kind == FSKCtrlEventArriving && !sawArrive {
					sawArrive = true
					arrive = e
					if sawFrame {
						t.Fatal("arriving after frame")
					}
				}
				if e.Kind == FSKCtrlEventFrame {
					sawFrame = true
				}
			}
			i = j
		}
		for _, e := range rx.Flush() {
			if e.Kind == FSKCtrlEventFrame {
				sawFrame = true
			}
		}
		if !sawArrive || !sawFrame {
			t.Fatalf("%s: arriving=%v frame=%v", tc.length, sawArrive, sawFrame)
		}
		if arrive.Length != tc.length {
			t.Fatalf("%s: arriving length %s", tc.length, arrive.Length)
		}
		if fskCtrlAbsInt(arrive.Start-tc.lead) > 2 {
			t.Fatalf("%s: arriving start %d want %d", tc.length, arrive.Start, tc.lead)
		}
		if fskCtrlAbsInt(arrive.ExpectedEnd-(tc.lead+tc.length.Samples())) > 2 {
			t.Fatalf("%s: ExpectedEnd %d", tc.length, arrive.ExpectedEnd)
		}
	}
}

func TestFSKCtrlArrivingThenCancelled(t *testing.T) {
	ch, err := fskCtrlEncodeChain(FSKCtrlLengthShort, fskCtrlGoldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	startOnly := fskCtrlModulateTones(ch.Tones[:24], 0)
	rng := rand.New(rand.NewSource(3))
	noise := make([]float64, FSKCtrlShortSamples)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.05
	}
	buf := fskCtrlConcatLead(make([]float64, 800), append(startOnly, noise...))
	rx := NewFSKCtrlReceiver()
	ev := fskCtrlFeedStream(rx, buf, []int{360})
	var arrive, cancel, frame int
	for _, e := range ev {
		switch e.Kind {
		case FSKCtrlEventArriving:
			arrive++
		case FSKCtrlEventCancelled:
			cancel++
		case FSKCtrlEventFrame:
			frame++
		}
	}
	if arrive == 0 || cancel == 0 || frame != 0 {
		t.Fatalf("arrive=%d cancel=%d frame=%d events=%+v", arrive, cancel, frame, ev)
	}
}

func TestFSKCtrlCancelledLongStillFound(t *testing.T) {
	pay := fskCtrlGoldenLongPayload()
	ch, err := fskCtrlEncodeChain(FSKCtrlLengthLong, pay)
	if err != nil {
		t.Fatal(err)
	}
	tones := append([]int(nil), ch.Tones...)
	for i := 124; i < 148; i++ {
		tones[i] = 0
		if fskCtrlLongSyncMiddle[i-124] == 0 {
			tones[i] = 8
		}
	}
	audio := fskCtrlModulateTones(tones, 0)
	rng := rand.New(rand.NewSource(13))
	for i := 4 * fskCtrlSymSamp; i < 24*fskCtrlSymSamp; i++ {
		audio[i] = rng.NormFloat64() * 0.05
	}
	lead := 640
	buf := fskCtrlConcatLead(make([]float64, lead), audio)
	if _, err := DecodeAtFSKCtrl(buf, FSKCtrlDetection{Length: FSKCtrlLengthLong, Start: lead, FreqHz: 0}); err != nil {
		t.Fatalf("damaged long frame should still decode at the true start: %v", err)
	}
	rx := NewFSKCtrlReceiver()
	ev := fskCtrlFeedStream(rx, buf, []int{360})
	var frames, cancels, arrives int
	for _, e := range ev {
		near := fskCtrlAbsInt(e.Start-lead) <= fskCtrlSameFrameSamples
		if e.Kind == FSKCtrlEventArriving && near {
			arrives++
		}
		if e.Kind == FSKCtrlEventCancelled && near {
			cancels++
		}
		if e.Kind == FSKCtrlEventFrame && e.Length == FSKCtrlLengthLong && fskCtrlBitsEqual(e.Result.Payload, pay) {
			frames++
		}
	}
	if arrives == 0 || cancels == 0 || frames != 1 {
		t.Fatalf("cancelled-but-found: arrive=%d cancel=%d frame=%d events=%+v", arrives, cancels, frames, ev)
	}
}

func TestFSKCtrlStreamingNoDuplicates(t *testing.T) {
	short, err := ModulateFSKCtrl(FSKCtrlLengthShort, fskCtrlGoldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	long, err := ModulateFSKCtrl(FSKCtrlLengthLong, fskCtrlGoldenLongPayload())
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
		rx := NewFSKCtrlReceiver()
		ev := fskCtrlFeedStream(rx, buf, []int{chunk})
		frames := fskCtrlFrameEvents(ev)
		if len(frames) != 3 {
			t.Fatalf("chunk %d: got %d frames", chunk, len(frames))
		}
		arr := map[int]int{}
		can := map[int]int{}
		for _, e := range ev {
			key := e.Start / fskCtrlSameFrameSamples
			if e.Kind == FSKCtrlEventArriving {
				arr[key]++
				if arr[key] > 1 {
					t.Fatalf("chunk %d: duplicate arriving near %d", chunk, e.Start)
				}
			}
			if e.Kind == FSKCtrlEventCancelled {
				can[key]++
				if can[key] > 1 {
					t.Fatalf("chunk %d: duplicate cancel near %d", chunk, e.Start)
				}
			}
		}
	}
}

func TestFSKCtrlTimedReplyStreaming(t *testing.T) {
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		trueStart := 8000
		buf := fskCtrlConcatLead(make([]float64, trueStart), audio)
		for _, delta := range []int{int(0.3 * float64(fskCtrlSampleRate)), -int(0.3 * float64(fskCtrlSampleRate))} {
			rx := NewFSKCtrlReceiver()
			rx.ArmTimedReply(trueStart + delta)
			ev := fskCtrlFeedStream(rx, buf, []int{360})
			frames := fskCtrlFrameEvents(ev)
			ok := false
			for _, e := range frames {
				if e.Length == length && fskCtrlBitsEqual(e.Result.Payload, pay) && fskCtrlAbsInt(e.Start-trueStart) <= 2 {
					ok = true
				}
			}
			if !ok {
				t.Fatalf("%s delta %d: timed frames %+v", length, delta, frames)
			}
		}
		rx := NewFSKCtrlReceiver()
		rx.ArmTimedReply(trueStart - int(0.7*float64(fskCtrlSampleRate)))
		rx.loadSamples(buf)
		if _, ok := rx.timedSearchOnly(length); ok {
			t.Fatalf("%s: streaming timed search reported a frame outside the window", length)
		}
	}
}

func TestFSKCtrlStreamingNoiseNoFrame(t *testing.T) {
	rng := rand.New(rand.NewSource(99))
	noise := make([]float64, 12*fskCtrlSampleRate)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.2
	}
	rx := NewFSKCtrlReceiver()
	ev := fskCtrlFeedStream(rx, noise, []int{360})
	frames := fskCtrlFrameEvents(ev)
	arr := 0
	for _, e := range ev {
		if e.Kind == FSKCtrlEventArriving {
			arr++
		}
	}
	t.Logf("12 s noise: EventArriving=%d EventFrame=%d", arr, len(frames))
	if len(frames) != 0 {
		t.Fatalf("noise produced frames: %+v", frames)
	}
}

func TestFSKCtrlStreamingNoisyDecodeMinus15(t *testing.T) {
	cases := []struct {
		length FSKCtrlLength
		pay    []byte
		seed   int64
		lead   int
	}{
		{FSKCtrlLengthShort, fskCtrlGoldenShortPayload(), 101, 1008},
		{FSKCtrlLengthLong, fskCtrlGoldenLongPayload(), 202, 1040},
	}
	for _, tc := range cases {
		audio, err := ModulateFSKCtrl(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		buf := fskCtrlConcatLead(make([]float64, tc.lead), audio)
		rng := rand.New(rand.NewSource(tc.seed))
		fskCtrlAddAWGN2500(buf, -15, rng)
		rx := NewFSKCtrlReceiver()
		frames := fskCtrlFrameEvents(fskCtrlFeedStream(rx, buf, []int{360}))
		ok := false
		for _, e := range frames {
			if e.Length == tc.length && fskCtrlBitsEqual(e.Result.Payload, tc.pay) {
				ok = true
			}
		}
		if !ok {
			t.Fatalf("%s -15 dB streaming decode failed, frames=%d batch=%d", tc.length, len(frames), len(DecodeFSKCtrl(buf)))
		}
	}
}

func TestFSKCtrlSNRFixedSeeds(t *testing.T) {
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		for _, snr := range []float64{10, 0, -12} {
			rng := rand.New(rand.NewSource(int64(snr+20) + int64(length)*17))
			noisy := append([]float64(nil), audio...)
			fskCtrlAddAWGN2500(noisy, snr, rng)
			res, err := DecodeAtFSKCtrl(noisy, FSKCtrlDetection{Length: length, Start: 0})
			if err != nil {
				dets := DetectFSKCtrl(noisy)
				if len(dets) == 0 {
					t.Fatalf("%s SNR %.0f: not detected", length, snr)
				}
				res, err = DecodeAtFSKCtrl(noisy, dets[0])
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

func TestFSKCtrlSNRValidNearZero(t *testing.T) {
	audio, err := ModulateFSKCtrl(FSKCtrlLengthShort, fskCtrlGoldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(44))
	fskCtrlAddAWGN2500(audio, 0, rng)
	res, err := DecodeAtFSKCtrl(audio, FSKCtrlDetection{Length: FSKCtrlLengthShort, Start: 0})
	if err != nil {
		t.Fatal(err)
	}
	if !res.SNRValid {
		t.Fatal("SNRValid should be true even near 0 dB")
	}
	if math.Abs(res.SNRDB) > 3 {
		t.Fatalf("near-zero SNR estimate %.2f", res.SNRDB)
	}
	_, valid := fskCtrlEstimateSNR(FSKCtrlLengthShort, nil, nil)
	if valid {
		t.Fatal("SNRValid should be false when the estimate was not computed")
	}
	zero := FSKCtrlDetection{}
	if zero.SNRValid {
		t.Fatal("zero detection must report SNRValid false")
	}
}

func TestFSKCtrlLLRWeightingsRoundTrip(t *testing.T) {
	for _, w := range []fskCtrlLlrWeighting{fskCtrlLlrOld, fskCtrlLlrRaw, fskCtrlLlrHybrid} {
		for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
			pay := fskCtrlGoldenShortPayload()
			if length == FSKCtrlLengthLong {
				pay = fskCtrlGoldenLongPayload()
			}
			audio, err := ModulateFSKCtrl(length, pay)
			if err != nil {
				t.Fatal(err)
			}
			res, err := fskCtrlDecodeAtWeighting(audio, FSKCtrlDetection{Length: length, Start: 0}, w)
			if err != nil || !fskCtrlBitsEqual(res.Payload, pay) {
				t.Fatalf("weight %d %s clean: %v", w, length, err)
			}
			rng := rand.New(rand.NewSource(8 + int64(w)))
			noisy := append([]float64(nil), audio...)
			fskCtrlAddAWGN2500(noisy, -8, rng)
			res, err = fskCtrlDecodeAtWeighting(noisy, FSKCtrlDetection{Length: length, Start: 0}, w)
			if err != nil || !fskCtrlBitsEqual(res.Payload, pay) {
				t.Fatalf("weight %d %s -8 dB: %v", w, length, err)
			}
		}
	}
	// Production decode stays on the original normalized energies.
	pay := fskCtrlGoldenShortPayload()
	audio, err := ModulateFSKCtrl(FSKCtrlLengthShort, pay)
	if err != nil {
		t.Fatal(err)
	}
	res, err := DecodeAtFSKCtrl(audio, FSKCtrlDetection{Length: FSKCtrlLengthShort, Start: 0})
	if err != nil || !fskCtrlBitsEqual(res.Payload, pay) {
		t.Fatalf("production decode: %v", err)
	}
}

func TestFSKCtrlHybridSoftBitsClipped(t *testing.T) {
	raw := make([][fskCtrlNTones]float64, fskCtrlShortTotalSyms)
	for s := range raw {
		for k := 0; k < fskCtrlNTones; k++ {
			raw[s][k] = 1
		}
		raw[s][0] = 4
	}
	for k := 0; k < fskCtrlNTones; k++ {
		raw[30][k] = 1
	}
	raw[30][3] = 1e6
	soft := fskCtrlDataSoftFromRawWeight(FSKCtrlLengthShort, raw, fskCtrlLlrHybrid)
	for i, v := range soft {
		if v > fskCtrlHybridClip+1e-9 || v < -fskCtrlHybridClip-1e-9 {
			t.Fatalf("soft bit %d = %g exceeds clip", i, v)
		}
	}
}

func TestFSKCtrlReceiverBoundedMemory(t *testing.T) {
	rx := NewFSKCtrlReceiver()
	sampleCap := rx.sampleCap()
	specCap := rx.specCap()
	chunk := make([]float64, 360)
	rng := rand.New(rand.NewSource(1))
	n := 120 * fskCtrlSampleRate
	for i := 0; i < n; i += len(chunk) {
		for j := range chunk {
			chunk[j] = rng.NormFloat64() * 0.01
		}
		rx.Feed(chunk)
		if rx.sampleCap() != sampleCap || rx.specCap() != specCap {
			t.Fatalf("capacity grew: samples %d spec %d", rx.sampleCap(), rx.specCap())
		}
	}
	bytes := sampleCap*8 + specCap*rx.bank.nCFO*fskCtrlNTones*4
	t.Logf("retained sample cap=%d spec cap=%d approx bytes=%d", sampleCap, specCap, bytes)
	if bytes > 16*1024*1024 {
		t.Fatalf("retained buffers %d bytes exceed 16 MB", bytes)
	}
}

func TestFSKCtrlReceiverCPUTiming(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	idle := make([]float64, 2*fskCtrlSampleRate)
	for i := range idle {
		idle[i] = rng.NormFloat64() * 0.05
	}
	rx := NewFSKCtrlReceiver()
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

	audio, err := ModulateFSKCtrl(FSKCtrlLengthShort, fskCtrlGoldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	rx = NewFSKCtrlReceiver()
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
	trackPct := 100 * trackDur.Seconds() / (float64(len(audio)) / float64(fskCtrlSampleRate))
	t.Logf("CPU idle %.2f%% of real time, tracking %.2f%%, worst Feed %s", idlePct, trackPct, worst)
}

func TestFSKCtrlConcurrentDecode(t *testing.T) {
	audio, err := ModulateFSKCtrl(FSKCtrlLengthShort, fskCtrlGoldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errc := make(chan string, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got := DecodeFSKCtrl(audio)
			if len(got) == 0 || !fskCtrlBitsEqual(got[0].Payload, fskCtrlGoldenShortPayload()) {
				errc <- "concurrent decode failed"
			}
			if _, err := DecodeAtFSKCtrl(audio, FSKCtrlDetection{Length: FSKCtrlLengthShort, Start: 0}); err != nil {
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

func TestFSKCtrlSNRCleanAndHighAWGN(t *testing.T) {
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		res, err := DecodeAtFSKCtrl(audio, FSKCtrlDetection{Length: length, Start: 0})
		if err != nil {
			t.Fatal(err)
		}
		if res.SNRDB <= 40 {
			t.Fatalf("%s clean SNR %.2f, want > 40", length, res.SNRDB)
		}
		for _, snr := range []float64{21, 25} {
			rng := rand.New(rand.NewSource(int64(snr) + int64(length)*31))
			noisy := append([]float64(nil), audio...)
			fskCtrlAddAWGN2500(noisy, snr, rng)
			got, err := DecodeAtFSKCtrl(noisy, FSKCtrlDetection{Length: length, Start: 0})
			if err != nil {
				t.Fatalf("%s SNR %.0f: %v", length, snr, err)
			}
			if math.Abs(got.SNRDB-snr) > 2 {
				t.Fatalf("%s SNR %.0f estimate %.2f", length, snr, got.SNRDB)
			}
		}
	}
}

func TestFSKCtrlFlushReportsFrameAtEnd(t *testing.T) {
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		lead := 96
		buf := append(make([]float64, lead), audio...)
		buf = append(buf, make([]float64, 4)...)
		rx := NewFSKCtrlReceiver()
		rx.Feed(buf)
		found := false
		for _, e := range rx.Flush() {
			if e.Kind == FSKCtrlEventFrame && e.Length == length && fskCtrlBitsEqual(e.Result.Payload, pay) {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: Flush missed a frame ending near the stream end", length)
		}

		// Damage the start group so no early notice is raised, but the frame still decodes.
		damaged := append([]float64(nil), audio...)
		rng := rand.New(rand.NewSource(21))
		for i := 8 * fskCtrlSymSamp; i < 24*fskCtrlSymSamp; i++ {
			damaged[i] = rng.NormFloat64() * 0.05
		}
		buf = append(make([]float64, lead), damaged...)
		if _, err := DecodeAtFSKCtrl(buf, FSKCtrlDetection{Length: length, Start: lead}); err != nil {
			t.Fatalf("%s damaged start still needs to decode: %v", length, err)
		}
		rx = NewFSKCtrlReceiver()
		rx.Feed(buf)
		found = false
		arrive := false
		for _, e := range append([]FSKCtrlEvent{}, rx.Flush()...) {
			if e.Kind == FSKCtrlEventArriving {
				arrive = true
			}
			if e.Kind == FSKCtrlEventFrame && fskCtrlBitsEqual(e.Result.Payload, pay) {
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

func TestFSKCtrlFlushRunsPendingTimedSearch(t *testing.T) {
	audio, err := ModulateFSKCtrl(FSKCtrlLengthShort, fskCtrlGoldenShortPayload())
	if err != nil {
		t.Fatal(err)
	}
	trueStart := 8000
	buf := append(make([]float64, trueStart), audio...)
	rx := NewFSKCtrlReceiver()
	rx.ArmTimedReply(trueStart)
	rx.Feed(buf)
	if !rx.timed.active {
		t.Fatal("timed search should still be pending before Flush")
	}
	found := false
	for _, e := range rx.Flush() {
		if e.Kind == FSKCtrlEventFrame && fskCtrlBitsEqual(e.Result.Payload, fskCtrlGoldenShortPayload()) {
			found = true
		}
	}
	if !found {
		t.Fatal("Flush did not run the pending timed search")
	}
}

func TestFSKCtrlEventHistoryTrimmedByAge(t *testing.T) {
	pay := fskCtrlGoldenShortPayload()
	audio, err := ModulateFSKCtrl(FSKCtrlLengthShort, pay)
	if err != nil {
		t.Fatal(err)
	}
	rx := NewFSKCtrlReceiver()
	lead := make([]float64, 800)
	_ = rx.Feed(append(lead, audio...))
	found := false
	for _, e := range rx.Flush() {
		if e.Kind == FSKCtrlEventFrame {
			found = true
		}
	}
	if !found {
		t.Fatal("expected a frame before history trim")
	}
	if len(rx.heard) == 0 {
		t.Fatal("heard history empty after a decoded frame")
	}
	silence := make([]float64, 360)
	need := fskCtrlRxRetainSamples + 2000
	for n := 0; n < need; n += len(silence) {
		_ = rx.Feed(silence)
	}
	_ = rx.Flush()
	if len(rx.heard) != 0 || len(rx.arriving) != 0 || len(rx.cancels) != 0 {
		t.Fatalf("history not trimmed through Feed/Flush: heard=%d arriving=%d cancels=%d", len(rx.heard), len(rx.arriving), len(rx.cancels))
	}
}

func TestFSKCtrlLateArmTimedReply(t *testing.T) {
	pay := fskCtrlGoldenShortPayload()
	audio, err := ModulateFSKCtrl(FSKCtrlLengthShort, pay)
	if err != nil {
		t.Fatal(err)
	}
	trueStart := 8000
	buf := fskCtrlConcatLead(make([]float64, trueStart), audio)
	rx := NewFSKCtrlReceiver()
	// Feed part of the reply before the timed search is armed.
	rx.Feed(buf[:trueStart+len(audio)/3])
	rx.ArmTimedReply(trueStart)
	rx.Feed(buf[trueStart+len(audio)/3:])
	found := false
	for _, e := range rx.Flush() {
		if e.Kind == FSKCtrlEventFrame && fskCtrlBitsEqual(e.Result.Payload, pay) {
			found = true
		}
	}
	if !found {
		t.Fatal("late ArmTimedReply did not decode the reply")
	}
}

func TestFSKCtrlTimedSearchStartClamped(t *testing.T) {
	pay := fskCtrlGoldenShortPayload()
	audio, err := ModulateFSKCtrl(FSKCtrlLengthShort, pay)
	if err != nil {
		t.Fatal(err)
	}
	expected := 8000
	half := fskCtrlTimedSearchHalfWindow
	trueStart := expected + half + 12
	buf := fskCtrlConcatLead(make([]float64, trueStart), audio)
	lo := expected - half
	hi := expected + half
	got, err := SearchTimedFSKCtrl(buf, FSKCtrlLengthShort, expected)
	if err == nil && (got.Start < lo || got.Start > hi) {
		t.Fatalf("timed start %d outside [%d, %d]", got.Start, lo, hi)
	}
	inside, err := SearchTimedFSKCtrl(fskCtrlConcatLead(make([]float64, expected), audio), FSKCtrlLengthShort, expected)
	if err != nil {
		t.Fatalf("timed search inside window: %v", err)
	}
	if inside.Start < lo || inside.Start > hi {
		t.Fatalf("timed start %d outside [%d, %d]", inside.Start, lo, hi)
	}
}

func TestFSKCtrlCleanFrameSingleNotice(t *testing.T) {
	for _, tc := range []struct {
		length FSKCtrlLength
		pay    []byte
	}{
		{FSKCtrlLengthShort, fskCtrlGoldenShortPayload()},
		{FSKCtrlLengthLong, fskCtrlGoldenLongPayload()},
	} {
		audio, err := ModulateFSKCtrl(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		rx := NewFSKCtrlReceiver()
		n := 0
		for _, e := range fskCtrlFeedStream(rx, fskCtrlConcatLead(make([]float64, 800), audio), []int{360}) {
			if e.Kind == FSKCtrlEventArriving {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("%s raised %d notices, want 1", tc.length, n)
		}
	}
}

func TestFSKCtrlStrongerFrameAfterWeakFalseStart(t *testing.T) {
	longPay := fskCtrlGoldenLongPayload()
	ch, err := fskCtrlEncodeChain(FSKCtrlLengthLong, longPay)
	if err != nil {
		t.Fatal(err)
	}
	weak := fskCtrlModulateTones(ch.Tones[:24], 0)
	rng := rand.New(rand.NewSource(4))
	for i := 5 * fskCtrlSymSamp; i < len(weak); i++ {
		weak[i] = rng.NormFloat64() * 0.05
	}
	short, err := ModulateFSKCtrl(FSKCtrlLengthShort, fskCtrlGoldenShortPayload())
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
	rx := NewFSKCtrlReceiver()
	ev := fskCtrlFeedStream(rx, buf, []int{360})
	weakNotice, strongNotice, frame := false, false, false
	for _, e := range ev {
		if e.Kind == FSKCtrlEventArriving && fskCtrlAbsInt(e.Start-640) < 2000 {
			weakNotice = true
		}
		if e.Kind == FSKCtrlEventArriving && fskCtrlAbsInt(e.Start-realStart) <= 4 {
			strongNotice = true
		}
		if e.Kind == FSKCtrlEventFrame && fskCtrlBitsEqual(e.Result.Payload, fskCtrlGoldenShortPayload()) {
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

func fskCtrlCpuMeasureClip(snr float64, seed int64) []float64 {
	pay := fskCtrlGoldenLongPayload()
	audio, err := ModulateFSKCtrl(FSKCtrlLengthLong, pay)
	if err != nil {
		panic(err)
	}
	buf := make([]float64, 24*fskCtrlSampleRate)
	copy(buf[2*fskCtrlSampleRate:], audio)
	var p float64
	for _, x := range audio {
		p += x * x
	}
	p /= float64(len(audio))
	fskCtrlAddNoiseFromPower(buf, p, snr, rand.New(rand.NewSource(seed)))
	return buf
}

func TestFSKCtrlStreamingCPUStrongFrame(t *testing.T) {
	const seed int64 = 1
	buf := fskCtrlCpuMeasureClip(10, seed)
	rx := NewFSKCtrlReceiver()
	t0 := time.Now()
	var worst time.Duration
	over := 0
	var frames []FSKCtrlEvent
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
			if e.Kind == FSKCtrlEventFrame {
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
		if e.Kind == FSKCtrlEventFrame {
			frames = append(frames, e)
		}
	}
	total := time.Since(t0)
	t.Logf("24 s +10 dB seed %d: CPU %s, worst Feed %s, Feed calls over 20 ms: %d", seed, total, worst, over)
	found := false
	for _, e := range frames {
		if e.Length == FSKCtrlLengthLong && fskCtrlBitsEqual(e.Result.Payload, fskCtrlGoldenLongPayload()) {
			found = true
		}
	}
	if !found {
		t.Fatalf("required long frame missing, frames=%+v", frames)
	}
}

func fskCtrlPairClip(first, second FSKCtrlLength, gap int) ([]float64, int, int, []byte, []byte) {
	pay1 := fskCtrlGoldenShortPayload()
	if first == FSKCtrlLengthLong {
		pay1 = fskCtrlGoldenLongPayload()
	}
	pay2 := fskCtrlGoldenShortPayload()
	if second == FSKCtrlLengthLong {
		pay2 = fskCtrlGoldenLongPayload()
	}
	a, err := ModulateFSKCtrl(first, pay1)
	if err != nil {
		panic(err)
	}
	b, err := ModulateFSKCtrl(second, pay2)
	if err != nil {
		panic(err)
	}
	lead := 1008
	buf := make([]float64, lead+len(a)+gap+len(b)+64)
	copy(buf[lead:], a)
	copy(buf[lead+len(a)+gap:], b)
	return buf, lead, lead + len(a) + gap, pay1, pay2
}

func fskCtrlRequireExactFrames(t *testing.T, ev []FSKCtrlEvent, want []FSKCtrlEvent) {
	t.Helper()
	got := fskCtrlFrameEvents(ev)
	if len(got) != len(want) {
		t.Fatalf("got %d frames, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Length != want[i].Length || fskCtrlAbsInt(got[i].Start-want[i].Start) > 2 || !fskCtrlBitsEqual(got[i].Result.Payload, want[i].Result.Payload) {
			t.Fatalf("frame %d: got %s start %d, want %s start %d", i, got[i].Length, got[i].Start, want[i].Length, want[i].Start)
		}
	}
}

func TestFSKCtrlGhostLongThenShortNoGap(t *testing.T) {
	buf, longStart, shortStart, longPay, shortPay := fskCtrlPairClip(FSKCtrlLengthLong, FSKCtrlLengthShort, 0)
	if shortStart != 105456 {
		t.Fatalf("short start %d, want 105456", shortStart)
	}
	rx := NewFSKCtrlReceiver()
	ev := fskCtrlFeedStream(rx, buf, []int{360})
	fskCtrlRequireExactFrames(t, ev, []FSKCtrlEvent{
		{Length: FSKCtrlLengthLong, Start: longStart, Result: FSKCtrlResult{Payload: longPay}},
		{Length: FSKCtrlLengthShort, Start: shortStart, Result: FSKCtrlResult{Payload: shortPay}},
	})
	for _, e := range fskCtrlFrameEvents(ev) {
		if e.Length == FSKCtrlLengthShort && fskCtrlAbsInt(e.Start-83931) <= 2 {
			t.Fatalf("ghost short frame still reported at %d score %.4f", e.Start, e.Score)
		}
	}
}

func TestFSKCtrlGhostFramePairings(t *testing.T) {
	lengths := []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong}
	for _, first := range lengths {
		for _, second := range lengths {
			for _, gap := range []int{0, 2400} {
				buf, s1, s2, p1, p2 := fskCtrlPairClip(first, second, gap)
				rx := NewFSKCtrlReceiver()
				ev := fskCtrlFeedStream(rx, buf, []int{360})
				fskCtrlRequireExactFrames(t, ev, []FSKCtrlEvent{
					{Length: first, Start: s1, Result: FSKCtrlResult{Payload: p1}},
					{Length: second, Start: s2, Result: FSKCtrlResult{Payload: p2}},
				})
			}
		}
	}
}

func TestFSKCtrlCopyAlignmentRejectsShiftedDecode(t *testing.T) {
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		trueStart := 20000
		shifts := fskCtrlCopyShiftSymbols(length)
		need := trueStart + length.Samples() + 158*fskCtrlSymSamp + 64
		buf := make([]float64, need)
		copy(buf[trueStart:], audio)
		for _, shift := range shifts {
			ghost := trueStart - shift*fskCtrlSymSamp
			if ghost < 0 || ghost+length.Samples() > len(buf) {
				continue
			}
			if !fskCtrlCopyAlignmentRejectsAt(buf, ghost, 0, length, pay) {
				adv, _ := fskCtrlCopyAlignmentAdvantage(buf, ghost, 0, length, pay)
				t.Fatalf("%s shift %d: decode at %d was kept, advantage %.4f", length, shift, ghost, adv)
			}
			if fskCtrlCopyAlignmentRejectsAt(buf, trueStart, 0, length, pay) {
				adv, _ := fskCtrlCopyAlignmentAdvantage(buf, trueStart, 0, length, pay)
				t.Fatalf("%s real decode rejected, advantage %.4f", length, adv)
			}
		}
	}
}

func fskCtrlFeedThrough(rx *FSKCtrlReceiver, samples []float64) {
	const chunk = 360
	for i := 0; i < len(samples); i += chunk {
		j := i + chunk
		if j > len(samples) {
			j = len(samples)
		}
		rx.Feed(samples[i:j])
	}
}

func fskCtrlLongResult(start int, pay []byte) FSKCtrlResult {
	return FSKCtrlResult{
		FSKCtrlDetection: FSKCtrlDetection{Length: FSKCtrlLengthLong, Start: start, FreqHz: 0, Score: 0.2},
		Payload:          pay,
	}
}

func TestFSKCtrlReceiverCopyAlignmentLateLongFrame(t *testing.T) {
	pay := fskCtrlGoldenLongPayload()
	audio, err := ModulateFSKCtrl(FSKCtrlLengthLong, pay)
	if err != nil {
		t.Fatal(err)
	}
	trueStart := 16 * fskCtrlSampleRate
	if trueStart <= 15*fskCtrlSampleRate {
		t.Fatal("true start must be more than 15 s into the stream")
	}
	need := FSKCtrlLengthLong.Samples()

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
		rx := NewFSKCtrlReceiver()
		fskCtrlFeedThrough(rx, buf)
		got := rx.copyAlignmentRejects(fskCtrlLongResult(decodeStart, pay))
		if got != wantReject {
			t.Fatalf("start %d reject=%v, want %v", decodeStart, got, wantReject)
		}
	}

	check(t, trueStart, false)
	for _, shift := range fskCtrlCopyShiftSymbols(FSKCtrlLengthLong) {
		ghost := trueStart - shift*fskCtrlSymSamp
		if ghost < 0 {
			t.Fatalf("shift %d produced a negative ghost start", shift)
		}
		check(t, ghost, true)
	}

	// A decode near the start of the stream has negative copy-shift starts.
	// Those shifts must still be scored from the overlapping audio.
	earlyStart := 8000
	earlyBuf := make([]float64, earlyStart+need+158*fskCtrlSymSamp)
	copy(earlyBuf[earlyStart:], audio)
	rx := NewFSKCtrlReceiver()
	fskCtrlFeedThrough(rx, earlyBuf[:earlyStart+need])
	if rx.copyAlignmentRejects(fskCtrlLongResult(earlyStart, pay)) {
		t.Fatal("true long alignment near sample 0 was rejected")
	}
	if earlyStart-158*fskCtrlSymSamp >= 0 {
		t.Fatal("expected a negative shifted start for the early true frame")
	}
	negGhost := earlyStart + 158*fskCtrlSymSamp
	rx = NewFSKCtrlReceiver()
	fskCtrlFeedThrough(rx, earlyBuf[:negGhost+need])
	if !rx.copyAlignmentRejects(fskCtrlLongResult(negGhost, pay)) {
		t.Fatalf("ghost at %d with negative shift back to %d was kept", negGhost, earlyStart)
	}
}

func TestFSKCtrlCopyAlignmentKeepsWeakRealFrames(t *testing.T) {
	maxAdv := -1.0
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		seeds := []int64{1, 2, 3, 4, 5, 6, 8, 9}
		if length == FSKCtrlLengthLong {
			seeds = []int64{1, 2, 7, 9, 12, 17, 24, 26}
		}
		for _, seed := range seeds {
			lead := 1008
			pad := 160 * fskCtrlSymSamp
			buf := make([]float64, lead+len(audio)+pad)
			copy(buf[lead:], audio)
			rng := rand.New(rand.NewSource(seed))
			fskCtrlAddAWGN2500(buf, -15, rng)
			res, err := DecodeAtFSKCtrl(buf, FSKCtrlDetection{Length: length, Start: lead, FreqHz: 0})
			if err != nil || !fskCtrlBitsEqual(res.Payload, pay) {
				t.Fatalf("%s seed %d: real frame did not decode: %v", length, seed, err)
			}
			if fskCtrlCopyAlignmentRejectsAt(buf, res.Start, res.FreqHz, length, res.Payload) {
				adv, _ := fskCtrlCopyAlignmentAdvantage(buf, res.Start, res.FreqHz, length, res.Payload)
				t.Fatalf("%s seed %d: alignment check dropped a real decode, advantage %.4f", length, seed, adv)
			}
			adv, ok := fskCtrlCopyAlignmentAdvantage(buf, res.Start, res.FreqHz, length, res.Payload)
			if ok && adv > maxAdv {
				maxAdv = adv
			}
		}
	}
	t.Logf("largest copy-alignment advantage on real -15 dB frames: %.4f", maxAdv)
}

func TestFSKCtrlCancelSuppressedWhenFrameReported(t *testing.T) {
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for seed := int64(1); seed <= 40; seed++ {
			lead := 1008
			buf := fskCtrlConcatLead(make([]float64, lead), audio)
			buf = buf[:lead+len(audio)]
			rng := rand.New(rand.NewSource(seed + int64(length)*50))
			fskCtrlAddAWGN2500(buf, -8, rng)
			rx := NewFSKCtrlReceiver()
			var candStart int
			sawArrive := false
			i := 0
			for i < len(buf) {
				j := i + 360
				if j > len(buf) {
					j = len(buf)
				}
				for _, e := range rx.Feed(buf[i:j]) {
					if e.Kind == FSKCtrlEventArriving && !sawArrive {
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
				if e.Kind == FSKCtrlEventFrame && e.Length == length && fskCtrlBitsEqual(e.Result.Payload, pay) {
					frames++
				}
				if e.Kind == FSKCtrlEventCancelled && fskCtrlAbsInt(e.Start-candStart) <= fskCtrlSameFrameSamples {
					cancels++
				}
			}
			// The frame may already have been emitted during Feed.
			if frames == 0 {
				// Flush is the only remaining chance; if Feed already reported it,
				// check heard state instead.
				for _, h := range rx.heard {
					if h.length == length && fskCtrlAbsInt(h.start-lead) <= 4 {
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
