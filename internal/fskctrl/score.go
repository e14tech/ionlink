package fskctrl

const (
	startGroupSyms       = 24
	startGroupSamples    = startGroupSyms * SymSamp
	startMinScoreShort   = 0.1553
	startMinScoreLong    = 0.1477
	sameFrameSamples     = 192
	middleCheckSymbolEnd = 148 // symbols 124-147 received
	middleRecenterTime   = 64
	middleRecenterCFO    = 5.0
	arrivingLookahead    = 1184 // 0.1 s, used to confirm a start-group local max
)

func startMinScore(length Length) float64 {
	if length == LengthLong {
		return startMinScoreLong
	}
	return startMinScoreShort
}

func startGroupScoreExact(samples []float64, start int, length Length, tab *toneTables) float64 {
	return groupsScoreExact(samples, start, tab, []syncGroup{syncGroups(length)[0]})
}

func startMiddleScoreExact(samples []float64, start int, tab *toneTables) float64 {
	g := syncGroups(LengthLong)
	return groupsScoreExact(samples, start, tab, g[:2])
}

func groupsScoreExact(samples []float64, start int, tab *toneTables, groups []syncGroup) float64 {
	var sum float64
	n := 0
	for _, g := range groups {
		for i, tone := range g.tones {
			off := start + (g.pos+i)*SymSamp
			if off < 0 || off+SymSamp > len(samples) {
				return 0
			}
			var e [NTones]float64
			toneEnergies(samples[off:off+SymSamp], tab, &e)
			sum += expectedToneShare(&e, tone)
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

// expectedToneShare returns the expected-tone energy divided by the total
// energy of all 16 tones, matching normalizeEnergies followed by e[tone].
func expectedToneShare(e *[NTones]float64, tone int) float64 {
	var tot float64
	for k := 0; k < NTones; k++ {
		tot += e[k]
	}
	if tot < 1e-30 {
		return 1.0 / float64(NTones)
	}
	return e[tone] / tot
}

func longMiddleReadySamples() int {
	return middleCheckSymbolEnd * SymSamp
}
