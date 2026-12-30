package phy

import (
	"fmt"
	"math"
	"math/rand"
	"sync"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/channel"
)

func fskCtrlSweepEnabled(t *testing.T) { mfskSweepEnabled(t) }

func TestFSKCtrlSweepSNRAccuracy(t *testing.T) {
	fskCtrlSweepEnabled(t)
	levels := []float64{-18, -15, -12, -9, -6, -3, 0, 3, 6, 9, 12, 15, 18, 21, 25}
	channels := []string{"awgn", "good", "poor"}
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		traces := map[string]fskCtrlFadingTrace{
			"good": fskCtrlBuildFadingFrames(t, "good", 11, length, pay),
			"poor": fskCtrlBuildFadingFrames(t, "poor", 12, length, pay),
		}
		for _, chName := range channels {
			t.Logf("SNR sweep %s %s", length, chName)
			t.Logf("%6s %6s %8s %8s %8s %8s", "snr", "det", "medErr", "syncErr", "mae", "miss")
			var poolAbs []float64
			for _, snr := range levels {
				var signed, syncSigned, absErr []float64
				miss := 0
				for trial := 0; trial < 20; trial++ {
					imp := fskCtrlImpairClip(audio, chName, traces[chName], snr, trial, length)
					clip, trueSNR := imp.clip, imp.trueSNR
					dets := DetectFSKCtrl(clip)
					var d FSKCtrlDetection
					found := false
					for _, cand := range dets {
						if cand.Length == length {
							d = cand
							found = true
							break
						}
					}
					if !found {
						miss++
						continue
					}
					syncSigned = append(syncSigned, d.SNRDB-trueSNR)
					res, err := DecodeAtFSKCtrl(clip, d)
					if err != nil {
						miss++
						continue
					}
					errDB := res.SNRDB - trueSNR
					signed = append(signed, errDB)
					absErr = append(absErr, math.Abs(errDB))
					if trueSNR >= -8 {
						poolAbs = append(poolAbs, math.Abs(errDB))
					}
				}
				t.Logf("%6.0f %6d %8.2f %8.2f %8.2f %8d", snr, len(signed), fskCtrlMedianFloat(signed), fskCtrlMedianFloat(syncSigned), fskCtrlMedianFloat(absErr), miss)
			}
			t.Logf("pooled MAE SNR>=-8: %.2f n=%d", fskCtrlMedianFloat(poolAbs), len(poolAbs))
		}
	}

	// Back-to-back frames, second starts immediately after the first.
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		var errs []float64
		for trial := 0; trial < 20; trial++ {
			buf := append(append([]float64(nil), audio...), audio...)
			rng := rand.New(rand.NewSource(fskCtrlSweepSeed("awgn", length, 0, trial)))
			var p float64
			for _, x := range audio {
				p += x * x
			}
			fskCtrlAddNoiseFromPower(buf, p/float64(len(audio)), 0, rng)
			rx := NewFSKCtrlReceiver()
			frames := fskCtrlFrameEvents(fskCtrlFeedStream(rx, buf, []int{360}))
			if len(frames) < 2 {
				continue
			}
			errs = append(errs, frames[1].SNRDB-0)
		}
		t.Logf("back-to-back %s second-frame median err %.2f n=%d", length, fskCtrlMedianFloat(errs), len(errs))
	}
}

func TestFSKCtrlSweepSensitivity(t *testing.T) {
	fskCtrlSweepEnabled(t)
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		traces := map[string]fskCtrlFadingTrace{
			"good": fskCtrlBuildFadingFrames(t, "good", 21, length, pay),
			"poor": fskCtrlBuildFadingFrames(t, "poor", 22, length, pay),
		}
		for _, chName := range []string{"awgn", "good", "poor"} {
			for _, snr := range []float64{-18, -15, -12, -8} {
				batchOK, streamOK := 0, 0
				for trial := 0; trial < 20; trial++ {
					clip := fskCtrlImpairClip(audio, chName, traces[chName], snr, trial, length).clip
					if fskCtrlDecodedPayload(DecodeFSKCtrl(clip), length, pay) {
						batchOK++
					}
					rx := NewFSKCtrlReceiver()
					if fskCtrlDecodedEvent(fskCtrlFrameEvents(fskCtrlFeedStream(rx, clip, []int{360})), length, pay) {
						streamOK++
					}
				}
				t.Logf("sensitivity %s %s SNR %.0f batch %d/20 stream %d/20", length, chName, snr, batchOK, streamOK)
			}
		}
	}
}

func TestFSKCtrlSweepNoticeRates(t *testing.T) {
	fskCtrlSweepEnabled(t)
	rng := rand.New(rand.NewSource(77))
	noise := make([]float64, 12*fskCtrlSampleRate)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.2
	}
	rx := NewFSKCtrlReceiver()
	ev := fskCtrlFeedStream(rx, noise, []int{360})
	arr, can, fr := 0, 0, 0
	for _, e := range ev {
		switch e.Kind {
		case FSKCtrlEventArriving:
			arr++
		case FSKCtrlEventCancelled:
			can++
		case FSKCtrlEventFrame:
			fr++
		}
	}
	t.Logf("noise notices arriving=%d cancelled=%d frames=%d", arr, can, fr)

	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, _ := ModulateFSKCtrl(length, pay)
		hit, miss, cancel := 0, 0, 0
		for trial := 0; trial < 20; trial++ {
			clip := append([]float64(nil), audio...)
			clip = append(clip, make([]float64, fskCtrlSampleRate)...)
			var p float64
			for _, x := range audio {
				p += x * x
			}
			fskCtrlAddNoiseFromPower(clip, p/float64(len(audio)), -12, rand.New(rand.NewSource(fskCtrlSweepSeed("awgn", length, -12, trial))))
			rx := NewFSKCtrlReceiver()
			ev := fskCtrlFeedStream(rx, clip, []int{360})
			sawA, sawC := false, false
			for _, e := range ev {
				if e.Kind == FSKCtrlEventArriving {
					sawA = true
				}
				if e.Kind == FSKCtrlEventCancelled {
					sawC = true
				}
			}
			if sawA {
				hit++
			} else {
				miss++
			}
			if sawC {
				cancel++
			}
		}
		t.Logf("%s -12 dB arriving hit=%d miss=%d cancel=%d", length, hit, miss, cancel)
	}
}

func TestFSKCtrlSweepLLRWeighting(t *testing.T) {
	fskCtrlSweepEnabled(t)
	defer func() { fskCtrlDecodeWeighting = fskCtrlLlrOld }()
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		pay := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			pay = fskCtrlGoldenLongPayload()
		}
		audio, err := ModulateFSKCtrl(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		traces := map[string]fskCtrlFadingTrace{
			"good": fskCtrlBuildFadingFramesN(t, "good", 31, length, pay, 100),
			"poor": fskCtrlBuildFadingFramesN(t, "poor", 32, length, pay, 100),
		}
		for _, chName := range []string{"awgn", "good", "poor", "impulse"} {
			if (chName == "good" || chName == "poor") && traces[chName].count() < 100 {
				t.Fatalf("%s %s: only %d distinct faded frames, want 100", length, chName, traces[chName].count())
			}
			for _, snr := range []float64{-18, -15, -12, -8} {
				ok := map[fskCtrlLlrWeighting]int{}
				pass := make([][3]bool, 100)
				for trial := 0; trial < 100; trial++ {
					imp := fskCtrlImpairClip(audio, chName, traces[chName], snr, trial, length)
					d := FSKCtrlDetection{Length: length, Start: imp.start, FreqHz: imp.cfo}
					for wi, w := range []fskCtrlLlrWeighting{fskCtrlLlrOld, fskCtrlLlrRaw, fskCtrlLlrHybrid} {
						fskCtrlDecodeWeighting = w
						res, err := DecodeAtFSKCtrl(imp.clip, d)
						if err == nil && fskCtrlBitsEqual(res.Payload, pay) {
							ok[w]++
							pass[trial][wi] = true
						}
					}
				}
				t.Logf("LLR %s %s SNR %.0f old=%d raw=%d hybrid=%d /100", length, chName, snr, ok[fskCtrlLlrOld], ok[fskCtrlLlrRaw], ok[fskCtrlLlrHybrid])
				names := []string{"old", "raw", "hybrid"}
				for a := 0; a < 3; a++ {
					for b := a + 1; b < 3; b++ {
						ab, ba := 0, 0
						for trial := 0; trial < 100; trial++ {
							if pass[trial][a] && !pass[trial][b] {
								ab++
							}
							if pass[trial][b] && !pass[trial][a] {
								ba++
							}
						}
						t.Logf("  paired %s>%s %d  %s>%s %d", names[a], names[b], ab, names[b], names[a], ba)
					}
				}
			}
		}
	}
}

func TestFSKCtrlSweepCPU(t *testing.T) {
	fskCtrlSweepEnabled(t)
	rng := rand.New(rand.NewSource(3))
	audio := make([]float64, 60*fskCtrlSampleRate)
	for i := range audio {
		audio[i] = rng.NormFloat64() * 0.05
	}
	frame, err := ModulateFSKCtrl(FSKCtrlLengthLong, fskCtrlGoldenLongPayload())
	if err != nil {
		t.Fatal(err)
	}
	copy(audio[5*fskCtrlSampleRate:], frame)
	rx := NewFSKCtrlReceiver()
	t0 := time.Now()
	var worst time.Duration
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
	dur := time.Since(t0)
	t.Logf("60 s CPU %.2f%% of real time, worst Feed %s", 100*dur.Seconds()/60, worst)
}

type fskCtrlFadingTrace struct {
	parts []fskCtrlFadingPart
}

type fskCtrlFadingPart struct {
	samples []float64
	starts  []int
	cfos    []float64
}

func (tr fskCtrlFadingTrace) count() int {
	n := 0
	for _, p := range tr.parts {
		n += len(p.starts)
	}
	return n
}

func (tr fskCtrlFadingTrace) frame(trial int) (samples []float64, start int, cfo float64, ok bool) {
	if trial < 0 {
		return nil, 0, 0, false
	}
	for _, p := range tr.parts {
		if trial < len(p.starts) {
			return p.samples, p.starts[trial], p.cfos[trial], true
		}
		trial -= len(p.starts)
	}
	return nil, 0, 0, false
}

func fskCtrlBuildFadingFrames(t *testing.T, itu string, seed int64, length FSKCtrlLength, pay []byte) fskCtrlFadingTrace {
	t.Helper()
	return fskCtrlBuildFadingFramesN(t, itu, seed, length, pay, 0)
}

func fskCtrlBuildFadingFramesN(t *testing.T, itu string, seed int64, length FSKCtrlLength, pay []byte, need int) fskCtrlFadingTrace {
	t.Helper()
	var tr fskCtrlFadingTrace
	part := 0
	for need <= 0 || tr.count() < need {
		tr.parts = append(tr.parts, fskCtrlBuildOneFadingTrace(t, itu, seed+int64(part)*17, length, pay))
		part++
		if need <= 0 || part > 8 {
			break
		}
	}
	return tr
}

func fskCtrlBuildOneFadingTrace(t *testing.T, itu string, seed int64, length FSKCtrlLength, pay []byte) fskCtrlFadingPart {
	t.Helper()
	n := 300 * fskCtrlSampleRate
	rng := rand.New(rand.NewSource(seed))
	in := make([]float64, n)
	var starts []int
	var cfos []float64
	pos := fskCtrlSampleRate
	for pos+length.Samples()+fskCtrlSampleRate < n {
		cfo := -50 + rng.Float64()*100
		ch, err := fskCtrlEncodeChain(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		audio := fskCtrlModulateTones(ch.Tones, cfo)
		copy(in[pos:], audio)
		starts = append(starts, pos)
		cfos = append(cfos, cfo)
		gap := fskCtrlSampleRate + rng.Intn(2*fskCtrlSampleRate)
		pos += length.Samples() + gap
	}
	st := channel.NewStream(seed, itu, 0, n)
	out := st.Apply(in)
	var pIn, pOut float64
	for _, s := range starts {
		for i := 0; i < length.Samples(); i++ {
			pIn += in[s+i] * in[s+i]
			pOut += out[s+i] * out[s+i]
		}
	}
	if pOut > 0 {
		scale := math.Sqrt(pIn / pOut)
		for i := range out {
			out[i] *= scale
		}
	}
	return fskCtrlFadingPart{samples: out, starts: starts, cfos: cfos}
}

type fskCtrlImpairOut struct {
	clip    []float64
	trueSNR float64
	start   int
	cfo     float64
}

func fskCtrlImpairClip(audio []float64, chName string, trace fskCtrlFadingTrace, snr float64, trial int, length FSKCtrlLength) fskCtrlImpairOut {
	rng := rand.New(rand.NewSource(fskCtrlSweepSeed(chName, length, snr, trial)))
	var pNom float64
	for _, x := range audio {
		pNom += x * x
	}
	pNom /= float64(len(audio))
	if chName == "good" || chName == "poor" {
		samples, start, cfo, ok := trace.frame(trial)
		if !ok {
			clip := fskCtrlConcatLead(make([]float64, 800), audio)
			fskCtrlAddNoiseFromPower(clip, pNom, snr, rng)
			return fskCtrlImpairOut{clip: clip, trueSNR: snr, start: 800, cfo: 0}
		}
		lead := 800
		from := start - lead
		if from < 0 {
			from = 0
			lead = start
		}
		to := start + length.Samples() + 64
		if to > len(samples) {
			to = len(samples)
		}
		clip := append([]float64(nil), samples[from:to]...)
		var pFrame float64
		for i := 0; i < length.Samples() && lead+i < len(clip); i++ {
			pFrame += clip[lead+i] * clip[lead+i]
		}
		pFrame /= float64(length.Samples())
		fskCtrlAddNoiseFromPower(clip, pNom, snr, rng)
		trueSNR := snr
		if pNom > 0 && pFrame > 0 {
			trueSNR = snr + 10*math.Log10(pFrame/pNom)
		}
		return fskCtrlImpairOut{clip: clip, trueSNR: trueSNR, start: lead, cfo: cfo}
	}
	lead := 800 + rng.Intn(400)
	clip := fskCtrlConcatLead(make([]float64, lead), audio)
	cfo := -50 + rng.Float64()*100
	if cfo != 0 {
		shifted := fskCtrlShiftClipCFO(audio, cfo)
		copy(clip[lead:], shifted)
	}
	fskCtrlAddNoiseFromPower(clip, pNom, snr, rng)
	if chName == "impulse" {
		bgVar := (pNom / math.Pow(10, snr/10)) * (6000.0 / 2500.0)
		fskCtrlAddImpulses(clip, bgVar, rng)
	}
	return fskCtrlImpairOut{clip: clip, trueSNR: snr, start: lead, cfo: cfo}
}

func fskCtrlSweepSeed(chName string, length FSKCtrlLength, snr float64, trial int) int64 {
	chID := int64(1)
	switch chName {
	case "good":
		chID = 2
	case "poor":
		chID = 3
	case "impulse":
		chID = 4
	}
	return chID*1_000_000_000 + int64(length)*10_000_000 + int64(math.Round(snr+40))*10_000 + int64(trial)
}

func fskCtrlAddNoiseFromPower(samples []float64, sigPower, snrDB float64, rng *rand.Rand) {
	mfskAddNoiseFromPower(samples, sigPower, snrDB, rng)
}

func fskCtrlAddImpulses(samples []float64, bgVar float64, rng *rand.Rand) {
	sigma := math.Sqrt(bgVar * 100)
	nBurst := int(math.Round(2 * float64(len(samples)) / float64(fskCtrlSampleRate)))
	for b := 0; b < nBurst; b++ {
		dur := (5 + rng.Intn(26)) * fskCtrlSampleRate / 1000
		if dur < 1 || dur >= len(samples) {
			continue
		}
		start := rng.Intn(len(samples) - dur)
		for i := 0; i < dur; i++ {
			samples[start+i] += rng.NormFloat64() * sigma
		}
	}
}

func fskCtrlShiftClipCFO(x []float64, hz float64) []float64 { return mfskShiftClipCFO(x, hz) }

func fskCtrlDecodedPayload(res []FSKCtrlResult, length FSKCtrlLength, pay []byte) bool {
	for _, r := range res {
		if r.Length == length && fskCtrlBitsEqual(r.Payload, pay) {
			return true
		}
	}
	return false
}

func fskCtrlDecodedEvent(ev []FSKCtrlEvent, length FSKCtrlLength, pay []byte) bool {
	for _, e := range ev {
		if e.Kind == FSKCtrlEventFrame && e.Length == length && fskCtrlBitsEqual(e.Result.Payload, pay) {
			return true
		}
	}
	return false
}

const fskCtrlSweepIterOffset = 32

func TestFSKCtrlSweepIterative(t *testing.T) {
	fskCtrlSweepEnabled(t)
	type point struct {
		length FSKCtrlLength
		ch     string
		snr    float64
	}
	var points []point
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		for _, ch := range []string{"awgn", "good", "poor", "impulse"} {
			for snr := -19.0; snr <= -13.0; snr++ {
				points = append(points, point{length, ch, snr})
			}
		}
		for _, ch := range []string{"good", "poor"} {
			for _, snr := range []float64{-11, -9} {
				points = append(points, point{length, ch, snr})
			}
		}
	}

	audio := map[FSKCtrlLength][]float64{}
	pay := map[FSKCtrlLength][]byte{}
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		p := fskCtrlGoldenShortPayload()
		if length == FSKCtrlLengthLong {
			p = fskCtrlGoldenLongPayload()
		}
		a, err := ModulateFSKCtrl(length, p)
		if err != nil {
			t.Fatal(err)
		}
		audio[length] = a
		pay[length] = p
	}
	traces := map[string]fskCtrlFadingTrace{}
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		traces[fskCtrlTraceKey(length, "good")] = fskCtrlBuildFadingFramesN(t, "good", 41, length, pay[length], 200)
		traces[fskCtrlTraceKey(length, "poor")] = fskCtrlBuildFadingFramesN(t, "poor", 42, length, pay[length], 200)
		if traces[fskCtrlTraceKey(length, "good")].count() < 200 || traces[fskCtrlTraceKey(length, "poor")].count() < 200 {
			t.Fatalf("%s fading traces too short", length)
		}
	}

	t.Logf("%6s %6s %6s %6s %8s %8s %8s %8s %8s %8s", "len", "ch", "snr", "pos", "plain", "fall", "fWin", "pWin", "passes", "n")
	for _, pt := range points {
		for _, pos := range []string{"true", "offset"} {
			plainOK, fallOK, fallWin, plainWin := 0, 0, 0, 0
			var passSum int
			n := 200
			type trialOut struct {
				plain, fall bool
				passes      int
			}
			out := make([]trialOut, n)
			fskCtrlRunParallel(n, func(trial int) {
				imp := fskCtrlImpairClip(audio[pt.length], pt.ch, traces[fskCtrlTraceKey(pt.length, pt.ch)], pt.snr, trial, pt.length)
				start := imp.start
				if pos == "offset" {
					start += fskCtrlSweepIterOffset
				}
				d := FSKCtrlDetection{Length: pt.length, Start: start, FreqHz: imp.cfo}
				plain, _, perr := fskCtrlDecodeAt(imp.clip, d, fskCtrlDecodePlainOnly)
				fall, tr, ferr := fskCtrlDecodeAt(imp.clip, d, fskCtrlDecodeDefault)
				pOK := perr == nil && fskCtrlBitsEqual(plain.Payload, pay[pt.length])
				fOK := ferr == nil && fskCtrlBitsEqual(fall.Payload, pay[pt.length])
				out[trial] = trialOut{plain: pOK, fall: fOK, passes: tr.passes}
			})
			for _, r := range out {
				if r.plain {
					plainOK++
				}
				if r.fall {
					fallOK++
				}
				if r.fall && !r.plain {
					fallWin++
				}
				if r.plain && !r.fall {
					plainWin++
				}
				passSum += r.passes
			}
			t.Logf("%6s %6s %6.0f %6s %8.3f %8.3f %8d %8d %8.2f %8d",
				pt.length, pt.ch, pt.snr, pos,
				float64(plainOK)/float64(n), float64(fallOK)/float64(n),
				fallWin, plainWin, float64(passSum)/float64(n), n)
		}
	}
}

func TestFSKCtrlSweepFalseAccepts(t *testing.T) {
	fskCtrlSweepEnabled(t)
	const trials = 2000
	for _, length := range []FSKCtrlLength{FSKCtrlLengthShort, FSKCtrlLengthLong} {
		need := length.Samples()
		var mu sync.Mutex
		var wordSum, crcPass, plainPass int
		fskCtrlRunParallel(trials, func(trial int) {
			rng := rand.New(rand.NewSource(9000 + int64(length)*10000 + int64(trial)))
			noise := make([]float64, need)
			for i := range noise {
				noise[i] = rng.NormFloat64() * 0.2
			}
			_, tr, err := fskCtrlDecodeAt(noise, FSKCtrlDetection{Length: length, Start: 0}, fskCtrlDecodeDefault)
			nDistinct := fskCtrlDistinctBitWords(tr.crcWords)
			mu.Lock()
			wordSum += nDistinct
			if err == nil {
				crcPass++
			}
			if tr.plainCRC {
				plainPass++
			}
			mu.Unlock()
		})
		mean := float64(wordSum) / float64(trials)
		denom := math.Pow(2, 16)
		if length == FSKCtrlLengthLong {
			denom = math.Pow(2, 24)
		}
		t.Logf("false-accept %s trials=%d meanCRCWords=%.3f expectedFA=%.6g plainRate=%.6g crcPasses=%d",
			length, trials, mean, mean/denom, float64(plainPass)/float64(trials), crcPass)
	}
}

func fskCtrlTraceKey(length FSKCtrlLength, ch string) string {
	return fmt.Sprintf("%s-%s", length, ch)
}

func fskCtrlRunParallel(n int, fn func(trial int)) { mfskRunParallel(n, fn) }

func fskCtrlDistinctBitWords(words [][]byte) int {
	seen := map[string]struct{}{}
	for _, w := range words {
		seen[fskCtrlBitsString(w)] = struct{}{}
	}
	return len(seen)
}
