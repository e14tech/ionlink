package phy

import (
	"errors"

	"github.com/e14tech/ionlink/internal/fec"
)

// hybridMin16Mean is the mean of the 16 lowest of 32 i.i.d. exponential
// random variables with mean 1. For Exp order statistics,
// E[X_(k)] = sum_{j=1}^{k} 1/(n-j+1). Averaging k=1..16 with n=32 gives
// 0.3222337977924732, so dividing the 16-lowest mean by this factor
// yields an unbiased estimate of the per-bin noise energy.
const gearLHybridMin16Mean = 0.3222337977924732

func gearLHybridSymbolNoise(e [gearLNTones]float64) float64 {
	return mfskHybridSymbolNoise(e[:], 16, gearLHybridMin16Mean)
}

func gearLMedianFloat(v []float64) float64 { return mfskMedianFloat(v) }

func gearLDataSoftFromRaw(raw [][gearLNTones]float64) []float64 {
	norm := make([][gearLNTones]float64, len(raw))
	for i := range raw {
		e := raw[i]
		gearLNormalizeEnergies(&e)
		norm[i] = e
	}
	return gearLDataSoftFromEnergies(norm)
}

// logI0 returns log(I0(x)). I0 is even, so the argument is taken in absolute
// value. The approximation stays finite for large |x|.
func gearLLogI0(x float64) float64 { return mfskLogI0(x) }

// snrFloorDB is reported when the tone-bin signal estimate is not positive.
const gearLSnrFloorDB = -30.0

// snrBinHz is the equivalent noise bandwidth of one Hann-windowed 768-sample
// tone bin. A periodic Hann window has ENBW 1.5 bins, so 1.5*15.625 = 23.4375 Hz.
const gearLSnrBinHz = 1.5 * gearLToneSpace

// snrRefHz is the noise-bandwidth reference for reported SNR.
const gearLSnrRefHz = 2500.0

// estimateSNR returns a calibrated SNR in dB referenced to 2500 Hz.
// energies are un-normalized Hann-windowed tone energies. If tones is nil,
// only the sync symbols are used; otherwise tones[s] is the known tone of
// every symbol.
func gearLEstimateSNR(energies [][gearLNTones]float64, tones []int) (float64, bool) {
	if len(energies) == 0 {
		return 0, false
	}
	var ssum, nsum float64
	m := 0
	use := func(sym, tone int) {
		if sym < 0 || sym >= len(energies) {
			return
		}
		e := energies[sym]
		ssum += e[tone]
		nsum += gearLNoiseBinMean(e, tone)
		m++
	}
	if len(tones) == gearLTotalSyms {
		for s, tone := range tones {
			use(s, tone)
		}
	} else {
		i := 0
		for g := 0; g < 5; g++ {
			for k := 0; k < gearLSyncGroupLen[g]; k++ {
				use(gearLSyncGroupPos[g]+k, gearLSyncToneTable[i])
				i++
			}
		}
	}
	return mfskSNRFromSums(ssum, nsum, m, gearLSnrBinHz, 0)
}

func gearLNoiseBinMean(e [gearLNTones]float64, tone int) float64 { return mfskNoiseBinMean(e[:], tone) }

const (
	gearLIterMaxPasses   = 6
	gearLIterSNRMin      = 0.5
	gearLIterSNRMax      = 20.0
	gearLIterFeedbackMax = 18.0
	gearLIterDamping     = 0.75
	gearLIterNoiseFloor  = 1e-30
)

func gearLFinite(v float64) bool { return mfskFinite(v) }

func gearLClipAbs(v, lim float64) float64 { return mfskClipAbs(v, lim) }

func gearLMaxStar(a, b float64) float64 { return mfskMaxStar(a, b) }

func gearLLogSumExp16(v *[16]float64) float64 {
	a := gearLMaxStar(v[0], v[1])
	b := gearLMaxStar(v[2], v[3])
	c := gearLMaxStar(v[4], v[5])
	d := gearLMaxStar(v[6], v[7])
	e := gearLMaxStar(v[8], v[9])
	f := gearLMaxStar(v[10], v[11])
	g := gearLMaxStar(v[12], v[13])
	h := gearLMaxStar(v[14], v[15])
	return gearLMaxStar(gearLMaxStar(gearLMaxStar(a, b), gearLMaxStar(c, d)), gearLMaxStar(gearLMaxStar(e, f), gearLMaxStar(g, h)))
}

func gearLScaleHybridEnergies(raw [][gearLNTones]float64) [][gearLNTones]float64 {
	nsym := len(raw)
	est := make([]float64, nsym)
	for s := 0; s < nsym; s++ {
		est[s] = gearLHybridSymbolNoise(raw[s])
	}
	med := gearLMedianFloat(est)
	if med < gearLIterNoiseFloor {
		med = gearLIterNoiseFloor
	}
	scaled := make([][gearLNTones]float64, nsym)
	for s := 0; s < nsym; s++ {
		den := est[s]
		if den < med {
			den = med
		}
		if den < gearLIterNoiseFloor {
			den = gearLIterNoiseFloor
		}
		inv := 1.0 / den
		for k := 0; k < gearLNTones; k++ {
			v := raw[s][k] * inv
			if v < 0 || !gearLFinite(v) {
				v = 0
			}
			scaled[s][k] = v
		}
	}
	return scaled
}

func gearLEstimateToneSNR(scaled [][gearLNTones]float64) float64 {
	var sig, noise float64
	n := 0
	i := 0
	for g := 0; g < 5; g++ {
		for k := 0; k < gearLSyncGroupLen[g]; k++ {
			p := gearLSyncGroupPos[g] + k
			tone := gearLSyncToneTable[i]
			i++
			if p < 0 || p >= len(scaled) {
				continue
			}
			e := scaled[p]
			sig += e[tone]
			var other float64
			for t := 0; t < gearLNTones; t++ {
				if t != tone {
					other += e[t]
				}
			}
			noise += other / float64(gearLNTones-1)
			n++
		}
	}
	g := gearLIterSNRMin
	if n > 0 && noise > 0 && gearLFinite(sig) && gearLFinite(noise) {
		g = sig/noise - 1
	}
	if !gearLFinite(g) {
		g = gearLIterSNRMin
	}
	if g < gearLIterSNRMin {
		g = gearLIterSNRMin
	}
	if g > gearLIterSNRMax {
		g = gearLIterSNRMax
	}
	return g
}

func gearLDataToneLLR(scaled [][gearLNTones]float64, g float64) [][gearLNTones]float64 {
	out := make([][gearLNTones]float64, gearLDataSyms)
	for i, p := range gearLDataPos {
		var e [gearLNTones]float64
		if p >= 0 && p < len(scaled) {
			e = scaled[p]
		}
		mfskToneLLR(e[:], g, out[i][:])
	}
	return out
}

func gearLDemapExtrinsic(toneLL [][gearLNTones]float64, prior []float64, out []float64) bool {
	nsym := len(toneLL)
	if len(prior) < nsym*gearLBitsPerSym || len(out) < nsym*gearLBitsPerSym {
		return false
	}
	var score [gearLNTones]float64
	var b0, b1 [gearLNTones / 2]float64
	for k := 0; k < nsym; k++ {
		base := k * gearLBitsPerSym
		for v := 0; v < gearLNTones; v++ {
			sc := toneLL[k][gearLGrayMap(v)]
			for b := 0; b < gearLBitsPerSym; b++ {
				shift := gearLBitsPerSym - 1 - b
				if (v>>shift)&1 == 0 {
					sc += 0.5 * prior[base+b]
				} else {
					sc -= 0.5 * prior[base+b]
				}
			}
			if !gearLFinite(sc) {
				return false
			}
			score[v] = sc
		}
		for b := 0; b < gearLBitsPerSym; b++ {
			shift := gearLBitsPerSym - 1 - b
			i0, i1 := 0, 0
			for v := 0; v < gearLNTones; v++ {
				if (v>>shift)&1 == 0 {
					b0[i0] = score[v]
					i0++
				} else {
					b1[i1] = score[v]
					i1++
				}
			}
			llr := gearLLogSumExp16(&b0) - gearLLogSumExp16(&b1) - prior[base+b]
			if !gearLFinite(llr) {
				return false
			}
			out[base+b] = llr
		}
	}
	return true
}

func gearLAllFinite(v []float64) bool { return mfskAllFinite(v) }

func gearLDecodeIterative(raw [][gearLNTones]float64) (gearLUnpackResult, int, bool) {
	scaled := gearLScaleHybridEnergies(raw)
	g := gearLEstimateToneSNR(scaled)
	toneLL := gearLDataToneLLR(scaled, g)

	prior := make([]float64, gearLCodedBits)
	demap := make([]float64, gearLCodedBits)
	var ws fec.MAPWorkspace

	for pass := 1; pass <= gearLIterMaxPasses; pass++ {
		if !gearLDemapExtrinsic(toneLL, prior, demap) {
			return gearLUnpackResult{}, pass, false
		}
		coded := gearLDeinterleaveSoft(demap)
		mother := gearLDepuncture(coded)
		gearLDescrambleLLR(mother)
		if !gearLAllFinite(mother) {
			return gearLUnpackResult{}, pass, false
		}
		wantPost := pass < gearLIterMaxPasses
		info, post := ws.Decode(mother, gearLInfoBits, 4, wantPost)
		if len(info) != gearLInfoBits {
			return gearLUnpackResult{}, pass, false
		}
		u := gearLUnpackInfo(info)
		if u.ok {
			return u, pass, true
		}
		if pass == gearLIterMaxPasses {
			break
		}
		if len(post) != gearLMotherBits {
			return gearLUnpackResult{}, pass, false
		}
		if !gearLAllFinite(post) {
			return gearLUnpackResult{}, pass, false
		}
		// Posterior is in the descrambled mother domain. Rescramble, drop
		// punctured positions, and interleave so the feedback matches the
		// demapper output. There are no repeated copies, so the prior is
		// the extrinsic decoder output for that coded bit.
		resc := append([]float64(nil), post...)
		gearLDescrambleLLR(resc)
		codedPost := gearLPuncturePost(resc)
		ilvPost := gearLInterleaveSoft(codedPost)
		for i := 0; i < gearLCodedBits; i++ {
			ext := ilvPost[i] - demap[i]
			if !gearLFinite(ext) {
				return gearLUnpackResult{}, pass, false
			}
			prior[i] = gearLClipAbs(ext, gearLIterFeedbackMax) * gearLIterDamping
		}
	}
	return gearLUnpackResult{}, gearLIterMaxPasses, false
}

func gearLViterbiInfo(softInterleaved []float64) []byte {
	coded := gearLDeinterleaveSoft(softInterleaved)
	mother := gearLDepuncture(coded)
	gearLDescrambleLLR(mother)
	return fec.ConvDecode(mother, gearLInfoBits)
}

var (
	gearLErrTimedWindow = errors.New("timed search window is empty")
	gearLErrCRC         = errors.New("CRC-32C mismatch")
	gearLErrRange       = errors.New("detection out of range")
)

// Options selects the FEC path for one decode call. DisableIterative skips
// the BICM-ID fallback. Options are per call so parallel trials cannot race.
type GearLOptions struct {
	DisableIterative bool
}

// Result is a CRC-checked gear L frame.
//
// Callers must not act on the payload of a result with Reserved set.
// Start and FreqHz are filled even when SearchTimed returns a CRC error.
type GearLResult struct {
	GearLDetection
	Header    GearLHeader
	Payload   []byte
	Reserved  bool
	Iterative bool
}

type gearLDecodeTrace struct {
	iterative bool
	passes    int
	plainCRC  bool
}

// DecodeAt demodulates and FEC-decodes one detection.
func DecodeAtGearL(samples []float64, d GearLDetection) (GearLResult, error) {
	res, _, err := gearLDecodeAt(samples, d, GearLOptions{})
	return res, err
}

// DecodeAtWithOptions is DecodeAt with a per-call FEC path.
func DecodeAtGearLWithOptions(samples []float64, d GearLDetection, opt GearLOptions) (GearLResult, error) {
	res, _, err := gearLDecodeAt(samples, d, opt)
	return res, err
}

func gearLDecodeAt(samples []float64, d GearLDetection, opt GearLOptions) (GearLResult, gearLDecodeTrace, error) {
	var tr gearLDecodeTrace
	if d.Start < 0 || d.Start+GearLSamples > len(samples) {
		return GearLResult{GearLDetection: d}, tr, gearLErrRange
	}
	raw := gearLDemodSymbolEnergiesRaw(samples, d.Start, gearLTotalSyms, d.FreqHz)
	var u gearLUnpackResult
	soft := gearLDataSoftFromRaw(raw)
	info := gearLViterbiInfo(soft)
	u = gearLUnpackInfo(info)
	if u.ok {
		tr.plainCRC = true
	} else if opt.DisableIterative {
		return GearLResult{GearLDetection: d}, tr, gearLErrCRC
	}
	if !u.ok {
		var ok bool
		u, tr.passes, ok = gearLDecodeIterative(raw)
		if !ok {
			return GearLResult{GearLDetection: d}, tr, gearLErrCRC
		}
		tr.iterative = true
	}
	res := gearLFinishResult(samples, d, u, tr.iterative)
	return res, tr, nil
}

func gearLFinishResult(samples []float64, d GearLDetection, u gearLUnpackResult, iterative bool) GearLResult {
	res := GearLResult{
		GearLDetection: d,
		Header:         u.header,
		Payload:        u.payload,
		Reserved:       u.reserved,
		Iterative:      iterative,
	}
	snrRaw := gearLDemodSymbolEnergies(samples, d.Start, gearLTotalSyms, d.FreqHz, true)
	if tones := gearLTonesFromBlock(u.block); tones != nil {
		res.SNRDB, res.SNRValid = gearLEstimateSNR(snrRaw, tones)
	} else if !d.SNRValid {
		res.SNRDB, res.SNRValid = gearLEstimateSNR(snrRaw, nil)
	}
	return res
}

// Decode finds gear L frames and returns those that pass CRC.
func DecodeGearL(samples []float64) []GearLResult {
	var out []GearLResult
	for _, d := range DetectGearL(samples) {
		res, err := DecodeAtGearL(samples, d)
		if err != nil {
			continue
		}
		out = append(out, res)
	}
	return out
}

// SearchTimedWithOptions is SearchTimed with a per-call FEC path.
func SearchTimedGearLWithOptions(samples []float64, expectedStart int, opt GearLOptions) (GearLResult, error) {
	d, err := gearLSearchTimedDetection(samples, expectedStart)
	if err != nil {
		return GearLResult{}, err
	}
	res, err := DecodeAtGearLWithOptions(samples, d, opt)
	if err != nil {
		return GearLResult{GearLDetection: d}, err
	}
	return res, nil
}
