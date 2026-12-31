// Package proto holds IonLink wire-protocol constants shared by PHY, FEC, and ARQ.
package proto

import "strconv"

const (
	Version = "0.7.0-dev"

	// ProtoVersion is the 4-bit wire version carried in long control frames.
	ProtoVersion = 9

	SampleRate = 12000
	FFTSize    = 256
	CPLen      = 64
	SymbolLen  = FFTSize + CPLen // 320 samples, 26.667 ms
	WOLALen    = 8
	CenterHz   = 1500.0
	CenterBin  = 32

	// Default 2300 Hz chirp: 1000→2000 Hz, 80 ms halves.
	ChirpHzLo        = 1000.0
	ChirpHzHi        = 2000.0
	ChirpHzLo500     = 1250.0
	ChirpHzHi500     = 1750.0
	ChirpHalfSamp    = 960  // 80 ms
	ChirpSamples     = 1920 // 160 ms; data-frame preamble
	CtrlChirpCopies  = 2
	CtrlChirpSamples = ChirpSamples * CtrlChirpCopies // 320 ms double chirp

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

	// v0.6.0 control frames: 32-bit payload + CRC-16, R=1/4 K=7, 216 coded bits.
	CtrlPayloadBits    = 32
	CtrlCRCBits        = 16
	CtrlInfoBits       = CtrlPayloadBits + CtrlCRCBits // 48
	CtrlCodedBits      = 216                           // (48 + 6 tail) * 4
	CtrlInterleaveCols = 18

	// 2300 Hz control OFDM: 18 stride-2 bins, 38 symbols (30 data + 8 pilot).
	CtrlBins2300     = 18
	CtrlBinLo2300    = 16
	CtrlBinStride    = 2
	CtrlSymbols2300  = 38
	CtrlDataSyms2300 = 30
	CtrlPilotEvery   = 5
	CtrlRepeats      = 540 // 2.5 × 216
	CtrlShiftBins    = 6

	// 500 Hz control OFDM: 9 contiguous bins, 2× symbols.
	CtrlBins500     = 9
	CtrlSymbols500  = 76
	CtrlDataSyms500 = 60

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

// Frame types carried in data-frame headers and 32-bit control payloads.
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
	FrameACKOVER = 0x19 // ACK_OVER; 0x1A stays unused
	FrameSTATUS  = 0x1B
)

// Timing constants for live turnaround. Waits are counted in audio samples.
const (
	TurnaroundMs    = 350
	ReplyMarginMs   = 220
	PostTXGuardMs   = 50
	IRSClearGuardMs = 50
	BusyHangMs      = 300
	PTTLeadMinMs    = 50
	PTTLeadMaxMs    = 80

	// ReplyDelayMs is 50 ms turnaround plus 60 ms for audio chunks.
	ReplyDelayMs = 110
	// ShortWaitExtraMs is added to the 5.120 s short FSK reply airtime.
	// Short wait = 5.120 s + 900 ms = 6.020 s.
	ShortWaitExtraMs = 900
	// ShortWaitMs is the short-reply wait: 5.120 s frame + ShortWaitExtraMs.
	ShortWaitMs = 6020
	// LongWaitMs is the longer wait for a short reply after OVER, STATUS, or a
	// repeated data burst: 5.120 s + 1.900 s = 7.020 s. It is not a wait for
	// an 8.704 s long frame; long replies in this release use ConackWaitMs.
	LongWaitMs = 7020
	// ConackWaitMs is the caller's wait for CONACK or a refusal after each
	// CONNECT, and the DISC sender's wait for the DISC+ID echo.
	ConackWaitMs = 10600
	// IDRoomWaitMs is the reply wait when the peer's last ID is at least
	// IDRoomSec old at the end of our transmission, leaving room for a long reply.
	IDRoomWaitMs = 10600
	// IDRoomSec is 7:50 since lastPeerID: leave room for a long reply.
	IDRoomSec = 470
	// IDDueSec is 8:00 since lastOwnID: our ID is due.
	IDDueSec = 480
	// IDForceQuietSec is 9:30: the listener sends an ID when the channel is quiet.
	IDForceQuietSec = 570
	// IDForceAnySec is 9:45: the listener sends an ID regardless of channel.
	IDForceAnySec = 585
	// CallMaxRetry is the number of CONNECT repeats after the first try.
	// Five CONNECT frames are sent in total. Independent of Config.MaxRetry.
	CallMaxRetry = 4
	// OverHoldMs is how long a caller with no data waits before the first OVER.
	OverHoldMs = 800
	// FirstTXMaxMs is the longest first transmission after OVER.
	FirstTXMaxMs = 5120
	// IdleStatusPeriodMs is the idle STATUS poll interval once the holder is idle.
	IdleStatusPeriodMs = 75000
	// ListenerNoLockMs is the listener's quiet wait before DISC. Only time
	// with no RX lock held is counted.
	ListenerNoLockMs = 7000
	// DiscHoldSec is how long B answers a repeated DISC+ID after its first echo.
	DiscHoldSec = 40
	// RXLockSlackMs is added to the locked frame length for the RX-lock hold.
	RXLockSlackMs = 500
	// SilentSessionSec ends a session with no valid frame.
	SilentSessionSec = 270
	// TeardownLimitSec bounds an orderly hang-up.
	TeardownLimitSec = 90
	// IdleLimitSec is the default holder idle hang-up. In Config, 0 means this
	// default and a negative value means never.
	IdleLimitSec = 600
	// IdleListenExtraSec is how much later the listener hangs up if the holder is gone.
	IdleListenExtraSec = 60
	// RetryJitterCallerMaxMs is the caller's extra delay after a wait expires.
	RetryJitterCallerMaxMs = 250
	// RetryJitterPeerMinMs and RetryJitterPeerMaxMs bound the other station's delay.
	RetryJitterPeerMinMs = 250
	RetryJitterPeerMaxMs = 600
)

// ChirpBand returns the up-chirp start/stop frequencies for a bandwidth mode.
func ChirpBand(bw int) (lo, hi float64) {
	if bw == 500 {
		return ChirpHzLo500, ChirpHzHi500
	}
	return ChirpHzLo, ChirpHzHi
}

// ChirpBandwidthHz is the LFM sweep width used for CFO from peak lag.
func ChirpBandwidthHz(bw int) float64 {
	lo, hi := ChirpBand(bw)
	return hi - lo
}

// CtrlOFDMSymbols is the control-body OFDM symbol count for a bandwidth mode.
func CtrlOFDMSymbols(bw int) int {
	if bw == 500 {
		return CtrlSymbols500
	}
	return CtrlSymbols2300
}

// CtrlBodySamples is the control OFDM body length (no WOLA tail).
func CtrlBodySamples(bw int) int {
	return CtrlOFDMSymbols(bw) * SymbolLen
}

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

// PackGearBurst encodes gear in bits 3–0 and frames still to come after this
// one (0–7) in bits 6–4. A last or only frame leaves the gear byte equal to
// the gear index.
func PackGearBurst(gear, framesLeft int) byte {
	if framesLeft < 0 {
		framesLeft = 0
	}
	if framesLeft > MaxBurst-1 {
		framesLeft = MaxBurst - 1
	}
	return byte(gear&0x0f) | byte((framesLeft&7)<<4)
}

// UnpackGearBurst decodes the gear/burst header byte. framesLeft is the
// number of frames still to come after this one in the same burst.
func UnpackGearBurst(b byte) (gear, framesLeft int) {
	gear = int(b & 0x0f)
	framesLeft = int((b >> 4) & 7)
	return gear, framesLeft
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

// TypeNibble maps an 8-bit frame type onto the 4-bit control Type field.
func TypeNibble(t byte) byte {
	switch t {
	case FrameCONNECT:
		return 0
	case FrameCONACK:
		return 1
	case FrameACK:
		return 2
	case FrameNAK:
		return 3
	case FramePING:
		return 4
	case FrameDISC:
		return 5
	case FrameID:
		return 6
	case FrameOVER:
		return 7
	case FrameBREAK:
		return 8
	case FrameACKOVER:
		// Host code 0x19. Nibble 9 was unused on the control wire.
		// Nibble 10 stays free with 0x1A.
		return 9
	case FrameSTATUS:
		return 11
	default:
		return t & 0x0f
	}
}

// TypeFromNibble restores the 8-bit frame type from the 4-bit control field.
func TypeFromNibble(n byte) byte {
	switch n & 0x0f {
	case 0:
		return FrameCONNECT
	case 1:
		return FrameCONACK
	case 2:
		return FrameACK
	case 3:
		return FrameNAK
	case 4:
		return FramePING
	case 5:
		return FrameDISC
	case 6:
		return FrameID
	case 7:
		return FrameOVER
	case 8:
		return FrameBREAK
	case 9:
		return FrameACKOVER
	case 11:
		return FrameSTATUS
	default:
		return n & 0x0f
	}
}
