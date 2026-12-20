package dsp

import (
	"math"
	"sort"

	"github.com/e14tech/ionlink/internal/proto"
)

const (
	busyFFT     = 512
	busyHop     = 120 // 10 ms at 12 kHz
	busyLoHz    = 300.0
	busyHiHz    = 2800.0
	busyHistSec = 2.0
	busyNeed    = 2 // consecutive blocks = 20 ms
	busyHangMs  = 300
)

// BusyDetector is a 512-pt FFT spectral occupancy detector for listen-before-talk.
type BusyDetector struct {
	win      []float64
	hopBuf   []float64
	hist     [][]float64 // per-bin power history for non-busy, non-TX blocks
	bandHist []float64
	histN    int
	floor    []float64
	bandFl   float64
	consec   int
	hang     int // samples remaining in hang timer
	busy     bool
	tx       bool
	chirp    bool
	learned  int
	floorAge int
	binLo    int
	binHi    int
	hann     []float64
	scratch  []complex128
}

// NewBusyDetector builds a detector for 12 kHz PCM.
func NewBusyDetector() *BusyDetector {
	d := &BusyDetector{
		hann:    make([]float64, busyFFT),
		scratch: make([]complex128, busyFFT),
		floor:   make([]float64, busyFFT/2+1),
	}
	for i := 0; i < busyFFT; i++ {
		d.hann[i] = 0.5 * (1 - math.Cos(2*math.Pi*float64(i)/float64(busyFFT-1)))
	}
	binHz := float64(proto.SampleRate) / float64(busyFFT)
	d.binLo = int(math.Ceil(busyLoHz / binHz))
	d.binHi = int(math.Floor(busyHiHz / binHz))
	if d.binLo < 1 {
		d.binLo = 1
	}
	if d.binHi > busyFFT/2 {
		d.binHi = busyFFT / 2
	}
	nBins := d.binHi - d.binLo + 1
	_ = nBins
	histSec := busyHistSec
	maxHist := int(histSec*float64(proto.SampleRate)/float64(busyHop) + 0.5)
	if maxHist < 8 {
		maxHist = 8
	}
	d.histN = maxHist
	for k := range d.floor {
		d.floor[k] = 1e-12
	}
	return d
}

// SetTX freezes the noise floor while the local station is transmitting.
func (d *BusyDetector) SetTX(on bool) { d.tx = on }

// SetChirpLock ORs an active chirp/rxLock into the busy state.
func (d *BusyDetector) SetChirpLock(on bool) { d.chirp = on }

// Busy reports whether the channel is occupied, including the 300 ms hang.
func (d *BusyDetector) Busy() bool {
	return d.busy || d.chirp || d.hang > 0
}

// Push feeds capture samples and updates the busy state.
func (d *BusyDetector) Push(samples []float64) {
	if d == nil || len(samples) == 0 {
		if d != nil && d.hang > 0 {
			d.hang -= len(samples)
			if d.hang < 0 {
				d.hang = 0
			}
		}
		return
	}
	d.hopBuf = append(d.hopBuf, samples...)
	for len(d.hopBuf) >= busyFFT {
		d.analyze(d.hopBuf[:busyFFT])
		d.hopBuf = d.hopBuf[busyHop:]
		if d.hang > 0 {
			d.hang -= busyHop
			if d.hang < 0 {
				d.hang = 0
			}
		}
	}
}

func (d *BusyDetector) analyze(block []float64) {
	for i := 0; i < busyFFT; i++ {
		d.scratch[i] = complex(block[i]*d.hann[i], 0)
	}
	FFT(d.scratch)
	nSpec := busyFFT/2 + 1
	pow := make([]float64, nSpec)
	for k := 0; k < nSpec; k++ {
		pow[k] = Mag2(d.scratch[k])
	}

	band := pow[d.binLo : d.binHi+1]
	var bandE float64
	for _, p := range band {
		bandE += p
	}
	bandE /= float64(len(band))

	floorE := d.bandFl
	if floorE < 1e-18 {
		var sum float64
		for k := d.binLo; k <= d.binHi; k++ {
			sum += d.floor[k]
		}
		floorE = sum / float64(len(band))
	}
	if floorE < 1e-18 {
		floorE = 1e-18
	}

	// Spectral flatness: geometric mean / arithmetic mean.
	var logSum, arith float64
	for _, p := range band {
		if p < 1e-18 {
			p = 1e-18
		}
		logSum += math.Log(p)
		arith += p
	}
	arith /= float64(len(band))
	flat := math.Exp(logSum/float64(len(band))) / (arith + 1e-18)

	med := medianCopy(band)
	tone := false
	for i, p := range band {
		binFloor := d.floor[d.binLo+i]
		if binFloor < 1e-18 {
			binFloor = 1e-18
		}
		// Spec: any bin > +10 dB above band median. Also require the bin
		// to sit above its own noise floor so AWGN peaks do not chatter.
		if p > med*10 && p > binFloor*10 {
			tone = true
			break
		}
	}

	energyHot := bandE > floorE*math.Pow(10, 0.6) // +6 dB
	shaped := flat < 0.40 || tone
	trigger := d.learned >= 20 && energyHot && shaped

	if trigger {
		d.consec++
	} else {
		d.consec = 0
	}
	wasBusy := d.busy
	if d.consec >= busyNeed {
		d.busy = true
		d.hang = proto.SampleRate * busyHangMs / 1000
	} else if d.busy && d.hang <= 0 && !trigger {
		d.busy = false
	}
	if wasBusy && !d.busy && d.hang <= 0 {
		d.hang = 0
	}

	// Update rolling noise floor only on non-busy, non-TX blocks.
	// The first blocks always train the floor so a cold start cannot
	// treat ordinary AWGN as a +6 dB occupancy event.
	if !d.tx && !d.chirp && (d.learned < 20 || (!d.busy && !trigger)) {
		d.hist = append(d.hist, pow)
		d.bandHist = append(d.bandHist, bandE)
		if len(d.hist) > d.histN {
			d.hist = d.hist[len(d.hist)-d.histN:]
		}
		if len(d.bandHist) > d.histN {
			d.bandHist = d.bandHist[len(d.bandHist)-d.histN:]
		}
		d.floorAge++
		if d.learned < 20 || d.floorAge >= 8 {
			d.recomputeFloor()
			d.floorAge = 0
		}
		if d.learned < 20 {
			d.learned++
		}
	}
}

func (d *BusyDetector) recomputeFloor() {
	if len(d.hist) == 0 {
		return
	}
	n := len(d.hist)
	idx := n / 5 // 20th percentile
	if idx >= n {
		idx = n - 1
	}
	col := make([]float64, n)
	for k := d.binLo; k <= d.binHi; k++ {
		for i := 0; i < n; i++ {
			col[i] = d.hist[i][k]
		}
		sort.Float64s(col)
		d.floor[k] = col[idx]
		if d.floor[k] < 1e-18 {
			d.floor[k] = 1e-18
		}
	}
	if len(d.bandHist) > 0 {
		b := append([]float64(nil), d.bandHist...)
		sort.Float64s(b)
		d.bandFl = b[len(b)/5]
		if d.bandFl < 1e-18 {
			d.bandFl = 1e-18
		}
	}
}

func medianCopy(x []float64) float64 {
	if len(x) == 0 {
		return 1e-18
	}
	c := append([]float64(nil), x...)
	sort.Float64s(c)
	m := c[len(c)/2]
	if m < 1e-18 {
		return 1e-18
	}
	return m
}
