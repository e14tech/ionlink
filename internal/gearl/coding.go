package gearl

import (
	"fmt"

	"github.com/e14tech/ionlink/internal/fec"
)

// Header is the 5-byte inner header. The modem packs these fields and does
// not interpret COMP, session or seq beyond storing them.
type Header struct {
	Comp    bool
	Type    byte // DATA is 0x01
	Session byte
	Seq     byte
	Length  int
}

// Chain holds the transmit coding intermediates for one frame.
type Chain struct {
	Header      Header
	Payload     []byte
	Block       []byte
	Info        []byte
	Mother      []byte
	Scrambled   []byte
	Coded       []byte
	Interleaved []byte
	DataTones   []int
	Tones       []int
}

// motherOfCoded[i] is the mother-bit index of coded bit i.
// codedKept[m] is true when mother bit m is transmitted.
var (
	motherOfCoded [CodedBits]int
	codedKept     [MotherBits]bool
	puncturedPos  [21]int
)

func init() {
	keepG12 := [G12Bits]bool{}
	for j := 0; j < KeptG12Bits; j++ {
		pos := (j*G12Bits + MotherSteps) / KeptG12Bits
		keepG12[pos] = true
	}
	p := 0
	for pos := PunctFirst; pos <= 573; pos += PunctStep {
		puncturedPos[p] = pos
		p++
	}
	c := 0
	for step := 0; step < MotherSteps; step++ {
		base := step * 4
		motherOfCoded[c] = base + 0
		codedKept[base+0] = true
		c++
		pos1 := 2 * step
		if keepG12[pos1] {
			motherOfCoded[c] = base + 1
			codedKept[base+1] = true
			c++
		}
		pos2 := 2*step + 1
		if keepG12[pos2] {
			motherOfCoded[c] = base + 2
			codedKept[base+2] = true
			c++
		}
		motherOfCoded[c] = base + 3
		codedKept[base+3] = true
		c++
	}
}

// PuncturedPositions returns the 21 punctured g1/g2 positions.
func PuncturedPositions() []int {
	out := make([]int, len(puncturedPos))
	copy(out, puncturedPos[:])
	return out
}

func puncture(scrambled []byte) []byte {
	out := make([]byte, CodedBits)
	for i := 0; i < CodedBits; i++ {
		out[i] = scrambled[motherOfCoded[i]]
	}
	return out
}

func depuncture(coded []float64) []float64 {
	out := make([]float64, MotherBits)
	for i := 0; i < CodedBits; i++ {
		out[motherOfCoded[i]] = coded[i]
	}
	return out
}

func puncturePost(mother []float64) []float64 {
	out := make([]float64, CodedBits)
	for i := 0; i < CodedBits; i++ {
		out[i] = mother[motherOfCoded[i]]
	}
	return out
}

// Interleave applies ilv[(i*713)%1155] = coded[i].
func Interleave(coded []byte) []byte {
	out := make([]byte, CodedBits)
	for i := 0; i < CodedBits; i++ {
		out[(i*IlvS)%CodedBits] = coded[i]
	}
	return out
}

func deinterleaveSoft(ilv []float64) []float64 {
	out := make([]float64, CodedBits)
	for i := 0; i < CodedBits; i++ {
		out[i] = ilv[(i*IlvS)%CodedBits]
	}
	return out
}

func interleaveSoft(coded []float64) []float64 {
	out := make([]float64, CodedBits)
	for i := 0; i < CodedBits; i++ {
		out[(i*IlvS)%CodedBits] = coded[i]
	}
	return out
}

func bitsToSymbols(bits []byte) []int {
	tones := make([]int, DataSyms)
	for i := 0; i < DataSyms; i++ {
		v := 0
		for b := 0; b < BitsPerSym; b++ {
			v = (v << 1) | int(bits[i*BitsPerSym+b]&1)
		}
		tones[i] = grayMap(v)
	}
	return tones
}

func assembleTones(dataTones []int) []int {
	tones := make([]int, TotalSyms)
	for s := 0; s < TotalSyms; s++ {
		if syncAt[s] >= 0 {
			tones[s] = syncAt[s]
		}
	}
	for i, p := range dataPos {
		tones[p] = dataTones[i]
	}
	return tones
}

// PackBlock builds the 36-byte information block.
func PackBlock(h Header, payload []byte) ([]byte, error) {
	if h.Length < 0 || h.Length > MaxPayload {
		return nil, fmt.Errorf("payload length %d out of range 0..%d", h.Length, MaxPayload)
	}
	if len(payload) != h.Length {
		return nil, fmt.Errorf("payload length %d, want %d", len(payload), h.Length)
	}
	typ := h.Type
	if typ == 0 {
		typ = DataType
	}
	block := make([]byte, BlockBytes)
	block[0] = typ & 0x7F
	if h.Comp {
		block[0] |= 0x80
	}
	block[1] = h.Session
	block[2] = h.Seq
	block[3] = byte(h.Length & 0x3F)
	block[4] = 0
	copy(block[5:], payload)
	crc := fec.CRC32C(block[:5+h.Length])
	off := 5 + h.Length
	block[off] = byte(crc >> 24)
	block[off+1] = byte(crc >> 16)
	block[off+2] = byte(crc >> 8)
	block[off+3] = byte(crc)
	return block, nil
}

type unpackResult struct {
	header   Header
	payload  []byte
	block    []byte
	reserved bool
	ok       bool
}

func unpackBlock(block []byte) unpackResult {
	if len(block) < BlockBytes {
		return unpackResult{}
	}
	length := int(block[3] & 0x3F)
	if length > MaxPayload {
		return unpackResult{}
	}
	end := 9 + length
	if end > BlockBytes {
		return unpackResult{}
	}
	if !fec.CheckCRC32C(block[:end]) {
		return unpackResult{}
	}
	h := Header{
		Comp:    block[0]&0x80 != 0,
		Type:    block[0] & 0x7F,
		Session: block[1],
		Seq:     block[2],
		Length:  length,
	}
	reserved := h.Type != DataType || block[3]&0xC0 != 0 || block[4] != 0
	var payload []byte
	if !reserved {
		payload = cloneBytes(block[5 : 5+length])
	}
	return unpackResult{header: h, payload: payload, block: cloneBytes(block[:BlockBytes]), reserved: reserved, ok: true}
}

func unpackInfo(info []byte) unpackResult {
	if len(info) < InfoBits {
		return unpackResult{}
	}
	return unpackBlock(bitsToBytes(info[:InfoBits]))
}

// EncodeChain builds the coding chain for one gear L frame.
func EncodeChain(h Header, payload []byte) (Chain, error) {
	if h.Length == 0 {
		h.Length = len(payload)
	}
	if h.Type == 0 {
		h.Type = DataType
	}
	block, err := PackBlock(h, payload)
	if err != nil {
		return Chain{}, err
	}
	info := bytesToBits(block)
	mother := fec.ConvEncode(info)
	if len(mother) != MotherBits {
		return Chain{}, fmt.Errorf("mother bits %d, want %d", len(mother), MotherBits)
	}
	scrambled := scrambleMother(mother)
	coded := puncture(scrambled)
	ilv := Interleave(coded)
	dataTones := bitsToSymbols(ilv)
	tones := assembleTones(dataTones)
	return Chain{
		Header:      h,
		Payload:     cloneBytes(payload),
		Block:       block,
		Info:        info,
		Mother:      mother,
		Scrambled:   scrambled,
		Coded:       coded,
		Interleaved: ilv,
		DataTones:   dataTones,
		Tones:       tones,
	}, nil
}

func tonesFromBlock(block []byte) []int {
	if len(block) < BlockBytes {
		return nil
	}
	info := bytesToBits(block[:BlockBytes])
	mother := fec.ConvEncode(info)
	if len(mother) != MotherBits {
		return nil
	}
	coded := puncture(scrambleMother(mother))
	return assembleTones(bitsToSymbols(Interleave(coded)))
}
