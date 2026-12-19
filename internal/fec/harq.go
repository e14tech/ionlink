package fec

// HARQBuffer holds Chase-combining or IR-HARQ mother-code LLRs for one in-flight frame.
type HARQBuffer struct {
	LLR    []float64 // last combined vector (mother length for IR, TX length for legacy Chase)
	Mother []float64
	Passes int
	Gear   int
}

// Reset clears the buffer.
func (h *HARQBuffer) Reset() {
	h.LLR = nil
	h.Mother = nil
	h.Passes = 0
	h.Gear = 0
}

// Combine adds a new observation (Chase combining). The first pass stores llr;
// subsequent passes accumulate. Length is taken from the first observation.
func (h *HARQBuffer) Combine(llr []float64) []float64 {
	if h.Passes == 0 || len(h.LLR) != len(llr) {
		h.LLR = make([]float64, len(llr))
		copy(h.LLR, llr)
		h.Passes = 1
		return h.LLR
	}
	for i := range llr {
		h.LLR[i] += llr[i]
	}
	h.Passes++
	return h.LLR
}

// CombineMother adds a mother-code observation (IR-HARQ or Chase on R=1/2).
func (h *HARQBuffer) CombineMother(obs []float64) []float64 {
	if h.Passes == 0 || len(h.Mother) != len(obs) {
		h.Mother = make([]float64, len(obs))
		copy(h.Mother, obs)
		h.LLR = h.Mother
		h.Passes = 1
		return h.Mother
	}
	for i := range obs {
		h.Mother[i] += obs[i]
	}
	h.LLR = h.Mother
	h.Passes++
	return h.Mother
}

// Copy returns a snapshot of the combined LLRs.
func (h *HARQBuffer) Copy() []float64 {
	src := h.Mother
	if src == nil {
		src = h.LLR
	}
	if src == nil {
		return nil
	}
	out := make([]float64, len(src))
	copy(out, src)
	return out
}
