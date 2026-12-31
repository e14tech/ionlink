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
// Type bit 7 is COMP. Length bits 7–6 are reserved and sent as 0.
// Every frame is sent and decoded as redundancy version 0.
// Gear bits 3–0 are the gear; bits 6–4 are frames still to come.
type DataHeader struct {
	Type    byte
	Session byte
	Seq     byte
	Length  byte
	Comp    bool
	RV      byte
	Gear    byte
	// FramesLeft is the number of frames still to come after this one in
	// the same burst (0–7). BurstLen is kept as the same unpacked value.
	BurstLen   byte
	FramesLeft byte
	BurstIdx   byte
}

// PackInfo builds a K-bit information block: header + payload + CRC-32C, zero padded.
// payload is the on-air bytes (already compressed when h.Comp is set).
func PackInfo(gear int, h DataHeader, payload []byte) []byte {
	if !proto.GearActive(gear) || proto.IsGearL(gear) {
		return nil
	}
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
	// Every frame is sent as version 0. The length-byte RV bits stay zero
	// so a repeated frame is the same mother codeword and combining is valid.
	lenByte := byte(len(payload) & proto.LenMask)
	left := int(h.FramesLeft)
	raw := make([]byte, 0, proto.HeaderLen+len(payload)+proto.CRC32Size)
	raw = append(raw, typ, h.Session, h.Seq, lenByte, proto.PackGearBurst(gear, left))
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
	gear, framesLeft := proto.UnpackGearBurst(raw[4])
	h := DataHeader{
		Type:       raw[0] & proto.TypeMask,
		Session:    raw[1],
		Seq:        raw[2],
		Length:     raw[3] & proto.LenMask,
		Comp:       raw[0]&proto.CompFlag != 0,
		RV:         raw[3] >> proto.RVShift,
		Gear:       byte(gear),
		FramesLeft: byte(framesLeft),
		BurstLen:   byte(framesLeft),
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
	if proto.IsFSK16(gear) {
		return 16
	}
	if !proto.IsOFDMGear(gear) {
		return 1
	}
	g := proto.Gears[gear]
	return g.DataCar * g.BitsPerCar
}

func rate34(gear int) bool {
	return proto.Rate34(gear)
}

// EncodeDataFrame builds a complete on-air data frame for an active wire code.
// Gear L (wire 0) is a 32-FSK frame with no chirp. Chirp gears prepend the
// 160 ms preamble. Reserved or invalid codes return nil.
func EncodeDataFrame(gear int, h DataHeader, payload []byte) []float64 {
	if !proto.GearActive(gear) {
		return nil
	}
	if proto.IsGearL(gear) {
		max := proto.MaxPayload(gear)
		if len(payload) > max {
			payload = payload[:max]
		}
		pcm, err := ModulateGearL(GearLHeader{
			Comp:    h.Comp,
			Type:    proto.FrameDATA,
			Session: h.Session,
			Seq:     h.Seq,
			Length:  len(payload),
		}, payload)
		if err != nil {
			return nil
		}
		return pcm
	}
	info := PackInfo(gear, h, payload)
	if len(info) == 0 {
		return nil
	}
	code := fec.CodeForN(proto.Gears[gear].LDPCN)
	cw := code.Encode(info)
	tx := code.PunctureRV(cw, rate34(gear), int(h.RV))
	ilv := fec.Interleave(tx, interleaveCols(gear))
	bw := proto.Gears[gear].BWHz
	if bw != 500 {
		bw = 2300
	}
	pre := sync.PreambleBW(txRMS, bw)
	var body []float64
	if proto.IsFSK16(gear) {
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
// Otherwise the frame is decoded as version 0 and the mother LLRs of that
// observation are returned for later combining.
func DecodeDataFrame(samples []float64, gear int, combinedMother []float64) DecodeResult {
	if !proto.GearActive(gear) || proto.IsGearL(gear) {
		return DecodeResult{Gear: gear}
	}
	code := fec.CodeForN(proto.Gears[gear].LDPCN)
	body := samples
	if len(samples) > proto.ChirpSamples {
		body = samples[proto.ChirpSamples:]
	}
	var llr []float64
	if proto.IsFSK16(gear) {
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

	// Every frame is sent and decoded as version 0.
	mother := code.MapRVLLR(de, rate34(gear), 0)
	got := finishMother(gear, de, mother)
	got.RV = 0
	got.Header.RV = 0
	got.Mother = mother
	return got
}

func finishMother(gear int, txLLR, mother []float64) DecodeResult {
	if !proto.GearActive(gear) || proto.IsGearL(gear) {
		return DecodeResult{Gear: gear}
	}
	code := fec.CodeForN(proto.Gears[gear].LDPCN)
	iters := 40
	if proto.Gears[gear].BitsPerCar >= 4 {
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

// ControlFrame is a decoded v0.6.0 control payload.
// In ACK/NAK/BREAK, Seq is the next expected sequence number modulo 16 and
// SACK bit i means the frame i places after it is held. Bit 0 is always 0 in
// a reply to data.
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

// EncodeControl builds a 2300 Hz v0.6.0 control frame.
func EncodeControl(c ControlFrame) []float64 {
	return EncodeControlBW(c, 2300)
}

// EncodeControlBW builds a double-chirp + pilot-aided OFDM-BPSK control frame.
func EncodeControlBW(c ControlFrame, bw int) []float64 {
	if c.Extra == 0 {
		c.Extra = proto.ProtoVersion
	}
	if bw != 500 {
		bw = 2300
	}
	payload := packControlBits(c)
	crc := fec.CRC16Bits(payload)
	bits := make([]byte, proto.CtrlInfoBits)
	copy(bits, payload)
	for i := 0; i < 16; i++ {
		bits[proto.CtrlPayloadBits+i] = byte((crc >> (15 - i)) & 1)
	}
	coded := fec.ConvEncode(bits)
	ilv := fec.Interleave(coded, proto.CtrlInterleaveCols)
	pre := sync.DoublePreambleBW(txRMS, bw)
	body := ModulateControlOFDM(ilv, bw, txRMS)
	out := make([]float64, 0, len(pre)+len(body))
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
	arg := byte(0)
	switch c.Type {
	case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK, proto.FrameCONACK:
		arg = c.SACK
		if c.Type != proto.FrameCONACK {
			c.Extra = c.Seq & 15
		}
		if arg == 0 && c.Type == proto.FrameCONACK {
			arg = 0x01
		}
	case proto.FramePING, proto.FrameDISC:
		// DISC uses Seq 1 to mark an echo.
		arg = c.Seq
	case proto.FrameOVER, proto.FrameACKOVER, proto.FrameSTATUS:
		arg = c.Seq
	}
	if c.Type == proto.FrameDISC {
		// DISC carries the next expected sequence, not the protocol version.
		c.Extra = c.BurstLen & 15
	}
	put(0, 4, uint(proto.TypeNibble(c.Type)))
	put(4, 8, uint(c.Session))
	put(12, 8, uint(arg))
	put(20, 4, uint(snrToCode(c.SNR)))
	put(24, 4, uint(c.Gear&15))
	put(28, 4, uint(c.Extra&15))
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
	typ := proto.TypeFromNibble(byte(get(0, 4)))
	arg := byte(get(12, 8))
	cf := ControlFrame{
		Type:    typ,
		Session: byte(get(4, 8)),
		SNR:     codeToSNR(int(get(20, 4))),
		Gear:    byte(get(24, 4)),
		Extra:   byte(get(28, 4)),
	}
	switch typ {
	case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK, proto.FrameCONACK:
		cf.SACK = arg
		if typ != proto.FrameCONACK {
			// Replies carry the next expected sequence where other control
			// frames carry the protocol version.
			cf.Seq = cf.Extra
			cf.Extra = proto.ProtoVersion
		}
		if cf.SACK == 0 && typ == proto.FrameCONACK {
			cf.SACK = 0x01
		}
	case proto.FramePING:
		cf.Seq = arg
	case proto.FrameDISC:
		cf.Seq = arg
		// Last 4 bits are the next expected sequence, stored in BurstLen.
		cf.BurstLen = cf.Extra
		cf.Extra = proto.ProtoVersion
	case proto.FrameOVER, proto.FrameACKOVER, proto.FrameSTATUS:
		cf.Seq = arg
	}
	return cf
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

// DecodeControlFast demodulates without a wide timing search.
func DecodeControlFast(samples []float64) (ControlFrame, bool) {
	llr, ok := DemodControlLLR(samples)
	if !ok {
		return ControlFrame{}, false
	}
	return DecodeControlFromLLR(llr)
}

// DecodeControlTracked demodulates with a short OFDM timing search.
func DecodeControlTracked(samples []float64) (ControlFrame, bool) {
	if cf, ok := DecodeControlFast(samples); ok {
		return cf, true
	}
	for _, cfo := range []float64{-8, 8, -12, 12, -16, 16, -20, 20, -25, 25, -30, 30} {
		corr := sync.ApplyCFOCorrection(samples, cfo)
		if cf, ok := DecodeControlFast(corr); ok {
			return cf, true
		}
	}
	for _, d := range []int{4, 8, 12, 16, 24, 32, 48, 64} {
		if d >= len(samples) {
			continue
		}
		if cf, ok := DecodeControlFast(samples[d:]); ok {
			return cf, true
		}
	}
	return ControlFrame{}, false
}

// DemodControlLLR returns 216 deinterleaved control LLRs from a frame aligned
// to the first chirp. ok is false when the buffer is too short.
func DemodControlLLR(samples []float64) ([]float64, bool) {
	return DemodControlLLRBW(samples, 2300)
}

// DemodControlLLRBW demodulates a control body for the given bandwidth mode.
func DemodControlLLRBW(samples []float64, bw int) ([]float64, bool) {
	if bw != 500 {
		bw = 2300
	}
	body := samples
	if len(samples) > proto.CtrlChirpSamples {
		body = samples[proto.CtrlChirpSamples:]
	}
	need := proto.CtrlBodySamples(bw)
	if len(body) < need {
		return nil, false
	}
	best, ok := DemodControlOFDM(body[:need], bw)
	if ok {
		if _, decOK := DecodeControlFromLLR(best); decOK {
			return best, true
		}
	}
	for _, d := range []int{4, 8, 12, 16, 24, 32, 48, 64, -4, -8, -12, -16, -24, -32} {
		start := d
		src := body
		if d < 0 {
			// Body was sliced at chirp end; a late chirp lock needs a negative
			// body offset, which requires samples before the nominal body.
			if len(samples) < proto.CtrlChirpSamples+d+need || proto.CtrlChirpSamples+d < 0 {
				continue
			}
			src = samples[proto.CtrlChirpSamples+d:]
			start = 0
		}
		if start+need > len(src) {
			continue
		}
		llr, got := DemodControlOFDM(src[start:start+need], bw)
		if !got {
			continue
		}
		if _, decOK := DecodeControlFromLLR(llr); decOK {
			return llr, true
		}
		if !ok {
			best, ok = llr, true
		}
	}
	if bw == 2300 {
		if llr, got := DemodControlLLRBW(samples, 500); got {
			if _, decOK := DecodeControlFromLLR(llr); decOK {
				return llr, true
			}
		}
	}
	return best, ok
}

// DecodeControlFromLLR Viterbi-decodes 216 deinterleaved LLRs and checks CRC-16
// plus protocol version 8. DISC carries the next expected sequence in the last
// four bits, so its version is not checked there.
func DecodeControlFromLLR(llr []float64) (ControlFrame, bool) {
	if len(llr) > proto.CtrlCodedBits {
		llr = llr[:proto.CtrlCodedBits]
	}
	if len(llr) < proto.CtrlCodedBits {
		return ControlFrame{}, false
	}
	bits := fec.ConvDecode(llr, proto.CtrlInfoBits)
	if len(bits) < proto.CtrlInfoBits {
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
	if cf.Type != proto.FrameACK && cf.Type != proto.FrameNAK && cf.Type != proto.FrameBREAK && cf.Type != proto.FrameDISC {
		if cf.Extra != proto.ProtoVersion {
			return ControlFrame{}, false
		}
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
	if proto.IsGearL(gear) {
		return GearLSamples
	}
	if proto.IsFSK16(gear) {
		return proto.ChirpSamples + proto.Gear0FSKSymbols*proto.Gear0SymSamp
	}
	if proto.IsOFDMGear(gear) {
		return proto.ChirpSamples + OFDMSampleCount(gear)
	}
	return 0
}

// ControlSamples is the on-air length of a 2300 Hz v0.6.0 control frame.
func ControlSamples() int {
	return ControlSamplesBW(2300)
}

// ControlSamplesBW is the on-air length of a control frame for bw 500 or 2300.
func ControlSamplesBW(bw int) int {
	return proto.CtrlChirpSamples + proto.CtrlBodySamples(bw)
}

// ControlBodyOffset is the sample index of the OFDM control body after the
// 320 ms double chirp. copy is ignored; the detector rewinds to copy #1.
func ControlBodyOffset(copy int) int {
	_ = copy
	return proto.CtrlChirpSamples
}

// PAPROf returns the PAPR of an encoded frame body (excluding chirp).
func PAPROf(frame []float64) float64 {
	if len(frame) == GearLSamples {
		return dsp.PAPR(frame)
	}
	if len(frame) <= proto.ChirpSamples {
		return dsp.PAPR(frame)
	}
	return dsp.PAPR(frame[proto.ChirpSamples:])
}
