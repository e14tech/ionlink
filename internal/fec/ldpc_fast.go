package fec

import "math"

// edgeTables is a read-only flattening of the Tanner graph. Edges are numbered
// in checkEdges order. Variable-node lists keep varEdges order so APP sums
// add the same messages in the same order as decodeRef.
type edgeTables struct {
	start []int32 // first edge of each check; start[M] is the edge count
	varOf []int32 // variable index of each edge
	vs    []int32 // first entry of each variable in ve; vs[N] is len(ve)
	ve    []int32 // edge numbers incident on each variable, varEdges order
}

func newEdgeTables(c *Code) *edgeTables {
	f := &edgeTables{}
	idx := make([]map[int]int32, c.M)
	for i := 0; i < c.M; i++ {
		f.start = append(f.start, int32(len(f.varOf)))
		idx[i] = map[int]int32{}
		for _, v := range c.checkEdges[i] {
			idx[i][v] = int32(len(f.varOf))
			f.varOf = append(f.varOf, int32(v))
		}
	}
	f.start = append(f.start, int32(len(f.varOf)))
	for v := 0; v < c.N; v++ {
		f.vs = append(f.vs, int32(len(f.ve)))
		for _, chk := range c.varEdges[v] {
			f.ve = append(f.ve, idx[chk][v])
		}
	}
	f.vs = append(f.vs, int32(len(f.ve)))
	return f
}

func (c *Code) edgeTables() *edgeTables {
	c.tablesOnce.Do(func() {
		c.tables = newEdgeTables(c)
	})
	return c.tables
}

// decodeFast is the normalized min-sum decoder used by Decode. Check nodes
// take the two smallest absolute messages and the sign parity once per check.
// Scratch slices are allocated per call.
func (c *Code) decodeFast(llr []float64, maxIter int) ([]byte, bool) {
	if maxIter <= 0 {
		maxIter = 40
	}
	f := c.edgeTables()
	ne := len(f.varOf)
	cv := make([]float64, ne)
	vc := make([]float64, ne)
	for e, v := range f.varOf {
		vc[e] = llr[v]
	}
	hard := make([]byte, c.N)
	const alpha = 0.80
	for iter := 0; iter < maxIter; iter++ {
		for i := 0; i < c.M; i++ {
			a, b := f.start[i], f.start[i+1]
			row, out := vc[a:b], cv[a:b]
			min1, min2, at, neg := math.MaxFloat64, math.MaxFloat64, -1, 0
			for e, v := range row {
				if v < 0 {
					neg++
				}
				m := math.Abs(v)
				if m < min1 {
					min2, min1, at = min1, m, e
				} else if m < min2 {
					min2 = m
				}
			}
			for e, v := range row {
				m := min1
				if e == at {
					m = min2
				}
				if m == math.MaxFloat64 {
					m = 0
				}
				k := neg
				if v < 0 {
					k--
				}
				s := 1.0
				if k&1 == 1 {
					s = -1.0
				}
				out[e] = s * alpha * m
			}
		}
		for v := 0; v < c.N; v++ {
			es := f.ve[f.vs[v]:f.vs[v+1]]
			sum := llr[v]
			for _, e := range es {
				sum += cv[e]
			}
			if sum < 0 {
				hard[v] = 1
			} else {
				hard[v] = 0
			}
			for _, e := range es {
				vc[e] = sum - cv[e]
			}
		}
		ok := true
		for i := 0; i < c.M && ok; i++ {
			var s byte
			for _, v := range f.varOf[f.start[i]:f.start[i+1]] {
				s ^= hard[v]
			}
			ok = s == 0
		}
		if ok {
			return append([]byte(nil), hard[:c.K]...), true
		}
	}
	return append([]byte(nil), hard[:c.K]...), c.syndromeOK(hard)
}
