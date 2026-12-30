package fskctrl

import "fmt"

func checkWidth(name string, val, width int) error {
	if width <= 0 || width > 62 {
		return fmt.Errorf("%s: invalid width %d", name, width)
	}
	if val < 0 || val >= 1<<width {
		return fmt.Errorf("%s: value %d does not fit in %d bits", name, val, width)
	}
	return nil
}

func putBits(dst []byte, off, val, width int) {
	for i := 0; i < width; i++ {
		dst[off+i] = byte((val >> (width - 1 - i)) & 1)
	}
}

func getBits(src []byte, off, width int) int {
	v := 0
	for i := 0; i < width; i++ {
		v = (v << 1) | int(src[off+i]&1)
	}
	return v
}

func putBits64(dst []byte, off int, val uint64, width int) {
	for i := 0; i < width; i++ {
		dst[off+i] = byte((val >> (width - 1 - i)) & 1)
	}
}

func getBits64(src []byte, off, width int) uint64 {
	var v uint64
	for i := 0; i < width; i++ {
		v = (v << 1) | uint64(src[off+i]&1)
	}
	return v
}

func bitsEqual(a, b []byte) bool {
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

func cloneBits(b []byte) []byte {
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func appendBitCRC16(payload []byte) []byte {
	crc := CRC16BitsMSB(payload)
	out := make([]byte, len(payload)+CRC16Bits)
	copy(out, payload)
	putBits(out, len(payload), int(crc), CRC16Bits)
	return out
}

func appendBitCRC24(payload []byte) []byte {
	crc := CRC24BitsMSB(payload)
	out := make([]byte, len(payload)+CRC24Bits)
	copy(out, payload)
	putBits(out, len(payload), int(crc), CRC24Bits)
	return out
}

func checkBitCRC16(info []byte) bool {
	if len(info) < ShortPayloadBits+CRC16Bits {
		return false
	}
	payload := info[:ShortPayloadBits]
	got := getBits(info, ShortPayloadBits, CRC16Bits)
	return int(CRC16BitsMSB(payload)) == got
}

func checkBitCRC24(info []byte) bool {
	if len(info) < LongPayloadBits+CRC24Bits {
		return false
	}
	payload := info[:LongPayloadBits]
	got := getBits(info, LongPayloadBits, CRC24Bits)
	return int(CRC24BitsMSB(payload)) == got
}

// SNRCodeFromDB maps an SNR in dB to the 6-bit SNR code, clamped to -24..+39 dB.
func SNRCodeFromDB(snrDB int) int {
	if snrDB < -24 {
		snrDB = -24
	}
	if snrDB > 39 {
		snrDB = 39
	}
	return snrDB + 24
}

// SNRDBFromCode maps a 6-bit SNR code to dB (code - 24).
func SNRDBFromCode(code int) int {
	return code - 24
}

func grayMap(v int) int { return v ^ (v >> 1) }

func grayUnmap(tone int) int {
	v := tone
	v ^= v >> 1
	v ^= v >> 2
	v ^= v >> 4
	return v & 15
}
