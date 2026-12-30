package fec

import "math"

const (
	mapNegInf  = -1e30
	mapClipLLR = 50.0
	maxStarLim = 16.0
	maxStarN   = 2048
)

// maxStarTab[i] = log(1+exp(-d)) at d = i*maxStarLim/maxStarN. Filled once.
var maxStarTab [maxStarN + 1]float64

var (
	mapNext  [convStates][2]int
	mapPar14 [convStates][2][4]float64
	mapPar12 [convStates][2][2]float64
)

func init() {
	for i := 0; i <= maxStarN; i++ {
		d := float64(i) * maxStarLim / maxStarN
		maxStarTab[i] = math.Log1p(math.Exp(-d))
	}
	for s := 0; s < convStates; s++ {
		for b := 0; b < 2; b++ {
			r := uint8((s << 1) | b)
			mapNext[s][b] = int(r & (convStates - 1))
			for g := 0; g < 4; g++ {
				if convParity(r, convG[g]) == 0 {
					mapPar14[s][b][g] = 1
				} else {
					mapPar14[s][b][g] = -1
				}
			}
			for g := 0; g < 2; g++ {
				if convParity(r, convG12[g]) == 0 {
					mapPar12[s][b][g] = 1
				} else {
					mapPar12[s][b][g] = -1
				}
			}
		}
	}
}

// MAPWorkspace holds reusable BCJR buffers. Decode results remain valid until
// the next Decode on the same workspace. It is not safe for concurrent use.
type MAPWorkspace struct {
	alpha []float64
	beta  []float64
	gamma []float64
	hard  []byte
	post  []float64
}

func (w *MAPWorkspace) ensure(nSteps, nInfo, nOut int, wantPost bool) {
	needA := (nSteps + 1) * convStates
	needG := nSteps * convStates * 2
	if cap(w.alpha) < needA {
		w.alpha = make([]float64, needA)
		w.beta = make([]float64, needA)
	} else {
		w.alpha = w.alpha[:needA]
		w.beta = w.beta[:needA]
	}
	if cap(w.gamma) < needG {
		w.gamma = make([]float64, needG)
	} else {
		w.gamma = w.gamma[:needG]
	}
	if cap(w.hard) < nInfo {
		w.hard = make([]byte, nInfo)
	} else {
		w.hard = w.hard[:nInfo]
	}
	if wantPost {
		needP := nSteps * nOut
		if cap(w.post) < needP {
			w.post = make([]float64, needP)
		} else {
			w.post = w.post[:needP]
		}
	}
}

// ConvDecodeMAP performs exact log-MAP (BCJR) decoding of the K=7 rate-1/4
// convolutional code. llr length must be a multiple of 4. Positive LLR means
// bit 0. nInfo is the number of information bits, excluding the 6 tail bits.
// The trellis starts and ends in state 0, and tail bits are forced to 0.
//
// Returns hard information bits and a-posteriori LLRs for every coded bit,
// clipped to ±50. Forced tail bits can otherwise produce huge posteriors.
func ConvDecodeMAP(llr []float64, nInfo int) ([]byte, []float64) {
	var w MAPWorkspace
	info, post := w.Decode(llr, nInfo, 4, true)
	return cloneBytes(info), cloneFloats(post)
}

// ConvDecodeMAPR12 is the rate-1/2 counterpart of ConvDecodeMAP.
// llr length must be a multiple of 2.
func ConvDecodeMAPR12(llr []float64, nInfo int) ([]byte, []float64) {
	var w MAPWorkspace
	info, post := w.Decode(llr, nInfo, 2, true)
	return cloneBytes(info), cloneFloats(post)
}

// ConvDecodeMAPHard returns only the hard information bits.
func ConvDecodeMAPHard(llr []float64, nInfo int) []byte {
	var w MAPWorkspace
	info, _ := w.Decode(llr, nInfo, 4, false)
	return cloneBytes(info)
}

// ConvDecodeMAPHardR12 returns only the hard information bits.
func ConvDecodeMAPHardR12(llr []float64, nInfo int) []byte {
	var w MAPWorkspace
	info, _ := w.Decode(llr, nInfo, 2, false)
	return cloneBytes(info)
}

// Decode runs log-MAP BCJR using this workspace. nOut is 4 or 2.
// Returned slices alias the workspace and are overwritten by the next Decode.
func (w *MAPWorkspace) Decode(llr []float64, nInfo, nOut int, wantPost bool) ([]byte, []float64) {
	if (nOut != 2 && nOut != 4) || len(llr) < nOut {
		return nil, nil
	}
	nSteps := len(llr) / nOut
	if nInfo > nSteps {
		nInfo = nSteps
	}
	if nInfo < 0 {
		nInfo = 0
	}
	w.ensure(nSteps, nInfo, nOut, wantPost)
	return convDecodeMAPCore(llr, nInfo, nOut, nSteps, wantPost, w.alpha, w.beta, w.gamma, w.hard, w.post)
}

func convDecodeMAPCore(llr []float64, nInfo, nOut, nSteps int, wantPost bool, alpha, beta, gamma []float64, hard []byte, post []float64) ([]byte, []float64) {
	for t := 0; t <= nSteps; t++ {
		off := t * convStates
		for s := 0; s < convStates; s++ {
			alpha[off+s] = mapNegInf
			beta[off+s] = mapNegInf
		}
	}
	alpha[0] = 0
	beta[nSteps*convStates] = 0

	for t := 0; t < nSteps; t++ {
		obs := llr[t*nOut : t*nOut+nOut]
		maxB := 2
		if t >= nInfo {
			maxB = 1
		}
		gOff := t * convStates * 2
		for s := 0; s < convStates; s++ {
			for b := 0; b < 2; b++ {
				if b >= maxB {
					gamma[gOff+s*2+b] = mapNegInf
					continue
				}
				gamma[gOff+s*2+b] = branchGamma(obs, s, b, nOut)
			}
		}
	}

	for t := 0; t < nSteps; t++ {
		aOff := t * convStates
		nOff := (t + 1) * convStates
		gOff := t * convStates * 2
		for s := 0; s < convStates; s++ {
			alpha[nOff+s] = mapNegInf
		}
		for s := 0; s < convStates; s++ {
			a := alpha[aOff+s]
			if a < mapNegInf/2 {
				continue
			}
			for b := 0; b < 2; b++ {
				g := gamma[gOff+s*2+b]
				if g < mapNegInf/2 {
					continue
				}
				ns := mapNext[s][b]
				v := a + g
				if alpha[nOff+ns] < mapNegInf/2 {
					alpha[nOff+ns] = v
				} else {
					alpha[nOff+ns] = maxStarFinite(alpha[nOff+ns], v)
				}
			}
		}
		normalizeMAP(alpha[nOff : nOff+convStates])
	}

	for t := nSteps - 1; t >= 0; t-- {
		bOff := t * convStates
		nOff := (t + 1) * convStates
		gOff := t * convStates * 2
		for s := 0; s < convStates; s++ {
			bt := mapNegInf
			for b := 0; b < 2; b++ {
				g := gamma[gOff+s*2+b]
				if g < mapNegInf/2 {
					continue
				}
				ns := mapNext[s][b]
				nb := beta[nOff+ns]
				if nb < mapNegInf/2 {
					continue
				}
				if bt < mapNegInf/2 {
					bt = g + nb
				} else {
					bt = maxStarFinite(bt, g+nb)
				}
			}
			beta[bOff+s] = bt
		}
		normalizeMAP(beta[bOff : bOff+convStates])
	}

	for t := 0; t < nSteps; t++ {
		i0, i1 := mapNegInf, mapNegInf
		var c0, c1 [4]float64
		if wantPost {
			for g := 0; g < nOut; g++ {
				c0[g], c1[g] = mapNegInf, mapNegInf
			}
		}
		aOff := t * convStates
		nOff := (t + 1) * convStates
		gOff := t * convStates * 2
		for s := 0; s < convStates; s++ {
			a := alpha[aOff+s]
			if a < mapNegInf/2 {
				continue
			}
			maxB := 2
			if t >= nInfo {
				maxB = 1
			}
			for b := 0; b < maxB; b++ {
				gm := gamma[gOff+s*2+b]
				if gm < mapNegInf/2 {
					continue
				}
				ns := mapNext[s][b]
				bt := beta[nOff+ns]
				if bt < mapNegInf/2 {
					continue
				}
				m := a + gm + bt
				if b == 0 {
					i0 = maxStar(i0, m)
				} else {
					i1 = maxStar(i1, m)
				}
				if !wantPost {
					continue
				}
				if nOut == 4 {
					p := mapPar14[s][b]
					for g := 0; g < 4; g++ {
						if p[g] > 0 {
							c0[g] = maxStar(c0[g], m)
						} else {
							c1[g] = maxStar(c1[g], m)
						}
					}
				} else {
					p := mapPar12[s][b]
					if p[0] > 0 {
						c0[0] = maxStar(c0[0], m)
					} else {
						c1[0] = maxStar(c1[0], m)
					}
					if p[1] > 0 {
						c0[1] = maxStar(c0[1], m)
					} else {
						c1[1] = maxStar(c1[1], m)
					}
				}
			}
		}
		if t < nInfo {
			if i0 >= i1 {
				hard[t] = 0
			} else {
				hard[t] = 1
			}
		}
		if wantPost {
			for g := 0; g < nOut; g++ {
				v := c0[g] - c1[g]
				if math.IsNaN(v) || math.IsInf(v, 0) {
					v = 0
				}
				if v > mapClipLLR {
					v = mapClipLLR
				} else if v < -mapClipLLR {
					v = -mapClipLLR
				}
				post[t*nOut+g] = v
			}
		}
	}
	if !wantPost {
		return hard, nil
	}
	return hard, post
}

func branchGamma(obs []float64, s, b, nOut int) float64 {
	if nOut == 4 {
		p := mapPar14[s][b]
		return 0.5 * (obs[0]*p[0] + obs[1]*p[1] + obs[2]*p[2] + obs[3]*p[3])
	}
	p := mapPar12[s][b]
	return 0.5 * (obs[0]*p[0] + obs[1]*p[1])
}

func maxStar(a, b float64) float64 {
	if a < mapNegInf/2 {
		return b
	}
	if b < mapNegInf/2 {
		return a
	}
	return maxStarFinite(a, b)
}

func maxStarFinite(a, b float64) float64 {
	d := a - b
	m := a
	if b > a {
		d = -d
		m = b
	}
	if d >= maxStarLim {
		return m
	}
	x := d * (maxStarN / maxStarLim)
	i := int(x)
	f := x - float64(i)
	return m + maxStarTab[i] + f*(maxStarTab[i+1]-maxStarTab[i])
}

func normalizeMAP(v []float64) {
	mx := mapNegInf
	for _, x := range v {
		if x > mx {
			mx = x
		}
	}
	if mx < mapNegInf/2 {
		return
	}
	for i, x := range v {
		if x > mapNegInf/2 {
			v[i] = x - mx
		}
	}
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func cloneFloats(v []float64) []float64 {
	if v == nil {
		return nil
	}
	out := make([]float64, len(v))
	copy(out, v)
	return out
}
