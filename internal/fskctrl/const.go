// Package fskctrl implements IonLink v0.7.0 slow FSK control frames as a
// standalone PHY and packing layer. It does not integrate with the engine or ARQ.
package fskctrl

const (
	SampleRate = 12000
	SymSamp    = 384 // 32 ms
	NTones     = 16
	ToneLoHz   = 1250.0
	ToneSpace  = 31.25
	RampSamp   = 48                        // 4 ms raised-cosine frequency ramp
	FadeSamp   = 24                        // 2 ms raised-cosine amplitude fade
	PeakAmp    = 0.20 * 1.4142135623730951 // 0.20 * sqrt(2)

	ShortPayloadBits = 34
	LongPayloadBits  = 104
	CRC16Bits        = 16
	CRC24Bits        = 24
	ConvTailBits     = 6

	ShortInfoBits   = ShortPayloadBits + CRC16Bits // 50
	LongInfoBits    = LongPayloadBits + CRC24Bits  // 128
	ShortMotherBits = (ShortInfoBits + ConvTailBits) * 4
	LongMotherBits  = (LongInfoBits + ConvTailBits) * 2
	ShortRepeats    = 2
	LongRepeats     = 3
	ShortCodedBits  = ShortMotherBits * ShortRepeats // 448
	LongCodedBits   = LongMotherBits * LongRepeats   // 804
	ShortIlvS       = 277
	LongIlvS        = 497

	ShortDataSyms  = 112
	LongDataSyms   = 201
	ShortSyncSyms  = 48
	LongSyncSyms   = 71
	ShortTotalSyms = 160
	LongTotalSyms  = 272
	ShortSamples   = ShortTotalSyms * SymSamp // 61440
	LongSamples    = LongTotalSyms * SymSamp  // 104448

	CallsignBits = 41
	CQRaw        = uint64(0x1FFFFFFFFFF)
	VersionV070  = 9

	SearchCFOMin = -60.0
	SearchCFOMax = 60.0
)

// Length is the slow-control frame duration class.
type Length int

const (
	LengthShort Length = 1
	LengthLong  Length = 2
)

func (l Length) String() string {
	switch l {
	case LengthShort:
		return "short"
	case LengthLong:
		return "long"
	default:
		return "unknown"
	}
}

// Valid reports whether l is a short or long slow-control length.
func (l Length) Valid() bool {
	return l == LengthShort || l == LengthLong
}

func (l Length) PayloadBits() int {
	if l == LengthLong {
		return LongPayloadBits
	}
	return ShortPayloadBits
}

func (l Length) TotalSyms() int {
	if l == LengthLong {
		return LongTotalSyms
	}
	return ShortTotalSyms
}

func (l Length) Samples() int {
	if l == LengthLong {
		return LongSamples
	}
	return ShortSamples
}

func (l Length) CodedBits() int {
	if l == LengthLong {
		return LongCodedBits
	}
	return ShortCodedBits
}

func (l Length) MotherBits() int {
	if l == LengthLong {
		return LongMotherBits
	}
	return ShortMotherBits
}

func (l Length) Repeats() int {
	if l == LengthLong {
		return LongRepeats
	}
	return ShortRepeats
}

func (l Length) IlvS() int {
	if l == LengthLong {
		return LongIlvS
	}
	return ShortIlvS
}

func (l Length) InfoBits() int {
	if l == LengthLong {
		return LongInfoBits
	}
	return ShortInfoBits
}

// ToneHz returns the centre frequency of tone k (0..15), optionally shifted by cfoHz.
func ToneHz(k int, cfoHz float64) float64 {
	return ToneLoHz + (float64(k)+0.5)*ToneSpace + cfoHz
}

var (
	shortSyncStart = [24]int{4, 8, 14, 11, 5, 12, 0, 7, 4, 7, 15, 6, 11, 7, 5, 9, 3, 6, 8, 3, 14, 10, 15, 1}
	shortSyncEnd   = [24]int{12, 10, 2, 6, 1, 1, 12, 0, 1, 15, 8, 13, 4, 13, 12, 11, 9, 3, 6, 1, 1, 12, 8, 2}

	longSyncStart  = [24]int{10, 0, 3, 11, 1, 0, 3, 3, 6, 1, 5, 7, 4, 7, 6, 10, 9, 1, 8, 0, 10, 8, 2, 5}
	longSyncMiddle = [24]int{6, 13, 9, 11, 8, 2, 13, 12, 15, 15, 12, 11, 11, 3, 4, 4, 10, 1, 10, 3, 15, 12, 3, 8}
	longSyncEnd    = [23]int{10, 2, 14, 6, 10, 5, 7, 11, 10, 14, 3, 13, 6, 2, 10, 5, 14, 1, 9, 10, 13, 2, 8}
)

type syncGroup struct {
	pos   int
	tones []int
}

func syncGroups(length Length) []syncGroup {
	if length == LengthLong {
		return []syncGroup{
			{0, longSyncStart[:]},
			{124, longSyncMiddle[:]},
			{249, longSyncEnd[:]},
		}
	}
	return []syncGroup{
		{0, shortSyncStart[:]},
		{136, shortSyncEnd[:]},
	}
}

func dataPositions(length Length) []int {
	n := length.TotalSyms()
	used := make([]bool, n)
	for _, g := range syncGroups(length) {
		for i := range g.tones {
			used[g.pos+i] = true
		}
	}
	out := make([]int, 0, n)
	for i := 0; i < n; i++ {
		if !used[i] {
			out = append(out, i)
		}
	}
	return out
}

func pow37_6() uint64 {
	var v uint64 = 1
	for i := 0; i < 6; i++ {
		v *= 37
	}
	return v
}
