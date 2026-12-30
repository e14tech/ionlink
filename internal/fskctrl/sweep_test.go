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
					clip, trueSNR := impairClip(audio, chName, traces[chName], snr, trial, length)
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
					if snr >= -8 {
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
			rng := rand.New(rand.NewSource(int64(4000 + trial)))
			addAWGN2500(buf, 0, rng)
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
					clip, _ := impairClip(audio, chName, traces[chName], snr, trial, length)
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
			addAWGN2500(clip, -12, rand.New(rand.NewSource(int64(80+trial))))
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
			"good": buildFadingFrames(t, "good", 31, length, pay),
			"poor": buildFadingFrames(t, "poor", 32, length, pay),
		}
		for _, chName := range []string{"awgn", "good", "poor", "impulse"} {
			for _, snr := range []float64{-18, -15, -12, -8} {
				ok := map[llrWeighting]int{}
				for trial := 0; trial < 100; trial++ {
					clip, _ := impairClip(audio, chName, traces[chName], snr, trial, length)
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
						d = Detection{Length: length, Start: 0, FreqHz: 0}
					}
					for _, w := range []llrWeighting{llrOld, llrRaw, llrHybrid} {
						decodeWeighting = w
						res, err := DecodeAt(clip, d)
						if err == nil && bitsEqual(res.Payload, pay) {
							ok[w]++
						}
					}
				}
				t.Logf("LLR %s %s SNR %.0f old=%d raw=%d hybrid=%d /100", length, chName, snr, ok[llrOld], ok[llrRaw], ok[llrHybrid])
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
	samples []float64
	starts  []int
	length  Length
	pay     []byte
}

func buildFadingFrames(t *testing.T, itu string, seed int64, length Length, pay []byte) fadingTrace {
	t.Helper()
	n := 300 * SampleRate
	rng := rand.New(rand.NewSource(seed))
	in := make([]float64, n)
	var starts []int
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
		gap := SampleRate + rng.Intn(2*SampleRate)
		pos += length.Samples() + gap
	}
	st := channel.NewStream(seed, itu, 0, n)
	out := make([]float64, 0, n)
	for i := 0; i < n; i += 3 * SampleRate {
		j := i + 3*SampleRate
		if j > n {
			j = n
		}
		out = append(out, st.Apply(in[i:j])...)
	}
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
	return fadingTrace{samples: out, starts: starts, length: length, pay: pay}
}

func impairClip(audio []float64, chName string, trace fadingTrace, snr float64, trial int, length Length) ([]float64, float64) {
	rng := rand.New(rand.NewSource(int64(10000*int(length) + trial*17 + int(snr+30))))
	if chName == "good" || chName == "poor" {
		if len(trace.starts) == 0 {
			clip := concatLead(make([]float64, 800), audio)
			addAWGN2500(clip, snr, rng)
			return clip, snr
		}
		idx := trial % len(trace.starts)
		start := trace.starts[idx]
		lead := 800
		from := start - lead
		if from < 0 {
			from = 0
			lead = start
		}
		to := start + length.Samples() + 64
		if to > len(trace.samples) {
			to = len(trace.samples)
		}
		clip := append([]float64(nil), trace.samples[from:to]...)
		var pFrame, pNom float64
		for i := 0; i < length.Samples() && start+i < len(trace.samples); i++ {
			pFrame += clip[lead+i] * clip[lead+i]
			pNom += audio[i] * audio[i]
		}
		pFrame /= float64(length.Samples())
		pNom /= float64(len(audio))
		addNoiseFromPower(clip, pNom, snr, rng)
		trueSNR := snr
		if pNom > 0 && pFrame > 0 {
			trueSNR = snr + 10*math.Log10(pFrame/pNom)
		}
		return clip, trueSNR
	}
	lead := 800 + rng.Intn(400)
	clip := concatLead(make([]float64, lead), audio)
	cfo := -50 + rng.Float64()*100
	if cfo != 0 {
		clip = shiftClipCFO(clip, cfo)
	}
	if chName == "impulse" {
		addAWGN2500(clip, snr, rng)
		addImpulses(clip, snr, rng)
		return clip, snr
	}
	addAWGN2500(clip, snr, rng)
	return clip, snr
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

func addImpulses(samples []float64, snrDB float64, rng *rand.Rand) {
	var p float64
	for _, x := range samples {
		p += x * x
	}
	p /= float64(len(samples))
	snr := math.Pow(10, snrDB/10)
	noiseP := p / snr
	burstP := noiseP * 100
	sigma := math.Sqrt(burstP)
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
		if e.Length == length && bitsEqual(e.Result.Payload, pay) {
			return true
		}
	}
	return false
}
