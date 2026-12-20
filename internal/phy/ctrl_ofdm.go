package phy

import (
	"math"
	"sync"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

const ctrlDelayTaps = 42 // 3.5 ms at 12 kHz

var (
	ctrlPilotOnce sync.Once
	ctrlPilot2300 []float64
	ctrlPilot500  []float64
)

func ctrlBins(bw int) []int {
	if bw == 500 {
		out := make([]int, proto.CtrlBins500)
		for i := 0; i < proto.CtrlBins500; i++ {
			out[i] = proto.BW500BinLo + i
		}
		return out
	}
	out := make([]int, proto.CtrlBins2300)
	for i := 0; i < proto.CtrlBins2300; i++ {
		out[i] = proto.CtrlBinLo2300 + i*proto.CtrlBinStride
	}
	return out
}

func ctrlNSym(bw int) int {
	return proto.CtrlOFDMSymbols(bw)
}

func ctrlIsPilot(sym int) bool {
	return sym%proto.CtrlPilotEvery == 0
}

func ctrlPilotSeq(bw int) []float64 {
	ctrlPilotOnce.Do(initCtrlPilots)
	if bw == 500 {
		return ctrlPilot500
	}
	return ctrlPilot2300
}

func initCtrlPilots() {
	ctrlPilot2300 = searchLowPAPRPilot(ctrlBins(2300))
	ctrlPilot500 = searchLowPAPRPilot(ctrlBins(500))
}

func searchLowPAPRPilot(bins []int) []float64 {
	n := len(bins)
	best := make([]float64, n)
	bestPAPR := math.MaxFloat64
	// Newman-phase BPSK is a deterministic low-PAPR start; then flip bits
	// greedily if needed so the useful-symbol PAPR stays under 5.5 dB.
	for i := 0; i < n; i++ {
		phi := math.Pi * float64(i*i) / float64(n)
		if math.Cos(phi) >= 0 {
			best[i] = 1
		} else {
			best[i] = -1
		}
	}
	bestPAPR = pilotPAPR(bins, best)
	if bestPAPR < 5.5 {
		return best
	}
	limit := 1 << n
	if n > 12 {
		// 18-bin exhaustive search is 262144 IFFTs; acceptable once at init.
		limit = 1 << n
	}
	seq := make([]float64, n)
	for mask := 0; mask < limit; mask++ {
		for i := 0; i < n; i++ {
			if mask&(1<<i) == 0 {
				seq[i] = 1
			} else {
				seq[i] = -1
			}
		}
		p := pilotPAPR(bins, seq)
		if p < bestPAPR {
			bestPAPR = p
			copy(best, seq)
			if bestPAPR < 4.5 {
				break
			}
		}
	}
	return best
}

func pilotPAPR(bins []int, seq []float64) float64 {
	u := ofdmUseful(bins, seq)
	return dsp.PAPR(u)
}

func ofdmUseful(bins []int, signs []float64) []float64 {
	freq := make([]complex128, proto.FFTSize)
	for i, b := range bins {
		v := complex(signs[i], 0)
		freq[b] = v
		freq[proto.FFTSize-b] = dsp.Conj(v)
	}
	dsp.IFFT(freq)
	u := make([]float64, proto.FFTSize)
	for i := 0; i < proto.FFTSize; i++ {
		u[i] = real(freq[i])
	}
	return u
}

func appendOFDMSymbol(dst []float64, useful []float64) []float64 {
	// CP-OFDM: 64-sample cyclic prefix + 256-sample useful symbol.
	start := len(dst)
	dst = append(dst, make([]float64, proto.SymbolLen)...)
	copy(dst[start:], useful[proto.FFTSize-proto.CPLen:])
	copy(dst[start+proto.CPLen:], useful)
	return dst
}

// mapCtrlBits places 216 interleaved bits onto data tones with 2.5×
// repetition and a +6 bin cyclic shift per pass.
func mapCtrlBits(ilv []byte, bw int) [][]float64 {
	bins := ctrlBins(bw)
	nb := len(bins)
	nData := proto.CtrlDataSyms2300
	if bw == 500 {
		nData = proto.CtrlDataSyms500
	}
	need := nData * nb
	out := make([][]float64, nData)
	for s := 0; s < nData; s++ {
		out[s] = make([]float64, nb)
	}
	for k := 0; k < need; k++ {
		pass := k / proto.CtrlCodedBits
		idx := k % proto.CtrlCodedBits
		bit := byte(0)
		if idx < len(ilv) {
			bit = ilv[idx] & 1
		}
		sign := 1.0
		if bit == 1 {
			sign = -1
		}
		sym := k / nb
		tone := k % nb
		shift := (pass * proto.CtrlShiftBins) % nb
		tone = (tone + shift) % nb
		if sym < nData {
			out[sym][tone] = sign
		}
	}
	return out
}

// ModulateControlOFDM builds the v0.6.0 pilot-aided OFDM-BPSK control body.
func ModulateControlOFDM(ilv []byte, bw int, amp float64) []float64 {
	bins := ctrlBins(bw)
	nSym := ctrlNSym(bw)
	pilot := ctrlPilotSeq(bw)
	data := mapCtrlBits(ilv, bw)
	body := make([]float64, 0, nSym*proto.SymbolLen)
	di := 0
	for s := 0; s < nSym; s++ {
		var signs []float64
		if ctrlIsPilot(s) {
			signs = pilot
		} else {
			signs = data[di]
			di++
		}
		body = appendOFDMSymbol(body, ofdmUseful(bins, signs))
	}
	dsp.NormalizeRMS(body, amp)
	// Keep peaks well inside [-1, 1] after RMS scaling.
	if pk := dsp.PeakAbs(body); pk > 0.95 {
		dsp.Scale(body, 0.95/pk)
	}
	return body
}

func ctrlFFT(sym []float64) []complex128 {
	useful := make([]complex128, proto.FFTSize)
	off := proto.CPLen
	if len(sym) < proto.SymbolLen {
		return useful
	}
	for i := 0; i < proto.FFTSize; i++ {
		useful[i] = complex(sym[off+i], 0)
	}
	dsp.FFT(useful)
	return useful
}

func delayDenoise(H []complex128, bins []int) []complex128 {
	grid := make([]complex128, proto.FFTSize)
	// Fill occupied bins and linearly interpolate the stride-2 gaps so the
	// delay-domain transform sees a contiguous channel snapshot.
	if len(bins) == 0 {
		return H
	}
	lo, hi := bins[0], bins[len(bins)-1]
	known := map[int]complex128{}
	for _, b := range bins {
		known[b] = H[b]
		grid[b] = H[b]
	}
	for b := lo; b <= hi; b++ {
		if _, ok := known[b]; ok {
			continue
		}
		// nearest neighbours
		l, r := b-1, b+1
		for l >= lo {
			if _, ok := known[l]; ok {
				break
			}
			l--
		}
		for r <= hi {
			if _, ok := known[r]; ok {
				break
			}
			r++
		}
		switch {
		case l >= lo && r <= hi:
			w := float64(b-l) / float64(r-l)
			grid[b] = known[l]*(complex(1-w, 0)) + known[r]*complex(w, 0)
		case l >= lo:
			grid[b] = known[l]
		case r <= hi:
			grid[b] = known[r]
		}
	}
	for b := lo; b <= hi; b++ {
		grid[proto.FFTSize-b] = dsp.Conj(grid[b])
	}
	dsp.IFFT(grid)
	taps := ctrlDelayTaps
	// Room echo can exceed the 3.5 ms HF delay window (reflections at 7–12 ms).
	// Keep those taps when they carry real energy so indoor acoustic tests
	// still equalize; HF channels stay on the short window.
	var late, early float64
	for tau := 0; tau < proto.FFTSize; tau++ {
		e := dsp.Mag2(grid[tau])
		if tau <= ctrlDelayTaps || tau >= proto.FFTSize-ctrlDelayTaps {
			early += e
		} else if tau <= 180 || tau >= proto.FFTSize-180 {
			late += e
		}
	}
	if late > 0.15*early {
		taps = 180 // 15 ms
	}
	for tau := taps + 1; tau < proto.FFTSize-taps; tau++ {
		grid[tau] = 0
	}
	dsp.FFT(grid)
	out := make([]complex128, proto.FFTSize)
	copy(out, H)
	for _, b := range bins {
		out[b] = grid[b]
	}
	return out
}

func interpH(Hp [][]complex128, pilotSym []int, nSym int, bins []int) [][]complex128 {
	H := make([][]complex128, nSym)
	for s := 0; s < nSym; s++ {
		H[s] = make([]complex128, proto.FFTSize)
	}
	if len(pilotSym) == 0 {
		return H
	}
	for s := 0; s < nSym; s++ {
		// Find surrounding pilots.
		p0, p1 := 0, len(pilotSym)-1
		for i := 0; i < len(pilotSym); i++ {
			if pilotSym[i] <= s {
				p0 = i
			}
			if pilotSym[i] >= s {
				p1 = i
				break
			}
		}
		s0, s1 := pilotSym[p0], pilotSym[p1]
		w := 0.0
		if s1 != s0 {
			w = float64(s-s0) / float64(s1-s0)
		}
		for _, b := range bins {
			a := Hp[p0][b]
			c := Hp[p1][b]
			H[s][b] = a*complex(1-w, 0) + c*complex(w, 0)
		}
	}
	return H
}

func clipLLR(v float64) float64 {
	if v > 12 {
		return 12
	}
	if v < -12 {
		return -12
	}
	return v
}

// DemodControlOFDM returns 216 deinterleaved LLRs from a control body that
// starts at sample 0 (first OFDM symbol after the 320 ms preamble).
func DemodControlOFDM(body []float64, bw int) ([]float64, bool) {
	nSym := ctrlNSym(bw)
	need := nSym * proto.SymbolLen
	if len(body) < need {
		return nil, false
	}
	clipped := dsp.SoftClipQRN(body[:need])
	bins := ctrlBins(bw)
	nb := len(bins)
	pilot := ctrlPilotSeq(bw)
	nData := proto.CtrlDataSyms2300
	if bw == 500 {
		nData = proto.CtrlDataSyms500
	}

	Y := make([][]complex128, nSym)
	for s := 0; s < nSym; s++ {
		Y[s] = ctrlFFT(clipped[s*proto.SymbolLen : (s+1)*proto.SymbolLen])
	}

	var pilotSym []int
	var Hp [][]complex128
	for s := 0; s < nSym; s++ {
		if !ctrlIsPilot(s) {
			continue
		}
		Hraw := make([]complex128, proto.FFTSize)
		for i, b := range bins {
			P := complex(pilot[i], 0)
			Hraw[b] = Y[s][b] * dsp.Conj(P)
		}
		Hd := delayDenoise(Hraw, bins)
		pilotSym = append(pilotSym, s)
		Hp = append(Hp, Hd)
	}
	if len(Hp) < 2 {
		return nil, false
	}

	// Residual CFO from pilot-to-pilot phase slope.
	var acc complex128
	for k := 0; k < len(Hp)-1; k++ {
		for _, b := range bins {
			acc += Hp[k+1][b] * dsp.Conj(Hp[k][b])
		}
	}
	dt := float64(proto.CtrlPilotEvery*proto.SymbolLen) / float64(proto.SampleRate)
	cfo := math.Atan2(imag(acc), real(acc)) / (2 * math.Pi * dt)
	if math.Abs(cfo) > 0.05 && math.Abs(cfo) < 8 {
		corr := make([]float64, len(clipped))
		copy(corr, clipped)
		analytic := dsp.Hilbert(corr)
		dsp.ApplyCFO(analytic, float64(proto.SampleRate), cfo)
		corr = dsp.RealPart(analytic)
		for s := 0; s < nSym; s++ {
			Y[s] = ctrlFFT(corr[s*proto.SymbolLen : (s+1)*proto.SymbolLen])
		}
		pilotSym = pilotSym[:0]
		Hp = Hp[:0]
		for s := 0; s < nSym; s++ {
			if !ctrlIsPilot(s) {
				continue
			}
			Hraw := make([]complex128, proto.FFTSize)
			for i, b := range bins {
				P := complex(pilot[i], 0)
				Hraw[b] = Y[s][b] * dsp.Conj(P)
			}
			pilotSym = append(pilotSym, s)
			Hp = append(Hp, delayDenoise(Hraw, bins))
		}
	}

	H := interpH(Hp, pilotSym, nSym, bins)

	// Noise from pilot residuals.
	var n0 float64
	var nN int
	for pi, s := range pilotSym {
		for i, b := range bins {
			P := complex(pilot[i], 0)
			e := Y[s][b] - Hp[pi][b]*P
			n0 += dsp.Mag2(e)
			nN++
		}
	}
	if nN > 0 {
		n0 /= float64(nN)
	}
	if n0 < 1e-12 {
		n0 = 1e-12
	}

	// Collect 540 (or fewer) BPSK LLRs in transmit order, then fold the
	// 2.5× repetition with the +6 bin cyclic shift.
	raw := make([]float64, nData*nb)
	di := 0
	for s := 0; s < nSym; s++ {
		if ctrlIsPilot(s) {
			continue
		}
		for t, b := range bins {
			llr := 2 * real(dsp.Conj(H[s][b])*Y[s][b]) / n0
			raw[di*nb+t] = clipLLR(llr)
		}
		di++
	}

	comb := make([]float64, proto.CtrlCodedBits)
	for k := 0; k < nData*nb; k++ {
		pass := k / proto.CtrlCodedBits
		idx := k % proto.CtrlCodedBits
		sym := k / nb
		tone := k % nb
		shift := (pass * proto.CtrlShiftBins) % nb
		tone = (tone + shift) % nb
		if sym < nData {
			comb[idx] += raw[sym*nb+tone]
		}
	}
	de := fecDeinterleaveCtrl(comb)
	return de, true
}

func fecDeinterleaveCtrl(llr []float64) []float64 {
	// Local wrapper so ctrl_ofdm.go does not create an import cycle; frame.go
	// calls fec.DeinterleaveLLR. Keep the same 18-column layout here.
	cols := proto.CtrlInterleaveCols
	n := proto.CtrlCodedBits
	rows := (n + cols - 1) / cols
	padded := rows * cols
	grid := make([]float64, padded)
	k := 0
	src := llr
	if len(src) < padded {
		tmp := make([]float64, padded)
		copy(tmp, src)
		src = tmp
	}
	for c := 0; c < cols; c++ {
		for r := 0; r < rows; r++ {
			grid[r*cols+c] = src[k]
			k++
		}
	}
	out := make([]float64, n)
	copy(out, grid[:n])
	return out
}
