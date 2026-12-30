package phy

import (
	"math"
	"sort"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/fec"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

// SNRTrackNoise is a mean one-sided noise density snapshot taken just before
// a burst. Density is in (audio sample units)^2/Hz. For real white noise of
// variance v, Density is v/6000. Noise power in the 2500 Hz SNR reference
// bandwidth is Density*2500.
type SNRTrackNoise struct {
	Density float64 // one-sided mean noise power per Hz, (audio sample units)^2/Hz
	BWHz    int     // 500 or 2300
	Valid   bool
}

// SNRTrackBlock is one SNR reading over a contiguous body interval.
// Offset is measured from the start of the frame, including its chirp if any.
type SNRTrackBlock struct {
	Offset           int     // samples from the start of the frame, including its chirp if any
	Samples          int     // length of the measured interval
	SignalPower      float64 // whole-signal mean power, same audio units squared
	NoiseDensity     float64 // noise density used for this block
	SNRDB            float64 // 10*log10(SignalPower / (NoiseDensity*2500)), clamped to [-30, 40]
	Valid            bool
	DecisionDirected bool
}

// SNRTrackFrame is the block sequence for one received frame.
// Failed is set only when a decode result was supplied and that decode failed.
// A nil decode result leaves Failed false; the caller decides.
type SNRTrackFrame struct {
	Failed bool // frame did not decode; set by the caller if the estimator was given no decode result
	Blocks []SNRTrackBlock
}

const (
	snrTrackRefHz       = 2500.0
	snrTrackNyquistHz   = 6000.0
	snrTrackSNRFloorDB  = -30.0
	snrTrackSNRCeilDB   = 40.0
	snrTrackCarrierPow  = 32768.0 // |Y|^2 scale: unnormalized 256-FFT, |Y|^2/32768
	snrTrackOFDMBlock   = 10
	snrTrackOFDMHalf    = 5
	snrTrackSilenceRMS  = 1e-12
	snrTrackTrainCFOMax = 12.0
	snrTrackBinHz       = float64(proto.SampleRate) / float64(proto.FFTSize)
)

// MeasureBlockSNROFDM measures per-block SNR of a chirp-prefixed OFDM data
// frame. start is the first sample of the 160 ms data chirp. The chirp is
// excluded from the blocks. gear must be an OFDM gear.
func MeasureBlockSNROFDM(samples []float64, start, gear int, cfoHz float64, noise SNRTrackNoise, decoded *DecodeResult) SNRTrackFrame {
	failed := decoded != nil && !decoded.OK
	if start < 0 || gear < 0 || gear > proto.MaxGear || !proto.Gears[gear].OFDM {
		return snrTrackInvalidFrame(failed)
	}
	mode := ModeForGear(gear)
	nData := proto.DataOFDMSymbols(gear)
	nSym := proto.TrainSymbols + nData
	bodyOff := start + proto.ChirpSamples
	need := nSym * proto.SymbolLen
	if bodyOff < 0 || bodyOff+need > len(samples) {
		return snrTrackInvalidFrame(failed)
	}
	frameEnd := start + FrameSamples(gear)
	if frameEnd > len(samples) {
		frameEnd = bodyOff + OFDMSampleCount(gear)
		if frameEnd > len(samples) {
			return snrTrackInvalidFrame(failed)
		}
	}
	raw := samples[start:frameEnd]
	if !snrTrackAllFinite(raw) {
		return snrTrackInvalidFrame(failed)
	}
	bodyRaw := samples[bodyOff : bodyOff+need]
	if snrTrackRMS(bodyRaw) < snrTrackSilenceRMS {
		return snrTrackInvalidFrame(failed)
	}

	corr := snrTrackCopyCorrect(raw, cfoHz)
	body := corr[proto.ChirpSamples:]
	if len(body) < need {
		return snrTrackInvalidFrame(failed)
	}
	if residual := trainCFO(body, mode); math.Abs(residual) > 0.05 && math.Abs(residual) <= snrTrackTrainCFOMax {
		fixed := snrTrackCopyCorrect(body, residual)
		body = fixed
	}

	dd := false
	if decoded != nil && decoded.OK && int(decoded.Gear) == gear {
		if _, ok := snrTrackOFDMRefCarriers(gear, decoded); ok {
			dd = true
		}
	}

	density, densOK := snrTrackPickDensity(noise, mode.BWHz)
	if !densOK {
		density, densOK = snrTrackOFDMInternalNoise(body, mode)
	}
	if !densOK || !snrTrackFinite(density) || density <= 0 {
		return snrTrackInvalidFrame(failed)
	}

	spans := snrTrackSymbolSpans(nSym, snrTrackOFDMBlock, snrTrackOFDMHalf)
	bodySamples := OFDMSampleCount(gear)
	if bodyOff+bodySamples > len(samples) {
		bodySamples = len(samples) - bodyOff
	}
	blocks := make([]SNRTrackBlock, 0, len(spans))
	for _, sp := range spans {
		sig, ok := snrTrackOFDMBlockPower(body, mode, sp[0], sp[1], density)
		off := proto.ChirpSamples + sp[0]*proto.SymbolLen
		nsamp := (sp[1] - sp[0]) * proto.SymbolLen
		if sp[1] == nSym && bodySamples > nSym*proto.SymbolLen {
			nsamp = bodySamples - sp[0]*proto.SymbolLen
		}
		blocks = append(blocks, snrTrackMakeBlock(off, nsamp, sig, density, ok, dd))
	}
	return SNRTrackFrame{Failed: failed, Blocks: blocks}
}

// SummarizeBlockSNR averages valid blocks for burst or frame logging.
// Mean is the average of linear SNR ratios, converted back to dB.
// The 20th percentile sorts SNR ascending and linearly interpolates at
// 0.20*(n-1). When n >= 3 the result is clamped to at least the
// second-lowest reading so a single fade cannot set the percentile alone.
func SummarizeBlockSNR(frames []SNRTrackFrame) (meanDB, p20DB float64, valid bool) {
	var snr []float64
	for _, fr := range frames {
		for _, b := range fr.Blocks {
			if b.Valid && snrTrackFinite(b.SNRDB) {
				snr = append(snr, b.SNRDB)
			}
		}
	}
	n := len(snr)
	if n == 0 {
		return 0, 0, false
	}
	var lin float64
	for _, db := range snr {
		lin += math.Pow(10, db/10)
	}
	meanDB = 10 * math.Log10(lin/float64(n))
	sorted := append([]float64(nil), snr...)
	sort.Float64s(sorted)
	p20DB = snrTrackPercentile20(sorted)
	return meanDB, p20DB, true
}

func snrTrackPercentile20(sorted []float64) float64 {
	n := len(sorted)
	if n == 1 {
		return sorted[0]
	}
	pos := 0.20 * float64(n-1)
	i := int(pos)
	frac := pos - float64(i)
	var v float64
	if i >= n-1 {
		v = sorted[n-1]
	} else {
		v = sorted[i]*(1-frac) + sorted[i+1]*frac
	}
	if n >= 3 && v < sorted[1] {
		v = sorted[1]
	}
	return v
}

func snrTrackInvalidFrame(failed bool) SNRTrackFrame {
	return SNRTrackFrame{
		Failed: failed,
		Blocks: []SNRTrackBlock{{Valid: false}},
	}
}

func snrTrackMakeBlock(offset, samples int, sig, density float64, ok, dd bool) SNRTrackBlock {
	b := SNRTrackBlock{
		Offset:           offset,
		Samples:          samples,
		NoiseDensity:     density,
		DecisionDirected: dd,
	}
	if !ok || !snrTrackFinite(sig) || !snrTrackFinite(density) || density <= 0 {
		return b
	}
	if sig <= 0 {
		b.SignalPower = 0
		b.SNRDB = snrTrackSNRFloorDB
		b.Valid = true
		return b
	}
	snr := 10 * math.Log10(sig/(density*snrTrackRefHz))
	if !snrTrackFinite(snr) {
		return b
	}
	if snr < snrTrackSNRFloorDB {
		snr = snrTrackSNRFloorDB
	}
	if snr > snrTrackSNRCeilDB {
		snr = snrTrackSNRCeilDB
	}
	b.SignalPower = sig
	b.SNRDB = snr
	b.Valid = true
	return b
}

func snrTrackPickDensity(noise SNRTrackNoise, bw int) (float64, bool) {
	if !noise.Valid || noise.BWHz != bw {
		return 0, false
	}
	if !snrTrackFinite(noise.Density) || noise.Density <= 0 {
		return 0, false
	}
	return noise.Density, true
}

func snrTrackCopyCorrect(samples []float64, cfoHz float64) []float64 {
	return sync.ApplyCFOCorrection(samples, cfoHz)
}

func snrTrackAllFinite(x []float64) bool {
	for _, v := range x {
		if !snrTrackFinite(v) {
			return false
		}
	}
	return true
}

func snrTrackFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func snrTrackRMS(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	var s float64
	for _, v := range x {
		s += v * v
	}
	return math.Sqrt(s / float64(len(x)))
}

// snrTrackSymbolSpans groups nSym symbols into blocks of blockSym. A frame
// shorter than one block is one block. A remainder shorter than halfSym is
// merged into the previous block.
func snrTrackSymbolSpans(nSym, blockSym, halfSym int) [][2]int {
	if nSym <= 0 || blockSym <= 0 {
		return nil
	}
	if nSym <= blockSym {
		return [][2]int{{0, nSym}}
	}
	var spans [][2]int
	off := 0
	for off+blockSym <= nSym {
		spans = append(spans, [2]int{off, off + blockSym})
		off += blockSym
	}
	rem := nSym - off
	if rem == 0 {
		return spans
	}
	if rem < halfSym && len(spans) > 0 {
		spans[len(spans)-1][1] = nSym
		return spans
	}
	return append(spans, [2]int{off, nSym})
}

func snrTrackOFDMRefCarriers(gear int, decoded *DecodeResult) ([][]complex128, bool) {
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
	body := ModulateOFDM(ilv, gear, txRMS)
	nSym := proto.TrainSymbols + proto.DataOFDMSymbols(gear)
	if len(body) < nSym*proto.SymbolLen {
		return nil, false
	}
	out := make([][]complex128, nSym)
	for s := 0; s < nSym; s++ {
		off := s * proto.SymbolLen
		out[s] = fftSymbol(body[off : off+proto.SymbolLen])
	}
	return out, true
}

func snrTrackOFDMBlockPower(body []float64, mode Mode, sym0, sym1 int, density float64) (float64, bool) {
	if sym1 <= sym0 {
		return 0, false
	}
	var acc float64
	n := 0
	noisePow := density * float64(mode.K) * snrTrackBinHz
	for s := sym0; s < sym1; s++ {
		off := s * proto.SymbolLen
		if off+proto.SymbolLen > len(body) {
			return 0, false
		}
		Y := fftSymbol(body[off : off+proto.SymbolLen])
		var p float64
		for b := mode.BinLo; b <= mode.BinHi; b++ {
			p += snrTrackCarrierTimePower(Y[b])
		}
		acc += p - noisePow
		n++
	}
	if n == 0 {
		return 0, false
	}
	return acc / float64(n), true
}

func snrTrackCarrierTimePower(y complex128) float64 {
	return (real(y)*real(y) + imag(y)*imag(y)) / snrTrackCarrierPow
}

// snrTrackOFDMInternalNoise estimates mean noise density from the current
// frame when a tracked snapshot is missing or mismatched.
//
// Method snrTrackTrainPairDiff:
// The two training symbols carry the same known waveform, so their
// difference cancels the channel. After WOLA overlap-add the useful
// windows are not identical at the edges: the first symbol is faded in
// at the body start, and each window includes an 8-sample overlap with
// its neighbour. The estimator therefore windows the 256-sample
// difference, zeroing proto.WOLALen samples at each end, and takes an
// unnormalized FFT. Density is read from the occupied carriers,
// excluding the two band-edge bins when at least five carriers remain:
//
//	E[|D[k]|^2] = sum(w^2) * 2 * Density * 6000
//	Density = mean_interior(|D[k]|^2) / (sum(w^2) * 2 * 6000)
//
// sum(w^2) is the window noise gain. Dividing a time-domain difference
// by 6000 would assume white noise across the full 6 kHz Nyquist band
// and would read high after dsp.RXBandpass.
//
// At 500 Hz this is the primary estimate: both pilots carry SLM signs, so
// residuals after detectSLM would be fitted down. The same training-pair
// density is used at 2300 Hz so a frequency-selective channel is not
// mistaken for noise. Decision-directed reconstruction is reserved for
// the tracked-noise path's identical total-carrier measurement; internal
// noise does not need SLM signs.
//
// Limits: fading or a timing error between the two training symbols
// inflates the difference. A residual floor remains on the interior
// carriers, mainly on 500 Hz gears, and pulls the fallback reading low
// above about 20 dB. Fallback density is bounded below by a conservative
// fraction of occupied-carrier power, which caps how high a quiet pair
// can read. Out-of-band audio is not used.
func snrTrackOFDMInternalNoise(body []float64, mode Mode) (float64, bool) {
	if len(body) < 2*proto.SymbolLen {
		return 0, false
	}
	diff := make([]complex128, proto.FFTSize)
	var sumW2 float64
	skip := proto.WOLALen
	for i := 0; i < proto.FFTSize; i++ {
		a := body[proto.CPLen+i]
		b := body[proto.SymbolLen+proto.CPLen+i]
		if !snrTrackFinite(a) || !snrTrackFinite(b) {
			return 0, false
		}
		w := 1.0
		if i < skip || i >= proto.FFTSize-skip {
			w = 0
		}
		diff[i] = complex(w*(a-b), 0)
		sumW2 += w * w
	}
	if sumW2 <= 0 {
		return 0, false
	}
	dsp.FFT(diff)
	// Band-edge occupied carriers carry most of the deterministic
	// training-pair floor from whole-body filtering. Use the interior
	// occupied carriers when at least five remain.
	lo, hi := mode.BinLo, mode.BinHi
	if hi-lo+1 >= 5 {
		lo++
		hi--
	}
	var acc float64
	n := 0
	for k := lo; k <= hi; k++ {
		re, im := real(diff[k]), imag(diff[k])
		acc += re*re + im*im
		n++
	}
	if n == 0 {
		return 0, false
	}
	density := (acc / float64(n)) / (sumW2 * 2 * snrTrackNyquistHz)
	if !snrTrackFinite(density) || density <= 0 {
		return 0, false
	}
	// High-SNR bound: when the pair difference is within a few times the
	// conservative training-pair floor, subtract that floor and do not
	// report a density below it. 5 and 15 dB sit well above the floor, so
	// those readings stay unchanged. On 500 Hz the pair floor is
	// payload-dependent and sits near 20 dB, so a +25 dB fallback reading
	// can still land a few dB low; the floor clamp keeps that reading from
	// running away when the pair happens to look quiet.
	if floor := snrTrackOFDMFallbackFloor(body, mode); floor > 0 && density < 4*floor {
		density -= floor
		if density < floor {
			density = floor
		}
	}
	return density, true
}

// snrTrackOFDMFallbackFloor is a conservative lower bound on fallback
// density, proportional to occupied-carrier power. 500 Hz uses a larger
// fraction because its training-pair floor sits near 20 dB.
func snrTrackOFDMFallbackFloor(body []float64, mode Mode) float64 {
	nSym := len(body) / proto.SymbolLen
	if nSym < 1 {
		return 0
	}
	var p float64
	n := 0
	for s := 0; s < nSym && s < proto.TrainSymbols; s++ {
		off := s * proto.SymbolLen
		if off+proto.SymbolLen > len(body) {
			break
		}
		Y := fftSymbol(body[off : off+proto.SymbolLen])
		for b := mode.BinLo; b <= mode.BinHi; b++ {
			p += snrTrackCarrierTimePower(Y[b])
		}
		n++
	}
	if n == 0 {
		return 0
	}
	sig := p / float64(n)
	// k is relative to training-symbol occupied power, which is below the
	// body mean. Values sit under the measured interior-bin floor so 15 dB
	// stays above 4*floor and is not corrected.
	k := 1.2e-6
	if mode.BWHz == 500 {
		k = 6.0e-6
	}
	return sig * k
}
