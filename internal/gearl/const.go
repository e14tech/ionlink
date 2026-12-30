// Package gearl implements the IonLink v0.7.0 gear L data frame (wire code 0)
// as a standalone PHY and packing layer. It does not integrate with the engine
// or ARQ.
package gearl

const (
	SampleRate = 12000
	SymSamp    = 768 // 64 ms
	NTones     = 32
	BitsPerSym = 5
	ToneLoHz   = 1250.0
	ToneSpace  = 15.625
	RampSamp   = 48                        // 4 ms raised-cosine frequency ramp
	FadeSamp   = 24                        // 2 ms raised-cosine amplitude fade
	PeakAmp    = 0.20 * 1.4142135623730951 // 0.20 * sqrt(2)

	HeaderBytes  = 5
	MaxPayload   = 27
	CRCBytes     = 4
	BlockBytes   = 36
	InfoBits     = BlockBytes * 8 // 288
	ConvTailBits = 6
	MotherSteps  = InfoBits + ConvTailBits // 294
	MotherBits   = MotherSteps * 4         // 1176
	G12Bits      = MotherSteps * 2         // 588
	KeptG12Bits  = 567
	CodedBits    = 1155
	IlvS         = 713
	PunctStep    = 28
	PunctFirst   = 13

	DataSyms  = 231
	SyncSyms  = 58
	TotalSyms = 289
	Samples   = TotalSyms * SymSamp // 221952

	DataType = 0x01

	SearchCFOMin = -60.0
	SearchCFOMax = 60.0

	IdleThreshold = 0.058
)

// ToneHz returns the centre frequency of tone k (0..31), optionally shifted by cfoHz.
func ToneHz(k int, cfoHz float64) float64 {
	return ToneLoHz + (float64(k)+0.5)*ToneSpace + cfoHz
}

var (
	syncGroupPos = [5]int{0, 66, 139, 212, 278}
	syncGroupLen = [5]int{12, 12, 12, 11, 11}
	syncTones    = [SyncSyms]int{
		10, 25, 9, 1, 13, 22, 7, 28, 16, 29, 2, 21,
		31, 10, 4, 15, 2, 0, 17, 31, 27, 10, 18, 23,
		23, 15, 7, 1, 22, 8, 11, 30, 2, 30, 16, 24,
		28, 22, 11, 17, 30, 6, 1, 13, 9, 27, 21,
		8, 31, 0, 25, 16, 0, 23, 20, 15, 5, 12,
	}

	// dataPos[i] is the symbol index of data position i. Filled once at init.
	dataPos [DataSyms]int
	// syncAt[s] is the expected sync tone at symbol s, or -1 for a data symbol.
	syncAt [TotalSyms]int
)

func init() {
	for s := 0; s < TotalSyms; s++ {
		syncAt[s] = -1
	}
	i := 0
	for g := 0; g < 5; g++ {
		for k := 0; k < syncGroupLen[g]; k++ {
			syncAt[syncGroupPos[g]+k] = syncTones[i]
			i++
		}
	}
	n := 0
	for s := 0; s < TotalSyms; s++ {
		if syncAt[s] < 0 {
			dataPos[n] = s
			n++
		}
	}
}

// SyncTones returns the 58 transmitted sync tone indices in frame order.
func SyncTones() []int {
	out := make([]int, SyncSyms)
	copy(out, syncTones[:])
	return out
}

// DataPositions returns the 231 data symbol indices in frame order.
func DataPositions() []int {
	out := make([]int, DataSyms)
	copy(out, dataPos[:])
	return out
}
