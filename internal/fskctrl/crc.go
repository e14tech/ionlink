package fskctrl

import "github.com/e14tech/ionlink/internal/fec"

// CRC16CCITT computes CRC-16/CCITT-FALSE over bytes (poly 0x1021, init 0xFFFF).
func CRC16CCITT(data []byte) uint16 {
	return fec.CRC16CCITT(data)
}

// CRC16BitsMSB computes CRC-16/CCITT-FALSE over a 0/1 bit slice, MSB-first,
// without padding extra zero bits.
func CRC16BitsMSB(bits []byte) uint16 {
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
func CRC24OpenPGP(data []byte) uint32 {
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
func CRC24BitsMSB(bits []byte) uint32 {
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
func CRC32C(data []byte) uint32 {
	return fec.CRC32C(data)
}
