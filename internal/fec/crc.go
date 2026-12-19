package fec

import "hash/crc32"

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// CRC32C returns the Castagnoli CRC-32 of data.
func CRC32C(data []byte) uint32 {
	return crc32.Checksum(data, castagnoli)
}

// AppendCRC32C appends a big-endian CRC-32C to data.
func AppendCRC32C(data []byte) []byte {
	c := CRC32C(data)
	out := make([]byte, len(data)+4)
	copy(out, data)
	out[len(data)] = byte(c >> 24)
	out[len(data)+1] = byte(c >> 16)
	out[len(data)+2] = byte(c >> 8)
	out[len(data)+3] = byte(c)
	return out
}

// CheckCRC32C reports whether data ends with a valid CRC-32C.
func CheckCRC32C(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	body := data[:len(data)-4]
	got := uint32(data[len(data)-4])<<24 | uint32(data[len(data)-3])<<16 |
		uint32(data[len(data)-2])<<8 | uint32(data[len(data)-1])
	return CRC32C(body) == got
}

// CRC16CCITT computes CRC-16/CCITT-FALSE (poly 0x1021, init 0xFFFF).
func CRC16CCITT(data []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, b := range data {
		crc ^= uint16(b) << 8
		for i := 0; i < 8; i++ {
			if crc&0x8000 != 0 {
				crc = (crc << 1) ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

// CRC16Bits computes CRC-16 over a bit slice (MSB-first packing into bytes).
func CRC16Bits(bits []byte) uint16 {
	return CRC16CCITT(BitsToBytes(bits))
}
