package phy

import (
	"math"
	"math/rand"
	"os"
	"runtime"
	"sync"
	"testing"

	"github.com/e14tech/ionlink/internal/dsp"
)

func mfskAddAWGN2500(samples []float64, snrDB float64, rng *rand.Rand) {
	var p float64
	for _, x := range samples {
		p += x * x
	}
	if len(samples) == 0 {
		return
	}
	p /= float64(len(samples))
	if p < 1e-18 {
		p = 1e-18
	}
	snr := math.Pow(10, snrDB/10)
	pNoise2500 := p / snr
	sigma := math.Sqrt(pNoise2500 * 6000.0 / 2500.0)
	for i := range samples {
		samples[i] += rng.NormFloat64() * sigma
	}
}

func mfskAddNoiseFromPower(samples []float64, sigPower, snrDB float64, rng *rand.Rand) {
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

func mfskConcatLead(lead []float64, frame []float64) []float64 {
	out := make([]float64, len(lead)+len(frame)+64)
	copy(out, lead)
	copy(out[len(lead):], frame)
	return out
}

func mfskShiftClipCFO(x []float64, hz float64) []float64 {
	analytic := dsp.Hilbert(x)
	out := make([]float64, len(x))
	w := 2 * math.Pi * hz / float64(mfskSampleRate)
	phase := 0.0
	for i, a := range analytic {
		out[i] = real(a * dsp.Expj(phase))
		phase += w
	}
	return out
}

func mfskRunParallel(n int, fn func(trial int)) {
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

func mfskSweepEnabled(t *testing.T) {
	t.Helper()
	if os.Getenv("IONLINK_FSK_SWEEP") != "1" {
		t.Skip("set IONLINK_FSK_SWEEP=1 to run")
	}
}

func mfskAbsFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func fskCtrlParseBits(s string) []byte {
	out := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '1' {
			out[i] = 1
		}
	}
	return out
}

func fskCtrlBitsString(bits []byte) string {
	b := make([]byte, len(bits))
	for i, v := range bits {
		if v&1 != 0 {
			b[i] = '1'
		} else {
			b[i] = '0'
		}
	}
	return string(b)
}

func fskCtrlAddAWGN2500(samples []float64, snrDB float64, rng *rand.Rand) {
	mfskAddAWGN2500(samples, snrDB, rng)
}

func fskCtrlConcatLead(lead []float64, frame []float64) []float64 { return mfskConcatLead(lead, frame) }

func fskCtrlGoldenShortPayload() []byte {
	bits, err := PackFSKCtrlShort(FSKCtrlShortFrame{Type: FSKCtrlShortACK, Session: 0xA5, APP: true, SACK: 0x55, NextExp: 0x3C, Gear: 6, Length: 2})
	if err != nil {
		panic(err)
	}
	return bits
}

func fskCtrlGoldenLongPayload() []byte {
	bits, err := PackFSKCtrlLong(FSKCtrlLongFrame{
		Purpose: FSKCtrlPurposeCall, Session: 0x2A,
		To: "CQ", From: "KE0CPH",
		Bandwidth: 1, FeatureLevel: 9, TestOnly: true,
	})
	if err != nil {
		panic(err)
	}
	return bits
}

func gearLAddAWGN2500(samples []float64, snrDB float64, rng *rand.Rand) {
	mfskAddAWGN2500(samples, snrDB, rng)
}

func gearLConcatLead(lead []float64, frame []float64) []float64 { return mfskConcatLead(lead, frame) }

func gearLTestPayload(n int, seed int64) []byte {
	rng := rand.New(rand.NewSource(seed))
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(rng.Intn(256))
	}
	return out
}

func gearLTestHeader(session, seq byte, n int) GearLHeader {
	return GearLHeader{Type: GearLDataType, Session: session, Seq: seq, Length: n}
}

func gearLAbsInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func gearLAbsFloat(v float64) float64 { return mfskAbsFloat(v) }
