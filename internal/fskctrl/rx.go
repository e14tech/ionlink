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
	// Iterative is true when the frame was recovered by the BICM-ID fallback
	// after plain Viterbi failed CRC. Each extra pass gives noise another
	// chance to pass CRC-16, so callers using timed search must require the
	// expected session ID.
	Iterative bool
}

// DecodeAt demodulates and FEC-decodes one detection.
func DecodeAt(samples []float64, d Detection) (Result, error) {
	res, _, err := decodeAt(samples, d, decodeDefault)
	return res, err
}

func decodeAt(samples []float64, d Detection, path decodePath) (Result, decodeTrace, error) {
	var tr decodeTrace
	if !d.Length.Valid() {
		return Result{}, tr, errInvalidLength
	}
	need := d.Length.Samples()
	if d.Start < 0 || d.Start+need > len(samples) {
		return Result{}, tr, fmt.Errorf("detection out of range")
	}
	raw := DemodSymbolEnergiesRaw(samples, d.Start, d.Length.TotalSyms(), d.FreqHz)
	var payload []byte
	if path != decodeIterativeOnly {
		soft := dataSoftFromRaw(d.Length, raw)
		info := viterbiInfo(d.Length, soft)
		tr.plainInfo = cloneBits(info)
		tr.crcWords = append(tr.crcWords, cloneBits(info))
		if crcOK(d.Length, info) {
			tr.plainCRC = true
			payload = payloadFromInfo(d.Length, info)
		} else if path == decodePlainOnly {
			return Result{}, tr, crcError(d.Length)
		}
	}
	if payload == nil {
		var ok bool
		var words [][]byte
		payload, tr.passes, words, ok = decodeIterative(d.Length, raw)
		tr.iterInfos = words
		tr.crcWords = append(tr.crcWords, words...)
		if !ok {
			return Result{}, tr, crcError(d.Length)
		}
		tr.iterative = true
	}
	res, err := finishResult(samples, d, payload, tr.iterative)
	return res, tr, err
}

func crcError(length Length) error {
	if length == LengthLong {
		return fmt.Errorf("CRC-24 mismatch")
	}
	return fmt.Errorf("CRC-16 mismatch")
}

func finishResult(samples []float64, d Detection, payload []byte, iterative bool) (Result, error) {
	res := Result{Detection: d, Payload: payload, Iterative: iterative}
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
