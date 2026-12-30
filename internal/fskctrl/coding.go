package fskctrl

import (
	"fmt"

	"github.com/e14tech/ionlink/internal/fec"
)

// Chain holds the transmit coding intermediates for one payload.
type Chain struct {
	Length      Length
	Payload     []byte
	CRC         []byte
	Info        []byte
	Mother      []byte
	Repeated    []byte
	Interleaved []byte
	DataTones   []int
	Tones       []int
}

func repeatMother(mother []byte, repeats int) []byte {
	out := make([]byte, 0, len(mother)*repeats)
	for r := 0; r < repeats; r++ {
		out = append(out, mother...)
	}
	return out
}

// Interleave applies ilv[(i*S)%N] = coded[i].
func Interleave(coded []byte, s int) []byte {
	n := len(coded)
	out := make([]byte, n)
	for i := 0; i < n; i++ {
		out[(i*s)%n] = coded[i]
	}
	return out
}

// Deinterleave inverts Interleave.
func Deinterleave(ilv []byte, s int) []byte {
	n := len(ilv)
	out := make([]byte, n)
	for i := 0; i < n; i++ {
		out[i] = ilv[(i*s)%n]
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

func bitsToSymbols(bits []byte) []int {
	n := len(bits) / 4
	tones := make([]int, n)
	for i := 0; i < n; i++ {
		v := getBits(bits, i*4, 4)
		tones[i] = grayMap(v)
	}
	return tones
}

func assembleTones(length Length, dataTones []int) []int {
	total := length.TotalSyms()
	tones := make([]int, total)
	for _, g := range syncGroups(length) {
		copy(tones[g.pos:], g.tones)
	}
	pos := dataPositions(length)
	for i, p := range pos {
		tones[p] = dataTones[i]
	}
	return tones
}

// EncodeChain builds the coding chain for a short or long payload.
func EncodeChain(length Length, payload []byte) (Chain, error) {
	if len(payload) != length.PayloadBits() {
		return Chain{}, fmt.Errorf("%s payload length %d, want %d", length, len(payload), length.PayloadBits())
	}
	var info []byte
	var crcBits []byte
	if length == LengthLong {
		info = appendBitCRC24(payload)
		crcBits = info[LongPayloadBits:]
	} else {
		info = appendBitCRC16(payload)
		crcBits = info[ShortPayloadBits:]
	}
	var mother []byte
	if length == LengthLong {
		mother = fec.ConvEncodeR12(info)
	} else {
		mother = fec.ConvEncode(info)
	}
	if len(mother) != length.MotherBits() {
		return Chain{}, fmt.Errorf("mother bits %d, want %d", len(mother), length.MotherBits())
	}
	repeated := repeatMother(mother, length.Repeats())
	ilv := Interleave(repeated, length.IlvS())
	dataTones := bitsToSymbols(ilv)
	tones := assembleTones(length, dataTones)
	return Chain{
		Length:      length,
		Payload:     cloneBits(payload),
		CRC:         cloneBits(crcBits),
		Info:        info,
		Mother:      mother,
		Repeated:    repeated,
		Interleaved: ilv,
		DataTones:   dataTones,
		Tones:       tones,
	}, nil
}

func combineRepeats(soft []float64, mother, repeats int) []float64 {
	out := make([]float64, mother)
	for r := 0; r < repeats; r++ {
		off := r * mother
		for i := 0; i < mother; i++ {
			out[i] += soft[off+i]
		}
	}
	return out
}

func decodeSoft(length Length, softCoded []float64) ([]byte, error) {
	if len(softCoded) != length.CodedBits() {
		return nil, fmt.Errorf("coded soft length %d, want %d", len(softCoded), length.CodedBits())
	}
	deilv := deinterleaveSoft(softCoded, length.IlvS())
	combined := combineRepeats(deilv, length.MotherBits(), length.Repeats())
	var info []byte
	if length == LengthLong {
		info = fec.ConvDecodeR12(combined, length.InfoBits())
		if !checkBitCRC24(info) {
			return nil, fmt.Errorf("CRC-24 mismatch")
		}
		return cloneBits(info[:LongPayloadBits]), nil
	}
	info = fec.ConvDecode(combined, length.InfoBits())
	if !checkBitCRC16(info) {
		return nil, fmt.Errorf("CRC-16 mismatch")
	}
	return cloneBits(info[:ShortPayloadBits]), nil
}
