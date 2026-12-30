package fskctrl

import (
	"fmt"
	"math"
	"math/rand"
	"runtime"
	"sync"
	"testing"
)

const sweepIterOffset = 32

func TestSweepIterative(t *testing.T) {
	sweepEnabled(t)
	type point struct {
		length Length
		ch     string
		snr    float64
	}
	var points []point
	for _, length := range []Length{LengthShort, LengthLong} {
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

	audio := map[Length][]float64{}
	pay := map[Length][]byte{}
	for _, length := range []Length{LengthShort, LengthLong} {
		p := goldenShortPayload()
		if length == LengthLong {
			p = goldenLongPayload()
		}
		a, err := Modulate(length, p)
		if err != nil {
			t.Fatal(err)
		}
		audio[length] = a
		pay[length] = p
	}
	traces := map[string]fadingTrace{}
	for _, length := range []Length{LengthShort, LengthLong} {
		traces[traceKey(length, "good")] = buildFadingFramesN(t, "good", 41, length, pay[length], 200)
		traces[traceKey(length, "poor")] = buildFadingFramesN(t, "poor", 42, length, pay[length], 200)
		if traces[traceKey(length, "good")].count() < 200 || traces[traceKey(length, "poor")].count() < 200 {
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
			runParallel(n, func(trial int) {
				imp := impairClip(audio[pt.length], pt.ch, traces[traceKey(pt.length, pt.ch)], pt.snr, trial, pt.length)
				start := imp.start
				if pos == "offset" {
					start += sweepIterOffset
				}
				d := Detection{Length: pt.length, Start: start, FreqHz: imp.cfo}
				plain, _, perr := decodeAt(imp.clip, d, decodePlainOnly)
				fall, tr, ferr := decodeAt(imp.clip, d, decodeDefault)
				pOK := perr == nil && bitsEqual(plain.Payload, pay[pt.length])
				fOK := ferr == nil && bitsEqual(fall.Payload, pay[pt.length])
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

func TestSweepFalseAccepts(t *testing.T) {
	sweepEnabled(t)
	const trials = 2000
	for _, length := range []Length{LengthShort, LengthLong} {
		need := length.Samples()
		var mu sync.Mutex
		var wordSum, crcPass, plainPass int
		runParallel(trials, func(trial int) {
			rng := rand.New(rand.NewSource(9000 + int64(length)*10000 + int64(trial)))
			noise := make([]float64, need)
			for i := range noise {
				noise[i] = rng.NormFloat64() * 0.2
			}
			_, tr, err := decodeAt(noise, Detection{Length: length, Start: 0}, decodeDefault)
			nDistinct := distinctBitWords(tr.crcWords)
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
		if length == LengthLong {
			denom = math.Pow(2, 24)
		}
		t.Logf("false-accept %s trials=%d meanCRCWords=%.3f expectedFA=%.6g plainRate=%.6g crcPasses=%d",
			length, trials, mean, mean/denom, float64(plainPass)/float64(trials), crcPass)
	}
}

func traceKey(length Length, ch string) string {
	return fmt.Sprintf("%s-%s", length, ch)
}

func runParallel(n int, fn func(trial int)) {
	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > n {
		workers = n
	}
	var wg sync.WaitGroup
	ch := make(chan int, workers)
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for trial := range ch {
				fn(trial)
			}
		}()
	}
	for i := 0; i < n; i++ {
		ch <- i
	}
	close(ch)
	wg.Wait()
}

func distinctBitWords(words [][]byte) int {
	seen := map[string]struct{}{}
	for _, w := range words {
		seen[bitsString(w)] = struct{}{}
	}
	return len(seen)
}
