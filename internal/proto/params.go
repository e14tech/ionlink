// Package proto holds IonLink wire-protocol constants shared by PHY, FEC, and ARQ.
package proto

import "strconv"

const (
	Version = "0.5.0"

	// ProtoVersion is the 4-bit wire version carried in control frames.
	ProtoVersion = 5

	SampleRate = 12000
	FFTSize    = 256
	CPLen      = 64
	SymbolLen  = FFTSize + CPLen // 320 samples, 26.667 ms
	WOLALen    = 8
	CenterHz   = 1500.0
	CenterBin  = 32

	ChirpHzLo        = 1250.0
	ChirpHzHi        = 1750.0
	ChirpHalfSamp    = 480 // 40 ms
	ChirpSamples     = 960 // 80 ms; data-frame preamble
	CtrlChirpCopies  = 2
	CtrlChirpSamples = ChirpSamples * CtrlChirpCopies // 160 ms double chirp

	TrainSymbols = 2

	// 500 Hz OFDM occupancy: bins 28..36 inclusive.
	BW500BinLo = 28
	BW500BinHi = 36
	BW500K     = 9

	// 2300 Hz OFDM occupancy: bins 10..54 inclusive.
	BW2300BinLo = 10
	BW2300BinHi = 54
	BW2300K     = 45

	LDPCNShort = 576
	LDPCNLong  = 1152

	CRC32Size = 4
	HeaderLen = 5 // type/COMP, session, seq, length/RV, gear/burst

	// Header flag bits (v0.3).
	CompFlag   = 0x80 // Type byte bit 7: payload is zstd-compressed
	TypeMask   = 0x7f
	RVShift    = 6    // Length byte bits 7–6: HARQ redundancy version 0–3
	LenMask    = 0x3f // Length byte bits 5–0: on-air payload length 0–63
	MaxGear    = 8
	MaxRV      = 3
	MaxUserLen = 512 // decompressed user bytes per frame (zip-bomb cap)
	MaxBurst   = 8   // maximum data codewords in one TX burst

	Gear0FSKTones   = 16
	Gear0FSKSymbols = 144 // 576 coded bits / 4 bits per 16-FSK symbol
	Gear0SymSamp    = 384 // 32 ms; Δf = 31.25 Hz = 1/T, strictly orthogonal

	// Control frames use 8-FSK so 16 ms symbols are exactly orthogonal
	// (Δf = 62.5 Hz = 1/0.016 s) and longer than HF delay spread and room echo.
	// v0.5.0 uses a rate-1/2 K=7 convolutional code so the body is 47 symbols.
	CtrlFSKTones   = 8
	CtrlBitsPerSym = 3
	CtrlSymSamp    = 192 // 16 ms
	CtrlCodedBits  = 140 // (64 payload+CRC + 6 tail) * 2
	CtrlPadBits    = 1   // 140 is not divisible by 3; pad to 141
	CtrlFSKSymbols = 47  // (140+1)/3

	CtrlPayloadBits = 48
	CtrlCRCBits     = 16

	MaxCallLen = 6

	DefaultCmdPort  = 8300
	DefaultDataPort = 8301

	// Zstd dictionary identity published in SPEC.md.
	DictID     = 0x494C4B32
	DictSHA256 = "f3b9808263fcea0886a53f32ea21292c10ff950bec6ea47d6fe104adb8a34769"
	DictSize   = 12371
)

// Gear describes one rung of the adaptive speed ladder.
type Gear struct {
	Index      int
	Name       string
	BWHz       int
	Mod        string
	Rate       string
	LDPCN      int
	InfoBits   int
	TxBits     int
	DataCar    int
	BitsPerCar int
	Reserved   int // peak-reduction tones taken from the data-carrier set
	OFDM       bool
}

// Gears is the implemented speed ladder (L, 1–8). Gear L is index 0 on the
// wire and in TNC commands; GearLabel is the human-facing name.
var Gears = []Gear{
	{0, "Survival 16-FSK R=1/2", 500, "16-FSK", "1/2", LDPCNShort, 288, 576, 0, 4, 0, false},
	{1, "500 Hz BPSK R=1/2", 500, "BPSK", "1/2", LDPCNShort, 288, 576, 7, 1, 0, true},
	{2, "500 Hz QPSK R=1/2", 500, "QPSK", "1/2", LDPCNShort, 288, 576, 7, 2, 0, true},
	{3, "2300 Hz BPSK R=1/2", 2300, "BPSK", "1/2", LDPCNLong, 576, 1152, 36, 1, 0, true},
	{4, "2300 Hz QPSK R=1/2", 2300, "QPSK", "1/2", LDPCNLong, 576, 1152, 36, 2, 0, true},
	{5, "2300 Hz QPSK R=3/4", 2300, "QPSK", "3/4", LDPCNLong, 576, 768, 36, 2, 0, true},
	{6, "2300 Hz 8PSK R=3/4", 2300, "8PSK", "3/4", LDPCNLong, 576, 768, 36, 3, 0, true},
	{7, "2300 Hz 16QAM R=3/4", 2300, "16QAM", "3/4", LDPCNLong, 576, 768, 36, 4, 0, true},
	{8, "2300 Hz 64QAM R=3/4", 2300, "64QAM", "3/4", LDPCNLong, 576, 768, 26, 6, 10, true},
}

// Frame types carried in data-frame headers and 48-bit control payloads.
const (
	FrameDATA    = 0x01
	FrameCONNECT = 0x10
	FrameCONACK  = 0x11
	FrameACK     = 0x12
	FrameNAK     = 0x13
	FramePING    = 0x14
	FrameDISC    = 0x15
	FrameID      = 0x16
	FrameOVER    = 0x17
	FrameBREAK   = 0x18
)

// Timing constants for v0.5.0 live turnaround.
const (
	TurnaroundMs    = 480
	ReplyMarginMs   = 300
	PostTXGuardMs   = 50
	IRSClearGuardMs = 50
	BusyHangMs      = 300
	PTTLeadMinMs    = 50
	PTTLeadMaxMs    = 80
)

// MaxPayload is the largest on-air payload that fits in one LDPC information block
// after the 5-byte header and 4-byte CRC-32C. Length is stored in 6 bits (0–63).
func MaxPayload(gear int) int {
	if gear < 0 || gear > MaxGear {
		return 0
	}
	n := Gears[gear].InfoBits/8 - HeaderLen - CRC32Size
	if n < 0 {
		return 0
	}
	if n > LenMask {
		n = LenMask
	}
	return n
}

// PackGearBurst encodes gear in bits 3–0 and burst length (1–8) in bits 6–4.
// A single-codeword burst leaves the gear byte equal to the gear index.
func PackGearBurst(gear, burstLen int) byte {
	if burstLen < 1 {
		burstLen = 1
	}
	if burstLen > MaxBurst {
		burstLen = MaxBurst
	}
	return byte(gear&0x0f) | byte(((burstLen-1)&7)<<4)
}

// UnpackGearBurst decodes the gear/burst header byte.
func UnpackGearBurst(b byte) (gear, burstLen int) {
	gear = int(b & 0x0f)
	burstLen = int((b>>4)&7) + 1
	return gear, burstLen
}

// DefaultBurst is the nominal ARQ burst size for a gear before SNR/QRN fallback.
func DefaultBurst(gear int) int {
	switch {
	case gear <= 2:
		return 1
	case gear <= 4:
		return 2
	case gear <= 6:
		return 4
	default:
		return 8
	}
}

// DataOFDMSymbols returns the number of data OFDM symbols needed to carry TxBits
// at the gear's bits-per-OFDM-symbol, including padding.
func DataOFDMSymbols(gear int) int {
	g := Gears[gear]
	if !g.OFDM {
		return 0
	}
	bps := g.DataCar * g.BitsPerCar
	return (g.TxBits + bps - 1) / bps
}

// Rate34 reports whether the gear uses the punctured R=3/4 code.
func Rate34(gear int) bool {
	if gear < 0 || gear > MaxGear {
		return false
	}
	return Gears[gear].Rate == "3/4"
}

// GearLabel returns the human-facing name of a speed-ladder gear.
// Gear 0 is shown as "L" (low/granny gear). Protocol frames, bitfields,
// gear indices, and TNC commands still encode that gear as integer 0.
func GearLabel(gear int) string {
	if gear == 0 {
		return "L"
	}
	return strconv.Itoa(gear)
}
