package fskfast

import (
	"fmt"

	"github.com/e14tech/ionlink/internal/fec"
)

// chain holds the transmit coding intermediates for one payload.
type chain struct {
	Type        Type
	Payload     []byte
	CRC         []byte
	Info        []byte
	Mother      []byte
	Coded       []byte
	Interleaved []byte
	DataTones   []int
	Tones       []int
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

func interleaveSoft(coded []float64, s int) []float64 {
	n := len(coded)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[(i*s)%n] = coded[i]
	}
	return out
}

func bitsToSymbols(s *spec, bits []byte) []int {
	n := len(bits) / s.bitsPerSym
	tones := make([]int, n)
	for i := 0; i < n; i++ {
		v := getBits(bits, i*s.bitsPerSym, s.bitsPerSym)
		tones[i] = grayMap(v)
	}
	return tones
}

func assembleTones(s *spec, dataTones []int) []int {
	tones := make([]int, s.totalSyms)
	for i, t := range s.syncAt {
		if t >= 0 {
			tones[i] = t
		}
	}
	for i, p := range s.dataPos {
		tones[p] = dataTones[i]
	}
	return tones
}

func repeatMother(s *spec, mother []byte) []byte {
	if !s.partialRepeat {
		return cloneBits(mother)
	}
	out := make([]byte, s.codedBits)
	copy(out, mother)
	for j, pos := range s.repeatPos {
		out[s.motherBits+j] = mother[pos]
	}
	return out
}

func combineRepeatsSoft(s *spec, coded []float64) []float64 {
	out := make([]float64, s.motherBits)
	if !s.partialRepeat {
		copy(out, coded)
		return out
	}
	copy(out, coded[:s.motherBits])
	for j, pos := range s.repeatPos {
		out[pos] += coded[s.motherBits+j]
	}
	return out
}

func motherFromCodedSoft(s *spec, coded []float64) []float64 {
	if s.partialRepeat {
		return combineRepeatsSoft(s, coded)
	}
	out := make([]float64, s.motherBits)
	copy(out, coded)
	return out
}

func codedFromMotherPost(s *spec, post []float64) []float64 {
	out := make([]float64, s.codedBits)
	if s.partialRepeat {
		for i := 0; i < s.codedBits; i++ {
			out[i] = post[s.motherOfCoded[i]]
		}
		return out
	}
	copy(out, post)
	return out
}

func encodeChain(t Type, payload []byte) (chain, error) {
	s := specOf(t)
	if s == nil {
		return chain{}, errInvalidType(t)
	}
	if len(payload) != s.payloadBits {
		return chain{}, fmt.Errorf("%s payload length %d, want %d", t, len(payload), s.payloadBits)
	}
	if !validPayloadBits(payload) {
		return chain{}, fmt.Errorf("%s payload bits must be 0 or 1", t)
	}
	info := appendBitCRC(s, payload)
	mother := fec.ConvEncodeR12(info)
	if len(mother) != s.motherBits {
		return chain{}, fmt.Errorf("mother bits %d, want %d", len(mother), s.motherBits)
	}
	coded := repeatMother(s, mother)
	if len(coded) != s.codedBits {
		return chain{}, fmt.Errorf("coded bits %d, want %d", len(coded), s.codedBits)
	}
	ilv := interleave(coded, s.ilvS, s.codedBits)
	dataTones := bitsToSymbols(s, ilv)
	tones := assembleTones(s, dataTones)
	return chain{
		Type:        t,
		Payload:     cloneBits(payload),
		CRC:         cloneBits(info[s.payloadBits:]),
		Info:        info,
		Mother:      mother,
		Coded:       coded,
		Interleaved: ilv,
		DataTones:   dataTones,
		Tones:       tones,
	}, nil
}

func viterbiInfo(s *spec, softCoded []float64) []byte {
	deilv := deinterleaveSoft(softCoded, s.ilvS)
	mother := motherFromCodedSoft(s, deilv)
	return fec.ConvDecodeR12(mother, s.infoBits)
}

func payloadFromInfo(s *spec, info []byte) []byte {
	return cloneBits(info[:s.payloadBits])
}

func reencodeConsistent(s *spec, payload, info []byte) bool {
	if !checkBitCRC(s, info) {
		return false
	}
	if !bitsEqual(payload, info[:s.payloadBits]) {
		return false
	}
	want := appendBitCRC(s, payload)
	return bitsEqual(want, info)
}

func tonesFromPayload(t Type, payload []byte) []int {
	ch, err := encodeChain(t, payload)
	if err != nil {
		return nil
	}
	return ch.Tones
}
