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
	noise float64
	cfo   float64
	phase []float64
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

func corrKnown(bins []complex128, sign float64) complex128 {
	var c complex128
	for k := 0; k < nBins; k++ {
		x := knownBins[k] * complex(sign, 0)
		c += bins[k] * dsp.Conj(x)
	}
	return c
}

func refineCFOFromKnown(samples []float64, s *spec, start int, cfo float64) float64 {
	base := removeCFO(samples[start:start+s.samples()], cfo)
	type obs struct {
		t   float64
		ph  float64
		mag float64
	}
	var pts []obs
	for _, sym := range s.knownAt {
		bins := symbolBins(base, 0, sym)
		c := corrKnown(bins, knownSign(s, sym))
		pts = append(pts, obs{
			t:   float64(sym*symbolLen) / float64(sampleRate),
			ph:  math.Atan2(imag(c), real(c)),
			mag: dsp.Mag(c),
		})
	}
	if len(pts) < 2 {
		return cfo
	}
	// Use the preamble mean phase and the last known symbol.
	var p0 float64
	n0 := 0
	for i, sym := range s.knownAt {
		if sym >= preambleSyms {
			break
		}
		p0 += pts[i].ph
		n0++
	}
	if n0 == 0 {
		return cfo
	}
	p0 /= float64(n0)
	last := pts[len(pts)-1]
	dt := last.t - float64((preambleSyms-1)*symbolLen/2)/float64(sampleRate)
	if dt <= 0 {
		return cfo
	}
	dph := wrapPi(last.ph - p0)
	df := dph / (2 * math.Pi * dt)
	if !finite(df) {
		return cfo
	}
	if df > 8 {
		df = 8
	}
	if df < -8 {
		df = -8
	}
	return cfo + df
}

func interpolateH(s *spec, knownH map[int][]complex128) [][]complex128 {
	out := make([][]complex128, s.totalSyms)
	for i := 0; i < s.totalSyms; i++ {
		out[i] = make([]complex128, nBins)
	}
	// Average the six preamble estimates into one preamble channel.
	pre := make([]complex128, nBins)
	npre := 0
	for _, sym := range s.knownAt {
		if sym >= preambleSyms {
			continue
		}
		h := knownH[sym]
		for k := 0; k < nBins; k++ {
			pre[k] += h[k]
		}
		npre++
	}
	if npre > 0 {
		inv := complex(1/float64(npre), 0)
		for k := 0; k < nBins; k++ {
			pre[k] *= inv
		}
	}
	anchors := []int{preambleSyms - 1}
	anchorH := [][]complex128{pre}
	for _, sym := range s.knownAt {
		if sym < preambleSyms {
			continue
		}
		anchors = append(anchors, sym)
		anchorH = append(anchorH, knownH[sym])
	}
	for a := 0; a < len(anchors)-1; a++ {
		i0, i1 := anchors[a], anchors[a+1]
		h0, h1 := anchorH[a], anchorH[a+1]
		span := i1 - i0
		if span <= 0 {
			continue
		}
		for sym := i0; sym <= i1; sym++ {
			f := float64(sym-i0) / float64(span)
			for k := 0; k < nBins; k++ {
				out[sym][k] = h0[k]*complex(1-f, 0) + h1[k]*complex(f, 0)
			}
		}
	}
	for sym := 0; sym < anchors[0]; sym++ {
		copy(out[sym], anchorH[0])
	}
	last := anchors[len(anchors)-1]
	for sym := last; sym < s.totalSyms; sym++ {
		copy(out[sym], anchorH[len(anchorH)-1])
	}
	return out
}

func estimateChannel(samples []float64, s *spec, start int, cfo float64) chanEst {
	cfo = refineCFOFromKnown(samples, s, start, cfo)
	base := removeCFO(samples[start:start+s.samples()], cfo)
	knownH := map[int][]complex128{}
	phase := make([]float64, s.totalSyms)
	var noiseSum float64
	nNoise := 0
	for _, sym := range s.knownAt {
		bins := symbolBins(base, 0, sym)
		sign := knownSign(s, sym)
		h := estimateKnownH(bins, sign)
		knownH[sym] = h
		c := corrKnown(bins, sign)
		phase[sym] = math.Atan2(imag(c), real(c))
		for k := 0; k < nBins; k++ {
			x := knownBins[k] * complex(sign, 0)
			e := bins[k] - h[k]*x
			noiseSum += dsp.Mag2(e)
			nNoise++
		}
	}
	noise := 1e-6
	if nNoise > 0 {
		noise = noiseSum / float64(nNoise)
		if noise < 1e-12 {
			noise = 1e-12
		}
	}
	hAll := interpolateH(s, knownH)
	// Remaining common phase: interpolate unwrapped known-symbol phases.
	var knownPh []float64
	var knownSym []int
	for _, sym := range s.knownAt {
		knownSym = append(knownSym, sym)
		knownPh = append(knownPh, phase[sym])
	}
	for i := 1; i < len(knownPh); i++ {
		for knownPh[i]-knownPh[i-1] > math.Pi {
			knownPh[i] -= 2 * math.Pi
		}
		for knownPh[i]-knownPh[i-1] < -math.Pi {
			knownPh[i] += 2 * math.Pi
		}
	}
	fullPhase := make([]float64, s.totalSyms)
	if len(knownSym) > 0 {
		for sym := 0; sym < s.totalSyms; sym++ {
			fullPhase[sym] = interpPhase(knownSym, knownPh, sym)
		}
	}
	return chanEst{h: hAll, noise: noise, cfo: cfo, phase: fullPhase}
}

func interpPhase(syms []int, ph []float64, sym int) float64 {
	if len(syms) == 0 {
		return 0
	}
	if sym <= syms[0] {
		return ph[0]
	}
	if sym >= syms[len(syms)-1] {
		return ph[len(ph)-1]
	}
	for i := 0; i < len(syms)-1; i++ {
		if sym >= syms[i] && sym <= syms[i+1] {
			span := syms[i+1] - syms[i]
			if span <= 0 {
				return ph[i]
			}
			f := float64(sym-syms[i]) / float64(span)
			return ph[i]*(1-f) + ph[i+1]*f
		}
	}
	return ph[len(ph)-1]
}

func mmseEqualize(bins, h []complex128, noise float64) (eq []complex128, rel float64) {
	eq = make([]complex128, nBins)
	var rsum float64
	for k := 0; k < nBins; k++ {
		p := dsp.Mag2(h[k])
		den := p + noise
		if den < 1e-18 {
			continue
		}
		eq[k] = bins[k] * dsp.Conj(h[k]) / complex(den, 0)
		rsum += p / den
	}
	return eq, rsum / float64(nBins)
}

func softFromSC(s *spec, sc []complex128, rel float64) []float64 {
	scale := 2.0 * rel
	if scale < 1e-6 {
		scale = 1e-6
	}
	if s.bitsPerSym == 1 {
		out := make([]float64, nBins)
		for i, v := range sc {
			out[i] = scale * real(v)
		}
		return out
	}
	out := make([]float64, nBins*2)
	q := scale * math.Sqrt2
	for i, v := range sc {
		out[2*i] = q * real(v)
		out[2*i+1] = q * imag(v)
	}
	return out
}

func demodSoft(samples []float64, s *spec, start int, cfo float64) ([]float64, chanEst) {
	est := estimateChannel(samples, s, start, cfo)
	base := removeCFO(samples[start:start+s.samples()], est.cfo)
	resid := residualPhase(base, s, est)
	soft := make([]float64, 0, s.positions*s.bitsPerSym)
	for _, sym := range s.dataAt {
		bins := symbolBins(base, 0, sym)
		h := alignCommonPhase(est.h[sym], resid[sym])
		eq, rel := mmseEqualize(bins, h, est.noise)
		sc := idft9(eq)
		soft = append(soft, softFromSC(s, sc, rel)...)
	}
	return soft, est
}

func alignCommonPhase(h []complex128, want float64) []complex128 {
	var c complex128
	for _, v := range h {
		c += v
	}
	have := math.Atan2(imag(c), real(c))
	rot := dsp.Expj(want - have)
	out := make([]complex128, len(h))
	for i, v := range h {
		out[i] = v * rot
	}
	return out
}

func residualPhase(base []float64, s *spec, est chanEst) []float64 {
	_ = est
	knownSym := make([]int, 0, len(s.knownAt))
	knownPh := make([]float64, 0, len(s.knownAt))
	for _, sym := range s.knownAt {
		bins := symbolBins(base, 0, sym)
		h := estimateKnownH(bins, knownSign(s, sym))
		var c complex128
		for _, v := range h {
			c += v
		}
		knownSym = append(knownSym, sym)
		knownPh = append(knownPh, math.Atan2(imag(c), real(c)))
	}
	for i := 1; i < len(knownPh); i++ {
		for knownPh[i]-knownPh[i-1] > math.Pi {
			knownPh[i] -= 2 * math.Pi
		}
		for knownPh[i]-knownPh[i-1] < -math.Pi {
			knownPh[i] += 2 * math.Pi
		}
	}
	out := make([]float64, s.totalSyms)
	for sym := 0; sym < s.totalSyms; sym++ {
		out[sym] = interpPhase(knownSym, knownPh, sym)
	}
	return out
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
	rows := make([][]complex128, 0, len(s.knownAt))
	for _, sym := range s.knownAt {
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
