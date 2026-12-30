// Gear L data frame (wire code 0) for IonLink v0.7.0. These helpers do not
// integrate with the engine or ARQ.
package phy

import (
	"fmt"

	"github.com/e14tech/ionlink/internal/fec"
)

const (
	gearLSampleRate = 12000
	gearLSymSamp    = 768 // 64 ms
	gearLNTones     = 32
	gearLBitsPerSym = 5
	gearLToneLoHz   = 1250.0
	gearLToneSpace  = 15.625
	gearLRampSamp   = 48                        // 4 ms raised-cosine frequency ramp
	gearLFadeSamp   = 24                        // 2 ms raised-cosine amplitude fade
	gearLPeakAmp    = 0.20 * 1.4142135623730951 // 0.20 * sqrt(2)

	gearLHeaderBytes  = 5
	GearLMaxPayload   = 27
	gearLCRCBytes     = 4
	gearLBlockBytes   = 36
	gearLInfoBits     = gearLBlockBytes * 8 // 288
	gearLConvTailBits = 6
	gearLMotherSteps  = gearLInfoBits + gearLConvTailBits // 294
	gearLMotherBits   = gearLMotherSteps * 4              // 1176
	gearLG12Bits      = gearLMotherSteps * 2              // 588
	gearLKeptG12Bits  = 567
	gearLCodedBits    = 1155
	gearLIlvS         = 713
	gearLPunctStep    = 28
	gearLPunctFirst   = 13

	gearLDataSyms  = 231
	gearLSyncSyms  = 58
	gearLTotalSyms = 289
	GearLSamples   = gearLTotalSyms * gearLSymSamp // 221952

	GearLDataType = 0x01

	gearLSearchCFOMin = -60.0
	gearLSearchCFOMax = 60.0

	GearLIdleThreshold = 0.058
)

// ToneHz returns the centre frequency of tone k (0..31), optionally shifted by cfoHz.
func gearLToneHz(k int, cfoHz float64) float64 { return mfskToneHz(mfskGearL, k, cfoHz) }

var (
	gearLSyncGroupPos  = [5]int{0, 66, 139, 212, 278}
	gearLSyncGroupLen  = [5]int{12, 12, 12, 11, 11}
	gearLSyncToneTable = [gearLSyncSyms]int{
		10, 25, 9, 1, 13, 22, 7, 28, 16, 29, 2, 21,
		31, 10, 4, 15, 2, 0, 17, 31, 27, 10, 18, 23,
		23, 15, 7, 1, 22, 8, 11, 30, 2, 30, 16, 24,
		28, 22, 11, 17, 30, 6, 1, 13, 9, 27, 21,
		8, 31, 0, 25, 16, 0, 23, 20, 15, 5, 12,
	}

	// dataPos[i] is the symbol index of data position i. Filled once at init.
	gearLDataPos [gearLDataSyms]int
	// syncAt[s] is the expected sync tone at symbol s, or -1 for a data symbol.
	gearLSyncAt [gearLTotalSyms]int
)

func init() {
	for s := 0; s < gearLTotalSyms; s++ {
		gearLSyncAt[s] = -1
	}
	i := 0
	for g := 0; g < 5; g++ {
		for k := 0; k < gearLSyncGroupLen[g]; k++ {
			gearLSyncAt[gearLSyncGroupPos[g]+k] = gearLSyncToneTable[i]
			i++
		}
	}
	n := 0
	for s := 0; s < gearLTotalSyms; s++ {
		if gearLSyncAt[s] < 0 {
			gearLDataPos[n] = s
			n++
		}
	}
}

// SyncTones returns the 58 transmitted sync tone indices in frame order.
func gearLSyncTones() []int {
	out := make([]int, gearLSyncSyms)
	copy(out, gearLSyncToneTable[:])
	return out
}

// DataPositions returns the 231 data symbol indices in frame order.
func gearLDataPositions() []int {
	out := make([]int, gearLDataSyms)
	copy(out, gearLDataPos[:])
	return out
}

func gearLBytesToBits(b []byte) []byte {
	out := make([]byte, len(b)*8)
	for i, v := range b {
		for k := 0; k < 8; k++ {
			out[i*8+k] = (v >> (7 - k)) & 1
		}
	}
	return out
}

func gearLBitsToBytes(bits []byte) []byte {
	n := (len(bits) + 7) / 8
	out := make([]byte, n)
	for i, bit := range bits {
		if bit&1 != 0 {
			out[i/8] |= 1 << (7 - uint(i%8))
		}
	}
	return out
}

func gearLGrayMap(v int) int { return mfskGrayMap(v) }

func gearLCloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func gearLBytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Header is the 5-byte inner header. The modem packs these fields and does
// not interpret COMP, session or seq beyond storing them.
type GearLHeader struct {
	Comp    bool
	Type    byte // DATA is 0x01
	Session byte
	Seq     byte
	Length  int
}

// Chain holds the transmit coding intermediates for one frame.
type gearLChain struct {
	Header      GearLHeader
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
	gearLMotherOfCoded [gearLCodedBits]int
	gearLCodedKept     [gearLMotherBits]bool
	gearLPuncturedPos  [21]int
)

func init() {
	keepG12 := [gearLG12Bits]bool{}
	for j := 0; j < gearLKeptG12Bits; j++ {
		pos := (j*gearLG12Bits + gearLMotherSteps) / gearLKeptG12Bits
		keepG12[pos] = true
	}
	p := 0
	for pos := gearLPunctFirst; pos <= 573; pos += gearLPunctStep {
		gearLPuncturedPos[p] = pos
		p++
	}
	c := 0
	for step := 0; step < gearLMotherSteps; step++ {
		base := step * 4
		gearLMotherOfCoded[c] = base + 0
		gearLCodedKept[base+0] = true
		c++
		pos1 := 2 * step
		if keepG12[pos1] {
			gearLMotherOfCoded[c] = base + 1
			gearLCodedKept[base+1] = true
			c++
		}
		pos2 := 2*step + 1
		if keepG12[pos2] {
			gearLMotherOfCoded[c] = base + 2
			gearLCodedKept[base+2] = true
			c++
		}
		gearLMotherOfCoded[c] = base + 3
		gearLCodedKept[base+3] = true
		c++
	}
}

// PuncturedPositions returns the 21 punctured g1/g2 positions.
func gearLPuncturedPositions() []int {
	out := make([]int, len(gearLPuncturedPos))
	copy(out, gearLPuncturedPos[:])
	return out
}

func gearLPuncture(scrambled []byte) []byte {
	out := make([]byte, gearLCodedBits)
	for i := 0; i < gearLCodedBits; i++ {
		out[i] = scrambled[gearLMotherOfCoded[i]]
	}
	return out
}

func gearLDepuncture(coded []float64) []float64 {
	out := make([]float64, gearLMotherBits)
	for i := 0; i < gearLCodedBits; i++ {
		out[gearLMotherOfCoded[i]] = coded[i]
	}
	return out
}

func gearLPuncturePost(mother []float64) []float64 {
	out := make([]float64, gearLCodedBits)
	for i := 0; i < gearLCodedBits; i++ {
		out[i] = mother[gearLMotherOfCoded[i]]
	}
	return out
}

// Interleave applies ilv[(i*713)%1155] = coded[i].
func gearLInterleave(coded []byte) []byte {
	out := make([]byte, gearLCodedBits)
	for i := 0; i < gearLCodedBits; i++ {
		out[(i*gearLIlvS)%gearLCodedBits] = coded[i]
	}
	return out
}

func gearLDeinterleaveSoft(ilv []float64) []float64 {
	out := make([]float64, gearLCodedBits)
	for i := 0; i < gearLCodedBits; i++ {
		out[i] = ilv[(i*gearLIlvS)%gearLCodedBits]
	}
	return out
}

func gearLInterleaveSoft(coded []float64) []float64 {
	out := make([]float64, gearLCodedBits)
	for i := 0; i < gearLCodedBits; i++ {
		out[(i*gearLIlvS)%gearLCodedBits] = coded[i]
	}
	return out
}

func gearLBitsToSymbols(bits []byte) []int {
	tones := make([]int, gearLDataSyms)
	for i := 0; i < gearLDataSyms; i++ {
		v := 0
		for b := 0; b < gearLBitsPerSym; b++ {
			v = (v << 1) | int(bits[i*gearLBitsPerSym+b]&1)
		}
		tones[i] = gearLGrayMap(v)
	}
	return tones
}

func gearLAssembleTones(dataTones []int) []int {
	tones := make([]int, gearLTotalSyms)
	for s := 0; s < gearLTotalSyms; s++ {
		if gearLSyncAt[s] >= 0 {
			tones[s] = gearLSyncAt[s]
		}
	}
	for i, p := range gearLDataPos {
		tones[p] = dataTones[i]
	}
	return tones
}

// PackBlock builds the 36-byte information block.
func gearLPackBlock(h GearLHeader, payload []byte) ([]byte, error) {
	if h.Length < 0 || h.Length > GearLMaxPayload {
		return nil, fmt.Errorf("payload length %d out of range 0..%d", h.Length, GearLMaxPayload)
	}
	if len(payload) != h.Length {
		return nil, fmt.Errorf("payload length %d, want %d", len(payload), h.Length)
	}
	typ := h.Type
	if typ == 0 {
		typ = GearLDataType
	}
	block := make([]byte, gearLBlockBytes)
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

type gearLUnpackResult struct {
	header   GearLHeader
	payload  []byte
	block    []byte
	reserved bool
	ok       bool
}

func gearLUnpackBlock(block []byte) gearLUnpackResult {
	if len(block) < gearLBlockBytes {
		return gearLUnpackResult{}
	}
	length := int(block[3] & 0x3F)
	if length > GearLMaxPayload {
		return gearLUnpackResult{}
	}
	end := 9 + length
	if end > gearLBlockBytes {
		return gearLUnpackResult{}
	}
	if !fec.CheckCRC32C(block[:end]) {
		return gearLUnpackResult{}
	}
	h := GearLHeader{
		Comp:    block[0]&0x80 != 0,
		Type:    block[0] & 0x7F,
		Session: block[1],
		Seq:     block[2],
		Length:  length,
	}
	reserved := h.Type != GearLDataType || block[3]&0xC0 != 0 || block[4] != 0
	var payload []byte
	if !reserved {
		payload = gearLCloneBytes(block[5 : 5+length])
	}
	return gearLUnpackResult{header: h, payload: payload, block: gearLCloneBytes(block[:gearLBlockBytes]), reserved: reserved, ok: true}
}

func gearLUnpackInfo(info []byte) gearLUnpackResult {
	if len(info) < gearLInfoBits {
		return gearLUnpackResult{}
	}
	return gearLUnpackBlock(gearLBitsToBytes(info[:gearLInfoBits]))
}

// EncodeChain builds the coding chain for one gear L frame.
func gearLEncodeChain(h GearLHeader, payload []byte) (gearLChain, error) {
	if h.Length == 0 {
		h.Length = len(payload)
	}
	if h.Type == 0 {
		h.Type = GearLDataType
	}
	block, err := gearLPackBlock(h, payload)
	if err != nil {
		return gearLChain{}, err
	}
	info := gearLBytesToBits(block)
	mother := fec.ConvEncode(info)
	if len(mother) != gearLMotherBits {
		return gearLChain{}, fmt.Errorf("mother bits %d, want %d", len(mother), gearLMotherBits)
	}
	scrambled := gearLScrambleMother(mother)
	coded := gearLPuncture(scrambled)
	ilv := gearLInterleave(coded)
	dataTones := gearLBitsToSymbols(ilv)
	tones := gearLAssembleTones(dataTones)
	return gearLChain{
		Header:      h,
		Payload:     gearLCloneBytes(payload),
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

func gearLTonesFromBlock(block []byte) []int {
	if len(block) < gearLBlockBytes {
		return nil
	}
	info := gearLBytesToBits(block[:gearLBlockBytes])
	mother := fec.ConvEncode(info)
	if len(mother) != gearLMotherBits {
		return nil
	}
	coded := gearLPuncture(gearLScrambleMother(mother))
	return gearLAssembleTones(gearLBitsToSymbols(gearLInterleave(coded)))
}

const gearLScramblerSeed = 0x4A80

// prbsMother holds the 1,176-bit scrambling sequence. Filled once at init.
var gearLPrbsMother [gearLMotherBits]byte

func init() {
	seq := gearLScramblerBits(gearLMotherBits)
	copy(gearLPrbsMother[:], seq)
}

// scramblerBits generates n bits of the additive scrambler x^15 + x^14 + 1
// with seed 0x4A80.
func gearLScramblerBits(n int) []byte {
	out := make([]byte, n)
	reg := uint16(gearLScramblerSeed)
	for i := 0; i < n; i++ {
		fb := byte(((reg >> 1) ^ reg) & 1)
		out[i] = fb
		reg = (reg >> 1) | (uint16(fb) << 14)
	}
	return out
}

func gearLScrambleMother(mother []byte) []byte {
	out := make([]byte, len(mother))
	for i := range mother {
		out[i] = mother[i] ^ gearLPrbsMother[i]
	}
	return out
}

func gearLDescrambleLLR(llr []float64) {
	for i := range llr {
		if i < gearLMotherBits && gearLPrbsMother[i] == 1 {
			llr[i] = -llr[i]
		}
	}
}

func gearLRaisedCosine(u float64) float64 { return mfskRaisedCosine(u) }

func gearLFadeGain(n, total int) float64 { return mfskFadeGain(n, total) }

func gearLInstFreq(tones []int, n int, cfoHz float64) float64 {
	return mfskInstFreq(mfskGearL, tones, n, cfoHz)
}

// ModulateTones generates CPFSK audio for a tone sequence. cfoHz shifts every tone.
func gearLModulateTones(tones []int, cfoHz float64) []float64 {
	return mfskModulateTones(mfskGearL, tones, cfoHz)
}

// Modulate encodes a gear L frame and returns CPFSK samples.
func ModulateGearL(h GearLHeader, payload []byte) ([]float64, error) {
	ch, err := gearLEncodeChain(h, payload)
	if err != nil {
		return nil, err
	}
	return gearLModulateTones(ch.Tones, 0), nil
}

type gearLToneTables = mfskToneTables

// hannWin is the periodic Hann window used by the SNR estimator.
// It is filled once at init and never mutated afterwards.
var gearLHannWin []float64

func init() {
	if mfskGearL.hann == nil {
		mfskGearL.hann = mfskHannWindow(mfskGearL.symSamp)
	}
	gearLHannWin = mfskGearL.hann
}

func gearLMakeTables(cfoHz float64) *gearLToneTables {
	return gearLBuildTables(cfoHz)
}

func gearLBuildTables(cfoHz float64) *gearLToneTables { return mfskBuildTables(mfskGearL, cfoHz) }

func gearLToneEnergiesHann(seg []float64, tab *gearLToneTables, out *[gearLNTones]float64) {
	mfskToneEnergiesHann(seg, tab, gearLHannWin, out[:])
}

func gearLToneEnergies(seg []float64, tab *gearLToneTables, out *[gearLNTones]float64) {
	mfskToneEnergies(seg, tab, gearLSymSamp, out[:])
}

func gearLNormalizeEnergies(e *[gearLNTones]float64) { mfskNormalizeEnergies(e[:]) }

func gearLSymbolSoftBits(norm *[gearLNTones]float64) [gearLBitsPerSym]float64 {
	var llr [gearLBitsPerSym]float64
	mfskSymbolSoftBits(norm[:], gearLBitsPerSym, llr[:])
	return llr
}

func gearLHardTone(norm *[gearLNTones]float64) int { return mfskHardTone(norm[:]) }

func gearLDemodSymbolEnergies(samples []float64, start int, nsym int, cfoHz float64, hann bool) [][gearLNTones]float64 {
	tab := gearLMakeTables(cfoHz)
	out := make([][gearLNTones]float64, nsym)
	for s := 0; s < nsym; s++ {
		off := start + s*gearLSymSamp
		if off < 0 || off+gearLSymSamp > len(samples) {
			break
		}
		var e [gearLNTones]float64
		if hann {
			gearLToneEnergiesHann(samples[off:off+gearLSymSamp], tab, &e)
		} else {
			gearLToneEnergies(samples[off:off+gearLSymSamp], tab, &e)
		}
		out[s] = e
	}
	return out
}

// DemodSymbolEnergiesRaw returns per-symbol un-normalized 32-tone energies.
func gearLDemodSymbolEnergiesRaw(samples []float64, start int, nsym int, cfoHz float64) [][gearLNTones]float64 {
	return gearLDemodSymbolEnergies(samples, start, nsym, cfoHz, false)
}

func gearLDataSoftFromEnergies(energies [][gearLNTones]float64) []float64 {
	soft := make([]float64, gearLCodedBits)
	for i, p := range gearLDataPos {
		e := energies[p]
		gearLNormalizeEnergies(&e)
		llr := gearLSymbolSoftBits(&e)
		copy(soft[i*gearLBitsPerSym:], llr[:])
	}
	return soft
}

// HardTones returns the maximum-energy tone index of each symbol.
func gearLHardTones(energies [][gearLNTones]float64) []int {
	out := make([]int, len(energies))
	for i := range energies {
		e := energies[i]
		out[i] = gearLHardTone(&e)
	}
	return out
}
