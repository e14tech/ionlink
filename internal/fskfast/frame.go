// Package fskfast implements the v0.7.0 fast FSK control frames as a
// standalone test layer. It is not wired into the engine or ARQ.
//
// Sync scoring and data demapping use a rectangular window, as
// internal/fskmedium does. A periodic Hann window is used only for the
// SNR estimate.
package fskfast

import (
	"fmt"
	"math"
)

const (
	sampleRate   = 12000
	toneLoHz     = 1250.0
	rampSamp     = 48 // 4 ms raised-cosine frequency ramp
	rampSamp2ms  = 24 // 2 ms ramp, tests only
	fadeSamp     = 24 // 2 ms raised-cosine amplitude fade
	peakAmp      = 0.20 * 1.4142135623730951
	searchCFOMin = -60.0
	searchCFOMax = 60.0

	shortPayloadBits = 34
	longPayloadBits  = 104
	crc16Bits        = 16
	crc24Bits        = 24
	convTailBits     = 6

	refineCFOStep   = 0.25
	maxCandidates   = 8
	timedHalfWindow = sampleRate / 2 // 0.5 s

	snrFloorDB = -30.0
	snrRefHz   = 2500.0

	sessionBitOff     = 4
	longSessionBitOff = 6
	sessionBitLen     = 8
)

// Type identifies one fast control-frame candidate.
type Type int

const (
	TypeF4  Type = 1 // 4-FSK short, recommended
	TypeF8  Type = 2 // 8-FSK short, multipath comparison
	TypeFL8 Type = 3 // 8-FSK long, built on F8
)

func (t Type) String() string {
	switch t {
	case TypeF4:
		return "F4"
	case TypeF8:
		return "F8"
	case TypeFL8:
		return "FL8"
	default:
		return "unknown"
	}
}

// Valid reports whether t is a known fast frame type.
func (t Type) Valid() bool {
	return t == TypeF4 || t == TypeF8 || t == TypeFL8
}

// AllTypes is the two short fast frame types, in table order.
// Detect, Decode and the original sweeps default to this list.
var AllTypes = []Type{TypeF4, TypeF8}

// LongTypes is the fast long frame list. Multi-type entry points include
// FL8 only when the caller allows it or through this list.
var LongTypes = []Type{TypeFL8}

type syncGroup struct {
	pos   int
	tones []int
}

// spec is the complete definition of one fast frame. Tables are filled
// once at init and never mutated afterwards.
type spec struct {
	typ            Type
	nTones         int
	bitsPerSym     int
	symSamp        int
	toneSpace      float64
	cztDFHz        float64
	coarseHop      int
	coarseCFOStep  float64
	refineTimeSpan int
	refineTimeStep int
	refineCFOSpan  float64
	refineFineSpan int
	totalSyms      int
	payloadBits    int
	crcBits        int
	infoBits       int
	motherBits     int
	codedBits      int
	ilvS           int
	idleThreshold  float64
	partialRepeat  bool
	syncGroups     []syncGroup
	dataPos        []int
	syncAt         []int
	hann           []float64
	hybridLowest   int
	hybridMinMean  float64
	snrBinHz       float64
	motherOfCoded  []int
	repeatPos      []int
}

func (s *spec) samples() int { return s.totalSyms * s.symSamp }

func (s *spec) nData() int { return len(s.dataPos) }

var (
	specF4  spec
	specF8  spec
	specFL8 spec
	specs   [4]*spec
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
	s := specOf(t)
	if s == nil {
		return 0
	}
	return s.payloadBits
}

// IdleThreshold returns the provisional idle sync-score threshold.
func IdleThreshold(t Type) float64 {
	s := specOf(t)
	if s == nil {
		return 0
	}
	return s.idleThreshold
}

func errInvalidType(t Type) error {
	return fmt.Errorf("unknown fast frame type %d", t)
}

func init() {
	specF4 = spec{
		typ:            TypeF4,
		nTones:         4,
		bitsPerSym:     2,
		symSamp:        96,
		toneSpace:      125.0,
		cztDFHz:        1.25,
		coarseHop:      16,
		coarseCFOStep:  10.0,
		refineTimeSpan: 16,
		refineTimeStep: 4,
		refineCFOSpan:  5.0,
		refineFineSpan: 3,
		totalSyms:      80,
		payloadBits:    shortPayloadBits,
		crcBits:        crc16Bits,
		infoBits:       shortPayloadBits + crc16Bits,
		motherBits:     (shortPayloadBits + crc16Bits + convTailBits) * 2, // 112
		codedBits:      112,
		ilvS:           67,
		idleThreshold:  0.500,
		syncGroups: []syncGroup{
			{0, []int{1, 3, 0, 2, 1, 0, 3, 2, 1, 0, 2, 3}},
			{68, []int{0, 3, 2, 0, 1, 3, 1, 2, 3, 0, 1, 2}},
		},
		hybridLowest:  2,
		hybridMinMean: 0.416667,
		snrBinHz:      1.5 * 125.0,
	}
	specF8 = spec{
		typ:            TypeF8,
		nTones:         8,
		bitsPerSym:     3,
		symSamp:        192,
		toneSpace:      62.5,
		cztDFHz:        0.625,
		coarseHop:      32,
		coarseCFOStep:  5.0,
		refineTimeSpan: 32,
		refineTimeStep: 8,
		refineCFOSpan:  2.5,
		refineFineSpan: 7,
		totalSyms:      50,
		payloadBits:    shortPayloadBits,
		crcBits:        crc16Bits,
		infoBits:       shortPayloadBits + crc16Bits,
		motherBits:     (shortPayloadBits + crc16Bits + convTailBits) * 2, // 112
		codedBits:      114,
		ilvS:           71,
		idleThreshold:  0.360,
		partialRepeat:  true,
		syncGroups: []syncGroup{
			{0, []int{2, 6, 4, 7, 5, 0}},
			{44, []int{1, 5, 3, 0, 7, 2}},
		},
		hybridLowest:  4,
		hybridMinMean: 0.365476,
		snrBinHz:      1.5 * 62.5,
	}
	specFL8 = spec{
		typ:            TypeFL8,
		nTones:         8,
		bitsPerSym:     3,
		symSamp:        192,
		toneSpace:      62.5,
		cztDFHz:        0.625,
		coarseHop:      32,
		coarseCFOStep:  5.0,
		refineTimeSpan: 32,
		refineTimeStep: 8,
		refineCFOSpan:  2.5,
		refineFineSpan: 7,
		totalSyms:      106,
		payloadBits:    longPayloadBits,
		crcBits:        crc24Bits,
		infoBits:       longPayloadBits + crc24Bits,
		motherBits:     (longPayloadBits + crc24Bits + convTailBits) * 2, // 268
		codedBits:      270,
		ilvS:           167,
		idleThreshold:  0.340,
		partialRepeat:  true,
		syncGroups: []syncGroup{
			{0, []int{5, 1, 7, 2, 4, 0}},
			{51, []int{3, 6, 0, 5}},
			{100, []int{1, 6, 3, 7, 0, 4}},
		},
		hybridLowest:  4,
		hybridMinMean: 0.365476,
		snrBinHz:      1.5 * 62.5,
	}

	fillSpecMaps(&specF4)
	fillSpecMaps(&specF8)
	fillSpecMaps(&specFL8)
	fillPartialRepeat(&specF8)
	fillPartialRepeat(&specFL8)
	fillPassThrough(&specF4)

	specs[TypeF4] = &specF4
	specs[TypeF8] = &specF8
	specs[TypeFL8] = &specFL8
}

func fillSpecMaps(s *spec) {
	s.syncAt = make([]int, s.totalSyms)
	for i := range s.syncAt {
		s.syncAt[i] = -1
	}
	for _, g := range s.syncGroups {
		for i, tone := range g.tones {
			s.syncAt[g.pos+i] = tone
		}
	}
	s.dataPos = s.dataPos[:0]
	for i := 0; i < s.totalSyms; i++ {
		if s.syncAt[i] < 0 {
			s.dataPos = append(s.dataPos, i)
		}
	}
	s.hann = hannWindow(s.symSamp)
}

func fillPassThrough(s *spec) {
	s.motherOfCoded = make([]int, s.codedBits)
	for i := 0; i < s.codedBits; i++ {
		s.motherOfCoded[i] = i
	}
}

func fillPartialRepeat(s *spec) {
	nRep := s.codedBits - s.motherBits // 2
	s.repeatPos = make([]int, nRep)
	for j := 0; j < nRep; j++ {
		s.repeatPos[j] = (j*s.motherBits + s.motherBits/2) / nRep
	}
	s.motherOfCoded = make([]int, s.codedBits)
	for i := 0; i < s.motherBits; i++ {
		s.motherOfCoded[i] = i
	}
	for j, pos := range s.repeatPos {
		s.motherOfCoded[s.motherBits+j] = pos
	}
}

func hannWindow(n int) []float64 {
	w := make([]float64, n)
	for i := 0; i < n; i++ {
		w[i] = 0.5 * (1 - math.Cos(2*math.Pi*float64(i)/float64(n)))
	}
	return w
}

func payloadSession(payload []byte) int {
	return payloadSessionAt(payload, sessionBitOff)
}

func payloadSessionFor(t Type, payload []byte) int {
	off := sessionBitOff
	if t == TypeFL8 {
		off = longSessionBitOff
	}
	return payloadSessionAt(payload, off)
}

func payloadSessionAt(payload []byte, off int) int {
	if len(payload) < off+sessionBitLen {
		return -1
	}
	return getBits(payload, off, sessionBitLen)
}
