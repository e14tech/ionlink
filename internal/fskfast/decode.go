package fskfast

import (
	"fmt"

	"github.com/e14tech/ionlink/internal/fec"
)

const (
	iterMaxPasses   = 6
	iterFeedbackMax = 18.0
	iterDamping     = 0.75
)

// Options selects the FEC path and optional filters for one decode call.
// Options are per call so parallel trials cannot race. The session filter
// is off by default so tests can count raw CRC false accepts.
type Options struct {
	DisableIterative bool
	FilterSession    bool
	Session          int
	// FreqWindow narrows a timed search. Invalid windows are rejected.
	FreqWindow      bool
	FreqCenterHz    float64
	FreqHalfWidthHz float64
}

// Result is a successfully CRC-checked fast control frame.
type Result struct {
	Detection
	Payload []byte
	// Iterative is true when the frame was recovered by the BICM-ID fallback
	// after plain Viterbi failed CRC.
	Iterative bool
}

type decodeTrace struct {
	iterative bool
	passes    int
	plainCRC  bool
}

func dataSoftFromRaw(s *spec, raw [][]float64) []float64 {
	soft := make([]float64, s.codedBits)
	llr := make([]float64, s.bitsPerSym)
	norm := make([]float64, s.nTones)
	for i, p := range s.dataPos {
		copy(norm, raw[p])
		normalizeEnergies(norm)
		if energySum(norm) < 1e-30 {
			for k := range norm {
				norm[k] = 1.0 / float64(s.nTones)
			}
		}
		symbolSoftBits(norm, s.bitsPerSym, llr)
		copy(soft[i*s.bitsPerSym:], llr)
	}
	return soft
}

func scaleHybridEnergies(s *spec, raw [][]float64) [][]float64 {
	nsym := len(raw)
	est := make([]float64, nsym)
	for i := 0; i < nsym; i++ {
		est[i] = hybridSymbolNoise(raw[i], s.hybridLowest, s.hybridMinMean)
	}
	med := medianFloat(est)
	if med < iterNoiseFloor {
		med = iterNoiseFloor
	}
	scaled := make([][]float64, nsym)
	for i := 0; i < nsym; i++ {
		den := est[i]
		if den < med {
			den = med
		}
		if den < iterNoiseFloor {
			den = iterNoiseFloor
		}
		inv := 1.0 / den
		row := make([]float64, s.nTones)
		for k := 0; k < s.nTones; k++ {
			v := raw[i][k] * inv
			if v < 0 || !finite(v) {
				v = 0
			}
			row[k] = v
		}
		scaled[i] = row
	}
	return scaled
}

func estimateToneSNR(s *spec, scaled [][]float64) float64 {
	var sig, noise float64
	n := 0
	for _, g := range s.syncGroups {
		for i, tone := range g.tones {
			p := g.pos + i
			if p < 0 || p >= len(scaled) {
				continue
			}
			e := scaled[p]
			if tone < 0 || tone >= s.nTones {
				continue
			}
			sig += e[tone]
			var other float64
			for k := 0; k < s.nTones; k++ {
				if k != tone {
					other += e[k]
				}
			}
			noise += other / float64(s.nTones-1)
			n++
		}
	}
	g := iterSNRMin
	if n > 0 && noise > 0 && finite(sig) && finite(noise) {
		g = sig/noise - 1
	}
	if !finite(g) {
		g = iterSNRMin
	}
	if g < iterSNRMin {
		g = iterSNRMin
	}
	if g > iterSNRMax {
		g = iterSNRMax
	}
	return g
}

func dataToneLLR(s *spec, scaled [][]float64, g float64) [][]float64 {
	out := make([][]float64, len(s.dataPos))
	for i, p := range s.dataPos {
		row := make([]float64, s.nTones)
		if p >= 0 && p < len(scaled) {
			toneLLR(scaled[p], g, row)
		}
		out[i] = row
	}
	return out
}

func demapExtrinsic(s *spec, toneLL [][]float64, prior, out []float64) bool {
	nsym := len(toneLL)
	bps := s.bitsPerSym
	if len(prior) < nsym*bps || len(out) < nsym*bps {
		return false
	}
	score := make([]float64, s.nTones)
	half := s.nTones / 2
	b0 := make([]float64, half)
	b1 := make([]float64, half)
	for k := 0; k < nsym; k++ {
		base := k * bps
		for v := 0; v < s.nTones; v++ {
			sc := toneLL[k][grayMap(v)]
			for b := 0; b < bps; b++ {
				shift := bps - 1 - b
				if (v>>shift)&1 == 0 {
					sc += 0.5 * prior[base+b]
				} else {
					sc -= 0.5 * prior[base+b]
				}
			}
			if !finite(sc) {
				return false
			}
			score[v] = sc
		}
		for b := 0; b < bps; b++ {
			shift := bps - 1 - b
			i0, i1 := 0, 0
			for v := 0; v < s.nTones; v++ {
				if (v>>shift)&1 == 0 {
					b0[i0] = score[v]
					i0++
				} else {
					b1[i1] = score[v]
					i1++
				}
			}
			llr := logSumExpN(b0) - logSumExpN(b1) - prior[base+b]
			if !finite(llr) {
				return false
			}
			out[base+b] = llr
		}
	}
	return true
}

func decodeMAP(ws *fec.MAPWorkspace, s *spec, motherLLR []float64, wantPost bool) ([]byte, []float64) {
	return ws.Decode(motherLLR, s.infoBits, 2, wantPost)
}

func decodeIterative(s *spec, raw [][]float64) ([]byte, []byte, int, bool) {
	scaled := scaleHybridEnergies(s, raw)
	g := estimateToneSNR(s, scaled)
	toneLL := dataToneLLR(s, scaled, g)
	nCoded := s.codedBits
	stride := s.ilvS

	prior := make([]float64, nCoded)
	demap := make([]float64, nCoded)
	var ws fec.MAPWorkspace

	for pass := 1; pass <= iterMaxPasses; pass++ {
		if !demapExtrinsic(s, toneLL, prior, demap) {
			return nil, nil, pass, false
		}
		coded := deinterleaveSoft(demap, stride)
		mother := motherFromCodedSoft(s, coded)
		if !allFinite(mother) {
			return nil, nil, pass, false
		}
		wantPost := pass < iterMaxPasses
		info, post := decodeMAP(&ws, s, mother, wantPost)
		if len(info) != s.infoBits {
			return nil, nil, pass, false
		}
		if checkBitCRC(s, info) {
			pay := payloadFromInfo(s, info)
			if reencodeConsistent(s, pay, info) {
				return pay, info, pass, true
			}
		}
		if pass == iterMaxPasses {
			break
		}
		if len(post) != s.motherBits {
			return nil, nil, pass, false
		}
		if !allFinite(post) {
			return nil, nil, pass, false
		}
		codedPost := codedFromMotherPost(s, post)
		ilvPost := interleaveSoft(codedPost, stride)
		for i := 0; i < nCoded; i++ {
			ext := ilvPost[i] - demap[i]
			if !finite(ext) {
				return nil, nil, pass, false
			}
			prior[i] = clipAbs(ext, iterFeedbackMax) * iterDamping
		}
	}
	return nil, nil, iterMaxPasses, false
}

func crcError(s *spec) error {
	if s != nil && s.typ == TypeFL8 {
		return fmt.Errorf("CRC-24 mismatch")
	}
	return fmt.Errorf("CRC-16 mismatch")
}

func decodeAt(samples []float64, d Detection, opt Options) (Result, decodeTrace, error) {
	var tr decodeTrace
	s := specOf(d.Type)
	if s == nil {
		return Result{}, tr, errInvalidType(d.Type)
	}
	if opt.FilterSession && (opt.Session < 0 || opt.Session > 255) {
		return Result{}, tr, fmt.Errorf("invalid session filter")
	}
	need := s.samples()
	if d.Start < 0 || d.Start+need > len(samples) {
		return Result{}, tr, fmt.Errorf("detection out of range")
	}
	if !allFinite(samples[d.Start : d.Start+need]) {
		return Result{}, tr, fmt.Errorf("non-finite samples")
	}
	raw := demodEnergies(samples, d.Start, s, d.FreqHz, false)
	var payload []byte
	soft := dataSoftFromRaw(s, raw)
	info := viterbiInfo(s, soft)
	if checkBitCRC(s, info) {
		pay := payloadFromInfo(s, info)
		if reencodeConsistent(s, pay, info) {
			tr.plainCRC = true
			payload = pay
		}
	}
	if payload == nil {
		if opt.DisableIterative {
			return Result{Detection: d}, tr, crcError(s)
		}
		var ok bool
		var iterInfo []byte
		payload, iterInfo, tr.passes, ok = decodeIterative(s, raw)
		_ = iterInfo
		if !ok {
			return Result{Detection: d}, tr, crcError(s)
		}
		tr.iterative = true
	}
	if !sessionAllowed(opt, d.Type, payload) {
		return Result{Detection: d}, tr, fmt.Errorf("session mismatch")
	}
	res := finishResult(samples, d, payload, tr.iterative)
	return res, tr, nil
}

func finishResult(samples []float64, d Detection, payload []byte, iterative bool) Result {
	res := Result{Detection: d, Payload: payload, Iterative: iterative}
	s := specOf(d.Type)
	if s == nil {
		return res
	}
	snrRaw := demodEnergies(samples, d.Start, s, d.FreqHz, true)
	if tones := tonesFromPayload(d.Type, payload); tones != nil {
		res.SNRDB, res.SNRValid = estimateSNR(s, snrRaw, tones)
	} else if !d.SNRValid {
		res.SNRDB, res.SNRValid = estimateSNR(s, snrRaw, nil)
	}
	return res
}

// DecodeAt demodulates and FEC-decodes one detection.
func DecodeAt(samples []float64, d Detection) (Result, error) {
	return DecodeAtWithOptions(samples, d, Options{})
}

// DecodeAtWithOptions is DecodeAt with a per-call FEC path and session filter.
func DecodeAtWithOptions(samples []float64, d Detection, opt Options) (Result, error) {
	res, _, err := decodeAt(samples, d, opt)
	return res, err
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

// Decode finds fast frames of every type and returns those that pass CRC.
func Decode(samples []float64) []Result {
	return DecodeWithOptions(samples, Options{})
}

// DecodeWithOptions is Decode with a per-call FEC path and session filter.
func DecodeWithOptions(samples []float64, opt Options) []Result {
	return DecodeTypes(samples, AllTypes, opt)
}

// DecodeTypes tries the allowed frame types independently, keeps only CRC-good
// results, and never chooses a type by sync score. Each type has its own
// candidate cap of 8. Nearby starts of other types are also decoded.
func DecodeTypes(samples []float64, allowed []Type, opt Options) []Result {
	if !samplesUsable(samples) {
		return nil
	}
	if opt.FilterSession && (opt.Session < 0 || opt.Session > 255) {
		return nil
	}
	types := allowedTypes(allowed)
	perType := make(map[Type][]Detection, len(types))
	var starts []int
	for _, t := range types {
		dets := DetectType(samples, t)
		perType[t] = dets
		for _, d := range dets {
			starts = append(starts, d.Start)
		}
	}
	for _, t := range types {
		s := specOf(t)
		have := map[int]bool{}
		for _, d := range perType[t] {
			have[d.Start] = true
		}
		extra := 0
		for _, st := range starts {
			if extra+len(perType[t]) >= maxCandidates {
				break
			}
			if have[st] {
				continue
			}
			if st < 0 || st+s.samples() > len(samples) {
				continue
			}
			bestCFO := 0.0
			bestScore := -1.0
			for _, cfo := range cfoGrid(s.coarseCFOStep) {
				sc := scoreExact(samples, st, s, cfo)
				if sc > bestScore {
					bestScore = sc
					bestCFO = cfo
				}
			}
			p := peak{start: st, score: bestScore}
			d := refinePeakWindow(samples, s, p, bestCFO, 0, len(samples)-s.samples(), true, searchCFOMin, searchCFOMax)
			perType[t] = append(perType[t], d)
			have[st] = true
			extra++
		}
		perType[t] = capDetections(perType[t], maxCandidates)
	}

	var out []Result
	seen := map[string]bool{}
	for _, t := range types {
		for _, res := range decodeDetections(samples, perType[t], opt) {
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

// SearchTimedWithOptions is SearchTimed with a per-call FEC path, session
// filter and optional frequency window.
func SearchTimedWithOptions(samples []float64, t Type, expectedStart int, opt Options) (Result, error) {
	d, err := searchTimedDetection(samples, t, expectedStart, opt)
	if err != nil {
		return Result{}, err
	}
	res, err := DecodeAtWithOptions(samples, d, opt)
	if err != nil {
		return Result{Detection: d}, err
	}
	return res, nil
}

// SearchTimedTypes runs a timed search for each allowed type and returns
// every CRC-good result. Types are never chosen by sync score.
func SearchTimedTypes(samples []float64, allowed []Type, expectedStart int, opt Options) []Result {
	var out []Result
	for _, t := range allowedTypes(allowed) {
		res, err := SearchTimedWithOptions(samples, t, expectedStart, opt)
		if err != nil {
			continue
		}
		out = append(out, res)
	}
	return out
}
