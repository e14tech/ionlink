package phy

const fskCtrlCopyAlignMargin = 0.03

// copyShiftSymbols returns the symbol offsets of repeated payload copies.
// Short frames carry two copies 56 symbols apart. Long frames carry three
// copies 67 data symbols apart, which is 91 symbols when the shift crosses
// the middle sync group, and 134 or 158 symbols for two copies.
func fskCtrlCopyShiftSymbols(length FSKCtrlLength) []int {
	if length == FSKCtrlLengthLong {
		return []int{-67, 67, -91, 91, -134, 134, -158, 158}
	}
	return []int{-56, 56}
}

func (r *FSKCtrlReceiver) rejectIdleGhost(res FSKCtrlResult) bool {
	if r.overlapWeakerHeard(res) {
		return true
	}
	return r.copyAlignmentRejects(res)
}

func (r *FSKCtrlReceiver) overlapWeakerHeard(res FSKCtrlResult) bool {
	need := res.Length.Samples()
	halfSym := fskCtrlSymSamp / 2
	for _, h := range r.heard {
		if h.length != res.Length {
			continue
		}
		overlap := fskCtrlFrameOverlap(h.start, res.Start, need)
		if overlap > halfSym && res.Score < h.score {
			return true
		}
	}
	return false
}

func fskCtrlFrameOverlap(a, b, need int) int {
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

func (r *FSKCtrlReceiver) copyAlignmentRejects(res FSKCtrlResult) bool {
	tones := fskCtrlTonesFromPayload(res.Length, res.Payload)
	if len(tones) != res.Length.TotalSyms() {
		return false
	}
	need := res.Length.Samples()
	if res.Start < 0 || res.Start+need > r.nfed {
		return false
	}
	// The overlap of the decoded alignment and any copy-shifted alignment
	// lies inside the decoded frame, so only that frame's audio is loaded.
	buf := r.linearize(res.Start, need)
	if buf == nil {
		return false
	}
	cache := fskCtrlNewToneWindowCache(buf, res.FreqHz)
	for _, shift := range fskCtrlCopyShiftSymbols(res.Length) {
		other := shift * fskCtrlSymSamp
		cur, alt, ok := fskCtrlOverlapAlignScoresCached(cache, 0, other, tones)
		if !ok {
			continue
		}
		if alt >= cur+fskCtrlCopyAlignMargin {
			return true
		}
	}
	return false
}

// copyAlignmentAdvantage is the largest amount by which a copy-shifted
// alignment beats the decode alignment on the overlapping audio. A real
// frame should stay below copyAlignMargin.
func fskCtrlCopyAlignmentAdvantage(samples []float64, start int, cfo float64, length FSKCtrlLength, payload []byte) (float64, bool) {
	tones := fskCtrlTonesFromPayload(length, payload)
	if len(tones) != length.TotalSyms() {
		return 0, false
	}
	need := length.Samples()
	best := -1.0
	found := false
	cache := fskCtrlNewToneWindowCache(samples, cfo)
	for _, shift := range fskCtrlCopyShiftSymbols(length) {
		other := start + shift*fskCtrlSymSamp
		if start < 0 || start+need > len(samples) {
			continue
		}
		cur, alt, ok := fskCtrlOverlapAlignScoresCached(cache, start, other, tones)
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

type fskCtrlToneWindowCache struct {
	samples []float64
	tab     *fskCtrlToneTables
	win     map[int][fskCtrlNTones]float64
}

func fskCtrlNewToneWindowCache(samples []float64, cfo float64) *fskCtrlToneWindowCache {
	return &fskCtrlToneWindowCache{
		samples: samples,
		tab:     fskCtrlMakeTables(cfo),
		win:     make(map[int][fskCtrlNTones]float64),
	}
}

func (c *fskCtrlToneWindowCache) energies(off int) ([fskCtrlNTones]float64, bool) {
	if e, ok := c.win[off]; ok {
		return e, true
	}
	if off < 0 || off+fskCtrlSymSamp > len(c.samples) {
		return [fskCtrlNTones]float64{}, false
	}
	var e [fskCtrlNTones]float64
	fskCtrlToneEnergies(c.samples[off:off+fskCtrlSymSamp], c.tab, &e)
	c.win[off] = e
	return e, true
}

func fskCtrlOverlapAlignScores(samples []float64, startA, startB int, cfo float64, tones []int) (float64, float64, bool) {
	return fskCtrlOverlapAlignScoresCached(fskCtrlNewToneWindowCache(samples, cfo), startA, startB, tones)
}

func fskCtrlOverlapAlignScoresCached(cache *fskCtrlToneWindowCache, startA, startB int, tones []int) (float64, float64, bool) {
	samples := cache.samples
	need := len(tones) * fskCtrlSymSamp
	if startA < 0 || startA+need > len(samples) {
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
	if hi-lo < fskCtrlSymSamp {
		return 0, 0, false
	}
	score := func(start int) (float64, int) {
		var sum float64
		n := 0
		for i, tone := range tones {
			off := start + i*fskCtrlSymSamp
			if off < lo || off+fskCtrlSymSamp > hi {
				continue
			}
			e, ok := cache.energies(off)
			if !ok {
				continue
			}
			sum += fskCtrlExpectedToneShare(&e, tone)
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
func fskCtrlCopyAlignmentRejectsAt(samples []float64, start int, cfo float64, length FSKCtrlLength, payload []byte) bool {
	adv, ok := fskCtrlCopyAlignmentAdvantage(samples, start, cfo, length, payload)
	return ok && adv >= fskCtrlCopyAlignMargin
}
