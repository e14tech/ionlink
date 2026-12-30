package fskctrl

import "math"

// snrFloorDB is reported when the tone-bin signal estimate is not positive.
const snrFloorDB = -30.0

// snrBinHz is the equivalent noise bandwidth of one Hann-windowed 384-sample
// tone bin. A periodic Hann window has ENBW 1.5 bins, so 1.5*31.25 = 46.875 Hz.
const snrBinHz = 1.5 * ToneSpace

// snrRefHz is the noise-bandwidth reference for reported SNR.
const snrRefHz = 2500.0

// snrBiasDB is a constant AWGN correction applied to both frame lengths.
// It is fitted from fixed-seed AWGN trials between -12 and +10 dB.
// Known limitation: a steady carrier inside the 500 Hz tone band is counted as noise.
const snrBiasDB = 0.0

// estimateSNR returns a calibrated SNR in dB referenced to 2500 Hz.
// energies are un-normalized Hann-windowed tone energies. If tones is nil,
// only the sync symbols of the detected length are used; otherwise tones[s]
// is the known tone of every symbol. Sync scoring and LLR demodulation keep
// the rectangular window.
func estimateSNR(length Length, energies [][NTones]float64, tones []int) (float64, bool) {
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
	if len(tones) == length.TotalSyms() {
		for s, tone := range tones {
			use(s, tone)
		}
	} else {
		for _, g := range syncGroups(length) {
			for i, tone := range g.tones {
				use(g.pos+i, tone)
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
	return 10*math.Log10(snr2500) + snrBiasDB, true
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

func tonesFromPayload(length Length, payload []byte) []int {
	ch, err := EncodeChain(length, payload)
	if err != nil {
		return nil
	}
	return ch.Tones
}
