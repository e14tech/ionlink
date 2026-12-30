package sync_test

import (
	"math"
	"math/rand"
	"os"
	"sort"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

func TestSNRAcceptance(t *testing.T) {
	if os.Getenv("IONLINK_SNR_CHECK") != "1" {
		t.Skip("set IONLINK_SNR_CHECK=1 to run the chirp SNR acceptance sweep")
	}
	levels := snrSweepLevels()
	cases := []struct {
		name   string
		bw     int
		double bool
	}{
		{"2300-data", 2300, false},
		{"500-data", 500, false},
		{"2300-ctrl", 2300, true},
	}
	channels := []string{"awgn", "good", "poor"}
	for _, tc := range cases {
		for _, chName := range channels {
			var pool []float64
			for _, snr := range levels {
				var signed []float64
				detected := 0
				for trial := 0; trial < 100; trial++ {
					est, trueSNR, ok := snrAcceptTrial(tc.bw, tc.double, chName, snr, trial, nil)
					if !ok {
						continue
					}
					detected++
					err := est - trueSNR
					signed = append(signed, err)
					if trueSNR >= -8 {
						pool = append(pool, math.Abs(err))
					}
				}
				med := snrMedian(signed)
				t.Logf("%s %s snr %.1f det %d/100 medErr %.2f miss %d", tc.name, chName, snr, detected, med, 100-detected)
				if snr+1e-9 >= -8 && detected >= 50 {
					lim := 2.0
					if chName != "awgn" {
						lim = 3.0
					}
					if math.Abs(med) > lim {
						t.Errorf("%s %s snr %.1f median error %.2f exceeds ±%.0f dB", tc.name, chName, snr, med, lim)
					}
				}
			}
			mae := snrMedian(pool)
			lim := 1.0
			if chName != "awgn" {
				lim = 2.5
			}
			t.Logf("%s %s pooled MAE %.2f n=%d", tc.name, chName, mae, len(pool))
			if mae > lim {
				t.Errorf("%s %s pooled median absolute error %.2f exceeds %.1f dB", tc.name, chName, mae, lim)
			}
		}
	}

	// Second frame of a back-to-back burst.
	for _, bw := range []int{2300, 500} {
		var signed []float64
		for trial := 0; trial < 100; trial++ {
			est, trueSNR, ok := snrAcceptBurstSecond(bw, 6, trial)
			if !ok {
				continue
			}
			signed = append(signed, est-trueSNR)
		}
		med := snrMedian(signed)
		t.Logf("burst second bw %d medErr %.2f n=%d", bw, med, len(signed))
		if math.Abs(med) > 2 {
			t.Errorf("burst second bw %d median error %.2f exceeds ±2 dB", bw, med)
		}
	}

	impairments := []struct {
		name string
		fn   func([]float64) []float64
	}{
		{"one-sideband", func(x []float64) []float64 { return snrAttenuate(x, 2100, 2800, 0.03) }},
		{"both-sidebands", func(x []float64) []float64 {
			return snrAttenuate(snrAttenuate(x, 300, 900, 0.03), 2100, 2800, 0.03)
		}},
		{"carriers", func(x []float64) []float64 {
			snrAddTone(x, 1600, 0.08)
			snrAddTone(x, 1990, 0.08)
			snrAddTone(x, 2400, 0.08)
			return x
		}},
	}
	for _, imp := range impairments {
		for _, tc := range cases {
			for _, chName := range channels {
				var pool []float64
				for _, snr := range levels {
					var signed []float64
					detected := 0
					for trial := 0; trial < 100; trial++ {
						est, trueSNR, ok := snrAcceptTrial(tc.bw, tc.double, chName, snr, trial, imp.fn)
						if !ok {
							continue
						}
						detected++
						err := est - trueSNR
						signed = append(signed, err)
						if trueSNR >= -8 {
							pool = append(pool, math.Abs(err))
						}
					}
					med := snrMedian(signed)
					if snr+1e-9 >= -8 && detected >= 50 {
						lim := 2.0
						if chName != "awgn" {
							lim = 3.0
						}
						if math.Abs(med) > lim {
							t.Errorf("%s %s %s snr %.1f median error %.2f exceeds ±%.0f dB", imp.name, tc.name, chName, snr, med, lim)
						}
					}
				}
				mae := snrMedian(pool)
				lim := 1.0
				if chName != "awgn" {
					lim = 2.5
				}
				if mae > lim {
					t.Errorf("%s %s %s pooled MAE %.2f exceeds %.1f dB", imp.name, tc.name, chName, mae, lim)
				}
			}
		}
	}
}

func snrSweepLevels() []float64 {
	var out []float64
	for snr := -12.0; snr <= 25.0+1e-9; snr += 3.7 {
		out = append(out, snr)
	}
	// Include the earlier harness point.
	has := false
	for _, v := range out {
		if math.Abs(v+8.3) < 1e-9 {
			has = true
		}
	}
	if !has {
		out = append(out, -8.3)
		sort.Float64s(out)
	}
	return out
}

func snrAcceptTrial(bw int, double bool, chName string, snr float64, trial int, impair func([]float64) []float64) (est, trueSNR float64, detected bool) {
	lead := proto.SampleRate / 2
	tail := proto.SampleRate / 2
	var pre []float64
	span := proto.ChirpSamples
	if double {
		pre = sync.DoublePreambleBW(0.2, bw)
		span = proto.CtrlChirpSamples
	} else {
		pre = sync.PreambleBW(0.2, bw)
	}
	clean := make([]float64, lead+len(pre)+tail)
	copy(clean[lead:], pre)
	seed := int64(1000 + trial + int(snr*10) + bw)
	faded := clean
	if chName == "good" || chName == "poor" {
		faded = channel.Apply(clean, channel.Config{ITU: chName, NoAWGN: true, Seed: seed})
	}
	if impair != nil {
		faded = impair(append([]float64(nil), faded...))
	}
	p := snrMeanPower(faded[lead : lead+span])
	trueSNR = snr
	noisy := append([]float64(nil), faded...)
	snrAddAWGN(noisy, p, snr, rand.New(rand.NewSource(seed+17)))
	r := sync.Detect(noisy, 0.10)
	if !r.Found || absIntSyncTest(r.Offset-lead) > 48 {
		return 0, trueSNR, false
	}
	if r.Double != double {
		return 0, trueSNR, false
	}
	if !r.SNRValid {
		return r.SNRDb, trueSNR, true
	}
	return r.SNRDb, trueSNR, true
}

func snrAcceptBurstSecond(bw int, snr float64, trial int) (est, trueSNR float64, ok bool) {
	lead := proto.SampleRate / 2
	pre := sync.PreambleBW(0.2, bw)
	payload := make([]float64, 1800)
	for i := range payload {
		payload[i] = pre[i%len(pre)] * 0.7
	}
	clean := make([]float64, lead+len(pre)+len(payload)+len(pre)+proto.SampleRate/2)
	copy(clean[lead:], pre)
	copy(clean[lead+len(pre):], payload)
	second := lead + len(pre) + len(payload)
	copy(clean[second:], pre)
	p := snrMeanPower(clean[lead : lead+len(pre)])
	noisy := append([]float64(nil), clean...)
	snrAddAWGN(noisy, p, snr, rand.New(rand.NewSource(int64(4000+trial+bw))))
	first := sync.Detect(noisy[:second], 0.10)
	if !first.Found || !first.PreBurstNoise.Valid() {
		return 0, snr, false
	}
	r := sync.DetectInsideBurst(noisy, 0.10, first.PreBurstNoise)
	// Prefer the lock nearest the second preamble.
	if !r.Found || absIntSyncTest(r.Offset-second) > 48 {
		tail := noisy[second-80:]
		r = sync.DetectInsideBurst(tail, 0.10, first.PreBurstNoise)
		if !r.Found {
			return 0, snr, false
		}
	}
	return r.SNRDb, snr, r.SNRValid
}

func snrMeanPower(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	var p float64
	for _, v := range x {
		p += v * v
	}
	return p / float64(len(x))
}

func snrAddAWGN(buf []float64, sigPower, snrDB float64, rng *rand.Rand) {
	if sigPower < 1e-18 {
		sigPower = 1e-18
	}
	noiseVar := sigPower / math.Pow(10, snrDB/10) * (6000.0 / 2500.0)
	sigma := math.Sqrt(noiseVar)
	for i := range buf {
		buf[i] += rng.NormFloat64() * sigma
	}
}

func snrAddTone(x []float64, hz, amp float64) {
	for i := range x {
		x[i] += amp * math.Sin(2*math.Pi*hz*float64(i)/float64(proto.SampleRate))
	}
}

func snrAttenuate(x []float64, lo, hi, gain float64) []float64 {
	nfft := dsp.NextPow2(len(x) + 256)
	spec := make([]complex128, nfft)
	for i, v := range x {
		spec[i] = complex(v, 0)
	}
	dsp.FFT(spec)
	binHz := float64(proto.SampleRate) / float64(nfft)
	for k := 0; k < nfft; k++ {
		f := float64(k) * binHz
		if k > nfft/2 {
			f = float64(nfft-k) * binHz
		}
		if f >= lo && f <= hi {
			spec[k] *= complex(gain, 0)
		}
	}
	dsp.IFFT(spec)
	out := make([]float64, len(x))
	for i := range out {
		out[i] = real(spec[i])
	}
	return out
}

func snrMedian(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	cp := append([]float64(nil), v...)
	sort.Float64s(cp)
	n := len(cp)
	if n%2 == 1 {
		return cp[n/2]
	}
	return 0.5 * (cp[n/2-1] + cp[n/2])
}

func absIntSyncTest(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
