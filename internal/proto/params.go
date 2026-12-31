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
	MaxGear    = 10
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

// Waveform markers so callers can tell gear L, 16-FSK and OFDM apart
// without comparing bare wire codes.
const (
	WaveGearL    = "L"
	WaveFSK16    = "16-FSK"
	WaveOFDM     = "OFDM"
	WaveReserved = "reserved"
)

// Gear describes one rung of the adaptive speed ladder. Index is the
// permanent wire code. Label is the human-facing name and may change
// later without renumbering.
type Gear struct {
	Index      int
	Name       string
	Label      string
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
	Active     bool
	Wave       string
}

// Gears is the permanent 12-code table (wire codes 0..10). Code 4 is
// reserved and inactive in v0.7.0. Code 11 stays reserved and is not listed.
var Gears = []Gear{
	{Index: 0, Name: "Gear L 32-FSK R=1/4", Label: "L", BWHz: 500, Mod: "32-FSK", Rate: "1/4", LDPCN: 0, InfoBits: 288, TxBits: 1155, DataCar: 0, BitsPerCar: 5, Reserved: 0, OFDM: false, Active: true, Wave: WaveGearL},
	{Index: 1, Name: "Survival 16-FSK R=1/2", Label: "1", BWHz: 500, Mod: "16-FSK", Rate: "1/2", LDPCN: LDPCNShort, InfoBits: 288, TxBits: 576, DataCar: 0, BitsPerCar: 4, Reserved: 0, OFDM: false, Active: true, Wave: WaveFSK16},
	{Index: 2, Name: "500 Hz BPSK R=1/2", Label: "2", BWHz: 500, Mod: "BPSK", Rate: "1/2", LDPCN: LDPCNShort, InfoBits: 288, TxBits: 576, DataCar: 7, BitsPerCar: 1, Reserved: 0, OFDM: true, Active: true, Wave: WaveOFDM},
	{Index: 3, Name: "500 Hz QPSK R=1/2", Label: "3", BWHz: 500, Mod: "QPSK", Rate: "1/2", LDPCN: LDPCNShort, InfoBits: 288, TxBits: 576, DataCar: 7, BitsPerCar: 2, Reserved: 0, OFDM: true, Active: true, Wave: WaveOFDM},
	{Index: 4, Name: "reserved", Label: "reserved", BWHz: 0, Mod: "", Rate: "", LDPCN: 0, InfoBits: 0, TxBits: 0, DataCar: 0, BitsPerCar: 0, Reserved: 0, OFDM: false, Active: false, Wave: WaveReserved},
	{Index: 5, Name: "2300 Hz BPSK R=1/2", Label: "5", BWHz: 2300, Mod: "BPSK", Rate: "1/2", LDPCN: LDPCNLong, InfoBits: 576, TxBits: 1152, DataCar: 36, BitsPerCar: 1, Reserved: 0, OFDM: true, Active: true, Wave: WaveOFDM},
	{Index: 6, Name: "2300 Hz QPSK R=1/2", Label: "6", BWHz: 2300, Mod: "QPSK", Rate: "1/2", LDPCN: LDPCNLong, InfoBits: 576, TxBits: 1152, DataCar: 36, BitsPerCar: 2, Reserved: 0, OFDM: true, Active: true, Wave: WaveOFDM},
	{Index: 7, Name: "2300 Hz QPSK R=3/4", Label: "7", BWHz: 2300, Mod: "QPSK", Rate: "3/4", LDPCN: LDPCNLong, InfoBits: 576, TxBits: 768, DataCar: 36, BitsPerCar: 2, Reserved: 0, OFDM: true, Active: true, Wave: WaveOFDM},
	{Index: 8, Name: "2300 Hz 8PSK R=3/4", Label: "8", BWHz: 2300, Mod: "8PSK", Rate: "3/4", LDPCN: LDPCNLong, InfoBits: 576, TxBits: 768, DataCar: 36, BitsPerCar: 3, Reserved: 0, OFDM: true, Active: true, Wave: WaveOFDM},
	{Index: 9, Name: "2300 Hz 16QAM R=3/4", Label: "9", BWHz: 2300, Mod: "16QAM", Rate: "3/4", LDPCN: LDPCNLong, InfoBits: 576, TxBits: 768, DataCar: 36, BitsPerCar: 4, Reserved: 0, OFDM: true, Active: true, Wave: WaveOFDM},
	{Index: 10, Name: "2300 Hz 64QAM R=3/4", Label: "10", BWHz: 2300, Mod: "64QAM", Rate: "3/4", LDPCN: LDPCNLong, InfoBits: 576, TxBits: 768, DataCar: 26, BitsPerCar: 6, Reserved: 10, OFDM: true, Active: true, Wave: WaveOFDM},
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

// GearOK reports whether g is a listed wire code, including reserved 4.
func GearOK(g int) bool {
	return g >= 0 && g <= MaxGear && g < len(Gears)
}

// GearActive reports whether g is a transmittable wire code.
func GearActive(g int) bool {
	return GearOK(g) && Gears[g].Active
}

// IsGearL reports whether g is the gear L waveform (wire code 0).
func IsGearL(g int) bool {
	return GearOK(g) && Gears[g].Wave == WaveGearL
}

// IsFSK16 reports whether g is the 16-FSK survival waveform (wire code 1).
func IsFSK16(g int) bool {
	return GearOK(g) && Gears[g].Wave == WaveFSK16
}

// IsOFDMGear reports whether g is an active OFDM data gear.
func IsOFDMGear(g int) bool {
	return GearActive(g) && Gears[g].OFDM
}

// ActiveGears returns the active wire codes for bw in ladder order.
// 500 Hz uses [0, 1, 2, 3]; 2300 Hz uses every active code.
func ActiveGears(bw int) []int {
	out := make([]int, 0, len(Gears))
	for _, g := range Gears {
		if !g.Active {
			continue
		}
		if bw == 500 && g.Index > 3 {
			continue
		}
		out = append(out, g.Index)
	}
	return out
}

func gearInLadder(g int, ladder []int) int {
	for i, x := range ladder {
		if x == g {
			return i
		}
	}
	return -1
}

// NextGear moves to the next active code and stops at the top of the ladder.
func NextGear(g, bw int) int {
	ladder := ActiveGears(bw)
	if i := gearInLadder(g, ladder); i >= 0 {
		if i+1 < len(ladder) {
			return ladder[i+1]
		}
		return g
	}
	for _, x := range ladder {
		if x > g {
			return x
		}
	}
	if len(ladder) == 0 {
		return g
	}
	return ladder[len(ladder)-1]
}

// PrevGear moves to the previous active code and stops at the bottom.
func PrevGear(g, bw int) int {
	ladder := ActiveGears(bw)
	if i := gearInLadder(g, ladder); i >= 0 {
		if i > 0 {
			return ladder[i-1]
		}
		return g
	}
	for i := len(ladder) - 1; i >= 0; i-- {
		if ladder[i] < g {
			return ladder[i]
		}
	}
	if len(ladder) == 0 {
		return g
	}
	return ladder[0]
}

// StepGear moves delta active steps along the ladder for bw.
func StepGear(g, bw, delta int) int {
	if delta > 0 {
		for i := 0; i < delta; i++ {
			n := NextGear(g, bw)
			if n == g {
				return g
			}
			g = n
		}
		return g
	}
	for i := 0; i < -delta; i++ {
		n := PrevGear(g, bw)
		if n == g {
			return g
		}
		g = n
	}
	return g
}

// ClampGear maps an inactive or out-of-range code to the nearest active
// code at or below it, or the lowest active code. It never returns 4.
func ClampGear(g, bw int) int {
	ladder := ActiveGears(bw)
	if len(ladder) == 0 {
		return 0
	}
	best := ladder[0]
	for _, x := range ladder {
		if x <= g {
			best = x
		}
	}
	return best
}

// MaxPayload is the largest on-air payload that fits in one information
// block after the 5-byte header and 4-byte CRC-32C. Length is stored in
// 6 bits (0–63). Reserved and invalid codes return 0.
func MaxPayload(gear int) int {
	if !GearActive(gear) {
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
// Wire codes 0–3 send 1 frame; 5 and 6 send 2; 7 and 8 send 4; 9 and 10 send 8.
// Reserved 4 returns 1 and is never transmitted. Config.MaxBurst and MaxBurst
// still cap the result at the caller.
func DefaultBurst(gear int) int {
	switch gear {
	case 0, 1, 2, 3, 4:
		return 1
	case 5, 6:
		return 2
	case 7, 8:
		return 4
	case 9, 10:
		return 8
	default:
		return 1
	}
}

// DataOFDMSymbols returns the number of data OFDM symbols needed to carry TxBits
// at the gear's bits-per-OFDM-symbol, including padding.
func DataOFDMSymbols(gear int) int {
	if !IsOFDMGear(gear) {
		return 0
	}
	g := Gears[gear]
	bps := g.DataCar * g.BitsPerCar
	if bps <= 0 {
		return 0
	}
	return (g.TxBits + bps - 1) / bps
}

// Rate34 reports whether the gear uses the punctured R=3/4 code.
func Rate34(gear int) bool {
	if !GearOK(gear) {
		return false
	}
	return Gears[gear].Rate == "3/4"
}

// GearLabel returns the human-facing name of a speed-ladder gear.
// Labels equal the wire code except that code 0 is "L" and code 4 is
// "reserved". Labels stay separate from wire codes so a label can change
// later without renumbering.
func GearLabel(gear int) string {
	if GearOK(gear) {
		return Gears[gear].Label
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
