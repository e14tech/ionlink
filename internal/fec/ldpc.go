package fec

import (
	"math"
	"sync"
)

// Code is a systematic quasi-cyclic LDPC code with mother rate 1/2.
type Code struct {
	N      int // mother codeword length
	K      int // information bits
	M      int // parity bits
	Z      int // lifting size
	MB     int // base rows
	NB     int // base cols
	shifts [][]int
	// Tanner graph
	checkEdges [][]int // check -> variable indices
	varEdges   [][]int // variable -> check indices
	// Flat edge tables for the fast decoder. Built once, then read-only.
	tablesOnce sync.Once
	tables     *edgeTables
}

var (
	codeOnce sync.Once
	code576  *Code
	code1152 *Code
)

// ShortCode returns the N=576 mother code (500 Hz / short blocks).
func ShortCode() *Code {
	initCodes()
	return code576
}

// LongCode returns the N=1152 mother code (2300 Hz blocks).
func LongCode() *Code {
	initCodes()
	return code1152
}

// CodeForN returns the mother code for N=576 or N=1152.
func CodeForN(n int) *Code {
	if n == 1152 {
		return LongCode()
	}
	return ShortCode()
}

func initCodes() {
	codeOnce.Do(func() {
		code576 = newQC(24, 12, 24)
		code1152 = newQC(48, 12, 24)
	})
}

func newQC(z, mb, nb int) *Code {
	c := &Code{
		N:      nb * z,
		K:      (nb - mb) * z,
		M:      mb * z,
		Z:      z,
		MB:     mb,
		NB:     nb,
		shifts: make([][]int, mb),
	}
	for i := 0; i < mb; i++ {
		c.shifts[i] = make([]int, nb)
		for j := 0; j < nb; j++ {
			c.shifts[i][j] = -1
		}
	}
	kb := nb - mb // 12 information base columns
	// Dual-diagonal parity: identity circulants. H_p is triangular and
	// full rank, so every information vector has a unique parity solution.
	for i := 0; i < mb; i++ {
		c.shifts[i][kb+i] = 0
		if i > 0 {
			c.shifts[i][kb+i-1] = 0
		}
	}

	// Place weight-3 information columns with 4-cycle avoidance.
	for j := 0; j < kb; j++ {
		placed := 0
		for attempt := 0; attempt < z*mb && placed < 3; attempt++ {
			row := (j*3 + placed*5 + attempt) % mb
			if c.shifts[row][j] >= 0 {
				continue
			}
			shift := (j*7 + placed*11 + attempt*3 + row*5) % z
			if c.creates4Cycle(row, j, shift) {
				continue
			}
			c.shifts[row][j] = shift
			placed++
		}
		// Fallback: fill remaining edges even if a 4-cycle appears.
		for row := 0; placed < 3 && row < mb; row++ {
			if c.shifts[row][j] >= 0 {
				continue
			}
			c.shifts[row][j] = (j + row) % z
			placed++
		}
	}
	c.buildGraph()
	return c
}

func (c *Code) creates4Cycle(row, col, shift int) bool {
	z := c.Z
	for r := 0; r < c.MB; r++ {
		if r == row || c.shifts[r][col] < 0 {
			continue
		}
		for j := 0; j < c.NB; j++ {
			if j == col || c.shifts[row][j] < 0 || c.shifts[r][j] < 0 {
				continue
			}
			d1 := (shift - c.shifts[row][j] + z) % z
			d2 := (c.shifts[r][col] - c.shifts[r][j] + z) % z
			if d1 == d2 {
				return true
			}
		}
	}
	return false
}

func (c *Code) buildGraph() {
	c.checkEdges = make([][]int, c.M)
	c.varEdges = make([][]int, c.N)
	for i := 0; i < c.MB; i++ {
		for j := 0; j < c.NB; j++ {
			s := c.shifts[i][j]
			if s < 0 {
				continue
			}
			for r := 0; r < c.Z; r++ {
				check := i*c.Z + r
				variable := j*c.Z + (r+s)%c.Z
				c.checkEdges[check] = append(c.checkEdges[check], variable)
				c.varEdges[variable] = append(c.varEdges[variable], check)
			}
		}
	}
}

// Encode maps K information bits to a mother codeword of length N.
func (c *Code) Encode(info []byte) []byte {
	if len(info) != c.K {
		panic("fec.Encode: information length mismatch")
	}
	u := make([]byte, c.K)
	for i := 0; i < c.K; i++ {
		u[i] = info[i] & 1
	}
	p := c.solveParityGE(u)
	cw := make([]byte, c.N)
	copy(cw, u)
	copy(cw[c.K:], p)
	return cw
}

func (c *Code) solveParityGE(u []byte) []byte {
	m := c.M
	// Build augmented matrix [H_p | s] over GF(2), packed in bits.
	// H_p is M x M.
	words := (m + 1 + 63) / 64
	rows := make([][]uint64, m)
	for i := 0; i < m; i++ {
		rows[i] = make([]uint64, words)
	}
	// Fill H_p from parity columns and RHS from H_u * u.
	kb := c.NB - c.MB
	for i := 0; i < c.MB; i++ {
		for r := 0; r < c.Z; r++ {
			row := i*c.Z + r
			var rhs byte
			for j := 0; j < kb; j++ {
				s := c.shifts[i][j]
				if s < 0 {
					continue
				}
				rhs ^= u[j*c.Z+(r+s)%c.Z]
			}
			for j := kb; j < c.NB; j++ {
				s := c.shifts[i][j]
				if s < 0 {
					continue
				}
				col := (j-kb)*c.Z + (r+s)%c.Z
				rows[row][col/64] |= 1 << (uint(col) % 64)
			}
			if rhs&1 != 0 {
				rows[row][m/64] |= 1 << (uint(m) % 64)
			}
		}
	}
	// Gaussian elimination with partial pivoting.
	rank := 0
	pivotCol := make([]int, m)
	for i := range pivotCol {
		pivotCol[i] = -1
	}
	col := 0
	for col < m && rank < m {
		piv := -1
		for r := rank; r < m; r++ {
			if (rows[r][col/64]>>(uint(col)%64))&1 != 0 {
				piv = r
				break
			}
		}
		if piv < 0 {
			col++
			continue
		}
		rows[rank], rows[piv] = rows[piv], rows[rank]
		for r := 0; r < m; r++ {
			if r == rank {
				continue
			}
			if (rows[r][col/64]>>(uint(col)%64))&1 != 0 {
				for w := 0; w < words; w++ {
					rows[r][w] ^= rows[rank][w]
				}
			}
		}
		pivotCol[rank] = col
		rank++
		col++
	}
	p := make([]byte, m)
	// Free variables stay 0; back-substitute pivots.
	for r := rank - 1; r >= 0; r-- {
		pc := pivotCol[r]
		if pc < 0 {
			continue
		}
		var v byte
		if (rows[r][m/64]>>(uint(m)%64))&1 != 0 {
			v = 1
		}
		// subtract known later variables (already reduced, so only this pivot remains
		// if we did full elimination — we did full Gauss-Jordan).
		p[pc] = v
	}
	return p
}

// Puncture returns the transmitted bits for rate 1/2 (all N bits) or rate 3/4
// (K information bits plus the first M/3 parity bits). Equivalent to RV0.
func (c *Code) Puncture(cw []byte, rate34 bool) []byte {
	return c.PunctureRV(cw, rate34, 0)
}

// PunctureRV returns the transmitted bits for redundancy version rv (0–3).
// Rate 1/2 sends the full mother codeword for every RV (Chase combining).
// Rate 3/4 sends TxLen bits selected so RV0+RV1 cover the whole mother word.
func (c *Code) PunctureRV(cw []byte, rate34 bool, rv int) []byte {
	idx := c.RVIndex(rate34, rv)
	out := make([]byte, len(idx))
	for i, p := range idx {
		out[i] = cw[p]
	}
	return out
}

// RVIndex maps each transmitted bit of redundancy version rv onto a mother index.
func (c *Code) RVIndex(rate34 bool, rv int) []int {
	rv &= 3
	if !rate34 {
		idx := make([]int, c.N)
		for i := range idx {
			idx[i] = i
		}
		return idx
	}
	txLen := c.K + c.M/3
	idx := make([]int, txLen)
	part := c.M / 3
	switch rv {
	case 0:
		// systematic + first third of parity
		for i := 0; i < c.K; i++ {
			idx[i] = i
		}
		for i := 0; i < part; i++ {
			idx[c.K+i] = c.K + i
		}
	case 1:
		// remaining parity + prefix of systematic
		rem := c.M - part
		for i := 0; i < rem; i++ {
			idx[i] = c.K + part + i
		}
		for i := 0; i < txLen-rem; i++ {
			idx[rem+i] = i
		}
	case 2:
		// all parity + prefix of systematic
		for i := 0; i < c.M; i++ {
			idx[i] = c.K + i
		}
		for i := 0; i < txLen-c.M; i++ {
			idx[c.M+i] = i
		}
	default: // RV3
		for i := 0; i < c.K; i++ {
			idx[i] = i
		}
		for i := 0; i < part; i++ {
			idx[c.K+i] = c.K + part + i
		}
	}
	return idx
}

// MapRVLLR places transmitted LLRs of one RV onto a mother-length vector.
// Positions not carried by this RV stay 0 (erasure). Repeated mother indices
// accumulate.
func (c *Code) MapRVLLR(txLLR []float64, rate34 bool, rv int) []float64 {
	mother := make([]float64, c.N)
	idx := c.RVIndex(rate34, rv)
	n := len(idx)
	if len(txLLR) < n {
		n = len(txLLR)
	}
	for i := 0; i < n; i++ {
		mother[idx[i]] += txLLR[i]
	}
	return mother
}

// DepunctureLLR expands received LLRs to mother length N. Punctured bits get LLR 0.
// Equivalent to MapRVLLR(..., rv=0).
func (c *Code) DepunctureLLR(llr []float64, rate34 bool) []float64 {
	return c.MapRVLLR(llr, rate34, 0)
}

// Decode runs a normalized min-sum decoder. llr length must be N (use DepunctureLLR).
// Positive LLR means bit 0. Returns information bits and whether all checks passed.
func (c *Code) Decode(llr []float64, maxIter int) (info []byte, ok bool) {
	if maxIter <= 0 {
		maxIter = 40
	}
	return c.decodeFast(llr, maxIter)
}

// decodeRef is the original per-call decoder, kept as a bit-identical reference.
func (c *Code) decodeRef(llr []float64, maxIter int) (info []byte, ok bool) {
	if maxIter <= 0 {
		maxIter = 40
	}
	n := c.N
	// Edge messages: for each check, a message per connected variable, same order as checkEdges.
	msgCV := make([][]float64, c.M) // check to var
	msgVC := make([][]float64, c.M) // var to check
	for i := 0; i < c.M; i++ {
		d := len(c.checkEdges[i])
		msgCV[i] = make([]float64, d)
		msgVC[i] = make([]float64, d)
		for e, v := range c.checkEdges[i] {
			msgVC[i][e] = llr[v]
		}
	}
	// Map (check, var) -> edge index
	edgeIndex := make([]map[int]int, c.M)
	for i := 0; i < c.M; i++ {
		edgeIndex[i] = make(map[int]int, len(c.checkEdges[i]))
		for e, v := range c.checkEdges[i] {
			edgeIndex[i][v] = e
		}
	}
	app := make([]float64, n)
	hard := make([]byte, n)
	const alpha = 0.80

	for iter := 0; iter < maxIter; iter++ {
		// Check node update (normalized min-sum).
		for i := 0; i < c.M; i++ {
			edges := c.checkEdges[i]
			d := len(edges)
			for e := 0; e < d; e++ {
				sign := 1.0
				min1 := math.MaxFloat64
				for e2 := 0; e2 < d; e2++ {
					if e2 == e {
						continue
					}
					v := msgVC[i][e2]
					if v < 0 {
						sign = -sign
					}
					a := math.Abs(v)
					if a < min1 {
						min1 = a
					}
				}
				if min1 == math.MaxFloat64 {
					min1 = 0
				}
				msgCV[i][e] = sign * alpha * min1
			}
		}
		// Variable node update + APP.
		for v := 0; v < n; v++ {
			sum := llr[v]
			for _, chk := range c.varEdges[v] {
				e := edgeIndex[chk][v]
				sum += msgCV[chk][e]
			}
			app[v] = sum
			if sum < 0 {
				hard[v] = 1
			} else {
				hard[v] = 0
			}
			for _, chk := range c.varEdges[v] {
				e := edgeIndex[chk][v]
				msgVC[chk][e] = sum - msgCV[chk][e]
			}
		}
		if c.syndromeOK(hard) {
			info = make([]byte, c.K)
			copy(info, hard[:c.K])
			return info, true
		}
	}
	info = make([]byte, c.K)
	copy(info, hard[:c.K])
	return info, c.syndromeOK(hard)
}

func (c *Code) syndromeOK(cw []byte) bool {
	for i := 0; i < c.M; i++ {
		var s byte
		for _, v := range c.checkEdges[i] {
			s ^= cw[v] & 1
		}
		if s != 0 {
			return false
		}
	}
	return true
}

// SyndromeOK reports whether cw (length N) satisfies all parity checks.
func (c *Code) SyndromeOK(cw []byte) bool {
	return c.syndromeOK(cw)
}

// BaseShifts returns a copy of the QC base matrix. Entry -1 means no edge;
// otherwise the value is the circulant right-shift in 0..Z-1.
func (c *Code) BaseShifts() [][]int {
	out := make([][]int, len(c.shifts))
	for i := range c.shifts {
		out[i] = append([]int(nil), c.shifts[i]...)
	}
	return out
}

// TxLen returns the transmitted length for the given rate.
func (c *Code) TxLen(rate34 bool) int {
	if rate34 {
		return c.K + c.M/3
	}
	return c.N
}
