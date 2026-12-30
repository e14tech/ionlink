package fskctrl

import "fmt"

// Result is a successfully CRC-checked slow-control frame.
type Result struct {
	Detection
	Payload  []byte
	Short    *ShortFrame
	Long     *LongFrame
	Reserved bool
}

// DecodeAt demodulates and FEC-decodes one detection.
func DecodeAt(samples []float64, d Detection) (Result, error) {
	need := d.Length.Samples()
	if d.Start < 0 || d.Start+need > len(samples) {
		return Result{}, fmt.Errorf("detection out of range")
	}
	energies := DemodSymbolEnergies(samples, d.Start, d.Length.TotalSyms(), d.FreqHz)
	soft := dataSoftFromEnergies(d.Length, energies)
	payload, err := decodeSoft(d.Length, soft)
	if err != nil {
		return Result{}, err
	}
	res := Result{Detection: d, Payload: payload}
	if d.SNRDB == 0 {
		res.SNRDB = estimateSNR(d.Length, energies)
	}
	if d.Length == LengthLong {
		fr, err := UnpackLong(payload)
		if err != nil {
			return Result{}, err
		}
		res.Long = &fr
		return res, nil
	}
	fr, err := UnpackShort(payload)
	if err != nil {
		return Result{}, err
	}
	res.Short = &fr
	res.Reserved = fr.Reserved
	return res, nil
}

// Decode finds short and long frames and returns those that pass CRC.
func Decode(samples []float64) []Result {
	var out []Result
	for _, d := range Detect(samples) {
		res, err := DecodeAt(samples, d)
		if err != nil {
			continue
		}
		out = append(out, res)
	}
	return out
}

// HardTones returns the maximum-energy tone index of each symbol.
func HardTones(energies [][NTones]float64) []int {
	out := make([]int, len(energies))
	for i := range energies {
		out[i] = hardTone(&energies[i])
	}
	return out
}
