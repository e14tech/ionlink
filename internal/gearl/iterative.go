package gearl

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

func logSumExp16(v *[16]float64) float64 {
	a := maxStar(v[0], v[1])
	b := maxStar(v[2], v[3])
	c := maxStar(v[4], v[5])
	d := maxStar(v[6], v[7])
	e := maxStar(v[8], v[9])
	f := maxStar(v[10], v[11])
	g := maxStar(v[12], v[13])
	h := maxStar(v[14], v[15])
	return maxStar(maxStar(maxStar(a, b), maxStar(c, d)), maxStar(maxStar(e, f), maxStar(g, h)))
}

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

func estimateToneSNR(scaled [][NTones]float64) float64 {
	var sig, noise float64
	n := 0
	i := 0
	for g := 0; g < 5; g++ {
		for k := 0; k < syncGroupLen[g]; k++ {
			p := syncGroupPos[g] + k
			tone := syncTones[i]
			i++
			if p < 0 || p >= len(scaled) {
				continue
			}
			e := scaled[p]
			sig += e[tone]
			var other float64
			for t := 0; t < NTones; t++ {
				if t != tone {
					other += e[t]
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

func dataToneLLR(scaled [][NTones]float64, g float64) [][NTones]float64 {
	out := make([][NTones]float64, DataSyms)
	for i, p := range dataPos {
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
	if len(prior) < nsym*BitsPerSym || len(out) < nsym*BitsPerSym {
		return false
	}
	var score [NTones]float64
	var b0, b1 [NTones / 2]float64
	for k := 0; k < nsym; k++ {
		base := k * BitsPerSym
		for v := 0; v < NTones; v++ {
			sc := toneLL[k][grayMap(v)]
			for b := 0; b < BitsPerSym; b++ {
				shift := BitsPerSym - 1 - b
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
		for b := 0; b < BitsPerSym; b++ {
			shift := BitsPerSym - 1 - b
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
			llr := logSumExp16(&b0) - logSumExp16(&b1) - prior[base+b]
			if !finite(llr) {
				return false
			}
			out[base+b] = llr
		}
	}
	return true
}

func allFinite(v []float64) bool {
	for _, x := range v {
		if !finite(x) {
			return false
		}
	}
	return true
}

func decodeIterative(raw [][NTones]float64) (unpackResult, int, bool) {
	scaled := scaleHybridEnergies(raw)
	g := estimateToneSNR(scaled)
	toneLL := dataToneLLR(scaled, g)

	prior := make([]float64, CodedBits)
	demap := make([]float64, CodedBits)
	var ws fec.MAPWorkspace

	for pass := 1; pass <= iterMaxPasses; pass++ {
		if !demapExtrinsic(toneLL, prior, demap) {
			return unpackResult{}, pass, false
		}
		coded := deinterleaveSoft(demap)
		mother := depuncture(coded)
		descrambleLLR(mother)
		if !allFinite(mother) {
			return unpackResult{}, pass, false
		}
		wantPost := pass < iterMaxPasses
		info, post := ws.Decode(mother, InfoBits, 4, wantPost)
		if len(info) != InfoBits {
			return unpackResult{}, pass, false
		}
		u := unpackInfo(info)
		if u.ok {
			return u, pass, true
		}
		if pass == iterMaxPasses {
			break
		}
		if len(post) != MotherBits {
			return unpackResult{}, pass, false
		}
		if !allFinite(post) {
			return unpackResult{}, pass, false
		}
		// Posterior is in the descrambled mother domain. Rescramble, drop
		// punctured positions, and interleave so the feedback matches the
		// demapper output. There are no repeated copies, so the prior is
		// the extrinsic decoder output for that coded bit.
		resc := append([]float64(nil), post...)
		descrambleLLR(resc)
		codedPost := puncturePost(resc)
		ilvPost := interleaveSoft(codedPost)
		for i := 0; i < CodedBits; i++ {
			ext := ilvPost[i] - demap[i]
			if !finite(ext) {
				return unpackResult{}, pass, false
			}
			prior[i] = clipAbs(ext, iterFeedbackMax) * iterDamping
		}
	}
	return unpackResult{}, iterMaxPasses, false
}

func viterbiInfo(softInterleaved []float64) []byte {
	coded := deinterleaveSoft(softInterleaved)
	mother := depuncture(coded)
	descrambleLLR(mother)
	return fec.ConvDecode(mother, InfoBits)
}
