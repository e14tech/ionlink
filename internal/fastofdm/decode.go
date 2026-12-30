package fastofdm

import (
	"fmt"
	"math"

	"github.com/e14tech/ionlink/internal/dsp"
)

// Options selects optional filters for one decode call.
type Options struct {
	FilterSession   bool
	Session         int
	FreqWindow      bool
	FreqCenterHz    float64
	FreqHalfWidthHz float64
}

// Result is a successfully CRC-checked OFDM reply.
type Result struct {
	Detection
	Payload []byte
	// DecisionDirected is always false: the failed-CRC re-estimation pass
	// was dropped. The field is kept so callers can report the flag.
	DecisionDirected bool
}

type chanEst struct {
	h     [][]complex128 // [sym][bin]
	noise []float64      // per-bin noise power
	cfo   float64
}

func knownSign(s *spec, sym int) float64 {
	if sym >= 0 && sym < preambleSyms {
		return preambleCover[sym]
	}
	_ = s
	return 1
}

func estimateKnownH(bins []complex128, sign float64) []complex128 {
	h := make([]complex128, nBins)
	for k := 0; k < nBins; k++ {
		x := knownBins[k] * complex(sign, 0)
		if dsp.Mag2(x) < 1e-18 {
			continue
		}
		h[k] = bins[k] / x
	}
	return h
}

func phaseDelta(h1, h2 []complex128) (float64, float64) {
	var c complex128
	var e1, e2 float64
	for k := 0; k < nBins; k++ {
		c += h2[k] * dsp.Conj(h1[k])
		e1 += dsp.Mag2(h1[k])
		e2 += dsp.Mag2(h2[k])
	}
	coh := 0.0
	if e1 > 0 && e2 > 0 {
		coh = dsp.Mag(c) / math.Sqrt(e1*e2)
	}
	return math.Atan2(imag(c), real(c)), coh
}

func knownHAt(samples []float64, s *spec, start, sym int, cfo float64) []complex128 {
	base := removeCFO(samples[start:start+s.samples()], cfo)
	return estimateKnownH(symbolBins(base, 0, sym), knownSign(s, sym))
}

func cfoFromDelta(dph, dt float64) float64 {
	if dt <= 0 || !finite(dph) {
		return 0
	}
	df := dph / (2 * math.Pi * dt)
	lim := 0.45 / dt // stay inside the unambiguous ±1/(2 dt) range
	if df > lim {
		df = lim
	}
	if df < -lim {
		df = -lim
	}
	return df
}

func refineCFOFromKnown(samples []float64, s *spec, start int, cfo float64) float64 {
	// Stage 1: adjacent preamble symbols, unambiguous about ±18.75 Hz.
	var sum float64
	n := 0
	dtSym := float64(symbolLen) / float64(sampleRate)
	for sym := 0; sym < preambleSyms-1; sym++ {
		h1 := knownHAt(samples, s, start, sym, cfo)
		h2 := knownHAt(samples, s, start, sym+1, cfo)
		dph, coh := phaseDelta(h1, h2)
		if coh < 0.25 {
			continue
		}
		sum += dph
		n++
	}
	if n > 0 {
		cfo += cfoFromDelta(sum/float64(n), dtSym)
	}

	later := laterKnownSyms(s)
	prevSym := 2.5
	prevKnown := -1
	for _, sym := range later {
		var prevH []complex128
		if prevKnown < 0 {
			prevH = averagePreambleH(samples, s, start, cfo)
		} else {
			prevH = smoothH(knownHAt(samples, s, start, prevKnown, cfo))
		}
		h := smoothH(knownHAt(samples, s, start, sym, cfo))
		dt := (float64(sym) - prevSym) * dtSym
		dph, coh := phaseDelta(prevH, h)
		if coh >= 0.35 {
			cfo += cfoFromDelta(dph, dt)
		}
		prevKnown = sym
		prevSym = float64(sym)
	}
	return cfo
}

func laterKnownSyms(s *spec) []int {
	var out []int
	for _, sym := range s.knownAt {
		if sym >= preambleSyms {
			out = append(out, sym)
		}
	}
	return out
}

func averagePreambleH(samples []float64, s *spec, start int, cfo float64) []complex128 {
	pre := make([]complex128, nBins)
	for sym := 0; sym < preambleSyms; sym++ {
		h := knownHAt(samples, s, start, sym, cfo)
		for k := 0; k < nBins; k++ {
			pre[k] += h[k]
		}
	}
	inv := complex(1/float64(preambleSyms), 0)
	for k := 0; k < nBins; k++ {
		pre[k] *= inv
	}
	return pre
}

func smoothH(h []complex128) []complex128 {
	// Light 3-bin smoother. A 2 ms path rotates about 0.59 rad per bin,
	// so the centre weight stays high enough to keep that response.
	out := make([]complex128, nBins)
	for k := 0; k < nBins; k++ {
		var acc complex128
		var w float64
		for d, wt := range []float64{0.2, 0.6, 0.2} {
			j := k + d - 1
			if j < 0 || j >= nBins {
				continue
			}
			acc += h[j] * complex(wt, 0)
			w += wt
		}
		if w > 0 {
			out[k] = acc / complex(w, 0)
		}
	}
	return out
}

func interpolateH(s *spec, pre []complex128, knownH map[int][]complex128) [][]complex128 {
	out := make([][]complex128, s.totalSyms)
	for i := 0; i < s.totalSyms; i++ {
		out[i] = make([]complex128, nBins)
	}
	anchors := []float64{2.5}
	anchorH := [][]complex128{pre}
	for _, sym := range laterKnownSyms(s) {
		anchors = append(anchors, float64(sym))
		anchorH = append(anchorH, knownH[sym])
	}
	for a := 0; a < len(anchors)-1; a++ {
		i0, i1 := anchors[a], anchors[a+1]
		h0, h1 := anchorH[a], anchorH[a+1]
		span := i1 - i0
		if span <= 0 {
			continue
		}
		start := int(math.Ceil(i0))
		end := int(math.Floor(i1))
		for sym := start; sym <= end; sym++ {
			f := (float64(sym) - i0) / span
			for k := 0; k < nBins; k++ {
				out[sym][k] = h0[k]*complex(1-f, 0) + h1[k]*complex(f, 0)
			}
		}
	}
	for sym := 0; sym < preambleSyms; sym++ {
		copy(out[sym], pre)
	}
	last := int(anchors[len(anchors)-1])
	for sym := last; sym < s.totalSyms; sym++ {
		copy(out[sym], anchorH[len(anchorH)-1])
	}
	return out
}

func preambleNoise(knownH map[int][]complex128) []float64 {
	noise := make([]float64, nBins)
	pairs := 0
	for sym := 0; sym < preambleSyms-1; sym++ {
		h1, h2 := knownH[sym], knownH[sym+1]
		if h1 == nil || h2 == nil {
			continue
		}
		for k := 0; k < nBins; k++ {
			noise[k] += 0.5 * dsp.Mag2(h2[k]-h1[k])
		}
		pairs++
	}
	for k := 0; k < nBins; k++ {
		if pairs > 0 {
			noise[k] /= float64(pairs)
		}
		if noise[k] < 1e-12 {
			noise[k] = 1e-12
		}
	}
	return noise
}

func estimateChannel(samples []float64, s *spec, start int, cfo float64) chanEst {
	cfo = refineCFOFromKnown(samples, s, start, cfo)
	knownH := map[int][]complex128{}
	for _, sym := range s.knownAt {
		h := knownHAt(samples, s, start, sym, cfo)
		if sym >= preambleSyms {
			h = smoothH(h)
		}
		knownH[sym] = h
	}
	pre := make([]complex128, nBins)
	for sym := 0; sym < preambleSyms; sym++ {
		for k := 0; k < nBins; k++ {
			pre[k] += knownH[sym][k]
		}
	}
	inv := complex(1/float64(preambleSyms), 0)
	for k := 0; k < nBins; k++ {
		pre[k] *= inv
	}
	return chanEst{h: interpolateH(s, pre, knownH), noise: preambleNoise(knownH), cfo: cfo}
}

func mmseEqualize(bins, h []complex128, noise []float64) (eq []complex128, rel float64) {
	eq = make([]complex128, nBins)
	var rsum float64
	for k := 0; k < nBins; k++ {
		p := dsp.Mag2(h[k])
		nk := 1e-6
		if k < len(noise) {
			nk = noise[k]
		}
		den := p + nk
		if den < 1e-18 {
			continue
		}
		eq[k] = bins[k] * dsp.Conj(h[k]) / complex(den, 0)
		rsum += p / den
	}
	return eq, rsum / float64(nBins)
}

func postMMSESINR(rel float64) float64 {
	if rel < 1e-6 {
		rel = 1e-6
	}
	if rel > 0.999 {
		rel = 0.999
	}
	sinr := rel / (1 - rel)
	if sinr > 64 {
		sinr = 64
	}
	return sinr
}

func softFromSC(s *spec, sc []complex128, rel float64) []float64 {
	// Remove the MMSE gain bias, then weight by post-MMSE SINR.
	if rel < 1e-6 {
		rel = 1e-6
	}
	inv := 1 / rel
	sinr := postMMSESINR(rel)
	if s.bitsPerSym == 1 {
		out := make([]float64, nBins)
		for i, v := range sc {
			out[i] = 2 * real(v) * inv * sinr
		}
		return out
	}
	out := make([]float64, nBins*2)
	q := math.Sqrt2 * sinr * inv
	for i, v := range sc {
		out[2*i] = q * real(v)
		out[2*i+1] = q * imag(v)
	}
	return out
}

func decideSC(s *spec, v complex128) complex128 {
	if s.bitsPerSym == 1 {
		if real(v) >= 0 {
			return 1
		}
		return -1
	}
	re, im := 1.0, 1.0
	if real(v) < 0 {
		re = -1
	}
	if imag(v) < 0 {
		im = -1
	}
	g := math.Sqrt2 / 2
	return complex(re*g, im*g)
}

func correctCommonPhase(s *spec, sc []complex128) []complex128 {
	var c complex128
	for _, v := range sc {
		c += v * dsp.Conj(decideSC(s, v))
	}
	ph := math.Atan2(imag(c), real(c))
	if math.Abs(ph) > 0.6 {
		// A large jump is more likely a bad decision than residual phase.
		return sc
	}
	rot := dsp.Expj(-ph)
	out := make([]complex128, len(sc))
	for i, v := range sc {
		out[i] = v * rot
	}
	return out
}

func demodSoft(samples []float64, s *spec, start int, cfo float64) ([]float64, chanEst) {
	est := estimateChannel(samples, s, start, cfo)
	base := removeCFO(samples[start:start+s.samples()], est.cfo)
	soft := make([]float64, 0, s.positions*s.bitsPerSym)
	for _, sym := range s.dataAt {
		bins := symbolBins(base, 0, sym)
		eq, rel := mmseEqualize(bins, est.h[sym], est.noise)
		sc := correctCommonPhase(s, idft9(eq))
		soft = append(soft, softFromSC(s, sc, rel)...)
	}
	return soft, est
}

func estimateSNR(samples []float64, d Detection) (float64, bool) {
	s := specOf(d.Type)
	if s == nil || d.Start < 0 || d.Start+s.samples() > len(samples) {
		return 0, false
	}
	if !allFinite(samples[d.Start : d.Start+s.samples()]) {
		return 0, false
	}
	est := estimateChannel(samples, s, d.Start, d.FreqHz)
	base := removeCFO(samples[d.Start:d.Start+s.samples()], est.cfo)
	rows := make([][]complex128, 0, preambleSyms)
	for sym := 0; sym < preambleSyms; sym++ {
		bins := symbolBins(base, 0, sym)
		sign := knownSign(s, sym)
		row := make([]complex128, nBins)
		for k := 0; k < nBins; k++ {
			row[k] = bins[k] * complex(sign, 0)
		}
		rows = append(rows, row)
	}
	if len(rows) < 2 {
		return 0, false
	}
	var noise, power float64
	for k := 0; k < nBins; k++ {
		var mean complex128
		for _, r := range rows {
			mean += r[k]
		}
		mean /= complex(float64(len(rows)), 0)
		var v float64
		for _, r := range rows {
			v += dsp.Mag2(r[k] - mean)
			power += dsp.Mag2(r[k])
		}
		noise += v / float64(len(rows)-1)
	}
	noise /= float64(nBins)
	power = power/float64(len(rows)*nBins) - noise
	if noise <= 0 {
		return snrFloorDB, true
	}
	if power <= 0 {
		return snrFloorDB, true
	}
	// Occupied-bin signal power over noise in a 2500 Hz reference bandwidth.
	snr2500 := (power * float64(nBins)) / (noise * snrRefHz / binHz)
	if snr2500 < 1e-12 {
		return snrFloorDB, true
	}
	db := 10 * math.Log10(snr2500)
	if db < snrFloorDB {
		db = snrFloorDB
	}
	return db, true
}

func crcError() error {
	return fmt.Errorf("CRC-16 mismatch")
}

func decodeAt(samples []float64, d Detection, opt Options) (Result, error) {
	s := specOf(d.Type)
	if s == nil {
		return Result{}, errInvalidType(d.Type)
	}
	if opt.FilterSession && (opt.Session < 0 || opt.Session > 255) {
		return Result{}, fmt.Errorf("invalid session filter")
	}
	need := s.samples()
	if d.Start < 0 || d.Start+need > len(samples) {
		return Result{}, fmt.Errorf("detection out of range")
	}
	if !allFinite(samples[d.Start : d.Start+need]) {
		return Result{}, fmt.Errorf("non-finite samples")
	}
	soft, est := demodSoft(samples, s, d.Start, d.FreqHz)
	if len(soft) != s.positions*s.bitsPerSym {
		return Result{Detection: d}, crcError()
	}
	info := viterbiInfo(soft, s.repeatBits)
	if !checkBitCRC(info) {
		return Result{Detection: d}, crcError()
	}
	pay := payloadFromInfo(info)
	if !reencodeConsistent(pay, info) {
		return Result{Detection: d}, crcError()
	}
	if !sessionAllowed(opt, pay) {
		return Result{Detection: d}, fmt.Errorf("session mismatch")
	}
	d.FreqHz = est.cfo
	res := Result{Detection: d, Payload: pay}
	res.SNRDB, res.SNRValid = estimateSNR(samples, d)
	return res, nil
}

// DecodeAt demodulates and FEC-decodes one detection.
func DecodeAt(samples []float64, d Detection) (Result, error) {
	return DecodeAtWithOptions(samples, d, Options{})
}

// DecodeAtWithOptions is DecodeAt with a per-call session filter.
func DecodeAtWithOptions(samples []float64, d Detection, opt Options) (Result, error) {
	return decodeAt(samples, d, opt)
}

func allowedTypes(allowed []Type) []Type {
	if len(allowed) == 0 {
		return AllTypes
	}
	var out []Type
	seen := map[Type]bool{}
	for _, t := range allowed {
		if t.Valid() && !seen[t] {
			out = append(out, t)
			seen[t] = true
		}
	}
	return out
}

func decodeDetections(samples []float64, dets []Detection, opt Options) []Result {
	var out []Result
	for _, d := range dets {
		res, err := DecodeAtWithOptions(samples, d, opt)
		if err != nil {
			continue
		}
		out = append(out, res)
	}
	return out
}

// Decode finds OFDM replies of every type and returns those that pass CRC.
func Decode(samples []float64) []Result {
	return DecodeWithOptions(samples, Options{})
}

// DecodeWithOptions is Decode with a per-call session filter.
func DecodeWithOptions(samples []float64, opt Options) []Result {
	return DecodeTypes(samples, AllTypes, opt)
}

// DecodeTypes tries every allowed type at each preamble match and keeps
// CRC-good results. Types are never chosen by correlation score.
func DecodeTypes(samples []float64, allowed []Type, opt Options) []Result {
	if !samplesUsable(samples) {
		return nil
	}
	if opt.FilterSession && (opt.Session < 0 || opt.Session > 255) {
		return nil
	}
	types := allowedTypes(allowed)
	var starts []Detection
	seenStart := map[int]Detection{}
	for _, t := range types {
		for _, d := range DetectType(samples, t) {
			if prev, ok := seenStart[d.Start]; !ok || d.Score > prev.Score {
				seenStart[d.Start] = d
			}
		}
	}
	for _, d := range seenStart {
		starts = append(starts, d)
	}
	var out []Result
	seen := map[string]bool{}
	for _, d := range starts {
		for _, t := range types {
			s := specOf(t)
			if d.Start < 0 || d.Start+s.samples() > len(samples) {
				continue
			}
			dd := d
			dd.Type = t
			res, err := DecodeAtWithOptions(samples, dd, opt)
			if err != nil {
				continue
			}
			key := fmt.Sprintf("%d:%d", res.Type, res.Start)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, res)
		}
	}
	return out
}

// SearchTimed looks for one frame of the given type near expectedStart.
// The search window is ±0.5 s, clamped to starts whose frame is fully
// received. No idle threshold is applied; CRC is the only accept decision.
func SearchTimed(samples []float64, t Type, expectedStart int) (Result, error) {
	return SearchTimedWithOptions(samples, t, expectedStart, Options{})
}

// SearchTimedWithOptions is SearchTimed with a per-call session filter and
// optional frequency window.
func SearchTimedWithOptions(samples []float64, t Type, expectedStart int, opt Options) (Result, error) {
	d, err := searchTimedDetection(samples, t, expectedStart, opt)
	if err != nil {
		return Result{}, err
	}
	return DecodeAtWithOptions(samples, d, opt)
}

// SearchTimedTypes runs a timed search for the shared preamble and tries
// every allowed type at the match. Every CRC-good result is returned.
func SearchTimedTypes(samples []float64, allowed []Type, expectedStart int, opt Options) []Result {
	types := allowedTypes(allowed)
	if len(types) == 0 {
		return nil
	}
	// Use the longest allowed frame that can fit so the complete-frame rule
	// is applied per type after the shared preamble match.
	var match Detection
	found := false
	for _, t := range types {
		d, err := searchTimedDetection(samples, t, expectedStart, opt)
		if err != nil {
			continue
		}
		if !found || d.Score > match.Score {
			match = d
			found = true
		}
	}
	if !found {
		return nil
	}
	var out []Result
	for _, t := range types {
		s := specOf(t)
		if match.Start < 0 || match.Start+s.samples() > len(samples) {
			continue
		}
		d := match
		d.Type = t
		res, err := DecodeAtWithOptions(samples, d, opt)
		if err != nil {
			continue
		}
		out = append(out, res)
	}
	return out
}
