package fec

// HARQBuffer holds Chase-combining soft LLRs for one in-flight frame.
type HARQBuffer struct {
	LLR    []float64
	Passes int
}

// Reset clears the buffer.
func (h *HARQBuffer) Reset() {
	h.LLR = nil
	h.Passes = 0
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

// Copy returns a snapshot of the combined LLRs.
func (h *HARQBuffer) Copy() []float64 {
	if h.LLR == nil {
		return nil
	}
	out := make([]float64, len(h.LLR))
	copy(out, h.LLR)
	return out
}
