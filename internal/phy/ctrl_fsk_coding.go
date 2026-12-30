package phy

import (
	"fmt"

	"github.com/e14tech/ionlink/internal/fec"
)

// Chain holds the transmit coding intermediates for one payload.
type fskCtrlChain struct {
	Length      FSKCtrlLength
	Payload     []byte
	CRC         []byte
	Info        []byte
	Mother      []byte
	Repeated    []byte
	Interleaved []byte
	DataTones   []int
	Tones       []int
}

func fskCtrlRepeatMother(mother []byte, repeats int) []byte {
	out := make([]byte, 0, len(mother)*repeats)
	for r := 0; r < repeats; r++ {
		out = append(out, mother...)
	}
	return out
}

// Interleave applies ilv[(i*S)%N] = coded[i].
func fskCtrlInterleave(coded []byte, s int) []byte {
	n := len(coded)
	out := make([]byte, n)
	for i := 0; i < n; i++ {
		out[(i*s)%n] = coded[i]
	}
	return out
}

// Deinterleave inverts Interleave.
func fskCtrlDeinterleave(ilv []byte, s int) []byte {
	n := len(ilv)
	out := make([]byte, n)
	for i := 0; i < n; i++ {
		out[i] = ilv[(i*s)%n]
	}
	return out
}

func fskCtrlDeinterleaveSoft(ilv []float64, s int) []float64 {
	n := len(ilv)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = ilv[(i*s)%n]
	}
	return out
}

func fskCtrlBitsToSymbols(bits []byte) []int {
	n := len(bits) / 4
	tones := make([]int, n)
	for i := 0; i < n; i++ {
		v := fskCtrlGetBits(bits, i*4, 4)
		tones[i] = fskCtrlGrayMap(v)
	}
	return tones
}

func fskCtrlAssembleTones(length FSKCtrlLength, dataTones []int) []int {
	total := length.TotalSyms()
	tones := make([]int, total)
	for _, g := range fskCtrlSyncGroups(length) {
		copy(tones[g.pos:], g.tones)
	}
	pos := fskCtrlDataPositions(length)
	for i, p := range pos {
		tones[p] = dataTones[i]
	}
	return tones
}

// EncodeChain builds the coding chain for a short or long payload.
func fskCtrlEncodeChain(length FSKCtrlLength, payload []byte) (fskCtrlChain, error) {
	if len(payload) != length.PayloadBits() {
		return fskCtrlChain{}, fmt.Errorf("%s payload length %d, want %d", length, len(payload), length.PayloadBits())
	}
	var info []byte
	var crcBits []byte
	if length == FSKCtrlLengthLong {
		info = fskCtrlAppendBitCRC24(payload)
		crcBits = info[fskCtrlLongPayloadBits:]
	} else {
		info = fskCtrlAppendBitCRC16(payload)
		crcBits = info[fskCtrlShortPayloadBits:]
	}
	var mother []byte
	if length == FSKCtrlLengthLong {
		mother = fec.ConvEncodeR12(info)
	} else {
		mother = fec.ConvEncode(info)
	}
	if len(mother) != length.MotherBits() {
		return fskCtrlChain{}, fmt.Errorf("mother bits %d, want %d", len(mother), length.MotherBits())
	}
	repeated := fskCtrlRepeatMother(mother, length.Repeats())
	ilv := fskCtrlInterleave(repeated, length.IlvS())
	dataTones := fskCtrlBitsToSymbols(ilv)
	tones := fskCtrlAssembleTones(length, dataTones)
	return fskCtrlChain{
		Length:      length,
		Payload:     fskCtrlCloneBits(payload),
		CRC:         fskCtrlCloneBits(crcBits),
		Info:        info,
		Mother:      mother,
		Repeated:    repeated,
		Interleaved: ilv,
		DataTones:   dataTones,
		Tones:       tones,
	}, nil
}

func fskCtrlCombineRepeats(soft []float64, mother, repeats int) []float64 {
	out := make([]float64, mother)
	for r := 0; r < repeats; r++ {
		off := r * mother
		for i := 0; i < mother; i++ {
			out[i] += soft[off+i]
		}
	}
	return out
}

func fskCtrlDecodeSoft(length FSKCtrlLength, softCoded []float64) ([]byte, error) {
	if len(softCoded) != length.CodedBits() {
		return nil, fmt.Errorf("coded soft length %d, want %d", len(softCoded), length.CodedBits())
	}
	deilv := fskCtrlDeinterleaveSoft(softCoded, length.IlvS())
	combined := fskCtrlCombineRepeats(deilv, length.MotherBits(), length.Repeats())
	var info []byte
	if length == FSKCtrlLengthLong {
		info = fec.ConvDecodeR12(combined, length.InfoBits())
		if !fskCtrlCheckBitCRC24(info) {
			return nil, fmt.Errorf("CRC-24 mismatch")
		}
		return fskCtrlCloneBits(info[:fskCtrlLongPayloadBits]), nil
	}
	info = fec.ConvDecode(combined, length.InfoBits())
	if !fskCtrlCheckBitCRC16(info) {
		return nil, fmt.Errorf("CRC-16 mismatch")
	}
	return fskCtrlCloneBits(info[:fskCtrlShortPayloadBits]), nil
}

// llrWeighting selects the soft-bit energy scaling used by decodeSoft.
// The default remains the original per-symbol normalization.
type fskCtrlLlrWeighting int

const (
	fskCtrlLlrOld fskCtrlLlrWeighting = iota
	fskCtrlLlrRaw
	fskCtrlLlrHybrid
)

// hybridClip is the symmetric clip applied to hybrid soft bits, in
// noise-normalized energy units. One constant is used for both lengths.
const fskCtrlHybridClip = 20.0

// hybridMin8Mean is the mean of the 8 lowest of 16 i.i.d. exponential
// random variables with mean 1. For Exp order statistics,
// E[X_(k)] = sum_{j=1}^{k} 1/(n-j+1). Averaging k=1..8 with n=16 gives
// 0.33712814962814963, so dividing the 8-lowest mean by this factor
// yields an unbiased estimate of the per-bin noise energy.
const fskCtrlHybridMin8Mean = 0.33712814962814963

func fskCtrlDataSoftFromRaw(length FSKCtrlLength, raw [][fskCtrlNTones]float64) []float64 {
	return fskCtrlDataSoftFromRawWeight(length, raw, fskCtrlLlrOld)
}

func fskCtrlDataSoftFromRawWeight(length FSKCtrlLength, raw [][fskCtrlNTones]float64, weighting fskCtrlLlrWeighting) []float64 {
	switch weighting {
	case fskCtrlLlrRaw:
		return fskCtrlDataSoftRaw(length, raw)
	case fskCtrlLlrHybrid:
		return fskCtrlDataSoftHybrid(length, raw)
	default:
		norm := make([][fskCtrlNTones]float64, len(raw))
		for i := range raw {
			e := raw[i]
			fskCtrlNormalizeEnergies(&e)
			norm[i] = e
		}
		return fskCtrlDataSoftFromEnergies(length, norm)
	}
}

func fskCtrlDataSoftRaw(length FSKCtrlLength, raw [][fskCtrlNTones]float64) []float64 {
	pos := fskCtrlDataPositions(length)
	var mean float64
	n := 0
	for _, p := range pos {
		if p < 0 || p >= len(raw) {
			continue
		}
		var sum float64
		for k := 0; k < fskCtrlNTones; k++ {
			sum += raw[p][k]
		}
		mean += sum
		n++
	}
	scale := 1.0
	if n > 0 && mean > 0 {
		scale = float64(n) / mean
	}
	soft := make([]float64, length.CodedBits())
	for i, p := range pos {
		e := raw[p]
		for k := 0; k < fskCtrlNTones; k++ {
			e[k] *= scale
		}
		llr := fskCtrlSymbolSoftBits(&e)
		copy(soft[i*4:], llr[:])
	}
	return soft
}

func fskCtrlDataSoftHybrid(length FSKCtrlLength, raw [][fskCtrlNTones]float64) []float64 {
	nsym := len(raw)
	est := make([]float64, nsym)
	for s := 0; s < nsym; s++ {
		est[s] = fskCtrlHybridSymbolNoise(raw[s])
	}
	med := fskCtrlMedianFloat(est)
	if med < 1e-30 {
		med = 1e-30
	}
	scaled := make([][fskCtrlNTones]float64, nsym)
	for s := 0; s < nsym; s++ {
		den := est[s]
		if den < med {
			den = med
		}
		if den < 1e-30 {
			den = 1e-30
		}
		inv := 1.0 / den
		for k := 0; k < fskCtrlNTones; k++ {
			scaled[s][k] = raw[s][k] * inv
		}
	}
	pos := fskCtrlDataPositions(length)
	soft := make([]float64, length.CodedBits())
	for i, p := range pos {
		llr := fskCtrlSymbolSoftBits(&scaled[p])
		for b := 0; b < 4; b++ {
			if llr[b] > fskCtrlHybridClip {
				llr[b] = fskCtrlHybridClip
			} else if llr[b] < -fskCtrlHybridClip {
				llr[b] = -fskCtrlHybridClip
			}
		}
		copy(soft[i*4:], llr[:])
	}
	return soft
}

func fskCtrlHybridSymbolNoise(e [fskCtrlNTones]float64) float64 {
	return mfskHybridSymbolNoise(e[:], 8, fskCtrlHybridMin8Mean)
}

func fskCtrlMedianFloat(v []float64) float64 { return mfskMedianFloat(v) }

// logI0 returns log(I0(x)). I0 is even, so the argument is taken in absolute
// value. The approximation stays finite for large |x|.
func fskCtrlLogI0(x float64) float64 { return mfskLogI0(x) }

const (
	fskCtrlIterMaxPasses   = 6
	fskCtrlIterSNRMin      = 0.5
	fskCtrlIterSNRMax      = 20.0
	fskCtrlIterFeedbackMax = 18.0
	fskCtrlIterDamping     = 0.75
	fskCtrlIterNoiseFloor  = 1e-30
)

// decodePath selects the FEC path used by decodeAt. Options are passed per
// call so parallel trials cannot race on a package global.
type fskCtrlDecodePath int

const (
	fskCtrlDecodeDefault fskCtrlDecodePath = iota
	fskCtrlDecodePlainOnly
	fskCtrlDecodeIterativeOnly
)

type fskCtrlDecodeTrace struct {
	iterative bool
	passes    int
	crcWords  [][]byte
	plainInfo []byte
	plainCRC  bool
	iterInfos [][]byte
}

func fskCtrlFinite(v float64) bool { return mfskFinite(v) }

func fskCtrlClipAbs(v, lim float64) float64 { return mfskClipAbs(v, lim) }

func fskCtrlMaxStar(a, b float64) float64 { return mfskMaxStar(a, b) }

func fskCtrlLogSumExp8(v *[8]float64) float64 {
	a := fskCtrlMaxStar(v[0], v[1])
	b := fskCtrlMaxStar(v[2], v[3])
	c := fskCtrlMaxStar(v[4], v[5])
	d := fskCtrlMaxStar(v[6], v[7])
	return fskCtrlMaxStar(fskCtrlMaxStar(a, b), fskCtrlMaxStar(c, d))
}

// scaleHybridEnergies divides each symbol's tone energies by the hybrid noise
// estimate: the larger of hybridSymbolNoise and the frame median.
func fskCtrlScaleHybridEnergies(raw [][fskCtrlNTones]float64) [][fskCtrlNTones]float64 {
	nsym := len(raw)
	est := make([]float64, nsym)
	for s := 0; s < nsym; s++ {
		est[s] = fskCtrlHybridSymbolNoise(raw[s])
	}
	med := fskCtrlMedianFloat(est)
	if med < fskCtrlIterNoiseFloor {
		med = fskCtrlIterNoiseFloor
	}
	scaled := make([][fskCtrlNTones]float64, nsym)
	for s := 0; s < nsym; s++ {
		den := est[s]
		if den < med {
			den = med
		}
		if den < fskCtrlIterNoiseFloor {
			den = fskCtrlIterNoiseFloor
		}
		inv := 1.0 / den
		for k := 0; k < fskCtrlNTones; k++ {
			v := raw[s][k] * inv
			if v < 0 || !fskCtrlFinite(v) {
				v = 0
			}
			scaled[s][k] = v
		}
	}
	return scaled
}

// estimateToneSNR returns g = sum(e_known)/sum(mean of other tones) - 1
// over the sync symbols, clamped to [0.5, 20].
func fskCtrlEstimateToneSNR(length FSKCtrlLength, scaled [][fskCtrlNTones]float64) float64 {
	var sig, noise float64
	n := 0
	for _, grp := range fskCtrlSyncGroups(length) {
		for i, tone := range grp.tones {
			p := grp.pos + i
			if p < 0 || p >= len(scaled) {
				continue
			}
			e := scaled[p]
			if tone < 0 || tone >= fskCtrlNTones {
				continue
			}
			sig += e[tone]
			var other float64
			for k := 0; k < fskCtrlNTones; k++ {
				if k != tone {
					other += e[k]
				}
			}
			noise += other / float64(fskCtrlNTones-1)
			n++
		}
	}
	g := fskCtrlIterSNRMin
	if n > 0 && noise > 0 && fskCtrlFinite(sig) && fskCtrlFinite(noise) {
		g = sig/noise - 1
	}
	if !fskCtrlFinite(g) {
		g = fskCtrlIterSNRMin
	}
	if g < fskCtrlIterSNRMin {
		g = fskCtrlIterSNRMin
	}
	if g > fskCtrlIterSNRMax {
		g = fskCtrlIterSNRMax
	}
	return g
}

func fskCtrlDataToneLLR(length FSKCtrlLength, scaled [][fskCtrlNTones]float64, g float64) [][fskCtrlNTones]float64 {
	pos := fskCtrlDataPositions(length)
	out := make([][fskCtrlNTones]float64, len(pos))
	for i, p := range pos {
		var e [fskCtrlNTones]float64
		if p >= 0 && p < len(scaled) {
			e = scaled[p]
		}
		mfskToneLLR(e[:], g, out[i][:])
	}
	return out
}

func fskCtrlDemapExtrinsic(toneLL [][fskCtrlNTones]float64, prior []float64, out []float64) bool {
	nsym := len(toneLL)
	if len(prior) < nsym*4 || len(out) < nsym*4 {
		return false
	}
	var score [fskCtrlNTones]float64
	var b0, b1 [fskCtrlNTones / 2]float64
	for k := 0; k < nsym; k++ {
		base := k * 4
		p0, p1, p2, p3 := prior[base], prior[base+1], prior[base+2], prior[base+3]
		for v := 0; v < fskCtrlNTones; v++ {
			sc := toneLL[k][fskCtrlGrayMap(v)]
			// A-priori log-probability is ±0.5 LLR, up to a symbol-independent constant.
			if v&8 == 0 {
				sc += 0.5 * p0
			} else {
				sc -= 0.5 * p0
			}
			if v&4 == 0 {
				sc += 0.5 * p1
			} else {
				sc -= 0.5 * p1
			}
			if v&2 == 0 {
				sc += 0.5 * p2
			} else {
				sc -= 0.5 * p2
			}
			if v&1 == 0 {
				sc += 0.5 * p3
			} else {
				sc -= 0.5 * p3
			}
			if !fskCtrlFinite(sc) {
				return false
			}
			score[v] = sc
		}
		for b := 0; b < 4; b++ {
			shift := 3 - b
			i0, i1 := 0, 0
			for v := 0; v < fskCtrlNTones; v++ {
				if (v>>shift)&1 == 0 {
					b0[i0] = score[v]
					i0++
				} else {
					b1[i1] = score[v]
					i1++
				}
			}
			// Scores include this bit's own prior; subtract it for the extrinsic LLR.
			llr := fskCtrlLogSumExp8(&b0) - fskCtrlLogSumExp8(&b1) - prior[base+b]
			if !fskCtrlFinite(llr) {
				return false
			}
			out[base+b] = llr
		}
	}
	return true
}

func fskCtrlCombineMotherLLR(repeated []float64, mother, repeats int) []float64 {
	out := make([]float64, mother)
	for r := 0; r < repeats; r++ {
		off := r * mother
		for i := 0; i < mother; i++ {
			out[i] += repeated[off+i]
		}
	}
	return out
}

func fskCtrlCrcOK(length FSKCtrlLength, info []byte) bool {
	if length == FSKCtrlLengthLong {
		return fskCtrlCheckBitCRC24(info)
	}
	return fskCtrlCheckBitCRC16(info)
}

func fskCtrlPayloadFromInfo(length FSKCtrlLength, info []byte) []byte {
	if length == FSKCtrlLengthLong {
		return fskCtrlCloneBits(info[:fskCtrlLongPayloadBits])
	}
	return fskCtrlCloneBits(info[:fskCtrlShortPayloadBits])
}

func fskCtrlDecodeMAP(ws *fec.MAPWorkspace, length FSKCtrlLength, motherLLR []float64, wantPost bool) ([]byte, []float64) {
	nOut := 4
	if length == FSKCtrlLengthLong {
		nOut = 2
	}
	return ws.Decode(motherLLR, length.InfoBits(), nOut, wantPost)
}

func fskCtrlAllFinite(v []float64) bool { return mfskAllFinite(v) }

// decodeIterative runs BICM-ID on un-normalized tone energies. It returns the
// payload, the number of passes used, and the hard-decided information words
// whose CRC was checked.
func fskCtrlDecodeIterative(length FSKCtrlLength, raw [][fskCtrlNTones]float64) ([]byte, int, [][]byte, bool) {
	scaled := fskCtrlScaleHybridEnergies(raw)
	g := fskCtrlEstimateToneSNR(length, scaled)
	toneLL := fskCtrlDataToneLLR(length, scaled, g)
	nCoded := length.CodedBits()
	nMother := length.MotherBits()
	repeats := length.Repeats()
	stride := length.IlvS()

	prior := make([]float64, nCoded)
	demap := make([]float64, nCoded)
	repeated := make([]float64, nCoded)
	var ws fec.MAPWorkspace
	var words [][]byte

	for pass := 1; pass <= fskCtrlIterMaxPasses; pass++ {
		if !fskCtrlDemapExtrinsic(toneLL, prior, demap) {
			return nil, pass, words, false
		}
		for i := 0; i < nCoded; i++ {
			repeated[i] = demap[(i*stride)%nCoded]
		}
		mother := fskCtrlCombineMotherLLR(repeated, nMother, repeats)
		if !fskCtrlAllFinite(mother) {
			return nil, pass, words, false
		}
		wantPost := pass < fskCtrlIterMaxPasses
		info, post := fskCtrlDecodeMAP(&ws, length, mother, wantPost)
		if len(info) != length.InfoBits() {
			return nil, pass, words, false
		}
		words = append(words, fskCtrlCloneBits(info))
		if fskCtrlCrcOK(length, info) {
			return fskCtrlPayloadFromInfo(length, info), pass, words, true
		}
		if pass == fskCtrlIterMaxPasses {
			break
		}
		if len(post) != nMother {
			return nil, pass, words, false
		}
		if !fskCtrlAllFinite(post) {
			return nil, pass, words, false
		}
		for i := 0; i < nCoded; i++ {
			ext := post[i%nMother] - repeated[i]
			if !fskCtrlFinite(ext) {
				return nil, pass, words, false
			}
			ext = fskCtrlClipAbs(ext, fskCtrlIterFeedbackMax) * fskCtrlIterDamping
			prior[(i*stride)%nCoded] = ext
		}
	}
	return nil, fskCtrlIterMaxPasses, words, false
}

func fskCtrlViterbiInfo(length FSKCtrlLength, softCoded []float64) []byte {
	deilv := fskCtrlDeinterleaveSoft(softCoded, length.IlvS())
	combined := fskCtrlCombineRepeats(deilv, length.MotherBits(), length.Repeats())
	if length == FSKCtrlLengthLong {
		return fec.ConvDecodeR12(combined, length.InfoBits())
	}
	return fec.ConvDecode(combined, length.InfoBits())
}
