package fskctrl

import (
	"errors"
	"fmt"
)

var (
	errInvalidLength = errors.New("length must be short or long")
	errTimedWindow   = errors.New("timed search window is empty")
)

// Result is a successfully CRC-checked slow-control frame.
//
// Callers must not act on the contents of a result with Reserved set, and
// must check that Long (or Short) is non-nil before using it. Long can be
// nil for a reserved or invalid-callsign frame even though CRC passed.
// An ID whose ACK_ID inner type is reserved is still a CRC-good ID and
// should count as an ID heard.
type Result struct {
	Detection
	Payload []byte
	Short   *ShortFrame
	Long    *LongFrame
	// Reserved is set when a CRC-good frame carries a reserved type,
	// reserved ACK_ID inner type, or an invalid callsign value.
	Reserved bool
}

// DecodeAt demodulates and FEC-decodes one detection.
func DecodeAt(samples []float64, d Detection) (Result, error) {
	if !d.Length.Valid() {
		return Result{}, errInvalidLength
	}
	need := d.Length.Samples()
	if d.Start < 0 || d.Start+need > len(samples) {
		return Result{}, fmt.Errorf("detection out of range")
	}
	raw := DemodSymbolEnergiesRaw(samples, d.Start, d.Length.TotalSyms(), d.FreqHz)
	soft := dataSoftFromRaw(d.Length, raw)
	payload, err := decodeSoft(d.Length, soft)
	if err != nil {
		return Result{}, err
	}
	res := Result{Detection: d, Payload: payload}
	snrRaw := DemodSymbolEnergiesSNR(samples, d.Start, d.Length.TotalSyms(), d.FreqHz)
	if tones := tonesFromPayload(d.Length, payload); tones != nil {
		res.SNRDB, res.SNRValid = estimateSNR(d.Length, snrRaw, tones)
	} else if !d.SNRValid {
		res.SNRDB, res.SNRValid = estimateSNR(d.Length, snrRaw, nil)
	}
	if d.Length == LengthLong {
		fr, err := UnpackLong(payload)
		if err != nil {
			// CRC already passed. Keep the raw payload and flag reserved or
			// invalid callsign content instead of dropping the frame.
			res.Reserved = true
			res.Long = nil
			return res, nil
		}
		res.Long = &fr
		res.Reserved = fr.Reserved || fr.Inner.Reserved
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
