package fskctrl

import (
	"math"

	"github.com/e14tech/ionlink/internal/fec"
)

const (
	iterMaxPasses   = 6
	iterSNRMin      = 0.5
	iterSNRMax      = 20.0
	iterFeedbackMax = 18.0
	iterDamping     = 0.75
	iterNoiseFloor  = 1e-30
)

// decodePath selects the FEC path used by decodeAt. Options are passed per
// call so parallel trials cannot race on a package global.
type decodePath int

const (
	decodeDefault decodePath = iota
	decodePlainOnly
	decodeIterativeOnly
)

type decodeTrace struct {
	iterative bool
	passes    int
	crcWords  [][]byte
	plainInfo []byte
	plainCRC  bool
	iterInfos [][]byte
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func clipAbs(v, lim float64) float64 {
	if v > lim {
		return lim
	}
	if v < -lim {
		return -lim
	}
	return v
}

const (
	demapStarLim = 16.0
	demapStarN   = 2048
)

// demapStarTab[i] = log(1+exp(-d)) at d = i*demapStarLim/demapStarN. Filled once.
var demapStarTab [demapStarN + 1]float64

func init() {
	for i := 0; i <= demapStarN; i++ {
		d := float64(i) * demapStarLim / demapStarN
		demapStarTab[i] = math.Log1p(math.Exp(-d))
	}
}

func maxStar(a, b float64) float64 {
	d := a - b
	if d < 0 {
		d = -d
	}
	m := a
	if b > m {
		m = b
	}
	if d >= demapStarLim {
		return m
	}
	x := d * (demapStarN / demapStarLim)
	i := int(x)
	f := x - float64(i)
	return m + demapStarTab[i] + f*(demapStarTab[i+1]-demapStarTab[i])
}

func logSumExp8(v *[8]float64) float64 {
	a := maxStar(v[0], v[1])
	b := maxStar(v[2], v[3])
	c := maxStar(v[4], v[5])
	d := maxStar(v[6], v[7])
	return maxStar(maxStar(a, b), maxStar(c, d))
}

// scaleHybridEnergies divides each symbol's tone energies by the hybrid noise
// estimate: the larger of hybridSymbolNoise and the frame median.
func scaleHybridEnergies(raw [][NTones]float64) [][NTones]float64 {
	nsym := len(raw)
	est := make([]float64, nsym)
	for s := 0; s < nsym; s++ {
		est[s] = hybridSymbolNoise(raw[s])
	}
	med := medianFloat(est)
	if med < iterNoiseFloor {
		med = iterNoiseFloor
	}
	scaled := make([][NTones]float64, nsym)
	for s := 0; s < nsym; s++ {
		den := est[s]
		if den < med {
			den = med
		}
		if den < iterNoiseFloor {
			den = iterNoiseFloor
		}
		inv := 1.0 / den
		for k := 0; k < NTones; k++ {
			v := raw[s][k] * inv
			if v < 0 || !finite(v) {
				v = 0
			}
			scaled[s][k] = v
		}
	}
	return scaled
}

// estimateToneSNR returns g = sum(e_known)/sum(mean of other tones) - 1
// over the sync symbols, clamped to [0.5, 20].
func estimateToneSNR(length Length, scaled [][NTones]float64) float64 {
	var sig, noise float64
	n := 0
	for _, grp := range syncGroups(length) {
		for i, tone := range grp.tones {
			p := grp.pos + i
			if p < 0 || p >= len(scaled) {
				continue
			}
			e := scaled[p]
			if tone < 0 || tone >= NTones {
				continue
			}
			sig += e[tone]
			var other float64
			for k := 0; k < NTones; k++ {
				if k != tone {
					other += e[k]
				}
			}
			noise += other / float64(NTones-1)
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

func dataToneLLR(length Length, scaled [][NTones]float64, g float64) [][NTones]float64 {
	pos := dataPositions(length)
	out := make([][NTones]float64, len(pos))
	for i, p := range pos {
		var e [NTones]float64
		if p >= 0 && p < len(scaled) {
			e = scaled[p]
		}
		for k := 0; k < NTones; k++ {
			arg := 2.0 * math.Sqrt(g*e[k])
			if !finite(arg) {
				arg = 0
			}
			out[i][k] = logI0(arg)
		}
	}
	return out
}

func demapExtrinsic(toneLL [][NTones]float64, prior []float64, out []float64) bool {
	nsym := len(toneLL)
	if len(prior) < nsym*4 || len(out) < nsym*4 {
		return false
	}
	var score [NTones]float64
	var b0, b1 [NTones / 2]float64
	for k := 0; k < nsym; k++ {
		base := k * 4
		p0, p1, p2, p3 := prior[base], prior[base+1], prior[base+2], prior[base+3]
		for v := 0; v < NTones; v++ {
			sc := toneLL[k][grayMap(v)]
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
			if !finite(sc) {
				return false
			}
			score[v] = sc
		}
		for b := 0; b < 4; b++ {
			shift := 3 - b
			i0, i1 := 0, 0
			for v := 0; v < NTones; v++ {
				if (v>>shift)&1 == 0 {
					b0[i0] = score[v]
					i0++
				} else {
					b1[i1] = score[v]
					i1++
				}
			}
			// Scores include this bit's own prior; subtract it for the extrinsic LLR.
			llr := logSumExp8(&b0) - logSumExp8(&b1) - prior[base+b]
			if !finite(llr) {
				return false
			}
			out[base+b] = llr
		}
	}
	return true
}

func combineMotherLLR(repeated []float64, mother, repeats int) []float64 {
	out := make([]float64, mother)
	for r := 0; r < repeats; r++ {
		off := r * mother
		for i := 0; i < mother; i++ {
			out[i] += repeated[off+i]
		}
	}
	return out
}

func crcOK(length Length, info []byte) bool {
	if length == LengthLong {
		return checkBitCRC24(info)
	}
	return checkBitCRC16(info)
}

func payloadFromInfo(length Length, info []byte) []byte {
	if length == LengthLong {
		return cloneBits(info[:LongPayloadBits])
	}
	return cloneBits(info[:ShortPayloadBits])
}

func decodeMAP(ws *fec.MAPWorkspace, length Length, motherLLR []float64, wantPost bool) ([]byte, []float64) {
	nOut := 4
	if length == LengthLong {
		nOut = 2
	}
	return ws.Decode(motherLLR, length.InfoBits(), nOut, wantPost)
}

func allFinite(v []float64) bool {
	for _, x := range v {
		if !finite(x) {
			return false
		}
	}
	return true
}

// decodeIterative runs BICM-ID on un-normalized tone energies. It returns the
// payload, the number of passes used, and the hard-decided information words
// whose CRC was checked.
func decodeIterative(length Length, raw [][NTones]float64) ([]byte, int, [][]byte, bool) {
	scaled := scaleHybridEnergies(raw)
	g := estimateToneSNR(length, scaled)
	toneLL := dataToneLLR(length, scaled, g)
	nCoded := length.CodedBits()
	nMother := length.MotherBits()
	repeats := length.Repeats()
	stride := length.IlvS()

	prior := make([]float64, nCoded)
	demap := make([]float64, nCoded)
	repeated := make([]float64, nCoded)
	var ws fec.MAPWorkspace
	var words [][]byte

	for pass := 1; pass <= iterMaxPasses; pass++ {
		if !demapExtrinsic(toneLL, prior, demap) {
			return nil, pass, words, false
		}
		for i := 0; i < nCoded; i++ {
			repeated[i] = demap[(i*stride)%nCoded]
		}
		mother := combineMotherLLR(repeated, nMother, repeats)
		if !allFinite(mother) {
			return nil, pass, words, false
		}
		wantPost := pass < iterMaxPasses
		info, post := decodeMAP(&ws, length, mother, wantPost)
		if len(info) != length.InfoBits() {
			return nil, pass, words, false
		}
		words = append(words, cloneBits(info))
		if crcOK(length, info) {
			return payloadFromInfo(length, info), pass, words, true
		}
		if pass == iterMaxPasses {
			break
		}
		if len(post) != nMother {
			return nil, pass, words, false
		}
		if !allFinite(post) {
			return nil, pass, words, false
		}
		for i := 0; i < nCoded; i++ {
			ext := post[i%nMother] - repeated[i]
			if !finite(ext) {
				return nil, pass, words, false
			}
			ext = clipAbs(ext, iterFeedbackMax) * iterDamping
			prior[(i*stride)%nCoded] = ext
		}
	}
	return nil, iterMaxPasses, words, false
}

func viterbiInfo(length Length, softCoded []float64) []byte {
	deilv := deinterleaveSoft(softCoded, length.IlvS())
	combined := combineRepeats(deilv, length.MotherBits(), length.Repeats())
	if length == LengthLong {
		return fec.ConvDecodeR12(combined, length.InfoBits())
	}
	return fec.ConvDecode(combined, length.InfoBits())
}
