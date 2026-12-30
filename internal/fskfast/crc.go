package fskfast

// CRC16CCITT computes CRC-16/CCITT-FALSE over bytes (poly 0x1021, init 0xFFFF).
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

func appendBitCRC(s *spec, payload []byte) []byte {
	out := make([]byte, len(payload)+s.crcBits)
	copy(out, payload)
	if s.typ == TypeFL8 {
		putBits(out, len(payload), int(CRC24BitsMSB(payload)), crc24Bits)
		return out
	}
	putBits(out, len(payload), int(CRC16BitsMSB(payload)), crc16Bits)
	return out
}

func checkBitCRC(s *spec, info []byte) bool {
	if len(info) < s.payloadBits+s.crcBits {
		return false
	}
	payload := info[:s.payloadBits]
	got := getBits(info, s.payloadBits, s.crcBits)
	if s.typ == TypeFL8 {
		return int(CRC24BitsMSB(payload)) == got
	}
	return int(CRC16BitsMSB(payload)) == got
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

func cloneBits(b []byte) []byte {
	if b == nil {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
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

func grayMap(v int) int { return v ^ (v >> 1) }

func validPayloadBits(payload []byte) bool {
	for _, b := range payload {
		if b != 0 && b != 1 {
			return false
		}
	}
	return true
}
