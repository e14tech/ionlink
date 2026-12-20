package phy

import (
	"github.com/e14tech/ionlink/internal/compress"
	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/fec"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

const txRMS = 0.20

// DataHeader is the 5-byte data-frame header.
// Type bit 7 is COMP. Length bits 7–6 are the HARQ redundancy version.
// Gear bits 3–0 are the gear; bits 6–4 are burst length minus one.
type DataHeader struct {
	Type     byte
	Session  byte
	Seq      byte
	Length   byte
	Comp     bool
	RV       byte
	Gear     byte
	BurstLen byte
	BurstIdx byte
}

// PackInfo builds a K-bit information block: header + payload + CRC-32C, zero padded.
// payload is the on-air bytes (already compressed when h.Comp is set).
func PackInfo(gear int, h DataHeader, payload []byte) []byte {
	code := fec.CodeForN(proto.Gears[gear].LDPCN)
	max := proto.MaxPayload(gear)
	if len(payload) > max {
		payload = payload[:max]
	}
	h.Length = byte(len(payload))
	typ := h.Type & proto.TypeMask
	if h.Comp {
		typ |= proto.CompFlag
	}
	// RV is recovered by blind puncture search. The length-byte RV bits stay
	// zero so every redundancy version of a frame shares one mother codeword
	// and IR-HARQ combining is valid.
	lenByte := byte(len(payload) & proto.LenMask)
	burstLen := int(h.BurstLen)
	if burstLen == 0 {
		burstLen = 1
	}
	raw := make([]byte, 0, proto.HeaderLen+len(payload)+proto.CRC32Size)
	raw = append(raw, typ, h.Session, h.Seq, lenByte, proto.PackGearBurst(gear, burstLen))
	raw = append(raw, payload...)
	raw = fec.AppendCRC32C(raw)
	bits := fec.BytesToBits(raw)
	info := make([]byte, code.K)
	copy(info, bits)
	return info
}

// UnpackInfo parses a decoded information block. ok is false on CRC failure
// or malformed length. When COMP is set the returned payload is still the
// on-air (compressed) bytes; callers that want user bytes call ExpandPayload.
func UnpackInfo(info []byte) (DataHeader, []byte, bool) {
	raw := fec.BitsToBytes(info)
	if len(raw) < proto.HeaderLen+proto.CRC32Size {
		return DataHeader{}, nil, false
	}
	gear, burstLen := proto.UnpackGearBurst(raw[4])
	h := DataHeader{
		Type:     raw[0] & proto.TypeMask,
		Session:  raw[1],
		Seq:      raw[2],
		Length:   raw[3] & proto.LenMask,
		Comp:     raw[0]&proto.CompFlag != 0,
		RV:       raw[3] >> proto.RVShift,
		Gear:     byte(gear),
		BurstLen: byte(burstLen),
	}
	n := int(h.Length)
	need := proto.HeaderLen + n + proto.CRC32Size
	if need > len(raw) {
		return h, nil, false
	}
	frame := raw[:need]
	if !fec.CheckCRC32C(frame) {
		return h, nil, false
	}
	payload := make([]byte, n)
	copy(payload, frame[proto.HeaderLen:proto.HeaderLen+n])
	return h, payload, true
}

// ExpandPayload returns user bytes, decompressing when COMP=1.
func ExpandPayload(h DataHeader, payload []byte) ([]byte, bool) {
	if !h.Comp {
		out := make([]byte, len(payload))
		copy(out, payload)
		return out, true
	}
	plain, err := compress.Decompress(payload)
	if err != nil {
		return nil, false
	}
	return plain, true
}

func interleaveCols(gear int) int {
	if gear == 0 {
		return 16
	}
	g := proto.Gears[gear]
	return g.DataCar * g.BitsPerCar
}

func rate34(gear int) bool {
	return proto.Rate34(gear)
}

// EncodeDataFrame builds a complete on-air data frame (chirp + PHY) for gears 0–8.
// payload is the on-air bytes. Set h.Comp / h.RV as needed.
func EncodeDataFrame(gear int, h DataHeader, payload []byte) []float64 {
	info := PackInfo(gear, h, payload)
	code := fec.CodeForN(proto.Gears[gear].LDPCN)
	cw := code.Encode(info)
	tx := code.PunctureRV(cw, rate34(gear), int(h.RV))
	ilv := fec.Interleave(tx, interleaveCols(gear))
	pre := sync.Preamble(txRMS)
	var body []float64
	if gear == 0 {
		body = ModulateFSK(ilv, proto.Gear0FSKTones, proto.Gear0SymSamp, txRMS)
	} else {
		body = ModulateOFDM(ilv, gear, txRMS)
	}
	out := make([]float64, 0, len(pre)+len(body)+64)
	out = append(out, pre...)
	out = append(out, body...)
	return out
}

// DecodeResult is a PHY decode attempt.
type DecodeResult struct {
	Header  DataHeader
	Payload []byte // user bytes (decompressed when COMP=1)
	Air     []byte // on-air payload bytes
	LLR     []float64
	Mother  []float64
	Info    []byte
	OK      bool
	Gear    int
	RV      int
}

// DecodeDataFrame demodulates and FEC-decodes a data frame whose chirp starts
// at sample 0 of samples (or samples already aligned to chirp start).
// If combinedMother is non-nil it is used as the mother-code LLR vector.
// Otherwise every redundancy version is tried and the mother LLRs of the
// first observation are returned for later IR/Chase combining.
func DecodeDataFrame(samples []float64, gear int, combinedMother []float64) DecodeResult {
	code := fec.CodeForN(proto.Gears[gear].LDPCN)
	body := samples
	if len(samples) > proto.ChirpSamples {
		body = samples[proto.ChirpSamples:]
	}
	var llr []float64
	if gear == 0 {
		need := proto.Gear0FSKSymbols * proto.Gear0SymSamp
		if len(body) < need {
			return DecodeResult{Gear: gear}
		}
		llr = DemodFSK(body[:need], proto.Gear0FSKTones, proto.Gear0SymSamp)
	} else {
		llr = DemodOFDM(body, gear)
	}
	if len(llr) == 0 {
		return DecodeResult{Gear: gear}
	}
	cols := interleaveCols(gear)
	txLen := code.TxLen(rate34(gear))
	padded := len(fec.Interleave(make([]byte, txLen), cols))
	if len(llr) < padded {
		tmp := make([]float64, padded)
		copy(tmp, llr)
		llr = tmp
	}
	de := fec.DeinterleaveLLR(llr, cols, txLen)

	if combinedMother != nil && len(combinedMother) == code.N {
		return finishMother(gear, de, combinedMother)
	}

	// Blind RV search: a clean first transmission is RV0; retransmissions
	// may carry a later incremental-redundancy version.
	var best DecodeResult
	for rv := 0; rv <= proto.MaxRV; rv++ {
		mother := code.MapRVLLR(de, rate34(gear), rv)
		got := finishMother(gear, de, mother)
		got.RV = rv
		got.Header.RV = byte(rv)
		got.Mother = mother
		if got.OK {
			return got
		}
		if rv == 0 {
			best = got
		}
	}
	return best
}

func finishMother(gear int, txLLR, mother []float64) DecodeResult {
	code := fec.CodeForN(proto.Gears[gear].LDPCN)
	iters := 40
	if gear >= 7 {
		iters = 100
	}
	info, _ := code.Decode(mother, iters)
	h, air, ok := UnpackInfo(info)
	res := DecodeResult{Header: h, Air: air, LLR: txLLR, Mother: mother, Info: info, OK: ok, Gear: gear, RV: int(h.RV)}
	if !ok {
		return res
	}
	user, expOK := ExpandPayload(h, air)
	if !expOK {
		res.OK = false
		return res
	}
	res.Payload = user
	return res
}

// DecodeMother FEC-decodes a combined mother-code LLR vector.
func DecodeMother(gear int, mother []float64) DecodeResult {
	return finishMother(gear, nil, mother)
}

// ControlFrame is a decoded 48-bit control payload.
// ACK/NAK carry a selective bitmap: bit i set means burst slot i decoded.
type ControlFrame struct {
	Type     byte
	Session  byte
	Seq      byte
	SACK     byte
	SNR      int
	Gear     byte
	BurstLen byte
	Extra    byte
}

// EncodeControl builds a v0.5.0 double-chirp + 8-FSK control frame.
func EncodeControl(c ControlFrame) []float64 {
	if c.Extra == 0 {
		c.Extra = proto.ProtoVersion
	}
	payload := packControlBits(c)
	crc := fec.CRC16Bits(payload)
	bits := make([]byte, proto.CtrlPayloadBits+proto.CtrlCRCBits)
	copy(bits, payload)
	for i := 0; i < 16; i++ {
		bits[proto.CtrlPayloadBits+i] = byte((crc >> (15 - i)) & 1)
	}
	coded := fec.ConvEncodeR12(bits)
	pre := sync.Preamble(txRMS)
	body := ModulateFSK(coded, proto.CtrlFSKTones, proto.CtrlSymSamp, txRMS)
	out := make([]float64, 0, proto.CtrlChirpSamples+len(body))
	out = append(out, pre...)
	out = append(out, pre...)
	out = append(out, body...)
	return out
}

func packControlBits(c ControlFrame) []byte {
	bits := make([]byte, proto.CtrlPayloadBits)
	put := func(off, n int, v uint) {
		for i := 0; i < n; i++ {
			bits[off+i] = byte((v >> uint(n-1-i)) & 1)
		}
	}
	sack := c.SACK
	burst := c.BurstLen
	if burst == 0 {
		burst = 1
	}
	if sack == 0 && (c.Type == proto.FrameACK || c.Type == proto.FrameCONACK) {
		sack = 0x01
	}
	put(0, 8, uint(c.Type))
	put(8, 8, uint(c.Session))
	put(16, 8, uint(c.Seq))
	put(24, 8, uint(sack))
	put(32, 4, uint(snrToCode(c.SNR)))
	put(36, 4, uint(c.Gear&15))
	put(40, 4, uint(burst&15))
	put(44, 4, uint(c.Extra&15))
	return bits
}

func unpackControlBits(bits []byte) ControlFrame {
	get := func(off, n int) uint {
		var v uint
		for i := 0; i < n; i++ {
			v = (v << 1) | uint(bits[off+i]&1)
		}
		return v
	}
	burst := byte(get(40, 4))
	if burst == 0 {
		burst = 1
	}
	return ControlFrame{
		Type:     byte(get(0, 8)),
		Session:  byte(get(8, 8)),
		Seq:      byte(get(16, 8)),
		SACK:     byte(get(24, 8)),
		SNR:      codeToSNR(int(get(32, 4))),
		Gear:     byte(get(36, 4)),
		BurstLen: burst,
		Extra:    byte(get(44, 4)),
	}
}

// snrToCode maps dB onto the 4-bit control field (2 dB steps, −16…+14).
func snrToCode(snr int) int {
	code := (snr + 16 + 1) / 2
	if snr < -16 {
		return 0
	}
	if code < 0 {
		return 0
	}
	if code > 15 {
		return 15
	}
	return code
}

func codeToSNR(code int) int {
	if code < 0 {
		code = 0
	}
	if code > 15 {
		code = 15
	}
	return code*2 - 16
}

// DecodeControl demodulates a control frame aligned to the first chirp start.
func DecodeControl(samples []float64) (ControlFrame, bool) {
	return DecodeControlTracked(samples)
}

// DecodeControlFast demodulates without per-symbol timing search.
func DecodeControlFast(samples []float64) (ControlFrame, bool) {
	need := proto.CtrlFSKSymbols * proto.CtrlSymSamp
	try := func(body []float64) (ControlFrame, bool) {
		if len(body) < need {
			return ControlFrame{}, false
		}
		return decodeCtrlLLR(DemodFSK(body[:need], proto.CtrlFSKTones, proto.CtrlSymSamp))
	}
	if cf, ok := try(samples[minInt(len(samples), proto.CtrlChirpSamples):]); ok {
		return cf, true
	}
	if len(samples) > proto.ChirpSamples {
		if cf, ok := try(samples[proto.ChirpSamples:]); ok {
			return cf, true
		}
	}
	return ControlFrame{}, false
}

// DecodeControlTracked demodulates with lightweight per-symbol timing search.
func DecodeControlTracked(samples []float64) (ControlFrame, bool) {
	need := proto.CtrlFSKSymbols * proto.CtrlSymSamp
	tryBody := func(body []float64) (ControlFrame, bool) {
		if len(body) < need {
			return ControlFrame{}, false
		}
		for _, d := range []int{0, 4, 8, 12, 16, 24} {
			start := d
			if start+need > len(body) {
				continue
			}
			llr := DemodFSK(body[start:start+need], proto.CtrlFSKTones, proto.CtrlSymSamp)
			if cf, ok := decodeCtrlLLR(llr); ok {
				return cf, true
			}
		}
		llr := DemodFSKTracked(body, proto.CtrlFSKTones, proto.CtrlSymSamp, proto.CtrlFSKSymbols)
		return decodeCtrlLLR(llr)
	}
	// Lock may sit on copy #1 (skip 160 ms) or copy #2 (skip 80 ms).
	if cf, ok := tryBody(samples[minInt(len(samples), proto.CtrlChirpSamples):]); ok {
		return cf, true
	}
	if len(samples) > proto.ChirpSamples {
		if cf, ok := tryBody(samples[proto.ChirpSamples:]); ok {
			return cf, true
		}
	}
	return ControlFrame{}, false
}

func decodeCtrlLLR(llr []float64) (ControlFrame, bool) {
	if len(llr) > proto.CtrlCodedBits {
		llr = llr[:proto.CtrlCodedBits]
	}
	if len(llr) < proto.CtrlCodedBits {
		return ControlFrame{}, false
	}
	nInfo := proto.CtrlPayloadBits + proto.CtrlCRCBits
	bits := fec.ConvDecodeR12(llr, nInfo)
	if len(bits) < nInfo {
		return ControlFrame{}, false
	}
	payload := bits[:proto.CtrlPayloadBits]
	crc := fec.CRC16Bits(payload)
	var got uint16
	for i := 0; i < 16; i++ {
		got = (got << 1) | uint16(bits[proto.CtrlPayloadBits+i]&1)
	}
	if got != crc {
		return ControlFrame{}, false
	}
	cf := unpackControlBits(payload)
	if cf.Extra != proto.ProtoVersion {
		return ControlFrame{}, false
	}
	return cf, true
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// FrameSamples returns the on-air sample count for a data frame of the given gear.
func FrameSamples(gear int) int {
	if gear == 0 {
		return proto.ChirpSamples + proto.Gear0FSKSymbols*proto.Gear0SymSamp
	}
	return proto.ChirpSamples + OFDMSampleCount(gear)
}

// ControlSamples is the on-air length of a v0.5.0 control frame.
func ControlSamples() int {
	return proto.CtrlChirpSamples + proto.CtrlFSKSymbols*proto.CtrlSymSamp
}

// ControlBodyOffset is the sample index of the 8-FSK body after a double chirp
// when the detector locked copy (0 = first, 1 = second).
func ControlBodyOffset(copy int) int {
	if copy <= 0 {
		return proto.CtrlChirpSamples
	}
	return proto.ChirpSamples
}

// PAPROf returns the PAPR of an encoded frame body (excluding chirp).
func PAPROf(frame []float64) float64 {
	if len(frame) <= proto.ChirpSamples {
		return dsp.PAPR(frame)
	}
	return dsp.PAPR(frame[proto.ChirpSamples:])
}
