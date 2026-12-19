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

// ModeForGear returns the OFDM mode for gears 1–7.
func ModeForGear(gear int) Mode {
	if gear <= 2 {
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

func dataBins(mode Mode, sym int) []int {
	pilots := pilotBins(mode, sym)
	out := make([]int, 0, mode.K)
	for b := mode.BinLo; b <= mode.BinHi; b++ {
		if !isPilot(pilots, b) {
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

func slmDataSign(mask, i int) float64 {
	x := uint32(mask+1)*0x9E3779B1 + uint32(i+3)*0x85EBCA6B
	x ^= x >> 16
	if x&1 == 0 {
		return 1
	}
	return -1
}

func slmPilotSign(mask, pilotIndex int) float64 {
	// Encode the SLM index in the first three pilot signs (or both pilots
	// in the 500 Hz mode). Remaining pilots keep their nominal signs.
	limit := 3
	if pilotIndex >= limit {
		return 1
	}
	if (mask>>pilotIndex)&1 == 1 {
		return -1
	}
	return 1
}

func slmSymbol(mode Mode, dataSym int, pilots, dbins []int, mapped []complex128) []float64 {
	bestPAPR := math.MaxFloat64
	var best []float64
	for mask := 0; mask < slmCount(mode); mask++ {
		cand := make([]complex128, proto.FFTSize)
		for i, b := range pilots {
			v := pilotValue(b, dataSym) * complex(slmPilotSign(mask, i), 0)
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

func detectSLM(Y, H []complex128, mode Mode, dataSym int, pilots []int) int {
	bestMask := 0
	bestScore := math.Inf(-1)
	nSide := 3
	if len(pilots) < nSide {
		nSide = len(pilots)
	}
	for mask := 0; mask < slmCount(mode); mask++ {
		var score float64
		for i := 0; i < nSide; i++ {
			b := pilots[i]
			h := H[b]
			eq := Y[b] * dsp.Conj(h) / complex(dsp.Mag2(h)+1e-8, 0)
			exp := pilotValue(b, dataSym) * complex(slmPilotSign(mask, i), 0)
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
	g := proto.Gears[gear]
	mode := ModeForGear(gear)
	bps := g.BitsPerCar
	dbins0 := dataBins(mode, 0)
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
			dbins := dataBins(mode, dataSym)
			chunk := padded[bitOff : bitOff+len(dbins)*bps]
			bitOff += len(dbins) * bps
			mapped := MapBits(chunk, bps)
			useful = slmSymbol(mode, dataSym, pilots, dbins, mapped)
		}
		// Per-symbol ICF ends on the out-of-band filter and IFFT.
		if mode.BWHz == 500 {
			dsp.ICFSymbolOS(useful, 5.4, 6, 8, mode.BinLo, mode.BinHi)
		} else if gear >= 8 {
			// Skip per-symbol clipping. Frame-level peak cancellation meets
			// the PAPR mask without collapsing the 64QAM constellation.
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
	} else if gear >= 8 {
		for pass := 0; pass < 20 && dsp.PAPR(out) > 7.42; pass++ {
			rms := dsp.RMS(out)
			if rms == 0 {
				break
			}
			dsp.CancelPeaks(out, rms*math.Pow(10, 7.40/20), mode.BinLo, mode.BinHi, 24)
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
	g := proto.Gears[gear]
	mode := ModeForGear(gear)
	bps := g.BitsPerCar
	nData := proto.DataOFDMSymbols(gear)
	nSym := proto.TrainSymbols + nData
	if len(samples) < proto.SymbolLen {
		return nil
	}

	// Fine CFO from CP correlation on the first training symbol.
	cfo := fineCFO(samples)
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
	Htrain := make([]complex128, proto.FFTSize)
	copy(Htrain, H)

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
		dbins := dataBins(mode, s)
		mask := detectSLM(Y, H, mode, s, pilots)
		// Update H from pilots and interpolate.
		Hp := make([]complex128, len(pilots))
		for i, b := range pilots {
			X := pilotValue(b, s) * complex(slmPilotSign(mask, i), 0)
			if X != 0 {
				Hp[i] = Y[b] / X
			}
		}
		H = interpolateH(H, mode, pilots, Hp)
		if gear >= 8 && mode.BWHz == 2300 {
			// 64QAM decision regions are tight. The outermost 2300 Hz
			// pilots sit on the transmit bandlimit transition, so hold
			// those edge bins at the training estimate.
			H[mode.BinLo] = Htrain[mode.BinLo]
			H[mode.BinHi] = Htrain[mode.BinHi]
			H[mode.BinHi-1] = 0.5*H[mode.BinHi-1] + 0.5*Htrain[mode.BinHi-1]
			H[mode.BinLo+1] = 0.5*H[mode.BinLo+1] + 0.5*Htrain[mode.BinLo+1]
		}
		eq := make([]complex128, len(dbins))
		for i, b := range dbins {
			h := H[b]
			den := dsp.Mag2(h) + 1e-8
			eq[i] = Y[b] * dsp.Conj(h) / complex(den, 0)
			eq[i] *= complex(slmDataSign(mask, i), 0)
		}
		for i, b := range pilots {
			X := pilotValue(b, s) * complex(slmPilotSign(mask, i), 0)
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
		llr = append(llr, SoftDemap(eq, bps, nv)...)
	}
	_ = nSym
	_ = g
	return llr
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
	for n := 0; n < proto.CPLen; n++ {
		acc += analytic[n] * dsp.Conj(analytic[n+proto.FFTSize])
	}
	ang := math.Atan2(imag(acc), real(acc))
	// phase = 2*pi*cfo*N/fs => cfo = ang * fs / (2*pi*N)
	return ang * float64(proto.SampleRate) / (2 * math.Pi * float64(proto.FFTSize))
}

func syncCorrect(samples []float64, cfo float64) []float64 {
	analytic := dsp.Hilbert(samples)
	dsp.ApplyCFO(analytic, float64(proto.SampleRate), cfo)
	return dsp.RealPart(analytic)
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
