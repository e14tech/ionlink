package snrtrack

import "math"

const (
	noiseSampleRate   = 12000
	noiseChunkSamples = 1024
	noiseHistCap      = 24
	noiseMaxAge       = 30 * noiseSampleRate
	noiseRMSFloor     = 1e-9
	noiseImpulseLen   = 32
	noiseImpulseFrac  = 0.5
	noiseJumpRatio    = 10.0 // 10 dB
	noiseRecentKeep   = 3
	noiseFilterDrop   = 0.1 // 10 dB
	noiseCarrierRatio = 8.0
	noiseCarrierHz    = 25.0
	noiseSub500Hz     = 150.0
	noiseSub2300Hz    = 100.0
	noiseBand500Lo    = 1200.0
	noiseBand500Hi    = 1800.0
	noiseBand2300Lo   = 470.0
	noiseBand2300Hi   = 2530.0
)

// NoiseTracker estimates mean noise density from idle audio between bursts.
// Histories for 500 Hz and 2300 Hz are independent and are filled from the
// same idle samples. The tracker holds no goroutines and does not modify
// caller slices.
type NoiseTracker struct {
	pending      []float64
	pendingStart int64
	nextStart    int64
	haveStream   bool
	hist500      []noiseChunk
	hist2300     []noiseChunk
	recentPower  []float64
}

type noiseChunk struct {
	end     int64
	power   float64
	bin0    int
	binHz   float64
	density []float64
}

// NewNoiseTracker returns an empty noise tracker.
func NewNoiseTracker() *NoiseTracker {
	return &NoiseTracker{
		pending: make([]float64, 0, noiseChunkSamples),
	}
}

// AddGap feeds received audio. idle is true only for audio between bursts,
// excluding local transmission and 10 ms guards around bursts. Non-idle
// audio is ignored and any partial chunk is discarded. Contiguous idle
// calls are concatenated; a gap in start discards a partial chunk. Output
// is independent of how contiguous idle input is split.
func (n *NoiseTracker) AddGap(samples []float64, start int64, idle bool) {
	if n == nil {
		return
	}
	if !idle {
		n.pending = n.pending[:0]
		n.haveStream = false
		return
	}
	if len(samples) == 0 {
		return
	}
	if n.haveStream && start != n.nextStart {
		n.pending = n.pending[:0]
	}
	if len(n.pending) == 0 {
		n.pendingStart = start
	}
	n.haveStream = true
	n.nextStart = start + int64(len(samples))

	off := 0
	for off < len(samples) {
		need := noiseChunkSamples - len(n.pending)
		take := len(samples) - off
		if take > need {
			take = need
		}
		n.pending = append(n.pending, samples[off:off+take]...)
		off += take
		if len(n.pending) == noiseChunkSamples {
			n.finishChunk(n.pending, n.pendingStart)
			n.pending = n.pending[:0]
			n.pendingStart += noiseChunkSamples
		}
	}
}

// Snapshot returns the mean noise density for bwHz (500 or 2300) using
// chunks retained at sample clock now. Chunks older than 30 seconds are
// discarded. The result is invalid when no usable history remains.
func (n *NoiseTracker) Snapshot(bwHz int, now int64) Noise {
	out := Noise{BWHz: bwHz}
	if n == nil {
		return out
	}
	if bwHz != 500 && bwHz != 2300 {
		return out
	}
	hist := n.history(bwHz)
	kept := expireChunks(*hist, now)
	*hist = kept
	if len(kept) == 0 {
		return out
	}
	dens, bin0, binHz := meanSpectrum(kept)
	if len(dens) == 0 || binHz <= 0 {
		return out
	}
	lo, hi, subW := noiseBand(bwHz)
	surv := dropFiltered(dens, bin0, binHz, lo, hi, subW)
	if len(surv) == 0 {
		return out
	}
	remain := dropCarriers(dens, surv, bin0, binHz)
	if len(remain) == 0 {
		return out
	}
	var sum float64
	for _, i := range remain {
		sum += dens[i]
	}
	mean := sum / float64(len(remain))
	if !finitePositive(mean) {
		return out
	}
	out.Density = mean
	out.Valid = true
	return out
}

// Reset clears both bandwidth histories and any partial chunk.
func (n *NoiseTracker) Reset() {
	if n == nil {
		return
	}
	n.pending = n.pending[:0]
	n.pendingStart = 0
	n.nextStart = 0
	n.haveStream = false
	n.hist500 = nil
	n.hist2300 = nil
	n.recentPower = n.recentPower[:0]
}

func (n *NoiseTracker) history(bwHz int) *[]noiseChunk {
	if bwHz == 500 {
		return &n.hist500
	}
	return &n.hist2300
}

func (n *NoiseTracker) finishChunk(samples []float64, start int64) {
	power, ok := chunkPower(samples)
	if !ok {
		return
	}
	end := start + noiseChunkSamples
	n.tryStore(500, samples, end, power)
	n.tryStore(2300, samples, end, power)
	n.pushRecent(power)
}

func (n *NoiseTracker) tryStore(bwHz int, samples []float64, end int64, power float64) {
	hist := n.history(bwHz)
	*hist = expireChunks(*hist, end)
	if n.jumpReject(*hist, power) {
		return
	}
	dens, bin0, binHz, ok := bandDensity(samples, bwHz)
	if !ok {
		return
	}
	ch := noiseChunk{end: end, power: power, bin0: bin0, binHz: binHz, density: dens}
	*hist = append(*hist, ch)
	if len(*hist) > noiseHistCap {
		*hist = append([]noiseChunk(nil), (*hist)[len(*hist)-noiseHistCap:]...)
	}
}

// jumpReject drops a chunk more than 10 dB above the median power of the
// retained history, unless the most recent chunks agree on the higher
// level. A 110 ms turnaround yields at most one 1024-sample chunk, so a
// single leftover burst chunk is rejected while a sustained rise is kept
// once consecutive chunks match.
func (n *NoiseTracker) jumpReject(hist []noiseChunk, power float64) bool {
	if len(hist) < 3 {
		return false
	}
	powers := make([]float64, len(hist))
	for i, c := range hist {
		powers[i] = c.power
	}
	med := median(powers)
	if med <= 0 || power <= noiseJumpRatio*med {
		return false
	}
	agree := 0
	if power > noiseJumpRatio*med {
		agree++
	}
	for i := len(n.recentPower) - 1; i >= 0 && len(n.recentPower)-i < noiseRecentKeep-1; i-- {
		if n.recentPower[i] > noiseJumpRatio*med {
			agree++
		}
	}
	return agree < 2
}

func (n *NoiseTracker) pushRecent(power float64) {
	n.recentPower = append(n.recentPower, power)
	if len(n.recentPower) > noiseRecentKeep {
		n.recentPower = append([]float64(nil), n.recentPower[len(n.recentPower)-noiseRecentKeep:]...)
	}
}

func chunkPower(samples []float64) (float64, bool) {
	if len(samples) != noiseChunkSamples {
		return 0, false
	}
	silent := true
	var sum float64
	for _, v := range samples {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		if v != 0 {
			silent = false
		}
		sum += v * v
	}
	if silent {
		return 0, false
	}
	rms := math.Sqrt(sum / float64(len(samples)))
	if rms < noiseRMSFloor {
		return 0, false
	}
	if impulseChunk(samples, sum) {
		return 0, false
	}
	return sum / float64(len(samples)), true
}

// impulseChunk reports whether the loudest 32 consecutive samples hold more
// than 50% of the chunk energy. The search is a sliding window of 32
// samples across the whole chunk.
func impulseChunk(samples []float64, energy float64) bool {
	if energy <= 0 || len(samples) < noiseImpulseLen {
		return false
	}
	var win float64
	for i := 0; i < noiseImpulseLen; i++ {
		win += samples[i] * samples[i]
	}
	best := win
	for i := noiseImpulseLen; i < len(samples); i++ {
		win += samples[i]*samples[i] - samples[i-noiseImpulseLen]*samples[i-noiseImpulseLen]
		if win > best {
			best = win
		}
	}
	return best > noiseImpulseFrac*energy
}

func bandDensity(samples []float64, bwHz int) (dens []float64, bin0 int, binHz float64, ok bool) {
	spec, binHz := oneSidedDensity(samples)
	if len(spec) == 0 || binHz <= 0 {
		return nil, 0, 0, false
	}
	lo, hi, _ := noiseBand(bwHz)
	bins := binsIn(len(spec), binHz, lo, hi)
	if len(bins) == 0 {
		return nil, 0, 0, false
	}
	dens = make([]float64, len(bins))
	for i, k := range bins {
		dens[i] = spec[k]
	}
	return dens, bins[0], binHz, true
}

func noiseBand(bwHz int) (lo, hi, sub float64) {
	if bwHz == 500 {
		return noiseBand500Lo, noiseBand500Hi, noiseSub500Hz
	}
	return noiseBand2300Lo, noiseBand2300Hi, noiseSub2300Hz
}

func expireChunks(hist []noiseChunk, now int64) []noiseChunk {
	if len(hist) == 0 {
		return hist
	}
	i := 0
	for i < len(hist) && now-hist[i].end > noiseMaxAge {
		i++
	}
	if i == 0 {
		return hist
	}
	if i >= len(hist) {
		return nil
	}
	return append([]noiseChunk(nil), hist[i:]...)
}

func meanSpectrum(hist []noiseChunk) (dens []float64, bin0 int, binHz float64) {
	if len(hist) == 0 {
		return nil, 0, 0
	}
	n := len(hist[0].density)
	dens = make([]float64, n)
	for _, c := range hist {
		if len(c.density) != n {
			return nil, 0, 0
		}
		for i, d := range c.density {
			dens[i] += d
		}
	}
	inv := 1 / float64(len(hist))
	for i := range dens {
		dens[i] *= inv
	}
	return dens, hist[0].bin0, hist[0].binHz
}

func dropFiltered(dens []float64, bin0 int, binHz, lo, hi, subW float64) []int {
	ranges := splitSubbands(lo, hi, subW)
	type sub struct {
		idx []int
		med float64
	}
	subs := make([]sub, 0, len(ranges))
	meds := make([]float64, 0, len(ranges))
	for _, r := range ranges {
		var idx []int
		var vals []float64
		for i := range dens {
			f := float64(bin0+i) * binHz
			if f+1e-9 >= r[0] && f-1e-9 <= r[1] {
				idx = append(idx, i)
				vals = append(vals, dens[i])
			}
		}
		if len(vals) == 0 {
			continue
		}
		m := median(vals)
		subs = append(subs, sub{idx: idx, med: m})
		meds = append(meds, m)
	}
	if len(subs) == 0 {
		return nil
	}
	ref := median(meds)
	var surv []int
	for _, s := range subs {
		if ref > 0 && s.med < noiseFilterDrop*ref {
			continue
		}
		surv = append(surv, s.idx...)
	}
	return surv
}

func dropCarriers(dens []float64, surv []int, bin0 int, binHz float64) []int {
	if len(surv) == 0 {
		return nil
	}
	vals := make([]float64, len(surv))
	for i, idx := range surv {
		vals[i] = dens[idx]
	}
	med := median(vals)
	var peaks []int
	if med > 0 {
		for _, idx := range surv {
			if dens[idx] > noiseCarrierRatio*med {
				peaks = append(peaks, idx)
			}
		}
	}
	excl := make(map[int]bool, len(surv))
	for _, p := range peaks {
		fp := float64(bin0+p) * binHz
		for _, idx := range surv {
			f := float64(bin0+idx) * binHz
			if math.Abs(f-fp) <= noiseCarrierHz+1e-9 {
				excl[idx] = true
			}
		}
	}
	remain := make([]int, 0, len(surv))
	for _, idx := range surv {
		if !excl[idx] {
			remain = append(remain, idx)
		}
	}
	return remain
}

func splitSubbands(lo, hi, width float64) [][2]float64 {
	if hi <= lo || width <= 0 {
		return nil
	}
	var blocks [][2]float64
	for f := lo; f < hi-1e-9; f += width {
		end := f + width
		if end > hi {
			end = hi
		}
		blocks = append(blocks, [2]float64{f, end})
	}
	if len(blocks) >= 2 {
		last := blocks[len(blocks)-1]
		if last[1]-last[0] < width-1e-6 {
			blocks[len(blocks)-2][1] = last[1]
			blocks = blocks[:len(blocks)-1]
		}
	}
	return blocks
}

func binsIn(nSpec int, binHz, lo, hi float64) []int {
	if nSpec <= 0 || binHz <= 0 {
		return nil
	}
	var out []int
	last := nSpec - 1
	for k := 1; k <= last; k++ {
		f := float64(k) * binHz
		if f+1e-9 >= lo && f-1e-9 <= hi {
			out = append(out, k)
		}
	}
	return out
}

func oneSidedDensity(samples []float64) (dens []float64, binHz float64) {
	n := len(samples)
	if n < 2 || n&(n-1) != 0 {
		return nil, 0
	}
	w := hann(n)
	spec := make([]complex128, n)
	var W float64
	for i := 0; i < n; i++ {
		W += w[i] * w[i]
		spec[i] = complex(samples[i]*w[i], 0)
	}
	if W <= 0 {
		return nil, 0
	}
	fftRadix2(spec)
	binHz = float64(noiseSampleRate) / float64(n)
	dens = make([]float64, n/2+1)
	scale := 2.0 / (float64(n) * W * binHz)
	for k := 1; k < n/2; k++ {
		re, im := real(spec[k]), imag(spec[k])
		dens[k] = scale * (re*re + im*im)
	}
	return dens, binHz
}

func hann(n int) []float64 {
	w := make([]float64, n)
	if n <= 1 {
		if n == 1 {
			w[0] = 1
		}
		return w
	}
	den := float64(n - 1)
	for i := 0; i < n; i++ {
		w[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/den)
	}
	return w
}

func fftRadix2(x []complex128) {
	n := len(x)
	if n <= 1 {
		return
	}
	j := 0
	for i := 1; i < n; i++ {
		bit := n >> 1
		for j&bit != 0 {
			j ^= bit
			bit >>= 1
		}
		j ^= bit
		if i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	for length := 2; length <= n; length <<= 1 {
		half := length >> 1
		ang := -2 * math.Pi / float64(length)
		wlen := complex(math.Cos(ang), math.Sin(ang))
		for i := 0; i < n; i += length {
			w := complex(1, 0)
			for k := 0; k < half; k++ {
				u := x[i+k]
				v := x[i+k+half] * w
				x[i+k] = u + v
				x[i+k+half] = u - v
				w *= wlen
			}
		}
	}
}

func median(v []float64) float64 {
	n := len(v)
	if n == 0 {
		return 0
	}
	cp := append([]float64(nil), v...)
	// insertion sort is enough for the small slices used here
	for i := 1; i < n; i++ {
		x := cp[i]
		j := i
		for j > 0 && cp[j-1] > x {
			cp[j] = cp[j-1]
			j--
		}
		cp[j] = x
	}
	if n%2 == 1 {
		return cp[n/2]
	}
	return 0.5 * (cp[n/2-1] + cp[n/2])
}

func finitePositive(v float64) bool {
	return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}
