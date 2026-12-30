// Package fskmedium implements the v0.7.0 medium FSK control frames as a
// standalone test layer. It is not wired into the engine or ARQ.
package fskmedium

import (
	"fmt"
	"math"
)

const (
	sampleRate   = 12000
	toneLoHz     = 1250.0
	rampSamp     = 48 // 4 ms raised-cosine frequency ramp
	fadeSamp     = 24 // 2 ms raised-cosine amplitude fade
	peakAmp      = 0.20 * 1.4142135623730951
	searchCFOMin = -60.0
	searchCFOMax = 60.0

	shortPayloadBits = 34
	longPayloadBits  = 104
	crc16Bits        = 16
	crc24Bits        = 24
	convTailBits     = 6

	coarseCFOStep   = 2.5
	refineTimeSpan  = 32
	refineTimeStep  = 8
	refineCFOSpan   = 1.25
	refineCFOStep   = 0.25
	refineFineSpan  = 7
	maxCandidates   = 8
	timedHalfWindow = sampleRate / 2 // 0.5 s

	snrFloorDB = -30.0
	snrRefHz   = 2500.0
)

// Type identifies one medium control-frame candidate.
type Type int

const (
	TypeMB  Type = 1 // 16-FSK short, recommended
	TypeMA  Type = 2 // 32-FSK short, comparison grid
	TypeMLB Type = 3 // 16-FSK long
)

func (t Type) String() string {
	switch t {
	case TypeMB:
		return "M-B"
	case TypeMA:
		return "M-A"
	case TypeMLB:
		return "ML-B"
	default:
		return "unknown"
	}
}

// Valid reports whether t is a known medium frame type.
func (t Type) Valid() bool {
	return t == TypeMB || t == TypeMA || t == TypeMLB
}

// AllTypes is the three medium frame types, in table order.
var AllTypes = []Type{TypeMB, TypeMA, TypeMLB}

type syncGroup struct {
	pos   int
	tones []int
}

// spec is the complete definition of one medium frame. Tables are filled
// once at init and never mutated afterwards.
type spec struct {
	typ           Type
	nTones        int
	bitsPerSym    int
	symSamp       int
	toneSpace     float64
	cztDFHz       float64
	coarseHop     int
	totalSyms     int
	payloadBits   int
	crcBits       int
	infoBits      int
	motherBits    int
	codedBits     int
	ilvS          int
	rate12        bool
	idleThreshold float64
	puncture      bool
	partialRepeat bool
	syncGroups    []syncGroup
	dataPos       []int
	syncAt        []int
	hann          []float64
	hybridLowest  int
	hybridMinMean float64
	snrBinHz      float64
	motherOfCoded []int
	codedKept     []bool
	repeatPos     []int
	keptG12Pos    []int
}

func (s *spec) samples() int { return s.totalSyms * s.symSamp }

func (s *spec) nData() int { return len(s.dataPos) }

var (
	specMB  spec
	specMA  spec
	specMLB spec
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
	return fmt.Errorf("unknown medium frame type %d", t)
}

func init() {
	specMB = spec{
		typ:           TypeMB,
		nTones:        16,
		bitsPerSym:    4,
		symSamp:       384,
		toneSpace:     31.25,
		cztDFHz:       1.25,
		coarseHop:     32,
		totalSyms:     80,
		payloadBits:   shortPayloadBits,
		crcBits:       crc16Bits,
		infoBits:      shortPayloadBits + crc16Bits,
		motherBits:    (shortPayloadBits + crc16Bits + convTailBits) * 4, // 224
		codedBits:     224,
		ilvS:          139,
		rate12:        false,
		idleThreshold: 0.150,
		syncGroups: []syncGroup{
			{0, []int{3, 9, 12, 5, 10, 7, 15, 0, 14, 2, 8, 4}},
			{68, []int{13, 3, 9, 15, 0, 12, 5, 10, 1, 8, 4, 7}},
		},
		hybridLowest:  8,
		hybridMinMean: 0.33712814962814963,
		snrBinHz:      1.5 * 31.25,
	}
	specMA = spec{
		typ:           TypeMA,
		nTones:        32,
		bitsPerSym:    5,
		symSamp:       768,
		toneSpace:     15.625,
		cztDFHz:       0.125,
		coarseHop:     64,
		totalSyms:     40,
		payloadBits:   shortPayloadBits,
		crcBits:       crc16Bits,
		infoBits:      shortPayloadBits + crc16Bits,
		motherBits:    (shortPayloadBits + crc16Bits + convTailBits) * 4, // 224
		codedBits:     155,
		ilvS:          96,
		rate12:        false,
		idleThreshold: 0.120,
		puncture:      true,
		syncGroups: []syncGroup{
			{0, []int{18, 10, 31}},
			{18, []int{31, 15, 13}},
			{37, []int{15, 1, 26}},
		},
		hybridLowest:  16,
		hybridMinMean: 0.3222337977924732,
		snrBinHz:      1.5 * 15.625,
	}
	specMLB = spec{
		typ:           TypeMLB,
		nTones:        16,
		bitsPerSym:    4,
		symSamp:       384,
		toneSpace:     31.25,
		cztDFHz:       1.25,
		coarseHop:     32,
		totalSyms:     112,
		payloadBits:   longPayloadBits,
		crcBits:       crc24Bits,
		infoBits:      longPayloadBits + crc24Bits,
		motherBits:    (longPayloadBits + crc24Bits + convTailBits) * 2, // 268
		codedBits:     352,
		ilvS:          217,
		rate12:        true,
		idleThreshold: 0.150,
		partialRepeat: true,
		syncGroups: []syncGroup{
			{0, []int{7, 10, 1, 14, 4, 9, 3, 0, 6, 15}},
			{52, []int{12, 4, 8, 1}},
			{102, []int{6, 0, 10, 7, 13, 3, 14, 8, 5, 2}},
		},
		hybridLowest:  8,
		hybridMinMean: 0.33712814962814963,
		snrBinHz:      1.5 * 31.25,
	}

	fillSpecMaps(&specMB)
	fillSpecMaps(&specMA)
	fillSpecMaps(&specMLB)
	fillMAPuncture(&specMA)
	fillMLBRepeat(&specMLB)

	specs[TypeMB] = &specMB
	specs[TypeMA] = &specMA
	specs[TypeMLB] = &specMLB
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

func fillMAPuncture(s *spec) {
	const nG12 = 112
	const nKeep = 43
	keep := make([]bool, nG12)
	s.keptG12Pos = make([]int, nKeep)
	for j := 0; j < nKeep; j++ {
		pos := (j*nG12 + 56) / nKeep
		keep[pos] = true
		s.keptG12Pos[j] = pos
	}
	s.motherOfCoded = make([]int, 0, s.codedBits)
	s.codedKept = make([]bool, s.motherBits)
	steps := s.motherBits / 4
	for step := 0; step < steps; step++ {
		base := step * 4
		s.motherOfCoded = append(s.motherOfCoded, base+0)
		s.codedKept[base+0] = true
		if keep[2*step] {
			s.motherOfCoded = append(s.motherOfCoded, base+1)
			s.codedKept[base+1] = true
		}
		if keep[2*step+1] {
			s.motherOfCoded = append(s.motherOfCoded, base+2)
			s.codedKept[base+2] = true
		}
		s.motherOfCoded = append(s.motherOfCoded, base+3)
		s.codedKept[base+3] = true
	}
}

func fillMLBRepeat(s *spec) {
	nRep := s.codedBits - s.motherBits // 84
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
