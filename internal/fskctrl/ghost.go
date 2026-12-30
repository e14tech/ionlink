package fskctrl

const copyAlignMargin = 0.03

// copyShiftSymbols returns the symbol offsets of repeated payload copies.
// Short frames carry two copies 56 symbols apart. Long frames carry three
// copies 67 data symbols apart, which is 91 symbols when the shift crosses
// the middle sync group, and 134 or 158 symbols for two copies.
func copyShiftSymbols(length Length) []int {
	if length == LengthLong {
		return []int{-67, 67, -91, 91, -134, 134, -158, 158}
	}
	return []int{-56, 56}
}

func (r *Receiver) rejectIdleGhost(res Result) bool {
	if r.overlapWeakerHeard(res) {
		return true
	}
	return r.copyAlignmentRejects(res)
}

func (r *Receiver) overlapWeakerHeard(res Result) bool {
	need := res.Length.Samples()
	halfSym := SymSamp / 2
	for _, h := range r.heard {
		if h.length != res.Length {
			continue
		}
		overlap := frameOverlap(h.start, res.Start, need)
		if overlap > halfSym && res.Score < h.score {
			return true
		}
	}
	return false
}

func frameOverlap(a, b, need int) int {
	lo := a
	if b > lo {
		lo = b
	}
	hi := a + need
	if b+need < hi {
		hi = b + need
	}
	if hi <= lo {
		return 0
	}
	return hi - lo
}

func (r *Receiver) copyAlignmentRejects(res Result) bool {
	tones := tonesFromPayload(res.Length, res.Payload)
	if len(tones) != res.Length.TotalSyms() {
		return false
	}
	need := res.Length.Samples()
	lo := res.Start
	hi := res.Start + need
	for _, shift := range copyShiftSymbols(res.Length) {
		other := res.Start + shift*SymSamp
		if other < 0 {
			continue
		}
		if other < lo {
			lo = other
		}
		if other+need > hi {
			hi = other + need
		}
	}
	if hi > r.nfed {
		hi = r.nfed
	}
	if lo < 0 || res.Start+need > r.nfed || hi-lo < SymSamp {
		return false
	}
	buf := r.linearize(lo, hi-lo)
	if buf == nil {
		return false
	}
	cache := newToneWindowCache(buf, res.FreqHz)
	for _, shift := range copyShiftSymbols(res.Length) {
		other := res.Start + shift*SymSamp
		if other < 0 {
			continue
		}
		cur, alt, ok := overlapAlignScoresCached(cache, res.Start-lo, other-lo, tones)
		if !ok {
			continue
		}
		if alt >= cur+copyAlignMargin {
			return true
		}
	}
	return false
}

// copyAlignmentAdvantage is the largest amount by which a copy-shifted
// alignment beats the decode alignment on the overlapping audio. A real
// frame should stay below copyAlignMargin.
func copyAlignmentAdvantage(samples []float64, start int, cfo float64, length Length, payload []byte) (float64, bool) {
	tones := tonesFromPayload(length, payload)
	if len(tones) != length.TotalSyms() {
		return 0, false
	}
	need := length.Samples()
	best := -1.0
	found := false
	cache := newToneWindowCache(samples, cfo)
	for _, shift := range copyShiftSymbols(length) {
		other := start + shift*SymSamp
		if other < 0 || start < 0 || start+need > len(samples) {
			continue
		}
		cur, alt, ok := overlapAlignScoresCached(cache, start, other, tones)
		if !ok {
			continue
		}
		adv := alt - cur
		if !found || adv > best {
			best = adv
			found = true
		}
	}
	if !found {
		return 0, false
	}
	return best, true
}

type toneWindowCache struct {
	samples []float64
	tab     *toneTables
	win     map[int][NTones]float64
}

func newToneWindowCache(samples []float64, cfo float64) *toneWindowCache {
	return &toneWindowCache{
		samples: samples,
		tab:     makeTables(cfo),
		win:     make(map[int][NTones]float64),
	}
}

func (c *toneWindowCache) energies(off int) ([NTones]float64, bool) {
	if e, ok := c.win[off]; ok {
		return e, true
	}
	if off < 0 || off+SymSamp > len(c.samples) {
		return [NTones]float64{}, false
	}
	var e [NTones]float64
	toneEnergies(c.samples[off:off+SymSamp], c.tab, &e)
	c.win[off] = e
	return e, true
}

func overlapAlignScores(samples []float64, startA, startB int, cfo float64, tones []int) (float64, float64, bool) {
	return overlapAlignScoresCached(newToneWindowCache(samples, cfo), startA, startB, tones)
}

func overlapAlignScoresCached(cache *toneWindowCache, startA, startB int, tones []int) (float64, float64, bool) {
	samples := cache.samples
	need := len(tones) * SymSamp
	if startA < 0 || startB < 0 || startA+need > len(samples) {
		return 0, 0, false
	}
	lo := startA
	if startB > lo {
		lo = startB
	}
	hi := startA + need
	if startB+need < hi {
		hi = startB + need
	}
	if hi > len(samples) {
		hi = len(samples)
	}
	if hi-lo < SymSamp {
		return 0, 0, false
	}
	score := func(start int) (float64, int) {
		var sum float64
		n := 0
		for i, tone := range tones {
			off := start + i*SymSamp
			if off < lo || off+SymSamp > hi {
				continue
			}
			e, ok := cache.energies(off)
			if !ok {
				continue
			}
			sum += expectedToneShare(&e, tone)
			n++
		}
		if n == 0 {
			return 0, 0
		}
		return sum / float64(n), n
	}
	sa, na := score(startA)
	sb, nb := score(startB)
	if na == 0 || nb == 0 {
		return 0, 0, false
	}
	return sa, sb, true
}

// copyAlignmentRejectsAt reports whether a decode at start would be dropped
// because a copy-shifted alignment scores at least 0.03 higher.
func copyAlignmentRejectsAt(samples []float64, start int, cfo float64, length Length, payload []byte) bool {
	adv, ok := copyAlignmentAdvantage(samples, start, cfo, length, payload)
	return ok && adv >= copyAlignMargin
}
