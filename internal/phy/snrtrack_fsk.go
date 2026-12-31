package phy

import (
	"math"

	"github.com/e14tech/ionlink/internal/fec"
	"github.com/e14tech/ionlink/internal/proto"
)

const (
	snrTrackFSK16Block = 8
	snrTrackFSK16Half  = 4
	snrTrackFSK32Block = 4
	snrTrackFSK32Half  = 2
)

// MeasureBlockSNRFSK measures per-block SNR of a chirp-prefixed 16-FSK data
// frame. start is the first sample of the 160 ms data chirp. The waveform is
// the non-OFDM 16-FSK data gear; gear L and control have their own functions.
func MeasureBlockSNRFSK(samples []float64, start int, cfoHz float64, noise SNRTrackNoise, decoded *DecodeResult) SNRTrackFrame {
	failed := decoded != nil && !decoded.OK
	gear, ok := snrTrackFSKDataGear()
	if !ok || start < 0 {
		return snrTrackInvalidFrame(failed)
	}
	need := proto.Gear0FSKSymbols * proto.Gear0SymSamp
	bodyOff := start + proto.ChirpSamples
	if bodyOff+need > len(samples) {
		return snrTrackInvalidFrame(failed)
	}
	raw := samples[start : bodyOff+need]
	if !snrTrackAllFinite(raw) {
		return snrTrackInvalidFrame(failed)
	}
	if snrTrackRMS(samples[bodyOff:bodyOff+need]) < snrTrackSilenceRMS {
		return snrTrackInvalidFrame(failed)
	}
	corr := snrTrackCopyCorrect(raw, cfoHz)
	body := corr[proto.ChirpSamples:]

	var tones []int
	dd := false
	if decoded != nil && decoded.OK && (decoded.Gear == gear || proto.IsFSK16(decoded.Gear)) {
		if t, tok := snrTrackFSKDataTones(gear, decoded); tok {
			tones = t
			dd = true
		}
	}

	density, densOK := snrTrackPickDensity(noise, 500)
	if !densOK {
		density, densOK = snrTrackFSKInternalNoiseRect(body, proto.Gear0FSKTones, proto.Gear0SymSamp, tones)
	}
	if !densOK || !snrTrackFinite(density) || density <= 0 {
		return snrTrackInvalidFrame(failed)
	}

	nSym := proto.Gear0FSKSymbols
	spans := snrTrackSymbolSpans(nSym, snrTrackFSK16Block, snrTrackFSK16Half)
	blocks := make([]SNRTrackBlock, 0, len(spans))
	for _, sp := range spans {
		sig, sok := snrTrackFSKBlockPowerRect(body, proto.Gear0FSKTones, proto.Gear0SymSamp, sp[0], sp[1], density, fskFreq)
		off := proto.ChirpSamples + sp[0]*proto.Gear0SymSamp
		nsamp := (sp[1] - sp[0]) * proto.Gear0SymSamp
		blocks = append(blocks, snrTrackMakeBlock(off, nsamp, sig, density, sok, dd))
	}
	return SNRTrackFrame{Failed: failed, Blocks: blocks}
}

// MeasureBlockSNRCtrl measures per-block SNR of a slow 16-FSK control frame.
// Correlators are tuned to d.FreqHz, matching the existing receiver.
func MeasureBlockSNRCtrl(samples []float64, d FSKCtrlDetection, noise SNRTrackNoise, decoded *FSKCtrlResult) SNRTrackFrame {
	failed := false
	if !d.Length.Valid() || d.Start < 0 {
		return snrTrackInvalidFrame(false)
	}
	need := d.Length.Samples()
	if d.Start+need > len(samples) {
		return snrTrackInvalidFrame(false)
	}
	raw := samples[d.Start : d.Start+need]
	if !snrTrackAllFinite(raw) {
		return snrTrackInvalidFrame(false)
	}
	if snrTrackRMS(raw) < snrTrackSilenceRMS {
		return snrTrackInvalidFrame(false)
	}
	body := append([]float64(nil), raw...)

	var tones []int
	dd := false
	if decoded != nil {
		if t := fskCtrlTonesFromPayload(d.Length, decoded.Payload); len(t) == d.Length.TotalSyms() {
			tones = t
			dd = true
		} else {
			failed = true
		}
	}

	tracked, densOK := snrTrackPickDensity(noise, 500)
	density := tracked
	if !densOK {
		var iok bool
		density, iok = snrTrackFSKInternalNoiseHann(body, mfskCtrl, d.FreqHz, snrTrackCtrlKnownTones(d.Length, tones))
		if !iok {
			return snrTrackInvalidFrame(failed)
		}
	}

	nSym := d.Length.TotalSyms()
	spans := snrTrackSymbolSpans(nSym, snrTrackFSK16Block, snrTrackFSK16Half)
	syncMask := snrTrackCtrlSyncMask(d.Length)
	blocks := make([]SNRTrackBlock, 0, len(spans))
	for _, sp := range spans {
		if !densOK && !dd && !snrTrackSpanHasSync(syncMask, sp[0], sp[1]) {
			blocks = append(blocks, SNRTrackBlock{
				Offset:  sp[0] * fskCtrlSymSamp,
				Samples: (sp[1] - sp[0]) * fskCtrlSymSamp,
			})
			continue
		}
		sig, sok := snrTrackFSKBlockPowerRectCFO(body, fskCtrlNTones, fskCtrlSymSamp, sp[0], sp[1], density, d.FreqHz, fskCtrlToneHz)
		blocks = append(blocks, snrTrackMakeBlock(sp[0]*fskCtrlSymSamp, (sp[1]-sp[0])*fskCtrlSymSamp, sig, density, sok, dd))
	}
	return SNRTrackFrame{Failed: failed, Blocks: blocks}
}

// MeasureBlockSNRGearL measures per-block SNR of a 32-FSK gear L frame.
// Correlators are tuned to d.FreqHz, matching the existing receiver.
func MeasureBlockSNRGearL(samples []float64, d GearLDetection, noise SNRTrackNoise, decoded *GearLResult) SNRTrackFrame {
	failed := false
	if d.Start < 0 || d.Start+GearLSamples > len(samples) {
		return snrTrackInvalidFrame(false)
	}
	raw := samples[d.Start : d.Start+GearLSamples]
	if !snrTrackAllFinite(raw) {
		return snrTrackInvalidFrame(false)
	}
	if snrTrackRMS(raw) < snrTrackSilenceRMS {
		return snrTrackInvalidFrame(false)
	}
	body := append([]float64(nil), raw...)

	var tones []int
	dd := false
	if decoded != nil {
		ch, err := gearLEncodeChain(decoded.Header, decoded.Payload)
		ok := err == nil && len(ch.Tones) == gearLTotalSyms && (decoded.Header.Type == GearLDataType || decoded.Header.Length > 0 || len(decoded.Payload) > 0)
		if ok {
			tones = ch.Tones
			dd = true
		} else {
			failed = true
		}
	}

	tracked, densOK := snrTrackPickDensity(noise, 500)
	density := tracked
	if !densOK {
		known := tones
		if len(known) != gearLTotalSyms {
			known = snrTrackGearLSyncTones()
		}
		var iok bool
		density, iok = snrTrackFSKInternalNoiseHann(body, mfskGearL, d.FreqHz, known)
		if !iok {
			return snrTrackInvalidFrame(failed)
		}
	}

	spans := snrTrackSymbolSpans(gearLTotalSyms, snrTrackFSK32Block, snrTrackFSK32Half)
	blocks := make([]SNRTrackBlock, 0, len(spans))
	for _, sp := range spans {
		if !densOK && !dd && !snrTrackGearLSpanHasSync(sp[0], sp[1]) {
			blocks = append(blocks, SNRTrackBlock{
				Offset:  sp[0] * gearLSymSamp,
				Samples: (sp[1] - sp[0]) * gearLSymSamp,
			})
			continue
		}
		sig, sok := snrTrackFSKBlockPowerRectCFO(body, gearLNTones, gearLSymSamp, sp[0], sp[1], density, d.FreqHz, gearLToneHz)
		blocks = append(blocks, snrTrackMakeBlock(sp[0]*gearLSymSamp, (sp[1]-sp[0])*gearLSymSamp, sig, density, sok, dd))
	}
	return SNRTrackFrame{Failed: failed, Blocks: blocks}
}

func snrTrackFSKDataGear() (int, bool) {
	for i, g := range proto.Gears {
		if !g.OFDM && g.Mod == "16-FSK" {
			return i, true
		}
	}
	return 0, false
}

func snrTrackFSKDataTones(gear int, decoded *DecodeResult) ([]int, bool) {
	if decoded == nil || len(decoded.Info) == 0 {
		return nil, false
	}
	g := proto.Gears[gear]
	code := fec.CodeForN(g.LDPCN)
	if len(decoded.Info) < code.K {
		return nil, false
	}
	info := decoded.Info[:code.K]
	cw := code.Encode(info)
	rv := decoded.RV
	if rv < 0 || rv > proto.MaxRV {
		rv = 0
	}
	tx := code.PunctureRV(cw, rate34(gear), rv)
	ilv := fec.Interleave(tx, interleaveCols(gear))
	bps := bitsPerTone(proto.Gear0FSKTones)
	ilv = padFSKBits(ilv, bps)
	nsym := len(ilv) / bps
	if nsym < proto.Gear0FSKSymbols {
		return nil, false
	}
	tones := make([]int, proto.Gear0FSKSymbols)
	mask := proto.Gear0FSKTones - 1
	for s := 0; s < proto.Gear0FSKSymbols; s++ {
		v := 0
		for b := 0; b < bps; b++ {
			v = (v << 1) | int(ilv[s*bps+b]&1)
		}
		tones[s] = gray(v) & mask
	}
	return tones, true
}

func snrTrackCtrlKnownTones(length FSKCtrlLength, decoded []int) []int {
	n := length.TotalSyms()
	out := make([]int, n)
	for i := range out {
		out[i] = -1
	}
	if len(decoded) == n {
		copy(out, decoded)
		return out
	}
	for _, g := range fskCtrlSyncGroups(length) {
		for i, tone := range g.tones {
			out[g.pos+i] = tone
		}
	}
	return out
}

func snrTrackCtrlSyncMask(length FSKCtrlLength) []bool {
	n := length.TotalSyms()
	used := make([]bool, n)
	for _, g := range fskCtrlSyncGroups(length) {
		for i := range g.tones {
			used[g.pos+i] = true
		}
	}
	return used
}

func snrTrackSpanHasSync(mask []bool, a, b int) bool {
	for i := a; i < b && i < len(mask); i++ {
		if mask[i] {
			return true
		}
	}
	return false
}

func snrTrackGearLSyncTones() []int {
	out := make([]int, gearLTotalSyms)
	for s := 0; s < gearLTotalSyms; s++ {
		out[s] = gearLSyncAt[s]
	}
	return out
}

func snrTrackGearLSpanHasSync(a, b int) bool {
	for s := a; s < b && s < gearLTotalSyms; s++ {
		if gearLSyncAt[s] >= 0 {
			return true
		}
	}
	return false
}

func snrTrackFSKBlockPowerRect(body []float64, nTones, symSamp, sym0, sym1 int, density float64, freq func(tone, tones int) float64) (float64, bool) {
	return snrTrackFSKBlockPowerRectCFO(body, nTones, symSamp, sym0, sym1, density, 0, func(k int, cfo float64) float64 {
		return freq(k, nTones) + cfo
	})
}

func snrTrackFSKBlockPowerRectCFO(body []float64, nTones, symSamp, sym0, sym1 int, density, cfoHz float64, freq func(k int, cfoHz float64) float64) (float64, bool) {
	if sym1 <= sym0 || nTones <= 0 || symSamp <= 0 {
		return 0, false
	}
	N := float64(symSamp)
	noiseTone := 2 * (density * snrTrackNyquistHz * N) / (N * N) // 2*E/N^2 with E=v*N
	noisePow := float64(nTones) * noiseTone
	var acc float64
	n := 0
	for s := sym0; s < sym1; s++ {
		off := s * symSamp
		if off+symSamp > len(body) {
			return 0, false
		}
		seg := body[off : off+symSamp]
		var tot float64
		for k := 0; k < nTones; k++ {
			e := snrTrackCorrEnergy(seg, freq(k, cfoHz), nil)
			tot += 2 * e / (N * N)
		}
		acc += tot - noisePow
		n++
	}
	if n == 0 {
		return 0, false
	}
	return acc / float64(n), true
}

func snrTrackCorrEnergy(seg []float64, freq float64, win []float64) float64 {
	w := 2 * math.Pi * freq / float64(proto.SampleRate)
	var re, im float64
	for n, x := range seg {
		a := x
		if win != nil {
			a *= win[n]
		}
		ang := w * float64(n)
		re += a * math.Cos(ang)
		im += a * math.Sin(ang)
	}
	return re*re + im*im
}

func snrTrackFSKInternalNoiseRect(body []float64, nTones, symSamp int, tones []int) (float64, bool) {
	nSym := len(body) / symSamp
	if nSym == 0 {
		return 0, false
	}
	N := float64(symSamp)
	var sum float64
	m := 0
	e := make([]float64, nTones)
	for s := 0; s < nSym; s++ {
		seg := body[s*symSamp : (s+1)*symSamp]
		for k := 0; k < nTones; k++ {
			e[k] = snrTrackCorrEnergy(seg, fskFreq(k, nTones), nil)
		}
		if len(tones) == nSym && tones[s] >= 0 && tones[s] < nTones {
			sum += mfskNoiseBinMean(e, tones[s])
			m++
			continue
		}
		// Noncoherent: median tone energy is an exponential median.
		// Divide by ln(2) to recover the mean; never report the median itself.
		med := mfskMedianFloat(e)
		sum += med / math.Ln2
		m++
	}
	if m == 0 || sum <= 0 {
		return 0, false
	}
	meanE := sum / float64(m)
	// Rectangular correlator: E[E] = Density*6000*sum(w^2) = Density*6000*N.
	density := meanE / (snrTrackNyquistHz * N)
	if !snrTrackFinite(density) || density <= 0 {
		return 0, false
	}
	return density, true
}

// snrTrackFSKInternalNoiseHann estimates density from Hann-windowed unused
// tone bins, matching fskCtrlEstimateSNR / gearLEstimateSNR. known[s] < 0
// means the symbol is unused. The Hann conversion is
// Density = E[corr] / (6000 * sum(w^2)).
func snrTrackFSKInternalNoiseHann(body []float64, p *mfskParams, cfoHz float64, known []int) (float64, bool) {
	if p == nil || p.hann == nil {
		return 0, false
	}
	nSym := len(body) / p.symSamp
	if nSym == 0 {
		return 0, false
	}
	var sumW2 float64
	for _, w := range p.hann {
		sumW2 += w * w
	}
	tab := mfskBuildTables(p, cfoHz)
	e := make([]float64, p.nTones)
	var sum float64
	m := 0
	limit := nSym
	if len(known) < limit {
		limit = len(known)
	}
	for s := 0; s < limit; s++ {
		tone := known[s]
		if tone < 0 || tone >= p.nTones {
			continue
		}
		off := s * p.symSamp
		mfskToneEnergiesHann(body[off:off+p.symSamp], tab, p.hann, e)
		sum += mfskNoiseBinMean(e, tone)
		m++
	}
	if m == 0 || sum <= 0 || sumW2 <= 0 {
		return 0, false
	}
	meanE := sum / float64(m)
	density := meanE / (snrTrackNyquistHz * sumW2)
	if !snrTrackFinite(density) || density <= 0 {
		return 0, false
	}
	return density, true
}
