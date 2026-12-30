package fskctrl

import (
	"math"
	"math/rand"
	"os"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/dsp"
)

func sweepEnabled(t *testing.T) {
	t.Helper()
	if os.Getenv("IONLINK_FSK_SWEEP") != "1" {
		t.Skip("set IONLINK_FSK_SWEEP=1 to run")
	}
}

func TestSweepSNRAccuracy(t *testing.T) {
	sweepEnabled(t)
	levels := []float64{-18, -15, -12, -9, -6, -3, 0, 3, 6, 9, 12, 15, 18, 21, 25}
	channels := []string{"awgn", "good", "poor"}
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		traces := map[string]fadingTrace{
			"good": buildFadingFrames(t, "good", 11, length, pay),
			"poor": buildFadingFrames(t, "poor", 12, length, pay),
		}
		for _, chName := range channels {
			t.Logf("SNR sweep %s %s", length, chName)
			t.Logf("%6s %6s %8s %8s %8s %8s", "snr", "det", "medErr", "syncErr", "mae", "miss")
			var poolAbs []float64
			for _, snr := range levels {
				var signed, syncSigned, absErr []float64
				miss := 0
				for trial := 0; trial < 20; trial++ {
					imp := impairClip(audio, chName, traces[chName], snr, trial, length)
					clip, trueSNR := imp.clip, imp.trueSNR
					dets := Detect(clip)
					var d Detection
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
					res, err := DecodeAt(clip, d)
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
				t.Logf("%6.0f %6d %8.2f %8.2f %8.2f %8d", snr, len(signed), medianFloat(signed), medianFloat(syncSigned), medianFloat(absErr), miss)
			}
			t.Logf("pooled MAE SNR>=-8: %.2f n=%d", medianFloat(poolAbs), len(poolAbs))
		}
	}

	// Back-to-back frames, second starts immediately after the first.
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		var errs []float64
		for trial := 0; trial < 20; trial++ {
			buf := append(append([]float64(nil), audio...), audio...)
			rng := rand.New(rand.NewSource(sweepSeed("awgn", length, 0, trial)))
			var p float64
			for _, x := range audio {
				p += x * x
			}
			addNoiseFromPower(buf, p/float64(len(audio)), 0, rng)
			rx := NewReceiver()
			frames := frameEvents(feedStream(rx, buf, []int{360}))
			if len(frames) < 2 {
				continue
			}
			errs = append(errs, frames[1].SNRDB-0)
		}
		t.Logf("back-to-back %s second-frame median err %.2f n=%d", length, medianFloat(errs), len(errs))
	}
}

func TestSweepSensitivity(t *testing.T) {
	sweepEnabled(t)
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		traces := map[string]fadingTrace{
			"good": buildFadingFrames(t, "good", 21, length, pay),
			"poor": buildFadingFrames(t, "poor", 22, length, pay),
		}
		for _, chName := range []string{"awgn", "good", "poor"} {
			for _, snr := range []float64{-18, -15, -12, -8} {
				batchOK, streamOK := 0, 0
				for trial := 0; trial < 20; trial++ {
					clip := impairClip(audio, chName, traces[chName], snr, trial, length).clip
					if decodedPayload(Decode(clip), length, pay) {
						batchOK++
					}
					rx := NewReceiver()
					if decodedEvent(frameEvents(feedStream(rx, clip, []int{360})), length, pay) {
						streamOK++
					}
				}
				t.Logf("sensitivity %s %s SNR %.0f batch %d/20 stream %d/20", length, chName, snr, batchOK, streamOK)
			}
		}
	}
}

func TestSweepNoticeRates(t *testing.T) {
	sweepEnabled(t)
	rng := rand.New(rand.NewSource(77))
	noise := make([]float64, 12*SampleRate)
	for i := range noise {
		noise[i] = rng.NormFloat64() * 0.2
	}
	rx := NewReceiver()
	ev := feedStream(rx, noise, []int{360})
	arr, can, fr := 0, 0, 0
	for _, e := range ev {
		switch e.Kind {
		case EventArriving:
			arr++
		case EventCancelled:
			can++
		case EventFrame:
			fr++
		}
	}
	t.Logf("noise notices arriving=%d cancelled=%d frames=%d", arr, can, fr)

	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, _ := Modulate(length, pay)
		hit, miss, cancel := 0, 0, 0
		for trial := 0; trial < 20; trial++ {
			clip := append([]float64(nil), audio...)
			clip = append(clip, make([]float64, SampleRate)...)
			var p float64
			for _, x := range audio {
				p += x * x
			}
			addNoiseFromPower(clip, p/float64(len(audio)), -12, rand.New(rand.NewSource(sweepSeed("awgn", length, -12, trial))))
			rx := NewReceiver()
			ev := feedStream(rx, clip, []int{360})
			sawA, sawC := false, false
			for _, e := range ev {
				if e.Kind == EventArriving {
					sawA = true
				}
				if e.Kind == EventCancelled {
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

func TestSweepLLRWeighting(t *testing.T) {
	sweepEnabled(t)
	defer func() { decodeWeighting = llrOld }()
	for _, length := range []Length{LengthShort, LengthLong} {
		pay := goldenShortPayload()
		if length == LengthLong {
			pay = goldenLongPayload()
		}
		audio, err := Modulate(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		traces := map[string]fadingTrace{
			"good": buildFadingFramesN(t, "good", 31, length, pay, 100),
			"poor": buildFadingFramesN(t, "poor", 32, length, pay, 100),
		}
		for _, chName := range []string{"awgn", "good", "poor", "impulse"} {
			if (chName == "good" || chName == "poor") && traces[chName].count() < 100 {
				t.Fatalf("%s %s: only %d distinct faded frames, want 100", length, chName, traces[chName].count())
			}
			for _, snr := range []float64{-18, -15, -12, -8} {
				ok := map[llrWeighting]int{}
				pass := make([][3]bool, 100)
				for trial := 0; trial < 100; trial++ {
					imp := impairClip(audio, chName, traces[chName], snr, trial, length)
					d := Detection{Length: length, Start: imp.start, FreqHz: imp.cfo}
					for wi, w := range []llrWeighting{llrOld, llrRaw, llrHybrid} {
						decodeWeighting = w
						res, err := DecodeAt(imp.clip, d)
						if err == nil && bitsEqual(res.Payload, pay) {
							ok[w]++
							pass[trial][wi] = true
						}
					}
				}
				t.Logf("LLR %s %s SNR %.0f old=%d raw=%d hybrid=%d /100", length, chName, snr, ok[llrOld], ok[llrRaw], ok[llrHybrid])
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

func TestSweepCPU(t *testing.T) {
	sweepEnabled(t)
	rng := rand.New(rand.NewSource(3))
	audio := make([]float64, 60*SampleRate)
	for i := range audio {
		audio[i] = rng.NormFloat64() * 0.05
	}
	frame, err := Modulate(LengthLong, goldenLongPayload())
	if err != nil {
		t.Fatal(err)
	}
	copy(audio[5*SampleRate:], frame)
	rx := NewReceiver()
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

type fadingTrace struct {
	parts []fadingPart
}

type fadingPart struct {
	samples []float64
	starts  []int
	cfos    []float64
}

func (tr fadingTrace) count() int {
	n := 0
	for _, p := range tr.parts {
		n += len(p.starts)
	}
	return n
}

func (tr fadingTrace) frame(trial int) (samples []float64, start int, cfo float64, ok bool) {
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

func buildFadingFrames(t *testing.T, itu string, seed int64, length Length, pay []byte) fadingTrace {
	t.Helper()
	return buildFadingFramesN(t, itu, seed, length, pay, 0)
}

func buildFadingFramesN(t *testing.T, itu string, seed int64, length Length, pay []byte, need int) fadingTrace {
	t.Helper()
	var tr fadingTrace
	part := 0
	for need <= 0 || tr.count() < need {
		tr.parts = append(tr.parts, buildOneFadingTrace(t, itu, seed+int64(part)*17, length, pay))
		part++
		if need <= 0 || part > 8 {
			break
		}
	}
	return tr
}

func buildOneFadingTrace(t *testing.T, itu string, seed int64, length Length, pay []byte) fadingPart {
	t.Helper()
	n := 300 * SampleRate
	rng := rand.New(rand.NewSource(seed))
	in := make([]float64, n)
	var starts []int
	var cfos []float64
	pos := SampleRate
	for pos+length.Samples()+SampleRate < n {
		cfo := -50 + rng.Float64()*100
		ch, err := EncodeChain(length, pay)
		if err != nil {
			t.Fatal(err)
		}
		audio := ModulateTones(ch.Tones, cfo)
		copy(in[pos:], audio)
		starts = append(starts, pos)
		cfos = append(cfos, cfo)
		gap := SampleRate + rng.Intn(2*SampleRate)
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
	return fadingPart{samples: out, starts: starts, cfos: cfos}
}

type impairOut struct {
	clip    []float64
	trueSNR float64
	start   int
	cfo     float64
}

func impairClip(audio []float64, chName string, trace fadingTrace, snr float64, trial int, length Length) impairOut {
	rng := rand.New(rand.NewSource(sweepSeed(chName, length, snr, trial)))
	var pNom float64
	for _, x := range audio {
		pNom += x * x
	}
	pNom /= float64(len(audio))
	if chName == "good" || chName == "poor" {
		samples, start, cfo, ok := trace.frame(trial)
		if !ok {
			clip := concatLead(make([]float64, 800), audio)
			addNoiseFromPower(clip, pNom, snr, rng)
			return impairOut{clip: clip, trueSNR: snr, start: 800, cfo: 0}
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
		addNoiseFromPower(clip, pNom, snr, rng)
		trueSNR := snr
		if pNom > 0 && pFrame > 0 {
			trueSNR = snr + 10*math.Log10(pFrame/pNom)
		}
		return impairOut{clip: clip, trueSNR: trueSNR, start: lead, cfo: cfo}
	}
	lead := 800 + rng.Intn(400)
	clip := concatLead(make([]float64, lead), audio)
	cfo := -50 + rng.Float64()*100
	if cfo != 0 {
		shifted := shiftClipCFO(audio, cfo)
		copy(clip[lead:], shifted)
	}
	addNoiseFromPower(clip, pNom, snr, rng)
	if chName == "impulse" {
		bgVar := (pNom / math.Pow(10, snr/10)) * (6000.0 / 2500.0)
		addImpulses(clip, bgVar, rng)
	}
	return impairOut{clip: clip, trueSNR: snr, start: lead, cfo: cfo}
}

func sweepSeed(chName string, length Length, snr float64, trial int) int64 {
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

func addNoiseFromPower(samples []float64, sigPower, snrDB float64, rng *rand.Rand) {
	if sigPower < 1e-18 {
		sigPower = 1e-18
	}
	snr := math.Pow(10, snrDB/10)
	pNoise2500 := sigPower / snr
	sigma := math.Sqrt(pNoise2500 * 6000.0 / 2500.0)
	for i := range samples {
		samples[i] += rng.NormFloat64() * sigma
	}
}

func addImpulses(samples []float64, bgVar float64, rng *rand.Rand) {
	sigma := math.Sqrt(bgVar * 100)
	nBurst := int(math.Round(2 * float64(len(samples)) / float64(SampleRate)))
	for b := 0; b < nBurst; b++ {
		dur := (5 + rng.Intn(26)) * SampleRate / 1000
		if dur < 1 || dur >= len(samples) {
			continue
		}
		start := rng.Intn(len(samples) - dur)
		for i := 0; i < dur; i++ {
			samples[start+i] += rng.NormFloat64() * sigma
		}
	}
}

func shiftClipCFO(x []float64, hz float64) []float64 {
	analytic := dsp.Hilbert(x)
	out := make([]float64, len(x))
	w := 2 * math.Pi * hz / float64(SampleRate)
	phase := 0.0
	for i, a := range analytic {
		out[i] = real(a * dsp.Expj(phase))
		phase += w
	}
	return out
}

func decodedPayload(res []Result, length Length, pay []byte) bool {
	for _, r := range res {
		if r.Length == length && bitsEqual(r.Payload, pay) {
			return true
		}
	}
	return false
}

func decodedEvent(ev []Event, length Length, pay []byte) bool {
	for _, e := range ev {
		if e.Kind == EventFrame && e.Length == length && bitsEqual(e.Result.Payload, pay) {
			return true
		}
	}
	return false
}
