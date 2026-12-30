// Slow FSK control frames for IonLink v0.7.0. These helpers do not integrate
// with the engine or ARQ.
package phy

import (
	"fmt"
	"github.com/e14tech/ionlink/internal/fec"
	"strings"
	"unicode"
)

const (
	fskCtrlSampleRate = 12000
	fskCtrlSymSamp    = 384 // 32 ms
	fskCtrlNTones     = 16
	fskCtrlToneLoHz   = 1250.0
	fskCtrlToneSpace  = 31.25
	fskCtrlRampSamp   = 48                        // 4 ms raised-cosine frequency ramp
	fskCtrlFadeSamp   = 24                        // 2 ms raised-cosine amplitude fade
	fskCtrlPeakAmp    = 0.20 * 1.4142135623730951 // 0.20 * sqrt(2)

	fskCtrlShortPayloadBits = 34
	fskCtrlLongPayloadBits  = 104
	fskCtrlCRC16Bits        = 16
	fskCtrlCRC24Bits        = 24
	fskCtrlConvTailBits     = 6

	fskCtrlShortInfoBits   = fskCtrlShortPayloadBits + fskCtrlCRC16Bits // 50
	fskCtrlLongInfoBits    = fskCtrlLongPayloadBits + fskCtrlCRC24Bits  // 128
	fskCtrlShortMotherBits = (fskCtrlShortInfoBits + fskCtrlConvTailBits) * 4
	fskCtrlLongMotherBits  = (fskCtrlLongInfoBits + fskCtrlConvTailBits) * 2
	fskCtrlShortRepeats    = 2
	fskCtrlLongRepeats     = 3
	fskCtrlShortCodedBits  = fskCtrlShortMotherBits * fskCtrlShortRepeats // 448
	fskCtrlLongCodedBits   = fskCtrlLongMotherBits * fskCtrlLongRepeats   // 804
	fskCtrlShortIlvS       = 277
	fskCtrlLongIlvS        = 497

	fskCtrlShortDataSyms  = 112
	fskCtrlLongDataSyms   = 201
	fskCtrlShortSyncSyms  = 48
	fskCtrlLongSyncSyms   = 71
	fskCtrlShortTotalSyms = 160
	fskCtrlLongTotalSyms  = 272
	FSKCtrlShortSamples   = fskCtrlShortTotalSyms * fskCtrlSymSamp // 61440
	FSKCtrlLongSamples    = fskCtrlLongTotalSyms * fskCtrlSymSamp  // 104448

	fskCtrlCallsignBits = 41
	fskCtrlCQRaw        = uint64(0x1FFFFFFFFFF)
	FSKCtrlVersionV070  = 9

	fskCtrlSearchCFOMin = -60.0
	fskCtrlSearchCFOMax = 60.0
)

// Length is the slow-control frame duration class.
type FSKCtrlLength int

const (
	FSKCtrlLengthShort FSKCtrlLength = 1
	FSKCtrlLengthLong  FSKCtrlLength = 2
)

func (l FSKCtrlLength) String() string {
	switch l {
	case FSKCtrlLengthShort:
		return "short"
	case FSKCtrlLengthLong:
		return "long"
	default:
		return "unknown"
	}
}

// Valid reports whether l is a short or long slow-control length.
func (l FSKCtrlLength) Valid() bool {
	return l == FSKCtrlLengthShort || l == FSKCtrlLengthLong
}

func (l FSKCtrlLength) PayloadBits() int {
	if l == FSKCtrlLengthLong {
		return fskCtrlLongPayloadBits
	}
	return fskCtrlShortPayloadBits
}

func (l FSKCtrlLength) TotalSyms() int {
	if l == FSKCtrlLengthLong {
		return fskCtrlLongTotalSyms
	}
	return fskCtrlShortTotalSyms
}

func (l FSKCtrlLength) Samples() int {
	if l == FSKCtrlLengthLong {
		return FSKCtrlLongSamples
	}
	return FSKCtrlShortSamples
}

func (l FSKCtrlLength) CodedBits() int {
	if l == FSKCtrlLengthLong {
		return fskCtrlLongCodedBits
	}
	return fskCtrlShortCodedBits
}

func (l FSKCtrlLength) MotherBits() int {
	if l == FSKCtrlLengthLong {
		return fskCtrlLongMotherBits
	}
	return fskCtrlShortMotherBits
}

func (l FSKCtrlLength) Repeats() int {
	if l == FSKCtrlLengthLong {
		return fskCtrlLongRepeats
	}
	return fskCtrlShortRepeats
}

func (l FSKCtrlLength) IlvS() int {
	if l == FSKCtrlLengthLong {
		return fskCtrlLongIlvS
	}
	return fskCtrlShortIlvS
}

func (l FSKCtrlLength) InfoBits() int {
	if l == FSKCtrlLengthLong {
		return fskCtrlLongInfoBits
	}
	return fskCtrlShortInfoBits
}

// ToneHz returns the centre frequency of tone k (0..15), optionally shifted by cfoHz.
func fskCtrlToneHz(k int, cfoHz float64) float64 { return mfskToneHz(mfskCtrl, k, cfoHz) }

var (
	fskCtrlShortSyncStart = [24]int{4, 8, 14, 11, 5, 12, 0, 7, 4, 7, 15, 6, 11, 7, 5, 9, 3, 6, 8, 3, 14, 10, 15, 1}
	fskCtrlShortSyncEnd   = [24]int{12, 10, 2, 6, 1, 1, 12, 0, 1, 15, 8, 13, 4, 13, 12, 11, 9, 3, 6, 1, 1, 12, 8, 2}

	fskCtrlLongSyncStart  = [24]int{10, 0, 3, 11, 1, 0, 3, 3, 6, 1, 5, 7, 4, 7, 6, 10, 9, 1, 8, 0, 10, 8, 2, 5}
	fskCtrlLongSyncMiddle = [24]int{6, 13, 9, 11, 8, 2, 13, 12, 15, 15, 12, 11, 11, 3, 4, 4, 10, 1, 10, 3, 15, 12, 3, 8}
	fskCtrlLongSyncEnd    = [23]int{10, 2, 14, 6, 10, 5, 7, 11, 10, 14, 3, 13, 6, 2, 10, 5, 14, 1, 9, 10, 13, 2, 8}
)

type fskCtrlSyncGroup struct {
	pos   int
	tones []int
}

func fskCtrlSyncGroups(length FSKCtrlLength) []fskCtrlSyncGroup {
	if length == FSKCtrlLengthLong {
		return []fskCtrlSyncGroup{
			{0, fskCtrlLongSyncStart[:]},
			{124, fskCtrlLongSyncMiddle[:]},
			{249, fskCtrlLongSyncEnd[:]},
		}
	}
	return []fskCtrlSyncGroup{
		{0, fskCtrlShortSyncStart[:]},
		{136, fskCtrlShortSyncEnd[:]},
	}
}

func fskCtrlDataPositions(length FSKCtrlLength) []int {
	n := length.TotalSyms()
	used := make([]bool, n)
	for _, g := range fskCtrlSyncGroups(length) {
		for i := range g.tones {
			used[g.pos+i] = true
		}
	}
	out := make([]int, 0, n)
	for i := 0; i < n; i++ {
		if !used[i] {
			out = append(out, i)
		}
	}
	return out
}

func fskCtrlPow37_6() uint64 {
	var v uint64 = 1
	for i := 0; i < 6; i++ {
		v *= 37
	}
	return v
}

func fskCtrlCheckWidth(name string, val, width int) error {
	if width <= 0 || width > 62 {
		return fmt.Errorf("%s: invalid width %d", name, width)
	}
	if val < 0 || val >= 1<<width {
		return fmt.Errorf("%s: value %d does not fit in %d bits", name, val, width)
	}
	return nil
}

func fskCtrlPutBits(dst []byte, off, val, width int) {
	for i := 0; i < width; i++ {
		dst[off+i] = byte((val >> (width - 1 - i)) & 1)
	}
}

func fskCtrlGetBits(src []byte, off, width int) int {
	v := 0
	for i := 0; i < width; i++ {
		v = (v << 1) | int(src[off+i]&1)
	}
	return v
}

func fskCtrlPutBits64(dst []byte, off int, val uint64, width int) {
	for i := 0; i < width; i++ {
		dst[off+i] = byte((val >> (width - 1 - i)) & 1)
	}
}

func fskCtrlGetBits64(src []byte, off, width int) uint64 {
	var v uint64
	for i := 0; i < width; i++ {
		v = (v << 1) | uint64(src[off+i]&1)
	}
	return v
}

func fskCtrlBitsEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i]&1 != b[i]&1 {
			return false
		}
	}
	return true
}

func fskCtrlCloneBits(b []byte) []byte {
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func fskCtrlAppendBitCRC16(payload []byte) []byte {
	crc := fskCtrlCRC16BitsMSB(payload)
	out := make([]byte, len(payload)+fskCtrlCRC16Bits)
	copy(out, payload)
	fskCtrlPutBits(out, len(payload), int(crc), fskCtrlCRC16Bits)
	return out
}

func fskCtrlAppendBitCRC24(payload []byte) []byte {
	crc := fskCtrlCRC24BitsMSB(payload)
	out := make([]byte, len(payload)+fskCtrlCRC24Bits)
	copy(out, payload)
	fskCtrlPutBits(out, len(payload), int(crc), fskCtrlCRC24Bits)
	return out
}

func fskCtrlCheckBitCRC16(info []byte) bool {
	if len(info) < fskCtrlShortPayloadBits+fskCtrlCRC16Bits {
		return false
	}
	payload := info[:fskCtrlShortPayloadBits]
	got := fskCtrlGetBits(info, fskCtrlShortPayloadBits, fskCtrlCRC16Bits)
	return int(fskCtrlCRC16BitsMSB(payload)) == got
}

func fskCtrlCheckBitCRC24(info []byte) bool {
	if len(info) < fskCtrlLongPayloadBits+fskCtrlCRC24Bits {
		return false
	}
	payload := info[:fskCtrlLongPayloadBits]
	got := fskCtrlGetBits(info, fskCtrlLongPayloadBits, fskCtrlCRC24Bits)
	return int(fskCtrlCRC24BitsMSB(payload)) == got
}

// SNRCodeFromDB maps an SNR in dB to the 6-bit SNR code, clamped to -24..+39 dB.
func FSKCtrlSNRCodeFromDB(snrDB int) int {
	if snrDB < -24 {
		snrDB = -24
	}
	if snrDB > 39 {
		snrDB = 39
	}
	return snrDB + 24
}

// SNRDBFromCode maps a 6-bit SNR code to dB (code - 24).
func FSKCtrlSNRDBFromCode(code int) int {
	return code - 24
}

func fskCtrlGrayMap(v int) int { return mfskGrayMap(v) }

func fskCtrlGrayUnmap(tone int) int {
	v := tone
	v ^= v >> 1
	v ^= v >> 2
	v ^= v >> 4
	return v & 15
}

// CRC16CCITT computes CRC-16/CCITT-FALSE over bytes (poly 0x1021, init 0xFFFF).
func fskCtrlCRC16CCITT(data []byte) uint16 {
	return fec.CRC16CCITT(data)
}

// CRC16BitsMSB computes CRC-16/CCITT-FALSE over a 0/1 bit slice, MSB-first,
// without padding extra zero bits.
func fskCtrlCRC16BitsMSB(bits []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, b := range bits {
		msb := (crc >> 15) & 1
		crc <<= 1
		if msb^uint16(b&1) != 0 {
			crc ^= 0x1021
		}
	}
	return crc
}

// CRC24OpenPGP computes CRC-24/OPENPGP over bytes in standard non-augmented
// form: poly 0x864CFB, init 0xB704CE, MSB-first, no final XOR.
func fskCtrlCRC24OpenPGP(data []byte) uint32 {
	crc := uint32(0xB704CE)
	for _, b := range data {
		crc ^= uint32(b) << 16
		for i := 0; i < 8; i++ {
			crc <<= 1
			if crc&0x1000000 != 0 {
				crc ^= 0x1864CFB
			}
			crc &= 0xFFFFFF
		}
	}
	return crc
}

// CRC24BitsMSB computes CRC-24/OPENPGP over a 0/1 bit slice, MSB-first,
// without feeding extra zero bits.
func fskCtrlCRC24BitsMSB(bits []byte) uint32 {
	crc := uint32(0xB704CE)
	for _, b := range bits {
		msb := (crc >> 23) & 1
		crc = (crc << 1) & 0xFFFFFF
		if msb^uint32(b&1) != 0 {
			crc ^= 0x864CFB
		}
	}
	return crc
}

// CRC32C is the Castagnoli CRC-32, reused from fec for the reference vector.
func fskCtrlCRC32C(data []byte) uint32 {
	return fec.CRC32C(data)
}

const fskCtrlCallAlphabet = " ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

var fskCtrlP37_6 = fskCtrlPow37_6()

func fskCtrlAlphabetIndex(c byte) int {
	switch {
	case c == ' ':
		return 0
	case c >= 'A' && c <= 'Z':
		return int(c-'A') + 1
	case c >= '0' && c <= '9':
		return int(c-'0') + 27
	default:
		return -1
	}
}

func fskCtrlIsBaseChar(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// PackCallsign encodes a station callsign into 41 bits. CQ is not accepted;
// use PackTo for the destination field.
func PackFSKCtrlCallsign(s string) (uint64, error) {
	raw, err := fskCtrlPackCallsign(s, false)
	return raw, err
}

// PackTo encodes a destination: a callsign or the special value CQ.
func PackFSKCtrlCallsignTo(s string) (uint64, error) {
	return fskCtrlPackCallsign(s, true)
}

func fskCtrlPackCallsign(s string, allowCQ bool) (uint64, error) {
	if s == "" {
		return 0, fmt.Errorf("empty callsign")
	}
	for _, r := range s {
		if r > unicode.MaxASCII {
			return 0, fmt.Errorf("invalid callsign %q", s)
		}
	}
	up := strings.ToUpper(s)
	if strings.HasPrefix(up, " ") {
		return 0, fmt.Errorf("leading space in callsign")
	}
	up = strings.TrimRight(up, " ")
	if up == "" {
		return 0, fmt.Errorf("empty callsign")
	}
	if strings.Contains(up, " ") {
		return 0, fmt.Errorf("internal space in callsign")
	}
	if up == "CQ" {
		if allowCQ {
			return fskCtrlCQRaw, nil
		}
		return 0, fmt.Errorf("CQ is not a station callsign")
	}

	base, suffix, err := fskCtrlSplitCallsign(up)
	if err != nil {
		return 0, err
	}
	if len(base) < 1 || len(base) > 6 {
		return 0, fmt.Errorf("callsign base %q must be 1-6 characters", base)
	}
	for i := 0; i < len(base); i++ {
		if !fskCtrlIsBaseChar(base[i]) {
			return 0, fmt.Errorf("invalid base character in %q", s)
		}
	}
	code, err := fskCtrlSuffixCode(suffix)
	if err != nil {
		return 0, err
	}
	padded := base
	for len(padded) < 6 {
		padded += " "
	}
	var baseVal uint64
	for i := 0; i < 6; i++ {
		idx := fskCtrlAlphabetIndex(padded[i])
		if idx < 0 {
			return 0, fmt.Errorf("invalid callsign %q", s)
		}
		baseVal = baseVal*37 + uint64(idx)
	}
	return uint64(code)*fskCtrlP37_6 + baseVal, nil
}

func fskCtrlSplitCallsign(up string) (base, suffix string, err error) {
	switch {
	case strings.HasSuffix(up, "/MM"):
		return up[:len(up)-3], "/MM", nil
	case strings.HasSuffix(up, "/AM"):
		return up[:len(up)-3], "/AM", nil
	case strings.HasSuffix(up, "/QRP"):
		return up[:len(up)-4], "/QRP", nil
	}
	if i := strings.LastIndexByte(up, '/'); i >= 0 {
		if i == 0 || i != len(up)-2 {
			return "", "", fmt.Errorf("unsupported callsign suffix in %q", up)
		}
		return up[:i], up[i:], nil
	}
	if i := strings.LastIndexByte(up, '-'); i >= 0 {
		if i == 0 || i == len(up)-1 {
			return "", "", fmt.Errorf("unsupported callsign suffix in %q", up)
		}
		return up[:i], up[i:], nil
	}
	return up, "", nil
}

func fskCtrlSuffixCode(suffix string) (int, error) {
	if suffix == "" {
		return 0, nil
	}
	switch suffix {
	case "/MM":
		return 52, nil
	case "/AM":
		return 53, nil
	case "/QRP":
		return 54, nil
	}
	if len(suffix) == 2 && suffix[0] == '/' {
		c := suffix[1]
		if c >= '0' && c <= '9' {
			return 16 + int(c-'0'), nil
		}
		if c >= 'A' && c <= 'Z' {
			return 26 + int(c-'A'), nil
		}
		return 0, fmt.Errorf("unsupported callsign suffix %q", suffix)
	}
	if len(suffix) >= 2 && suffix[0] == '-' {
		n := 0
		for i := 1; i < len(suffix); i++ {
			if suffix[i] < '0' || suffix[i] > '9' {
				return 0, fmt.Errorf("unsupported callsign suffix %q", suffix)
			}
			n = n*10 + int(suffix[i]-'0')
			if n > 15 {
				return 0, fmt.Errorf("unsupported callsign suffix %q", suffix)
			}
		}
		if n < 1 || n > 15 {
			return 0, fmt.Errorf("unsupported callsign suffix %q", suffix)
		}
		// Reject non-canonical forms such as -07.
		if suffix != fmt.Sprintf("-%d", n) {
			return 0, fmt.Errorf("unsupported callsign suffix %q", suffix)
		}
		return n, nil
	}
	return 0, fmt.Errorf("unsupported callsign suffix %q", suffix)
}

// UnpackCallsign decodes a 41-bit callsign value. CQ is returned as "CQ".
func UnpackFSKCtrlCallsign(raw uint64) (string, error) {
	if raw == fskCtrlCQRaw {
		return "CQ", nil
	}
	if raw == 0 || raw >= 512*fskCtrlP37_6 {
		return "", fmt.Errorf("reserved callsign value 0x%X", raw)
	}
	if raw > fskCtrlCQRaw {
		return "", fmt.Errorf("callsign value exceeds 41 bits")
	}
	suf := int(raw / fskCtrlP37_6)
	baseVal := raw % fskCtrlP37_6
	if suf > 54 {
		return "", fmt.Errorf("reserved suffix code %d", suf)
	}
	var chars [6]byte
	for i := 5; i >= 0; i-- {
		idx := int(baseVal % 37)
		baseVal /= 37
		chars[i] = fskCtrlCallAlphabet[idx]
	}
	base := strings.TrimRight(string(chars[:]), " ")
	if base == "" {
		return "", fmt.Errorf("empty callsign base")
	}
	// Interior spaces are not produced by a well-formed encode, but reject them.
	if strings.Contains(strings.TrimRight(string(chars[:]), " "), " ") {
		return "", fmt.Errorf("invalid callsign padding")
	}
	sufStr, err := fskCtrlSuffixString(suf)
	if err != nil {
		return "", err
	}
	return base + sufStr, nil
}

func fskCtrlSuffixString(code int) (string, error) {
	switch {
	case code == 0:
		return "", nil
	case code >= 1 && code <= 15:
		return fmt.Sprintf("-%d", code), nil
	case code >= 16 && code <= 25:
		return fmt.Sprintf("/%c", '0'+byte(code-16)), nil
	case code >= 26 && code <= 51:
		return fmt.Sprintf("/%c", 'A'+byte(code-26)), nil
	case code == 52:
		return "/MM", nil
	case code == 53:
		return "/AM", nil
	case code == 54:
		return "/QRP", nil
	default:
		return "", fmt.Errorf("reserved suffix code %d", code)
	}
}

// Short types.
const (
	FSKCtrlShortACK     = 2
	FSKCtrlShortNAK     = 3
	FSKCtrlShortDISC    = 5
	FSKCtrlShortOVER    = 7
	FSKCtrlShortBREAK   = 8
	FSKCtrlShortACKOVER = 9
	FSKCtrlShortSTATUS  = 11
)

// Long purposes.
const (
	FSKCtrlPurposeCall      = 0
	FSKCtrlPurposeAnswer    = 1
	FSKCtrlPurposeRefusal   = 2
	FSKCtrlPurposeStationID = 3
)

// Station ID kinds.
const (
	FSKCtrlIDKindStandalone = 0
	FSKCtrlIDKindACKID      = 1
)

// ShortFrame is a 34-bit slow short control payload.
type FSKCtrlShortFrame struct {
	Type     int
	Session  int
	Reserved bool // set on unpack for reserved types and type 5
	APP      bool
	SACK     int
	NextExp  int
	Gear     int
	Length   int
	Turn     int
	SNRCode  int
	SNRDB    int
}

// AckIDInner is the 41-bit payload carried in "to" when purpose=3 and kind=1.
type FSKCtrlAckIDInner struct {
	Type     int
	APP      bool
	SACK     int
	NextExp  int
	Gear     int
	Length   int
	Turn     int
	SNRCode  int
	SNRDB    int
	Echo     bool
	Spare    int
	Reserved bool
}

// LongFrame is a 104-bit slow long control payload.
type FSKCtrlLongFrame struct {
	Version      int
	Purpose      int
	Session      int
	To           string
	From         string
	ToRaw        uint64
	FromRaw      uint64
	Bandwidth    int
	FeatureLevel int
	TestOnly     bool
	AgreedLevel  int
	FirstGear    int
	Reason       int
	Kind         int
	Final        bool
	Inner        FSKCtrlAckIDInner
	Reserved     bool
}

func fskCtrlShortTypeReserved(t int) bool {
	switch t {
	case FSKCtrlShortACK, FSKCtrlShortNAK, FSKCtrlShortOVER, FSKCtrlShortBREAK, FSKCtrlShortACKOVER, FSKCtrlShortSTATUS:
		return false
	default:
		return true
	}
}

func fskCtrlAckLike(t int) bool {
	return t == FSKCtrlShortACK || t == FSKCtrlShortNAK || t == FSKCtrlShortBREAK
}

func fskCtrlTurnLike(t int) bool {
	return t == FSKCtrlShortOVER || t == FSKCtrlShortACKOVER || t == FSKCtrlShortSTATUS
}

// PackShort packs a short-frame payload into 34 MSB-first bits.
func PackFSKCtrlShort(f FSKCtrlShortFrame) ([]byte, error) {
	if err := fskCtrlCheckWidth("type", f.Type, 4); err != nil {
		return nil, err
	}
	if fskCtrlShortTypeReserved(f.Type) {
		return nil, fmt.Errorf("short type %d is reserved", f.Type)
	}
	if err := fskCtrlCheckWidth("session", f.Session, 8); err != nil {
		return nil, err
	}
	bits := make([]byte, fskCtrlShortPayloadBits)
	fskCtrlPutBits(bits, 0, f.Type, 4)
	fskCtrlPutBits(bits, 4, f.Session, 8)
	switch {
	case fskCtrlAckLike(f.Type):
		if f.APP {
			bits[12] = 1
		}
		if err := fskCtrlCheckWidth("SACK", f.SACK, 7); err != nil {
			return nil, err
		}
		if err := fskCtrlCheckWidth("next_exp", f.NextExp, 8); err != nil {
			return nil, err
		}
		if err := fskCtrlCheckWidth("gear", f.Gear, 4); err != nil {
			return nil, err
		}
		if err := fskCtrlCheckWidth("length_code", f.Length, 2); err != nil {
			return nil, err
		}
		fskCtrlPutBits(bits, 13, f.SACK, 7)
		fskCtrlPutBits(bits, 20, f.NextExp, 8)
		fskCtrlPutBits(bits, 28, f.Gear, 4)
		fskCtrlPutBits(bits, 32, f.Length, 2)
	case fskCtrlTurnLike(f.Type):
		if err := fskCtrlCheckWidth("turn", f.Turn, 8); err != nil {
			return nil, err
		}
		code := f.SNRCode
		if err := fskCtrlCheckWidth("SNR code", code, 6); err != nil {
			return nil, err
		}
		if err := fskCtrlCheckWidth("gear", f.Gear, 4); err != nil {
			return nil, err
		}
		fskCtrlPutBits(bits, 12, f.Turn, 8)
		fskCtrlPutBits(bits, 20, code, 6)
		// bits 26..27 zero
		fskCtrlPutBits(bits, 28, f.Gear, 4)
		// bits 32..33 reserved zero
	}
	return bits, nil
}

// UnpackShort unpacks a 34-bit short payload. Reserved types, including type 5,
// are reported with Reserved set and a nil error.
func UnpackFSKCtrlShort(bits []byte) (FSKCtrlShortFrame, error) {
	if len(bits) != fskCtrlShortPayloadBits {
		return FSKCtrlShortFrame{}, fmt.Errorf("short payload length %d, want %d", len(bits), fskCtrlShortPayloadBits)
	}
	f := FSKCtrlShortFrame{
		Type:    fskCtrlGetBits(bits, 0, 4),
		Session: fskCtrlGetBits(bits, 4, 8),
	}
	if fskCtrlShortTypeReserved(f.Type) {
		f.Reserved = true
		return f, nil
	}
	switch {
	case fskCtrlAckLike(f.Type):
		f.APP = bits[12]&1 != 0
		f.SACK = fskCtrlGetBits(bits, 13, 7)
		f.NextExp = fskCtrlGetBits(bits, 20, 8)
		f.Gear = fskCtrlGetBits(bits, 28, 4)
		f.Length = fskCtrlGetBits(bits, 32, 2)
	case fskCtrlTurnLike(f.Type):
		f.Turn = fskCtrlGetBits(bits, 12, 8)
		f.SNRCode = fskCtrlGetBits(bits, 20, 6)
		f.SNRDB = FSKCtrlSNRDBFromCode(f.SNRCode)
		f.Gear = fskCtrlGetBits(bits, 28, 4)
	}
	return f, nil
}

func fskCtrlPackInner(in FSKCtrlAckIDInner) (uint64, error) {
	if err := fskCtrlCheckWidth("inner type", in.Type, 4); err != nil {
		return 0, err
	}
	bits := make([]byte, fskCtrlCallsignBits)
	fskCtrlPutBits(bits, 0, in.Type, 4)
	switch {
	case fskCtrlAckLike(in.Type):
		if in.APP {
			bits[4] = 1
		}
		if err := fskCtrlCheckWidth("SACK", in.SACK, 7); err != nil {
			return 0, err
		}
		if err := fskCtrlCheckWidth("next_exp", in.NextExp, 8); err != nil {
			return 0, err
		}
		if err := fskCtrlCheckWidth("gear", in.Gear, 4); err != nil {
			return 0, err
		}
		if err := fskCtrlCheckWidth("length_code", in.Length, 2); err != nil {
			return 0, err
		}
		if in.Spare != 0 {
			return 0, fmt.Errorf("ACK_ID spare must be 0")
		}
		fskCtrlPutBits(bits, 5, in.SACK, 7)
		fskCtrlPutBits(bits, 12, in.NextExp, 8)
		fskCtrlPutBits(bits, 20, in.Gear, 4)
		fskCtrlPutBits(bits, 24, in.Length, 2)
		// spare bits 26..40 stay 0
	case fskCtrlTurnLike(in.Type):
		if err := fskCtrlCheckWidth("turn", in.Turn, 8); err != nil {
			return 0, err
		}
		code := in.SNRCode
		if err := fskCtrlCheckWidth("SNR code", code, 6); err != nil {
			return 0, err
		}
		if err := fskCtrlCheckWidth("gear", in.Gear, 4); err != nil {
			return 0, err
		}
		if in.Spare != 0 {
			return 0, fmt.Errorf("ACK_ID spare must be 0")
		}
		fskCtrlPutBits(bits, 4, in.Turn, 8)
		fskCtrlPutBits(bits, 12, code, 6)
		fskCtrlPutBits(bits, 20, in.Gear, 4)
		// spare bits 26..40 stay 0
	case in.Type == FSKCtrlShortDISC:
		if err := fskCtrlCheckWidth("next_exp", in.NextExp, 8); err != nil {
			return 0, err
		}
		if err := fskCtrlCheckWidth("gear", in.Gear, 4); err != nil {
			return 0, err
		}
		if in.Spare != 0 {
			return 0, fmt.Errorf("ACK_ID spare must be 0")
		}
		if in.Echo {
			bits[11] = 1
		}
		fskCtrlPutBits(bits, 12, in.NextExp, 8)
		fskCtrlPutBits(bits, 20, in.Gear, 4)
		// spare bits 26..40 stay 0
	default:
		return 0, fmt.Errorf("ACK_ID inner type %d is reserved", in.Type)
	}
	return fskCtrlGetBits64(bits, 0, fskCtrlCallsignBits), nil
}

func fskCtrlUnpackInner(raw uint64) (FSKCtrlAckIDInner, error) {
	bits := make([]byte, fskCtrlCallsignBits)
	fskCtrlPutBits64(bits, 0, raw, fskCtrlCallsignBits)
	in := FSKCtrlAckIDInner{Type: fskCtrlGetBits(bits, 0, 4)}
	switch {
	case fskCtrlAckLike(in.Type):
		in.APP = bits[4]&1 != 0
		in.SACK = fskCtrlGetBits(bits, 5, 7)
		in.NextExp = fskCtrlGetBits(bits, 12, 8)
		in.Gear = fskCtrlGetBits(bits, 20, 4)
		in.Length = fskCtrlGetBits(bits, 24, 2)
		// spare bits ignored on receive
	case fskCtrlTurnLike(in.Type):
		in.Turn = fskCtrlGetBits(bits, 4, 8)
		in.SNRCode = fskCtrlGetBits(bits, 12, 6)
		in.SNRDB = FSKCtrlSNRDBFromCode(in.SNRCode)
		in.Gear = fskCtrlGetBits(bits, 20, 4)
	case in.Type == FSKCtrlShortDISC:
		in.Echo = bits[11]&1 != 0
		in.NextExp = fskCtrlGetBits(bits, 12, 8)
		in.Gear = fskCtrlGetBits(bits, 20, 4)
	default:
		in.Reserved = true
	}
	return in, nil
}

// PackLong packs a long-frame payload into 104 MSB-first bits.
func PackFSKCtrlLong(f FSKCtrlLongFrame) ([]byte, error) {
	version := f.Version
	if version == 0 {
		version = FSKCtrlVersionV070
	}
	if version != FSKCtrlVersionV070 {
		return nil, fmt.Errorf("version %d, want %d", version, FSKCtrlVersionV070)
	}
	if err := fskCtrlCheckWidth("purpose", f.Purpose, 2); err != nil {
		return nil, err
	}
	if err := fskCtrlCheckWidth("session", f.Session, 8); err != nil {
		return nil, err
	}
	fromRaw := f.FromRaw
	if f.From != "" {
		var err error
		fromRaw, err = PackFSKCtrlCallsign(f.From)
		if err != nil {
			return nil, fmt.Errorf("from: %w", err)
		}
	} else if fromRaw == 0 {
		return nil, fmt.Errorf("from callsign required")
	} else if _, err := UnpackFSKCtrlCallsign(fromRaw); err != nil {
		return nil, fmt.Errorf("from: %w", err)
	} else if fromRaw == fskCtrlCQRaw {
		return nil, fmt.Errorf("from cannot be CQ")
	}

	var toRaw uint64
	switch f.Purpose {
	case FSKCtrlPurposeStationID:
		if err := fskCtrlCheckWidth("kind", f.Kind, 2); err != nil {
			return nil, err
		}
		if f.Kind != FSKCtrlIDKindStandalone && f.Kind != FSKCtrlIDKindACKID {
			return nil, fmt.Errorf("station-ID kind %d is reserved", f.Kind)
		}
		if f.Kind == FSKCtrlIDKindACKID {
			var err error
			toRaw, err = fskCtrlPackInner(f.Inner)
			if err != nil {
				return nil, err
			}
		} else {
			var err error
			toRaw, err = fskCtrlPackToField(f)
			if err != nil {
				return nil, err
			}
		}
	default:
		var err error
		toRaw, err = fskCtrlPackToField(f)
		if err != nil {
			return nil, err
		}
	}

	details := 0
	switch f.Purpose {
	case FSKCtrlPurposeCall:
		if err := fskCtrlCheckWidth("bandwidth", f.Bandwidth, 2); err != nil {
			return nil, err
		}
		if err := fskCtrlCheckWidth("feature_level", f.FeatureLevel, 4); err != nil {
			return nil, err
		}
		details = f.Bandwidth << 6
		details |= f.FeatureLevel << 2
		if f.TestOnly {
			details |= 1 << 1
		}
	case FSKCtrlPurposeAnswer:
		if err := fskCtrlCheckWidth("agreed_level", f.AgreedLevel, 4); err != nil {
			return nil, err
		}
		if err := fskCtrlCheckWidth("first_gear", f.FirstGear, 4); err != nil {
			return nil, err
		}
		details = f.AgreedLevel<<4 | f.FirstGear
	case FSKCtrlPurposeRefusal:
		if err := fskCtrlCheckWidth("reason", f.Reason, 4); err != nil {
			return nil, err
		}
		details = f.Reason << 4
	case FSKCtrlPurposeStationID:
		if err := fskCtrlCheckWidth("kind", f.Kind, 2); err != nil {
			return nil, err
		}
		details = f.Kind << 6
		if f.Kind == FSKCtrlIDKindStandalone && f.Final {
			details |= 1 << 5
		}
	}

	bits := make([]byte, fskCtrlLongPayloadBits)
	fskCtrlPutBits(bits, 0, version, 4)
	fskCtrlPutBits(bits, 4, f.Purpose, 2)
	fskCtrlPutBits(bits, 6, f.Session, 8)
	fskCtrlPutBits64(bits, 14, toRaw, 41)
	fskCtrlPutBits64(bits, 55, fromRaw, 41)
	fskCtrlPutBits(bits, 96, details, 8)
	return bits, nil
}

func fskCtrlPackToField(f FSKCtrlLongFrame) (uint64, error) {
	if f.To != "" {
		raw, err := PackFSKCtrlCallsignTo(f.To)
		if err != nil {
			return 0, fmt.Errorf("to: %w", err)
		}
		return raw, nil
	}
	if f.ToRaw == 0 {
		return 0, fmt.Errorf("to callsign required")
	}
	if f.ToRaw == fskCtrlCQRaw {
		return fskCtrlCQRaw, nil
	}
	if _, err := UnpackFSKCtrlCallsign(f.ToRaw); err != nil {
		return 0, fmt.Errorf("to: %w", err)
	}
	return f.ToRaw, nil
}

// UnpackLong unpacks a 104-bit long payload.
func UnpackFSKCtrlLong(bits []byte) (FSKCtrlLongFrame, error) {
	if len(bits) != fskCtrlLongPayloadBits {
		return FSKCtrlLongFrame{}, fmt.Errorf("long payload length %d, want %d", len(bits), fskCtrlLongPayloadBits)
	}
	f := FSKCtrlLongFrame{
		Version: fskCtrlGetBits(bits, 0, 4),
		Purpose: fskCtrlGetBits(bits, 4, 2),
		Session: fskCtrlGetBits(bits, 6, 8),
		ToRaw:   fskCtrlGetBits64(bits, 14, 41),
		FromRaw: fskCtrlGetBits64(bits, 55, 41),
	}
	details := fskCtrlGetBits(bits, 96, 8)
	from, err := UnpackFSKCtrlCallsign(f.FromRaw)
	if err != nil {
		return FSKCtrlLongFrame{}, fmt.Errorf("from: %w", err)
	}
	if from == "CQ" {
		return FSKCtrlLongFrame{}, fmt.Errorf("from cannot be CQ")
	}
	f.From = from

	switch f.Purpose {
	case FSKCtrlPurposeCall:
		f.Bandwidth = details >> 6
		f.FeatureLevel = (details >> 2) & 15
		f.TestOnly = details&2 != 0
	case FSKCtrlPurposeAnswer:
		f.AgreedLevel = details >> 4
		f.FirstGear = details & 15
	case FSKCtrlPurposeRefusal:
		f.Reason = details >> 4
	case FSKCtrlPurposeStationID:
		f.Kind = details >> 6
		f.Final = details&0x20 != 0
	}

	if f.Purpose == FSKCtrlPurposeStationID && f.Kind != FSKCtrlIDKindStandalone && f.Kind != FSKCtrlIDKindACKID {
		// Kinds 2–3 may carry future non-callsign data in ToRaw.
		f.Reserved = true
		return f, nil
	}
	if f.Purpose == FSKCtrlPurposeStationID && f.Kind == FSKCtrlIDKindACKID {
		inner, err := fskCtrlUnpackInner(f.ToRaw)
		if err != nil {
			return FSKCtrlLongFrame{}, err
		}
		f.Inner = inner
		if inner.Reserved {
			f.Reserved = true
		}
	} else {
		to, err := UnpackFSKCtrlCallsign(f.ToRaw)
		if err != nil {
			return FSKCtrlLongFrame{}, fmt.Errorf("to: %w", err)
		}
		f.To = to
	}
	return f, nil
}
