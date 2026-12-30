package snrtrack

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"testing"
)

func TestSNRTrackSweep(t *testing.T) {
	if os.Getenv("IONLINK_SNRTRACK_SWEEP") != "1" {
		t.Skip("set IONLINK_SNRTRACK_SWEEP=1 to run the SNR tracking sweep")
	}

	fmt.Println("percentile bias/spread for AWGN and Rayleigh-like block histories")
	fmt.Printf("%-10s %5s %8s %8s %8s %8s %8s %8s\n", "chan", "pct", "meanB", "meanS", "lowB", "lowS", "fadeB", "fadeS")
	for _, chName := range []string{"awgn", "rayleigh"} {
		for _, pct := range []float64{0.10, 0.20, 0.30} {
			meanB, meanS, lowB, lowS, fadeB, fadeS := sweepHistoryStats(chName, pct, 11)
			fmt.Printf("%-10s %5.2f %8.3f %8.3f %8.3f %8.3f %8.3f %8.3f\n",
				chName, pct, meanB, meanS, lowB, lowS, fadeB, fadeS)
		}
	}

	fmt.Println("noise-tracker error versus history length")
	fmt.Printf("%6s %8s %8s %8s\n", "chunks", "bw", "bias", "spread")
	for _, chunks := range []int{1, 2, 4, 8, 16, 24} {
		for _, bw := range []int{500, 2300} {
			bias, spread := sweepNoiseHistory(chunks, bw, 21)
			fmt.Printf("%6d %8d %8.3f %8.3f\n", chunks, bw, bias, spread)
		}
	}

	fmt.Println("recovery climb and step-down bursts")
	fmt.Printf("%6s %6s %8s %8s\n", "delta", "blend", "climb", "down")
	for _, delta := range []float64{2, 3, 4} {
		for _, blend := range []float64{0.5, 0.75, 1} {
			climb, down := sweepRecovery(delta, blend)
			fmt.Printf("%6.1f %6.2f %8.2f %8.2f\n", delta, blend, climb, down)
		}
	}
}

func sweepHistoryStats(chName string, pct float64, seed int64) (meanB, meanS, lowB, lowS, fadeB, fadeS float64) {
	cfg := DefaultConfig()
	cfg.Percentile = pct
	const trials = 80
	trueSNR := 8.0
	var meanE, lowE, fadeE []float64
	for trial := 0; trial < trials; trial++ {
		rng := rand.New(rand.NewSource(seed + int64(trial)*17 + int64(pct*100)))
		tr, err := New(cfg)
		if err != nil {
			panic(err)
		}
		var fadeTrue []float64
		for b := 0; b < 3; b++ {
			snr := make([]float64, 8)
			for i := range snr {
				snr[i] = synthBlockSNR(rng, chName, trueSNR)
				fadeTrue = append(fadeTrue, snr[i])
			}
			tr.AddBurst(burstSNR(int64(10+b), true, snr...))
		}
		s := tr.Summary(20)
		trueMean := refMeanLinearDB(fadeTrue)
		trueLow := refPercentileDB(fadeTrue, pct)
		trueFade := math.Max(0, trueMean-trueLow)
		meanE = append(meanE, s.MeanDB-trueMean)
		lowE = append(lowE, s.LowDB-trueLow)
		fadeE = append(fadeE, s.FadingDB-trueFade)
	}
	return meanOf(meanE), stddev(meanE), meanOf(lowE), stddev(lowE), meanOf(fadeE), stddev(fadeE)
}

func synthBlockSNR(rng *rand.Rand, chName string, meanDB float64) float64 {
	if chName == "awgn" {
		return meanDB + rng.NormFloat64()*0.4
	}
	// Rayleigh-like power: exponential fading around the mean ratio.
	p := math.Pow(10, meanDB/10) * rng.ExpFloat64()
	if p < 1e-6 {
		p = 1e-6
	}
	db := 10 * math.Log10(p)
	if db < -30 {
		db = -30
	}
	if db > 40 {
		db = 40
	}
	return db
}

func sweepNoiseHistory(chunks, bw int, seed int64) (bias, spread float64) {
	v := 0.03
	want := v / 6000
	const trials = 40
	var err []float64
	for trial := 0; trial < trials; trial++ {
		rng := rand.New(rand.NewSource(seed + int64(trial) + int64(chunks*10+bw)))
		n := NewNoiseTracker()
		var start int64
		for c := 0; c < chunks; c++ {
			n.AddGap(gaussChunk(rng, math.Sqrt(v)), start, true)
			start += noiseChunkSamples
		}
		s := n.Snapshot(bw, start)
		if !s.Valid {
			continue
		}
		err = append(err, 10*math.Log10(s.Density/want))
	}
	return meanOf(err), stddev(err)
}

func sweepRecovery(delta, blend float64) (climb, down float64) {
	ladder := []Gear{
		{Name: "g0", MinDB: -8, BW2300: true},
		{Name: "g1", MinDB: 0, BW2300: true},
		{Name: "g2", MinDB: 6, BW2300: true},
		{Name: "g3", MinDB: 12, BW2300: true},
	}
	cfg := DefaultConfig()
	cfg.RecoveryDeltaDB = delta
	cfg.RecoveryBlend = blend
	const trials = 20
	var climbN, downN float64
	for trial := 0; trial < trials; trial++ {
		tr, _ := New(cfg)
		cur := "g1"
		steps := 0
		for b := 0; b < 2; b++ {
			tr.AddBurst(burstSNR(int64(b+1), true, 1, 1, 1, 1, 1, 1, 1, 1))
		}
		for b := 0; b < 8; b++ {
			tr.AddBurst(burstSNR(int64(10+b), true, 16, 16, 16, 16, 16, 16, 16, 16))
			ch := tr.Choose(ladder, 2300, cur, int64(10+b))
			if ch.Valid {
				cur = ch.Gear.Name
			}
			steps++
			if cur == "g3" {
				break
			}
		}
		climbN += float64(steps)

		tr, _ = New(cfg)
		cur = "g3"
		steps = 0
		for b := 0; b < 2; b++ {
			tr.AddBurst(burstSNR(int64(b+1), true, 16, 16, 16, 16, 16, 16, 16, 16))
		}
		for b := 0; b < 8; b++ {
			tr.AddBurst(burstSNR(int64(10+b), true, -6, -6, -6, -6, -6, -6, -6, -6))
			ch := tr.Choose(ladder, 2300, cur, int64(10+b))
			if ch.Valid {
				cur = ch.Gear.Name
			}
			steps++
			if cur == "g0" {
				break
			}
		}
		downN += float64(steps)
	}
	return climbN / trials, downN / trials
}

func refPercentileDB(vals []float64, p float64) float64 {
	n := len(vals)
	if n == 0 {
		return 0
	}
	cp := append([]float64(nil), vals...)
	for i := 1; i < n; i++ {
		x := cp[i]
		j := i
		for j > 0 && cp[j-1] > x {
			cp[j] = cp[j-1]
			j--
		}
		cp[j] = x
	}
	if n == 1 {
		return cp[0]
	}
	idx := p * float64(n-1)
	i := int(idx)
	var v float64
	if i >= n-1 {
		v = cp[n-1]
	} else {
		frac := idx - float64(i)
		v = cp[i]*(1-frac) + cp[i+1]*frac
	}
	if n >= 3 && v < cp[1] {
		return cp[1]
	}
	return v
}

func refMeanLinearDB(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	var sum float64
	for _, db := range vals {
		sum += math.Pow(10, db/10)
	}
	return 10 * math.Log10(sum/float64(len(vals)))
}

func meanOf(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	var s float64
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}
