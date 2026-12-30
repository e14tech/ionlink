// Package fastofdm implements standalone fast OFDM reply candidates O-Q and
// O-B for comparison with the fast FSK frame F8. It is not wired into the
// engine or ARQ.
//
// Both candidates are single-carrier (DFT-spread) OFDM inside the 500 Hz
// slot, bins 28..36. The known symbols use the length-9 Zadoff-Chu sequence
// z[n] = exp(-j*pi*n*(n+1)/9).
package fastofdm

import (
	"fmt"
	"math"
	"os"
	"strconv"
)

const (
	sampleRate   = 12000
	slotCenterHz = 1500.0
	fftSize      = 256
	cpLen        = 64
	symbolLen    = fftSize + cpLen // 320 samples, 26.667 ms
	binLo        = 28
	binHi        = 36
	nBins        = 9
	binHz        = float64(sampleRate) / float64(fftSize) // 46.875 Hz
	fadeSamp     = 24
	searchCFOMin = -60.0
	searchCFOMax = 60.0

	shortPayloadBits = 34
	crc16Bits        = 16
	convTailBits     = 6
	infoBits         = shortPayloadBits + crc16Bits
	motherBits       = (infoBits + convTailBits) * 2 // 112
	ilvS             = 67
	ilvN             = 112

	preambleSyms    = 6
	preambleSamples = preambleSyms * symbolLen // 1920
	coarseDecim     = 8
	coarseCFOStep   = 2.0
	refineCFOStep   = 0.5
	maxCandidates   = 8
	timedHalfWindow = sampleRate / 2

	snrFloorDB = -30.0
	snrRefHz   = 2500.0
	nominalPwr = 0.04

	sessionBitOff = 4
	sessionBitLen = 8

	phaseWrapHz = float64(sampleRate) / float64(symbolLen) // 37.5 Hz
)

// Type identifies one fast OFDM reply candidate.
type Type int

const (
	TypeOQ Type = 1 // SC-FDMA QPSK R=1/2
	TypeOB Type = 2 // SC-FDMA BPSK R=1/2
)

func (t Type) String() string {
	switch t {
	case TypeOQ:
		return "O-Q"
	case TypeOB:
		return "O-B"
	default:
		return "unknown"
	}
}

// Valid reports whether t is a known OFDM reply type.
func (t Type) Valid() bool {
	return t == TypeOQ || t == TypeOB
}

// AllTypes is the two OFDM reply types, in table order.
var AllTypes = []Type{TypeOQ, TypeOB}

// preambleCover is the sign cover applied to the six preamble symbols.
var preambleCover = [preambleSyms]float64{1, 1, -1, 1, -1, -1}

// zadoffChu is the fixed length-9 known sequence, filled once at init.
var zadoffChu [nBins]complex128

// spec is the complete definition of one OFDM reply. Tables are filled
// once at init and never mutated afterwards.
type spec struct {
	typ        Type
	bitsPerSym int
	dataSyms   int
	totalSyms  int
	repeatBits int
	positions  int
	knownAt    []int
	dataAt     []int
	idleThresh float64
}

func (s *spec) samples() int { return s.totalSyms * symbolLen }

var (
	specOQ spec
	specOB spec
	specs  [3]*spec
)

func specOf(t Type) *spec {
	if t < 0 || int(t) >= len(specs) {
		return nil
	}
	return specs[t]
}

// Samples returns the frame length in samples, or 0 for an unknown type.
func Samples(t Type) int {
	s := specOf(t)
	if s == nil {
		return 0
	}
	return s.samples()
}

// PayloadBits returns the opaque payload length, or 0 for an unknown type.
func PayloadBits(t Type) int {
	if specOf(t) == nil {
		return 0
	}
	return shortPayloadBits
}

// IdleThreshold returns the provisional idle preamble-correlation threshold.
// IONLINK_OFDM_THRESH overrides it when set to a finite value in (0, 1].
func IdleThreshold(t Type) float64 {
	s := specOf(t)
	if s == nil {
		return 0
	}
	if v, ok := threshOverride(); ok {
		return v
	}
	return s.idleThresh
}

func threshOverride() (float64, bool) {
	s, ok := os.LookupEnv("IONLINK_OFDM_THRESH")
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !finite(v) || v <= 0 || v > 1 {
		return 0, false
	}
	return v, true
}

// KnownSequence returns a copy of the length-9 Zadoff-Chu known sequence.
func KnownSequence() []complex128 {
	out := make([]complex128, nBins)
	copy(out, zadoffChu[:])
	return out
}

// PreambleCover returns a copy of the six preamble sign values.
func PreambleCover() []float64 {
	out := make([]float64, preambleSyms)
	copy(out, preambleCover[:])
	return out
}

func errInvalidType(t Type) error {
	return fmt.Errorf("unknown fast OFDM type %d", t)
}

func init() {
	for n := 0; n < nBins; n++ {
		ang := -math.Pi * float64(n*(n+1)) / float64(nBins)
		zadoffChu[n] = complex(math.Cos(ang), math.Sin(ang))
	}

	specOQ = spec{
		typ:        TypeOQ,
		bitsPerSym: 2,
		dataSyms:   7,
		totalSyms:  14, // 6 preamble + 7 data + 1 postamble
		repeatBits: 14,
		positions:  63,
		idleThresh: 0.27,
	}
	specOB = spec{
		typ:        TypeOB,
		bitsPerSym: 1,
		dataSyms:   13,
		totalSyms:  21, // 6 preamble + 6 data + midamble + 7 data + postamble
		repeatBits: 5,
		positions:  117,
		idleThresh: 0.27,
	}
	fillLayout(&specOQ)
	fillLayout(&specOB)
	specs[TypeOQ] = &specOQ
	specs[TypeOB] = &specOB
	initTables()
}

func fillLayout(s *spec) {
	s.knownAt = s.knownAt[:0]
	s.dataAt = s.dataAt[:0]
	for i := 0; i < preambleSyms; i++ {
		s.knownAt = append(s.knownAt, i)
	}
	if s.typ == TypeOQ {
		for i := 0; i < s.dataSyms; i++ {
			s.dataAt = append(s.dataAt, preambleSyms+i)
		}
		s.knownAt = append(s.knownAt, preambleSyms+s.dataSyms) // postamble
		return
	}
	// O-B: 6 data, midamble, 7 data, postamble.
	for i := 0; i < 6; i++ {
		s.dataAt = append(s.dataAt, preambleSyms+i)
	}
	mid := preambleSyms + 6
	s.knownAt = append(s.knownAt, mid)
	for i := 0; i < 7; i++ {
		s.dataAt = append(s.dataAt, mid+1+i)
	}
	s.knownAt = append(s.knownAt, s.totalSyms-1)
}

func payloadSession(payload []byte) int {
	if len(payload) < sessionBitOff+sessionBitLen {
		return -1
	}
	return getBits(payload, sessionBitOff, sessionBitLen)
}
