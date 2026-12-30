package gearl

import (
	"errors"
)

var (
	errTimedWindow = errors.New("timed search window is empty")
	errCRC         = errors.New("CRC-32C mismatch")
	errRange       = errors.New("detection out of range")
)

// Options selects the FEC path for one decode call. DisableIterative skips
// the BICM-ID fallback. Options are per call so parallel trials cannot race.
type Options struct {
	DisableIterative bool
}

// Result is a CRC-checked gear L frame.
//
// Callers must not act on the payload of a result with Reserved set.
// Start and FreqHz are filled even when SearchTimed returns a CRC error.
type Result struct {
	Detection
	Header    Header
	Payload   []byte
	Reserved  bool
	Iterative bool
}

type decodeTrace struct {
	iterative bool
	passes    int
	plainCRC  bool
}

// DecodeAt demodulates and FEC-decodes one detection.
func DecodeAt(samples []float64, d Detection) (Result, error) {
	res, _, err := decodeAt(samples, d, Options{})
	return res, err
}

// DecodeAtWithOptions is DecodeAt with a per-call FEC path.
func DecodeAtWithOptions(samples []float64, d Detection, opt Options) (Result, error) {
	res, _, err := decodeAt(samples, d, opt)
	return res, err
}

func decodeAt(samples []float64, d Detection, opt Options) (Result, decodeTrace, error) {
	var tr decodeTrace
	if d.Start < 0 || d.Start+Samples > len(samples) {
		return Result{Detection: d}, tr, errRange
	}
	raw := DemodSymbolEnergiesRaw(samples, d.Start, TotalSyms, d.FreqHz)
	var u unpackResult
	soft := dataSoftFromRaw(raw)
	info := viterbiInfo(soft)
	u = unpackInfo(info)
	if u.ok {
		tr.plainCRC = true
	} else if opt.DisableIterative {
		return Result{Detection: d}, tr, errCRC
	}
	if !u.ok {
		var ok bool
		u, tr.passes, ok = decodeIterative(raw)
		if !ok {
			return Result{Detection: d}, tr, errCRC
		}
		tr.iterative = true
	}
	res := finishResult(samples, d, u, tr.iterative)
	return res, tr, nil
}

func finishResult(samples []float64, d Detection, u unpackResult, iterative bool) Result {
	res := Result{
		Detection: d,
		Header:    u.header,
		Payload:   u.payload,
		Reserved:  u.reserved,
		Iterative: iterative,
	}
	snrRaw := demodSymbolEnergies(samples, d.Start, TotalSyms, d.FreqHz, true)
	if tones := tonesFromBlock(u.block); tones != nil {
		res.SNRDB, res.SNRValid = estimateSNR(snrRaw, tones)
	} else if !d.SNRValid {
		res.SNRDB, res.SNRValid = estimateSNR(snrRaw, nil)
	}
	return res
}

// Decode finds gear L frames and returns those that pass CRC.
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

// SearchTimedWithOptions is SearchTimed with a per-call FEC path.
func SearchTimedWithOptions(samples []float64, expectedStart int, opt Options) (Result, error) {
	d, err := SearchTimedDetection(samples, expectedStart)
	if err != nil {
		return Result{}, err
	}
	res, err := DecodeAtWithOptions(samples, d, opt)
	if err != nil {
		return Result{Detection: d}, err
	}
	return res, nil
}
