package gearl

import "math"

// snrFloorDB is reported when the tone-bin signal estimate is not positive.
const snrFloorDB = -30.0

// snrBinHz is the equivalent noise bandwidth of one Hann-windowed 768-sample
// tone bin. A periodic Hann window has ENBW 1.5 bins, so 1.5*15.625 = 23.4375 Hz.
const snrBinHz = 1.5 * ToneSpace

// snrRefHz is the noise-bandwidth reference for reported SNR.
const snrRefHz = 2500.0

// estimateSNR returns a calibrated SNR in dB referenced to 2500 Hz.
// energies are un-normalized Hann-windowed tone energies. If tones is nil,
// only the sync symbols are used; otherwise tones[s] is the known tone of
// every symbol.
func estimateSNR(energies [][NTones]float64, tones []int) (float64, bool) {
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
		nsum += noiseBinMean(e, tone)
		m++
	}
	if len(tones) == TotalSyms {
		for s, tone := range tones {
			use(s, tone)
		}
	} else {
		i := 0
		for g := 0; g < 5; g++ {
			for k := 0; k < syncGroupLen[g]; k++ {
				use(syncGroupPos[g]+k, syncTones[i])
				i++
			}
		}
	}
	if m == 0 || nsum <= 0 {
		return snrFloorDB, true
	}
	sig := ssum - nsum
	if sig <= 0 {
		return snrFloorDB, true
	}
	rho := sig / nsum
	snr2500 := rho * snrBinHz / snrRefHz
	if snr2500 < 1e-12 {
		return snrFloorDB, true
	}
	return 10 * math.Log10(snr2500), true
}

func noiseBinMean(e [NTones]float64, tone int) float64 {
	var sum float64
	n := 0
	for k := 0; k < NTones; k++ {
		if k == tone || k == tone-1 || k == tone+1 {
			continue
		}
		sum += e[k]
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}
