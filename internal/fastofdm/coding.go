package fastofdm

import (
	"fmt"
	"math"

	"github.com/e14tech/ionlink/internal/fec"
)

type chain struct {
	Type        Type
	Payload     []byte
	Info        []byte
	Mother      []byte
	Interleaved []byte
	Filled      []byte
	SC          [][]complex128
}

func interleave(coded []byte, s, n int) []byte {
	out := make([]byte, n)
	for i := 0; i < n; i++ {
		out[(i*s)%n] = coded[i]
	}
	return out
}

func deinterleaveSoft(ilv []float64, s int) []float64 {
	n := len(ilv)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = ilv[(i*s)%n]
	}
	return out
}

func fillRepeats(ilv []byte, extra int) []byte {
	out := make([]byte, len(ilv)+extra)
	copy(out, ilv)
	for i := 0; i < extra; i++ {
		out[len(ilv)+i] = ilv[i]
	}
	return out
}

func combineRepeatLLR(soft []float64, mother, extra int) []float64 {
	out := make([]float64, mother)
	copy(out, soft[:mother])
	for i := 0; i < extra; i++ {
		out[i] += soft[mother+i]
	}
	return out
}

func mapBPSK(bit byte) complex128 {
	if bit&1 == 0 {
		return 1
	}
	return -1
}

func mapQPSK(b0, b1 byte) complex128 {
	re := 1.0
	im := 1.0
	if b0&1 != 0 {
		re = -1
	}
	if b1&1 != 0 {
		im = -1
	}
	s := math.Sqrt2 / 2
	return complex(re*s, im*s)
}

func bitsToSC(s *spec, bits []byte) [][]complex128 {
	out := make([][]complex128, s.dataSyms)
	pos := 0
	for d := 0; d < s.dataSyms; d++ {
		row := make([]complex128, nBins)
		for k := 0; k < nBins; k++ {
			if s.bitsPerSym == 1 {
				row[k] = mapBPSK(bits[pos])
				pos++
			} else {
				row[k] = mapQPSK(bits[pos], bits[pos+1])
				pos += 2
			}
		}
		out[d] = row
	}
	return out
}

func encodeChain(t Type, payload []byte) (chain, error) {
	s := specOf(t)
	if s == nil {
		return chain{}, errInvalidType(t)
	}
	if len(payload) != shortPayloadBits {
		return chain{}, fmt.Errorf("%s payload length %d, want %d", t, len(payload), shortPayloadBits)
	}
	if !validPayloadBits(payload) {
		return chain{}, fmt.Errorf("%s payload bits must be 0 or 1", t)
	}
	info := appendBitCRC(payload)
	mother := fec.ConvEncodeR12(info)
	if len(mother) != motherBits {
		return chain{}, fmt.Errorf("mother bits %d, want %d", len(mother), motherBits)
	}
	ilv := interleave(mother, ilvS, ilvN)
	filled := fillRepeats(ilv, s.repeatBits)
	if len(filled) != s.positions*s.bitsPerSym {
		return chain{}, fmt.Errorf("filled bits %d, want %d", len(filled), s.positions*s.bitsPerSym)
	}
	return chain{
		Type:        t,
		Payload:     cloneBits(payload),
		Info:        info,
		Mother:      mother,
		Interleaved: ilv,
		Filled:      filled,
		SC:          bitsToSC(s, filled),
	}, nil
}

func viterbiInfo(softFilled []float64, extra int) []byte {
	comb := combineRepeatLLR(softFilled, ilvN, extra)
	deilv := deinterleaveSoft(comb, ilvS)
	return fec.ConvDecodeR12(deilv, infoBits)
}

func payloadFromInfo(info []byte) []byte {
	return cloneBits(info[:shortPayloadBits])
}

func reencodeConsistent(payload, info []byte) bool {
	if !checkBitCRC(info) {
		return false
	}
	if !bitsEqual(payload, info[:shortPayloadBits]) {
		return false
	}
	want := appendBitCRC(payload)
	return bitsEqual(want, info)
}
