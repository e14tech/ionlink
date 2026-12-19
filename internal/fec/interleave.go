package fec

// Interleave applies a time-frequency block interleaver. Bits are written
// row-wise (time) across `cols` frequency bins and read column-wise so that
// a burst occupying one carrier or a short time crash is spread across the
// LDPC codeword. cols should equal the number of data carriers (or 16 for FSK).
func Interleave(bits []byte, cols int) []byte {
	if cols <= 1 || len(bits) == 0 {
		out := make([]byte, len(bits))
		copy(out, bits)
		return out
	}
	n := len(bits)
	rows := (n + cols - 1) / cols
	padded := rows * cols
	grid := make([]byte, padded)
	copy(grid, bits)
	out := make([]byte, padded)
	k := 0
	for c := 0; c < cols; c++ {
		for r := 0; r < rows; r++ {
			out[k] = grid[r*cols+c]
			k++
		}
	}
	return out
}

// Deinterleave inverts Interleave. n is the original (unpadded) length.
func Deinterleave(bits []byte, cols, n int) []byte {
	if cols <= 1 || len(bits) == 0 {
		out := make([]byte, n)
		copy(out, bits)
		return out
	}
	rows := (n + cols - 1) / cols
	padded := rows * cols
	if len(bits) < padded {
		tmp := make([]byte, padded)
		copy(tmp, bits)
		bits = tmp
	}
	grid := make([]byte, padded)
	k := 0
	for c := 0; c < cols; c++ {
		for r := 0; r < rows; r++ {
			grid[r*cols+c] = bits[k]
			k++
		}
	}
	out := make([]byte, n)
	copy(out, grid[:n])
	return out
}

// InterleaveLLR is the float64 analogue of Interleave.
func InterleaveLLR(llr []float64, cols int) []float64 {
	if cols <= 1 || len(llr) == 0 {
		out := make([]float64, len(llr))
		copy(out, llr)
		return out
	}
	n := len(llr)
	rows := (n + cols - 1) / cols
	padded := rows * cols
	grid := make([]float64, padded)
	copy(grid, llr)
	out := make([]float64, padded)
	k := 0
	for c := 0; c < cols; c++ {
		for r := 0; r < rows; r++ {
			out[k] = grid[r*cols+c]
			k++
		}
	}
	return out
}

// DeinterleaveLLR inverts InterleaveLLR. n is the original length.
func DeinterleaveLLR(llr []float64, cols, n int) []float64 {
	if cols <= 1 || len(llr) == 0 {
		out := make([]float64, n)
		copy(out, llr)
		return out
	}
	rows := (n + cols - 1) / cols
	padded := rows * cols
	if len(llr) < padded {
		tmp := make([]float64, padded)
		copy(tmp, llr)
		llr = tmp
	}
	grid := make([]float64, padded)
	k := 0
	for c := 0; c < cols; c++ {
		for r := 0; r < rows; r++ {
			grid[r*cols+c] = llr[k]
			k++
		}
	}
	out := make([]float64, n)
	copy(out, grid[:n])
	return out
}
