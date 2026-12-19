package phy

import (
	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/fec"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

const txRMS = 0.20

// DataHeader is the 5-byte data-frame header (type, session, seq, length, gear).
type DataHeader struct {
	Type    byte
	Session byte
	Seq     byte
	Length  byte
}

// PackInfo builds a K-bit information block: header + payload + CRC-32C, zero padded.
func PackInfo(gear int, h DataHeader, payload []byte) []byte {
	code := fec.CodeForN(proto.Gears[gear].LDPCN)
	max := proto.MaxPayload(gear)
	if len(payload) > max {
		payload = payload[:max]
	}
	h.Length = byte(len(payload))
	raw := make([]byte, 0, proto.HeaderLen+len(payload)+proto.CRC32Size)
	raw = append(raw, h.Type, h.Session, h.Seq, h.Length, byte(gear))
	raw = append(raw, payload...)
	raw = fec.AppendCRC32C(raw)
	bits := fec.BytesToBits(raw)
	info := make([]byte, code.K)
	copy(info, bits)
	return info
}

// UnpackInfo parses a decoded information block. ok is false on CRC failure
// or malformed length.
func UnpackInfo(info []byte) (DataHeader, []byte, bool) {
	raw := fec.BitsToBytes(info)
	if len(raw) < proto.HeaderLen+proto.CRC32Size {
		return DataHeader{}, nil, false
	}
	h := DataHeader{Type: raw[0], Session: raw[1], Seq: raw[2], Length: raw[3]}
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

func interleaveCols(gear int) int {
	if gear == 0 {
		return 16
	}
	g := proto.Gears[gear]
	return g.DataCar * g.BitsPerCar
}

func rate34(gear int) bool {
	return proto.Gears[gear].Rate == "3/4"
}

// EncodeDataFrame builds a complete on-air data frame (chirp + PHY) for gears 0–7.
func EncodeDataFrame(gear int, h DataHeader, payload []byte) []float64 {
	info := PackInfo(gear, h, payload)
	code := fec.CodeForN(proto.Gears[gear].LDPCN)
	cw := code.Encode(info)
	tx := code.Puncture(cw, rate34(gear))
	ilv := fec.Interleave(tx, interleaveCols(gear))
	pre := sync.Preamble(txRMS)
	var body []float64
	if gear == 0 {
		body = ModulateFSK(ilv, proto.Gear0SymSamp, txRMS)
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
	Payload []byte
	LLR     []float64
	Info    []byte
	OK      bool
	Gear    int
}

// DecodeDataFrame demodulates and FEC-decodes a data frame whose chirp starts
// at sample 0 of samples (or samples already aligned to chirp start).
// If combinedLLR is non-nil it is Chase-combined with this observation.
func DecodeDataFrame(samples []float64, gear int, combinedLLR []float64) DecodeResult {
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
		llr = DemodFSK(body[:need], proto.Gear0SymSamp)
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
	fecLLR := de
	if combinedLLR != nil && len(combinedLLR) == len(de) {
		fecLLR = make([]float64, len(de))
		for i := range de {
			fecLLR[i] = de[i] + combinedLLR[i]
		}
	}
	mother := code.DepunctureLLR(fecLLR, rate34(gear))
	info, _ := code.Decode(mother, 40)
	h, payload, ok := UnpackInfo(info)
	// LLR is the current observation only, so Chase combining can accumulate
	// independent retransmissions without double-counting.
	return DecodeResult{Header: h, Payload: payload, LLR: de, Info: info, OK: ok, Gear: gear}
}

// ControlFrame is a decoded 32-bit control payload.
type ControlFrame struct {
	Type    byte
	Session byte
	Seq     byte
	SNR     int // quantized dB, signed-ish stored as 0..63 mapping -20..43
	Gear    byte
	Extra   byte
}

// EncodeControl builds chirp + 16-FSK control frame.
func EncodeControl(c ControlFrame) []float64 {
	payload := packControlBits(c)
	crc := fec.CRC16Bits(payload)
	bits := make([]byte, 48)
	copy(bits, payload)
	for i := 0; i < 16; i++ {
		bits[32+i] = byte((crc >> (15 - i)) & 1)
	}
	coded := fec.ConvEncode(bits)
	pre := sync.Preamble(txRMS)
	body := ModulateFSK(coded, proto.CtrlSymSamp, txRMS)
	out := append(pre, body...)
	return out
}

func packControlBits(c ControlFrame) []byte {
	bits := make([]byte, 32)
	put := func(off, n int, v uint) {
		for i := 0; i < n; i++ {
			bits[off+i] = byte((v >> uint(n-1-i)) & 1)
		}
	}
	put(0, 8, uint(c.Type))
	put(8, 8, uint(c.Session))
	put(16, 8, uint(c.Seq))
	snr := c.SNR
	if snr < -16 {
		snr = -16
	}
	if snr > 15 {
		snr = 15
	}
	put(24, 5, uint(snr+16))
	put(29, 3, uint(c.Gear&7))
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
	snr := int(get(24, 5)) - 16
	return ControlFrame{
		Type:    byte(get(0, 8)),
		Session: byte(get(8, 8)),
		Seq:     byte(get(16, 8)),
		SNR:     snr,
		Gear:    byte(get(29, 3)),
	}
}

// DecodeControl demodulates a control frame aligned to chirp start.
func DecodeControl(samples []float64) (ControlFrame, bool) {
	body := samples
	if len(samples) > proto.ChirpSamples {
		body = samples[proto.ChirpSamples:]
	}
	need := proto.CtrlFSKSymbols * proto.CtrlSymSamp
	if len(body) < need {
		return ControlFrame{}, false
	}
	llr := DemodFSK(body[:need], proto.CtrlSymSamp)
	bits := fec.ConvDecode(llr, 48)
	if len(bits) < 48 {
		return ControlFrame{}, false
	}
	payload := bits[:32]
	crc := fec.CRC16Bits(payload)
	var got uint16
	for i := 0; i < 16; i++ {
		got = (got << 1) | uint16(bits[32+i]&1)
	}
	if got != crc {
		return ControlFrame{}, false
	}
	return unpackControlBits(payload), true
}

// FrameSamples returns the on-air sample count for a data frame of the given gear.
func FrameSamples(gear int) int {
	if gear == 0 {
		return proto.ChirpSamples + proto.Gear0FSKSymbols*proto.Gear0SymSamp
	}
	return proto.ChirpSamples + OFDMSampleCount(gear)
}

// ControlSamples is the on-air length of a control frame.
func ControlSamples() int {
	return proto.ChirpSamples + proto.CtrlFSKSymbols*proto.CtrlSymSamp
}

// PAPROf returns the PAPR of an encoded frame body (excluding chirp).
func PAPROf(frame []float64) float64 {
	if len(frame) <= proto.ChirpSamples {
		return dsp.PAPR(frame)
	}
	return dsp.PAPR(frame[proto.ChirpSamples:])
}
