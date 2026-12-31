package phy

import (
	"math"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

// Mode describes 500 Hz or 2300 Hz OFDM occupancy.
type Mode struct {
	BinLo  int
	BinHi  int
	K      int
	BWHz   int
	NPilot int
}

// Mode500 is the 500 Hz OFDM mode.
var Mode500 = Mode{BinLo: proto.BW500BinLo, BinHi: proto.BW500BinHi, K: proto.BW500K, BWHz: 500, NPilot: 2}

// Mode2300 is the 2300 Hz OFDM mode.
var Mode2300 = Mode{BinLo: proto.BW2300BinLo, BinHi: proto.BW2300BinHi, K: proto.BW2300K, BWHz: 2300, NPilot: 9}

// ModeForGear returns the OFDM mode for an OFDM wire code.
func ModeForGear(gear int) Mode {
	if proto.GearOK(gear) && proto.Gears[gear].BWHz == 500 {
		return Mode500
	}
	return Mode2300
}

func pilotBins(mode Mode, sym int) []int {
	if mode.BWHz == 500 {
		a := mode.BinLo + (sym % mode.K)
		b := mode.BinLo + ((sym + 4) % mode.K)
		return []int{a, b}
	}
	s := (2 * sym) % 5
	out := make([]int, 0, 9)
	for k := 0; k < 9; k++ {
		bin := mode.BinLo + s + 5*k
		if bin >= mode.BinLo && bin <= mode.BinHi {
			out = append(out, bin)
		}
	}
	return out
}

func isPilot(pilots []int, bin int) bool {
	for _, p := range pilots {
		if p == bin {
			return true
		}
	}
	return false
}

func reservedBins(mode Mode, gear, sym int) []int {
	n := 0
	if proto.GearOK(gear) {
		n = proto.Gears[gear].Reserved
	}
	if n <= 0 {
		return nil
	}
	all := rawDataBins(mode, sym)
	if n >= len(all) {
		return nil
	}
	out := make([]int, 0, n)
	used := map[int]bool{}
	add := func(b int) {
		if used[b] || len(out) >= n {
			return
		}
		for _, d := range all {
			if d == b {
				used[b] = true
				out = append(out, b)
				return
			}
		}
	}
	// Keep 64QAM data off the bandlimit transition at the occupied edges.
	add(mode.BinLo)
	add(mode.BinLo + 1)
	add(mode.BinHi - 1)
	add(mode.BinHi)
	// Remaining reserved tones are spaced across the interior so the
	// peak-reduction kernel still has degrees of freedom in-band.
	remain := n - len(out)
	for i := 0; i < remain; i++ {
		idx := ((i + 1) * len(all) / (remain + 1)) + (sym % 3)
		for tries := 0; tries < len(all); tries++ {
			if idx >= len(all) {
				idx -= len(all)
			}
			b := all[idx]
			if !used[b] {
				used[b] = true
				out = append(out, b)
				break
			}
			idx++
		}
	}
	return out
}

func rawDataBins(mode Mode, sym int) []int {
	pilots := pilotBins(mode, sym)
	out := make([]int, 0, mode.K)
	for b := mode.BinLo; b <= mode.BinHi; b++ {
		if !isPilot(pilots, b) {
			out = append(out, b)
		}
	}
	return out
}

func splitDataBins(mode Mode, gear, sym int) []int {
	all := rawDataBins(mode, sym)
	res := reservedBins(mode, gear, sym)
	if len(res) == 0 {
		return all
	}
	out := make([]int, 0, len(all)-len(res))
	for _, b := range all {
		if !isPilot(res, b) {
			out = append(out, b)
		}
	}
	return out
}

func slmCount(mode Mode) int {
	if mode.BWHz == 500 {
		return 4
	}
	return 8
}

func slmCountGear(mode Mode, gear int) int {
	return slmCount(mode)
}

func slmDataSign(mask, i int) float64 {
	x := uint32(mask+1)*0x9E3779B1 + uint32(i+3)*0x85EBCA6B
	x ^= x >> 16
	if x&1 == 0 {
		return 1
	}
	return -1
}

func slmSideBits(mode Mode, gear int) int {
	if mode.BWHz == 500 {
		return 2
	}
	return 3
}

func slmPilotSign(mask, pilotIndex, sideBits int) float64 {
	// Encode the SLM index in the first pilot signs. Remaining pilots keep
	// their nominal signs.
	if pilotIndex >= sideBits {
		return 1
	}
	if (mask>>pilotIndex)&1 == 1 {
		return -1
	}
	return 1
}

func slmSymbol(mode Mode, gear, dataSym int, pilots, dbins []int, mapped []complex128) []float64 {
	bestPAPR := math.MaxFloat64
	var best []float64
	nMask := slmCountGear(mode, gear)
	side := slmSideBits(mode, gear)
	for mask := 0; mask < nMask; mask++ {
		cand := make([]complex128, proto.FFTSize)
		for i, b := range pilots {
			v := pilotValue(b, dataSym) * complex(slmPilotSign(mask, i, side), 0)
			cand[b] = v
			cand[proto.FFTSize-b] = dsp.Conj(v)
		}
		for i, b := range dbins {
			v := mapped[i] * complex(slmDataSign(mask, i), 0)
			cand[b] = v
			cand[proto.FFTSize-b] = dsp.Conj(v)
		}
		dsp.IFFT(cand)
		u := make([]float64, proto.FFTSize)
		for i := 0; i < proto.FFTSize; i++ {
			u[i] = real(cand[i])
		}
		if p := dsp.PAPR(u); p < bestPAPR {
			bestPAPR = p
			best = u
		}
	}
	return best
}

func detectSLM(Y, H []complex128, mode Mode, gear, dataSym int, pilots []int) int {
	bestMask := 0
	bestScore := math.Inf(-1)
	nSide := slmSideBits(mode, gear)
	if len(pilots) < nSide {
		nSide = len(pilots)
	}
	for mask := 0; mask < slmCountGear(mode, gear); mask++ {
		var score float64
		for i := 0; i < nSide; i++ {
			b := pilots[i]
			h := H[b]
			eq := Y[b] * dsp.Conj(h) / complex(dsp.Mag2(h)+1e-8, 0)
			exp := pilotValue(b, dataSym) * complex(slmPilotSign(mask, i, nSide), 0)
			score += real(eq * dsp.Conj(exp))
		}
		if score > bestScore {
			bestScore = score
			bestMask = mask
		}
	}
	return bestMask
}

func pilotValue(bin, sym int) complex128 {
	// Known BPSK pilot from a simple LFSR-like hash.
	x := uint32(bin*17 + sym*31 + 1)
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	if x&1 == 0 {
		return complex(1, 0)
	}
	return complex(-1, 0)
}

func placeReserved(useful []float64, rbins []int) {
	freq := make([]complex128, proto.FFTSize)
	for i := 0; i < proto.FFTSize; i++ {
		freq[i] = complex(useful[i], 0)
	}
	dsp.FFT(freq)
	for _, b := range rbins {
		// Small deterministic seeds so the first TR pass has energy to shape.
		v := complex(0.15, 0)
		freq[b] = v
		freq[proto.FFTSize-b] = dsp.Conj(v)
	}
	dsp.IFFT(freq)
	for i := 0; i < proto.FFTSize; i++ {
		useful[i] = real(freq[i])
	}
}

// toneReserve reduces PAPR by clipping, then restoring data carriers and
// pilots so only the reserved tones absorb the peak-reduction energy.
func toneReserve(useful []float64, mode Mode, gear, dataSym int, clipDB float64, passes int) {
	if len(useful) != proto.FFTSize || passes <= 0 {
		return
	}
	freq := make([]complex128, proto.FFTSize)
	for i := 0; i < proto.FFTSize; i++ {
		freq[i] = complex(useful[i], 0)
	}
	dsp.FFT(freq)
	orig := make([]complex128, proto.FFTSize)
	copy(orig, freq)
	pilots := pilotBins(mode, dataSym)
	dbins := splitDataBins(mode, gear, dataSym)
	rbins := reservedBins(mode, gear, dataSym)

	for p := 0; p < passes; p++ {
		rms := dsp.RMS(useful)
		if rms == 0 {
			return
		}
		if dsp.PAPR(useful) <= clipDB+0.05 {
			break
		}
		limit := rms * math.Pow(10, clipDB/20)
		for i := 0; i < proto.FFTSize; i++ {
			v := useful[i]
			if v > limit {
				useful[i] = limit
			} else if v < -limit {
				useful[i] = -limit
			}
		}
		for i := 0; i < proto.FFTSize; i++ {
			freq[i] = complex(useful[i], 0)
		}
		dsp.FFT(freq)
		for k := 0; k < proto.FFTSize; k++ {
			pos := k
			if pos > proto.FFTSize/2 {
				pos = proto.FFTSize - pos
			}
			if pos < mode.BinLo || pos > mode.BinHi {
				freq[k] = 0
			}
		}
		for _, b := range pilots {
			freq[b] = orig[b]
			freq[proto.FFTSize-b] = dsp.Conj(orig[b])
		}
		for _, b := range dbins {
			freq[b] = orig[b]
			freq[proto.FFTSize-b] = dsp.Conj(orig[b])
		}
		for _, b := range rbins {
			v := freq[b]
			mag := dsp.Mag(v)
			if mag > 1.25 {
				v *= complex(1.25/mag, 0)
			}
			freq[b] = v
			freq[proto.FFTSize-b] = dsp.Conj(v)
		}
		dsp.IFFT(freq)
		for i := 0; i < proto.FFTSize; i++ {
			useful[i] = real(freq[i])
		}
	}
}

func trainValue(bin int) complex128 {
	// Newman phases keep the all-pilot training symbol near 3–6 dB PAPR
	// so ICF does not have to destroy the constellation to meet the budget.
	k := bin - 10
	ph := math.Pi * float64(k*k) / 45.0
	return dsp.Expj(ph)
}

// ModulateOFDM maps interleaved coded bits onto OFDM symbols, prepending
// two known training symbols. Returns real passband samples.
func ModulateOFDM(bits []byte, gear int, amp float64) []float64 {
	if !proto.IsOFDMGear(gear) {
		return nil
	}
	g := proto.Gears[gear]
	mode := ModeForGear(gear)
	bps := g.BitsPerCar
	dbins0 := splitDataBins(mode, gear, 0)
	bitsPerSym := len(dbins0) * bps
	nData := proto.DataOFDMSymbols(gear)
	need := nData * bitsPerSym
	padded := make([]byte, need)
	copy(padded, bits)

	nSym := proto.TrainSymbols + nData
	symbols := make([][]float64, nSym)
	bitOff := 0
	for s := 0; s < nSym; s++ {
		var useful []float64
		if s < proto.TrainSymbols {
			freq := make([]complex128, proto.FFTSize)
			for b := mode.BinLo; b <= mode.BinHi; b++ {
				v := trainValue(b)
				freq[b] = v
				freq[proto.FFTSize-b] = dsp.Conj(v)
			}
			dsp.IFFT(freq)
			useful = make([]float64, proto.FFTSize)
			for i := 0; i < proto.FFTSize; i++ {
				useful[i] = real(freq[i])
			}
		} else {
			dataSym := s - proto.TrainSymbols
			pilots := pilotBins(mode, dataSym)
			dbins := splitDataBins(mode, gear, dataSym)
			rbins := reservedBins(mode, gear, dataSym)
			chunk := padded[bitOff : bitOff+len(dbins)*bps]
			bitOff += len(dbins) * bps
			mapped := MapBits(chunk, bps)
			useful = slmSymbol(mode, gear, dataSym, pilots, dbins, mapped)
			if len(rbins) > 0 {
				placeReserved(useful, rbins)
			}
		}
		// Per-symbol ICF ends on the out-of-band filter and IFFT.
		if mode.BWHz == 500 {
			dsp.ICFSymbolOS(useful, 5.4, 6, 8, mode.BinLo, mode.BinHi)
		} else if proto.GearOK(gear) && proto.Gears[gear].Reserved > 0 {
			if s >= proto.TrainSymbols {
				toneReserve(useful, mode, gear, s-proto.TrainSymbols, 5.6, 80)
			}
		} else {
			dsp.ICFSymbolOS(useful, 6.5, 3, 4, mode.BinLo, mode.BinHi)
		}
		// CP (64) + useful (256) + cyclic suffix (8) so the 8-sample WOLA
		// taper never touches the FFT window. Overlap-add of 8 restores
		// the 320-sample symbol period.
		extLen := proto.SymbolLen + proto.WOLALen
		sym := make([]float64, extLen)
		copy(sym[:proto.CPLen], useful[proto.FFTSize-proto.CPLen:])
		copy(sym[proto.CPLen:proto.CPLen+proto.FFTSize], useful)
		copy(sym[proto.CPLen+proto.FFTSize:], useful[:proto.WOLALen])
		symbols[s] = sym
	}
	out := dsp.WOLAOverlapAdd(symbols, proto.WOLALen)
	dsp.Bandlimit(out, mode.BinLo, mode.BinHi)
	if mode.BWHz == 500 {
		// 500 Hz frames lose decode margin under repeated hard clipping, so
		// isolated peaks are cancelled with a bandlimited pulse instead.
		for pass := 0; pass < 8 && dsp.PAPR(out) > 7.35; pass++ {
			rms := dsp.RMS(out)
			if rms == 0 {
				break
			}
			dsp.CancelPeaks(out, rms*math.Pow(10, 7.25/20), mode.BinLo, mode.BinHi, 32)
			dsp.Bandlimit(out, mode.BinLo, mode.BinHi)
		}
	} else if proto.GearOK(gear) && proto.Gears[gear].Reserved > 0 {
		for pass := 0; pass < 12 && dsp.PAPR(out) > 7.45; pass++ {
			rms := dsp.RMS(out)
			if rms == 0 {
				break
			}
			dsp.CancelPeaks(out, rms*math.Pow(10, 7.42/20), mode.BinLo, mode.BinHi, 6)
			dsp.Bandlimit(out, mode.BinLo, mode.BinHi)
		}
	} else {
		for pass := 0; pass < 8 && dsp.PAPR(out) > 7.40; pass++ {
			rms := dsp.RMS(out)
			if rms == 0 {
				break
			}
			dsp.Clip(out, rms*math.Pow(10, 7.2/20))
			dsp.Bandlimit(out, mode.BinLo, mode.BinHi)
		}
	}
	dsp.NormalizeRMS(out, amp)
	return out
}

// DemodOFDM extracts soft LLRs from OFDM samples that begin at the first
// training symbol. nDataSym is the expected number of data symbols.
func DemodOFDM(samples []float64, gear int) []float64 {
	if !proto.IsOFDMGear(gear) {
		return nil
	}
	g := proto.Gears[gear]
	mode := ModeForGear(gear)
	bps := g.BitsPerCar
	nData := proto.DataOFDMSymbols(gear)
	nSym := proto.TrainSymbols + nData
	if len(samples) < proto.SymbolLen {
		return nil
	}

	// Residual CFO from the phase between the two identical training symbols.
	cfo := trainCFO(samples, mode)
	corr := make([]float64, len(samples))
	copy(corr, samples)
	if math.Abs(cfo) > 0.05 {
		corr = syncCorrect(corr, cfo)
	}

	hop := proto.SymbolLen
	H := make([]complex128, proto.FFTSize)
	for b := range H {
		H[b] = 1
	}

	// Average channel from training symbols.
	var nTrain int
	Hacc := make([]complex128, proto.FFTSize)
	for s := 0; s < proto.TrainSymbols; s++ {
		off := s * hop
		if off+proto.SymbolLen > len(corr) {
			break
		}
		Y := fftSymbol(corr[off : off+proto.SymbolLen])
		for b := mode.BinLo; b <= mode.BinHi; b++ {
			X := trainValue(b)
			Hacc[b] += Y[b] / X
		}
		nTrain++
	}
	if nTrain > 0 {
		for b := mode.BinLo; b <= mode.BinHi; b++ {
			H[b] = Hacc[b] / complex(float64(nTrain), 0)
		}
	}
	var llr []float64
	var noiseAcc float64
	var noiseN int
	for s := 0; s < nData; s++ {
		off := (proto.TrainSymbols + s) * hop
		if off+proto.SymbolLen > len(corr) {
			break
		}
		Y := fftSymbol(corr[off : off+proto.SymbolLen])
		pilots := pilotBins(mode, s)
		dbins := splitDataBins(mode, gear, s)
		mask := detectSLM(Y, H, mode, gear, s, pilots)
		// Update H from pilots and interpolate.
		Hp := make([]complex128, len(pilots))
		for i, b := range pilots {
			X := pilotValue(b, s) * complex(slmPilotSign(mask, i, slmSideBits(mode, gear)), 0)
			if X != 0 {
				Hp[i] = Y[b] / X
			}
		}
		if proto.GearOK(gear) && proto.Gears[gear].Reserved > 0 {
			H = cirInterpolate(H, mode, pilots, Hp, 16)
		} else {
			H = interpolateH(H, mode, pilots, Hp)
		}
		eq := make([]complex128, len(dbins))
		fade := make([]bool, len(dbins))
		medH := medianMag(H, dbins)
		nvMMSE := 0.02
		if noiseN > 0 {
			nvMMSE = noiseAcc / float64(noiseN)
		}
		for i, b := range dbins {
			h := H[b]
			mag := dsp.Mag(h)
			if proto.GearOK(gear) && proto.Gears[gear].Reserved > 0 && medH > 0 && mag < 0.38*medH {
				fade[i] = true
				continue
			}
			den := dsp.Mag2(h) + nvMMSE
			eq[i] = Y[b] * dsp.Conj(h) / complex(den, 0)
			eq[i] *= complex(slmDataSign(mask, i), 0)
		}
		for i, b := range pilots {
			X := pilotValue(b, s) * complex(slmPilotSign(mask, i, slmSideBits(mode, gear)), 0)
			h := H[b]
			den := dsp.Mag2(h) + 1e-8
			eqp := Y[b] * dsp.Conj(h) / complex(den, 0)
			dr := real(eqp) - real(X)
			di := imag(eqp) - imag(X)
			noiseAcc += dr*dr + di*di
			noiseN++
		}
		nv := 0.05
		if noiseN > 0 {
			nv = noiseAcc / float64(noiseN)
			if nv < 1e-4 {
				nv = 1e-4
			}
		}
		refH2 := medH * medH
		if refH2 < 1e-8 {
			refH2 = 1
		}
		part := make([]float64, len(eq)*bps)
		for i, b := range dbins {
			h2 := dsp.Mag2(H[b])
			nvk := nv
			// Soften only faded carriers so AWGN 16/64-QAM decisions stay intact.
			if h2 < refH2 {
				nvk = nv * refH2 / (h2 + 1e-8)
			}
			if nvk < 1e-4 {
				nvk = 1e-4
			}
			copy(part[i*bps:], demapSymbol(eq[i], bps, nvk))
		}
		for i, faded := range fade {
			if !faded {
				continue
			}
			for k := 0; k < bps; k++ {
				part[i*bps+k] = 0
			}
		}
		llr = append(llr, part...)
	}
	_ = nSym
	_ = g
	return llr
}

func medianMag(H []complex128, bins []int) float64 {
	if len(bins) == 0 {
		return 0
	}
	m := make([]float64, len(bins))
	for i, b := range bins {
		m[i] = dsp.Mag(H[b])
	}
	for i := 0; i < len(m); i++ {
		for j := i + 1; j < len(m); j++ {
			if m[j] < m[i] {
				m[i], m[j] = m[j], m[i]
			}
		}
	}
	return m[len(m)/2]
}

func fftSymbol(sym []float64) []complex128 {
	useful := make([]complex128, proto.FFTSize)
	for i := 0; i < proto.FFTSize; i++ {
		useful[i] = complex(sym[proto.CPLen+i], 0)
	}
	dsp.FFT(useful)
	return useful
}

func fineCFO(samples []float64) float64 {
	if len(samples) < proto.SymbolLen {
		return 0
	}
	var acc complex128
	for n := 0; n < proto.CPLen; n++ {
		a := complex(samples[n], 0)
		b := complex(samples[n+proto.FFTSize], 0)
		acc += a * dsp.Conj(b)
	}
	// For real signals this is biased; use analytic CP correlation.
	analytic := dsp.Hilbert(samples[:proto.SymbolLen])
	acc = 0
	// Schmidl-Cox: conj(CP) * later copy. Positive CFO then yields a
	// positive angle. The previous CP * conj(later) form inverted the sign
	// and syncCorrect doubled residual CFO.
	for n := 0; n < proto.CPLen; n++ {
		acc += dsp.Conj(analytic[n]) * analytic[n+proto.FFTSize]
	}
	ang := math.Atan2(imag(acc), real(acc))
	// phase = 2*pi*cfo*N/fs => cfo = ang * fs / (2*pi*N)
	return ang * float64(proto.SampleRate) / (2 * math.Pi * float64(proto.FFTSize))
}

// trainCFO measures residual carrier offset from the phase rotation between
// the two identical OFDM training symbols, using only in-band carriers.
// The 320-sample baseline is longer than the 64-sample cyclic prefix, and
// the comparison ignores out-of-band echo and noise, so it stays closer to
// the true leftover error than the guard-interval estimate on 500 Hz gears.
// The angle wraps at half the symbol rate: ±18.75 Hz at 12 kHz with
// 320-sample symbols. Short inputs fall back to fineCFO.
func trainCFO(samples []float64, mode Mode) float64 {
	if len(samples) < 2*proto.SymbolLen {
		return fineCFO(samples)
	}
	a := fftSymbol(samples[:proto.SymbolLen])
	b := fftSymbol(samples[proto.SymbolLen : 2*proto.SymbolLen])
	var acc complex128
	for k := mode.BinLo; k <= mode.BinHi; k++ {
		acc += dsp.Conj(a[k]) * b[k]
	}
	return math.Atan2(imag(acc), real(acc)) * float64(proto.SampleRate) / (2 * math.Pi * float64(proto.SymbolLen))
}

func syncCorrect(samples []float64, cfo float64) []float64 {
	analytic := dsp.Hilbert(samples)
	dsp.ApplyCFO(analytic, float64(proto.SampleRate), cfo)
	return dsp.RealPart(analytic)
}

// cirInterpolate fits a short complex impulse response to the pilot channel
// estimates and evaluates that response on every occupied bin. Linear
// interpolation smears the notches that 64QAM cannot tolerate.
func cirInterpolate(prev []complex128, mode Mode, pilots []int, Hp []complex128, taps int) []complex128 {
	H := make([]complex128, proto.FFTSize)
	copy(H, prev)
	if taps <= 0 {
		return H
	}
	for i, b := range pilots {
		if i < len(Hp) && Hp[i] != 0 {
			H[b] = 0.85*Hp[i] + 0.15*prev[b]
		}
	}
	// Fit the CIR from every occupied bin so the tap count is not capped by
	// the 9-pilot comb. 16 taps ≈ 1.33 ms covers ITU Moderate delay spread.
	var bins []int
	for b := mode.BinLo; b <= mode.BinHi; b++ {
		bins = append(bins, b)
	}
	if taps > len(bins) {
		taps = len(bins)
	}
	if taps > 32 {
		taps = 32
	}
	// Normal equations (A^H A) h = A^H y, A[p,l] = exp(-j 2 pi bin_p l / N).
	ata := make([][]complex128, taps)
	aty := make([]complex128, taps)
	for i := 0; i < taps; i++ {
		ata[i] = make([]complex128, taps)
	}
	for _, bin := range bins {
		var row [32]complex128
		for l := 0; l < taps; l++ {
			ang := -2 * math.Pi * float64(bin*l) / float64(proto.FFTSize)
			row[l] = dsp.Expj(ang)
		}
		obs := H[bin]
		for i := 0; i < taps; i++ {
			aty[i] += dsp.Conj(row[i]) * obs
			for j := 0; j < taps; j++ {
				ata[i][j] += dsp.Conj(row[i]) * row[j]
			}
		}
	}
	h, ok := solveComplex(ata, aty, taps)
	if !ok {
		return interpolateH(prev, mode, pilots, Hp)
	}
	for b := mode.BinLo; b <= mode.BinHi; b++ {
		var acc complex128
		for l := 0; l < taps; l++ {
			ang := -2 * math.Pi * float64(b*l) / float64(proto.FFTSize)
			acc += h[l] * dsp.Expj(ang)
		}
		H[b] = 0.90*acc + 0.10*prev[b]
	}
	return H
}

func solveComplex(a [][]complex128, y []complex128, n int) ([]complex128, bool) {
	m := make([][]complex128, n)
	for i := 0; i < n; i++ {
		m[i] = make([]complex128, n+1)
		copy(m[i], a[i])
		m[i][n] = y[i]
	}
	for col := 0; col < n; col++ {
		piv := col
		best := dsp.Mag2(m[col][col])
		for r := col + 1; r < n; r++ {
			if dsp.Mag2(m[r][col]) > best {
				best = dsp.Mag2(m[r][col])
				piv = r
			}
		}
		if best < 1e-12 {
			return nil, false
		}
		m[col], m[piv] = m[piv], m[col]
		diag := m[col][col]
		for c := col; c <= n; c++ {
			m[col][c] /= diag
		}
		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			f := m[r][col]
			for c := col; c <= n; c++ {
				m[r][c] -= f * m[col][c]
			}
		}
	}
	out := make([]complex128, n)
	for i := 0; i < n; i++ {
		out[i] = m[i][n]
	}
	return out, true
}

func interpolateH(prev []complex128, mode Mode, pilots []int, Hp []complex128) []complex128 {
	H := make([]complex128, proto.FFTSize)
	copy(H, prev)
	if len(pilots) == 0 {
		return H
	}
	// Place pilot estimates, linearly interpolate real/imag across frequency.
	est := make([]complex128, proto.FFTSize)
	known := make([]bool, proto.FFTSize)
	for i, b := range pilots {
		est[b] = Hp[i]
		known[b] = true
	}
	for b := mode.BinLo; b <= mode.BinHi; b++ {
		if known[b] {
			H[b] = 0.85*est[b] + 0.15*prev[b]
			continue
		}
		// find neighbours
		lo, hi := -1, -1
		for p := b - 1; p >= mode.BinLo; p-- {
			if known[p] {
				lo = p
				break
			}
		}
		for p := b + 1; p <= mode.BinHi; p++ {
			if known[p] {
				hi = p
				break
			}
		}
		switch {
		case lo >= 0 && hi >= 0:
			w := float64(b-lo) / float64(hi-lo)
			H[b] = est[lo]*(complex(1-w, 0)) + est[hi]*complex(w, 0)
		case lo >= 0:
			H[b] = est[lo]
		case hi >= 0:
			H[b] = est[hi]
		}
		H[b] = 0.85*H[b] + 0.15*prev[b]
	}
	return H
}

// OFDMSampleCount returns the number of PCM samples in the OFDM portion
// (training + data) after WOLA overlap.
func OFDMSampleCount(gear int) int {
	nSym := proto.TrainSymbols + proto.DataOFDMSymbols(gear)
	// WOLA overlap-add of (320+8)-sample extended symbols with 8-sample
	// overlap yields nSym*320 + 8 samples.
	return nSym*proto.SymbolLen + proto.WOLALen
}
