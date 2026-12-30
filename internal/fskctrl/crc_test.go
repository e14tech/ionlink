package fskctrl

import "testing"

func TestCRCCheckVectors(t *testing.T) {
	msg := []byte("123456789")
	if got := CRC16CCITT(msg); got != 0x29B1 {
		t.Fatalf("CRC-16/CCITT-FALSE = 0x%04X, want 0x29B1", got)
	}
	if got := CRC24OpenPGP(msg); got != 0x21CF02 {
		t.Fatalf("CRC-24/OPENPGP = 0x%06X, want 0x21CF02", got)
	}
	if got := CRC32C(msg); got != 0xE3069283 {
		t.Fatalf("CRC-32C = 0x%08X, want 0xE3069283", got)
	}

	bits := make([]byte, 0, len(msg)*8)
	for _, b := range msg {
		for k := 7; k >= 0; k-- {
			bits = append(bits, (b>>k)&1)
		}
	}
	if got := CRC16BitsMSB(bits); got != 0x29B1 {
		t.Fatalf("CRC-16 bits = 0x%04X, want 0x29B1", got)
	}
	if got := CRC24BitsMSB(bits); got != 0x21CF02 {
		t.Fatalf("CRC-24 bits = 0x%06X, want 0x21CF02", got)
	}
}

func TestFlippedBitFailsCRC(t *testing.T) {
	short := goldenShortPayload()
	info := appendBitCRC16(short)
	if !checkBitCRC16(info) {
		t.Fatal("short CRC should pass")
	}
	info[3] ^= 1
	if checkBitCRC16(info) {
		t.Fatal("flipped short bit should fail CRC-16")
	}

	long := goldenLongPayload()
	info = appendBitCRC24(long)
	if !checkBitCRC24(info) {
		t.Fatal("long CRC should pass")
	}
	info[10] ^= 1
	if checkBitCRC24(info) {
		t.Fatal("flipped long bit should fail CRC-24")
	}
}
