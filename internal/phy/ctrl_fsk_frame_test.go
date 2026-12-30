package phy

import "testing"

func TestFSKCtrlCallsignExamples(t *testing.T) {
	cases := []struct {
		in  string
		raw uint64
	}{
		{"KE0CPH", 0x0002E1B148E},
		{"KE0CPH-7", 0x0045C9C3A0D},
		{"KE0CPH-10", 0x0062765DC68},
		{"W1AW/P", 0x018E04B648C},
	}
	for _, tc := range cases {
		got, err := PackFSKCtrlCallsign(tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.in, err)
		}
		if got != tc.raw {
			t.Fatalf("%s packed 0x%011X, want 0x%011X", tc.in, got, tc.raw)
		}
		back, err := UnpackFSKCtrlCallsign(got)
		if err != nil {
			t.Fatalf("%s unpack: %v", tc.in, err)
		}
		if back != tc.in {
			t.Fatalf("%s unpacked %q", tc.in, back)
		}
	}
	cq, err := PackFSKCtrlCallsignTo("CQ")
	if err != nil {
		t.Fatal(err)
	}
	if cq != fskCtrlCQRaw {
		t.Fatalf("CQ = 0x%X", cq)
	}
	s, err := UnpackFSKCtrlCallsign(fskCtrlCQRaw)
	if err != nil || s != "CQ" {
		t.Fatalf("unpack CQ: %q %v", s, err)
	}
}

func TestFSKCtrlCallsignRoundTrip(t *testing.T) {
	calls := []string{
		"K1A", "W1AW", "KE0CPH", "VE3ABC", "2E0ABC",
		"KE0CPH-1", "KE0CPH-15", "W1AW/0", "W1AW/9",
		"W1AW/A", "W1AW/Z", "W1AW/MM", "W1AW/AM", "W1AW/QRP",
		"ke0cph",
	}
	for _, c := range calls {
		raw, err := PackFSKCtrlCallsign(c)
		if err != nil {
			t.Fatalf("%s: %v", c, err)
		}
		back, err := UnpackFSKCtrlCallsign(raw)
		if err != nil {
			t.Fatalf("%s unpack: %v", c, err)
		}
		want := c
		if c == "ke0cph" {
			want = "KE0CPH"
		}
		if back != want {
			t.Fatalf("%s -> %q", c, back)
		}
	}
}

func TestFSKCtrlInvalidCallsignsRejected(t *testing.T) {
	bad := []string{
		"",
		" KE0CPH",
		"KE0 CPH",
		"VE3/KE0CPH",
		"KE0CPHX",
		"KE0CPH-16",
		"KE0CPH-0",
		"KE0CPH-07",
		"KE0CPH/MM/P",
		"KE0CPH-7/P",
		"KE0CPH/",
		"CQ",
		"TOOLONG1",
	}
	for _, c := range bad {
		if _, err := PackFSKCtrlCallsign(c); err == nil {
			t.Fatalf("%q should be rejected", c)
		}
	}
	if _, err := UnpackFSKCtrlCallsign(0); err == nil {
		t.Fatal("raw 0 should be invalid")
	}
	if _, err := UnpackFSKCtrlCallsign(512 * fskCtrlPow37_6()); err == nil {
		t.Fatal("raw >= 512*37^6 should be invalid")
	}
}

func TestFSKCtrlInterleaverPermutationAndInverse(t *testing.T) {
	check := func(n, s int) {
		src := make([]byte, n)
		for i := range src {
			src[i] = byte(i % 2)
		}
		ilv := fskCtrlInterleave(src, s)
		seen := make([]bool, n)
		for i := 0; i < n; i++ {
			dst := (i * s) % n
			if seen[dst] {
				t.Fatalf("N=%d S=%d collision at %d", n, s, dst)
			}
			seen[dst] = true
		}
		for i := range seen {
			if !seen[i] {
				t.Fatalf("N=%d S=%d missing index %d", n, s, i)
			}
		}
		back := fskCtrlDeinterleave(ilv, s)
		if !fskCtrlBitsEqual(back, src) {
			t.Fatalf("N=%d S=%d inverse failed", n, s)
		}
	}
	check(fskCtrlShortCodedBits, fskCtrlShortIlvS)
	check(fskCtrlLongCodedBits, fskCtrlLongIlvS)
}

// The golden vectors below were cross-checked against an independent
// reference implementation of the v0.7.0 slow-control coding chain.
func TestFSKCtrlGoldenShortChain(t *testing.T) {
	payload := fskCtrlGoldenShortPayload()
	if fskCtrlBitsString(payload) != "0010101001011101010100111100010010" {
		t.Fatalf("short payload bits %s", fskCtrlBitsString(payload))
	}
	ch, err := fskCtrlEncodeChain(FSKCtrlLengthShort, payload)
	if err != nil {
		t.Fatal(err)
	}
	if fskCtrlBitsString(ch.CRC) != "0011011000111010" {
		t.Fatalf("short CRC bits %s", fskCtrlBitsString(ch.CRC))
	}
	if fskCtrlBitsString(ch.Mother) != "00000000111100111011100001100110011010100001010110000101001000101011011110011001011001101010111001101100000111000111001100101011010011101010010000100010100000001010010011101001110011010111110011011011100010100010111011110000" {
		t.Fatalf("short mother bits mismatch")
	}
	if fskCtrlBitsString(ch.Repeated) != "0000000011110011101110000110011001101010000101011000010100100010101101111001100101100110101011100110110000011100011100110010101101001110101001000010001010000000101001001110100111001101011111001101101110001010001011101111000000000000111100111011100001100110011010100001010110000101001000101011011110011001011001101010111001101100000111000111001100101011010011101010010000100010100000001010010011101001110011010111110011011011100010100010111011110000" {
		t.Fatalf("short repeated bits mismatch")
	}
	if fskCtrlBitsString(ch.Interleaved) != "0111000011110000000100101101010110111101101000010010101100101000001100111110111011101000011100001000000001001011000011000111101000101001001000101110111000111010011011111000110011010111110000111110010011000110000001001010111001110000111100000001001011010101101111011010000100101011001010000011001111101110111010000111000010000000010010110000110001111010001010010010001011101110001110100110111110001100110101111100001111100100110001100000010010101110" {
		t.Fatalf("short interleaved bits mismatch")
	}
	wantTones := []int{4, 8, 14, 11, 5, 12, 0, 7, 4, 7, 15, 6, 11, 7, 5, 9, 3, 6, 8, 3, 14, 10, 15, 1, 4, 0, 8, 0, 1, 3, 11, 7, 14, 11, 15, 1, 3, 14, 3, 12, 2, 2, 9, 9, 9, 12, 4, 0, 12, 0, 6, 14, 0, 10, 4, 15, 3, 13, 3, 3, 9, 9, 2, 15, 5, 8, 12, 10, 11, 4, 10, 2, 9, 6, 10, 5, 0, 6, 15, 9, 4, 0, 8, 0, 1, 3, 11, 7, 14, 11, 15, 1, 3, 14, 3, 12, 2, 2, 9, 9, 9, 12, 4, 0, 12, 0, 6, 14, 0, 10, 4, 15, 3, 13, 3, 3, 9, 9, 2, 15, 5, 8, 12, 10, 11, 4, 10, 2, 9, 6, 10, 5, 0, 6, 15, 9, 12, 10, 2, 6, 1, 1, 12, 0, 1, 15, 8, 13, 4, 13, 12, 11, 9, 3, 6, 1, 1, 12, 8, 2}
	if len(ch.Tones) != len(wantTones) {
		t.Fatalf("short tones len %d", len(ch.Tones))
	}
	for i := range wantTones {
		if ch.Tones[i] != wantTones[i] {
			t.Fatalf("short tone %d = %d, want %d", i, ch.Tones[i], wantTones[i])
		}
	}
}

func TestFSKCtrlGoldenLongChain(t *testing.T) {
	payload := fskCtrlGoldenLongPayload()
	if fskCtrlBitsString(payload) != "10010000101010111111111111111111111111111111111111111110000000000010111000011011000101001000111001100110" {
		t.Fatalf("long payload bits %s", fskCtrlBitsString(payload))
	}
	ch, err := fskCtrlEncodeChain(FSKCtrlLengthLong, payload)
	if err != nil {
		t.Fatal(err)
	}
	if fskCtrlBitsString(ch.CRC) != "011110001100111111010111" {
		t.Fatalf("long CRC bits %s", fskCtrlBitsString(ch.CRC))
	}
	mother := "1101000010100011011011100000111110110100111111111111111111111111111111111111111111111111111111111111111111111100010110011100000000001101110101001110101001010010001011100000101110011000000001100001000000111100001111111001100101111011111111101000001000010010001110100111"
	if fskCtrlBitsString(ch.Mother) != mother {
		t.Fatalf("long mother bits mismatch")
	}
	if fskCtrlBitsString(ch.Repeated) != mother+mother+mother {
		t.Fatalf("long repeated bits mismatch")
	}
	if fskCtrlBitsString(ch.Interleaved) != "111110001110111001101001110010101101111110111111100010101100001010010101100011110111101000011011101001111110000100111111111111010111010101001111111101111011000110101101011001101001001110000101011001110011000111001111101110011010111011100110011100011000111101111010110111111000111011100110100111001010110111111011111110001010110000101001010110001111011110100001101110100111111000010011111111111101011101010100111111110111101100011010110101100110100100111000010101100111001100011100111110111001101011101110011001110001100011110111101011011111100011101110011010011100101011011111101111111000101011000010100101011000111101111010000110111010011111100001001111111111110101110101010011111111011110110001101011010110011010010011100001010110011100110001110011111011100110101110111001100111000110001111011110101101" {
		t.Fatalf("long interleaved bits mismatch")
	}
	wantTones := []int{10, 0, 3, 11, 1, 0, 3, 3, 6, 1, 5, 7, 4, 7, 6, 10, 9, 1, 8, 0, 10, 8, 2, 5, 8, 12, 9, 9, 5, 13, 10, 15, 11, 8, 14, 8, 12, 15, 10, 3, 13, 7, 12, 8, 4, 15, 1, 14, 15, 4, 9, 1, 2, 8, 8, 11, 4, 7, 6, 8, 8, 4, 14, 1, 15, 11, 5, 5, 13, 2, 12, 7, 5, 4, 2, 1, 10, 8, 14, 13, 15, 9, 9, 5, 4, 1, 12, 8, 4, 15, 11, 8, 12, 9, 9, 5, 13, 10, 15, 11, 8, 14, 8, 12, 15, 10, 3, 13, 7, 12, 8, 4, 15, 1, 14, 15, 4, 9, 1, 2, 8, 8, 11, 4, 6, 13, 9, 11, 8, 2, 13, 12, 15, 15, 12, 11, 11, 3, 4, 4, 10, 1, 10, 3, 15, 12, 3, 8, 7, 6, 8, 8, 4, 14, 1, 15, 11, 5, 5, 13, 2, 12, 7, 5, 4, 2, 1, 10, 8, 14, 13, 15, 9, 9, 5, 4, 1, 12, 8, 4, 15, 11, 8, 12, 9, 9, 5, 13, 10, 15, 11, 8, 14, 8, 12, 15, 10, 3, 13, 7, 12, 8, 4, 15, 1, 14, 15, 4, 9, 1, 2, 8, 8, 11, 4, 7, 6, 8, 8, 4, 14, 1, 15, 11, 5, 5, 13, 2, 12, 7, 5, 4, 2, 1, 10, 8, 14, 13, 15, 9, 9, 5, 4, 1, 12, 8, 4, 15, 11, 10, 2, 14, 6, 10, 5, 7, 11, 10, 14, 3, 13, 6, 2, 10, 5, 14, 1, 9, 10, 13, 2, 8}
	if len(ch.Tones) != len(wantTones) {
		t.Fatalf("long tones len %d", len(ch.Tones))
	}
	for i := range wantTones {
		if ch.Tones[i] != wantTones[i] {
			t.Fatalf("long tone %d = %d, want %d", i, ch.Tones[i], wantTones[i])
		}
	}
}

func TestFSKCtrlCRCCheckVectors(t *testing.T) {
	msg := []byte("123456789")
	if got := fskCtrlCRC16CCITT(msg); got != 0x29B1 {
		t.Fatalf("CRC-16/CCITT-FALSE = 0x%04X, want 0x29B1", got)
	}
	if got := fskCtrlCRC24OpenPGP(msg); got != 0x21CF02 {
		t.Fatalf("CRC-24/OPENPGP = 0x%06X, want 0x21CF02", got)
	}
	if got := fskCtrlCRC32C(msg); got != 0xE3069283 {
		t.Fatalf("CRC-32C = 0x%08X, want 0xE3069283", got)
	}

	bits := make([]byte, 0, len(msg)*8)
	for _, b := range msg {
		for k := 7; k >= 0; k-- {
			bits = append(bits, (b>>k)&1)
		}
	}
	if got := fskCtrlCRC16BitsMSB(bits); got != 0x29B1 {
		t.Fatalf("CRC-16 bits = 0x%04X, want 0x29B1", got)
	}
	if got := fskCtrlCRC24BitsMSB(bits); got != 0x21CF02 {
		t.Fatalf("CRC-24 bits = 0x%06X, want 0x21CF02", got)
	}
}

func TestFSKCtrlFlippedBitFailsCRC(t *testing.T) {
	short := fskCtrlGoldenShortPayload()
	info := fskCtrlAppendBitCRC16(short)
	if !fskCtrlCheckBitCRC16(info) {
		t.Fatal("short CRC should pass")
	}
	info[3] ^= 1
	if fskCtrlCheckBitCRC16(info) {
		t.Fatal("flipped short bit should fail CRC-16")
	}

	long := fskCtrlGoldenLongPayload()
	info = fskCtrlAppendBitCRC24(long)
	if !fskCtrlCheckBitCRC24(info) {
		t.Fatal("long CRC should pass")
	}
	info[10] ^= 1
	if fskCtrlCheckBitCRC24(info) {
		t.Fatal("flipped long bit should fail CRC-24")
	}
}

func TestFSKCtrlShortRoundTripAllTypes(t *testing.T) {
	frames := []FSKCtrlShortFrame{
		{Type: FSKCtrlShortACK, Session: 7, APP: true, SACK: 0x2A, NextExp: 9, Gear: 3, Length: 1},
		{Type: FSKCtrlShortNAK, Session: 8, APP: false, SACK: 0x7F, NextExp: 255, Gear: 15, Length: 3},
		{Type: FSKCtrlShortBREAK, Session: 9, APP: true, SACK: 1, NextExp: 0, Gear: 0, Length: 0},
		{Type: FSKCtrlShortOVER, Session: 10, Turn: 4, SNRCode: FSKCtrlSNRCodeFromDB(-8), Gear: 2},
		{Type: FSKCtrlShortACKOVER, Session: 11, Turn: 200, SNRCode: FSKCtrlSNRCodeFromDB(12), Gear: 7},
		{Type: FSKCtrlShortSTATUS, Session: 12, Turn: 1, SNRCode: FSKCtrlSNRCodeFromDB(39), Gear: 8},
	}
	for _, f := range frames {
		bits, err := PackFSKCtrlShort(f)
		if err != nil {
			t.Fatalf("type %d pack: %v", f.Type, err)
		}
		got, err := UnpackFSKCtrlShort(bits)
		if err != nil {
			t.Fatalf("type %d unpack: %v", f.Type, err)
		}
		if got.Reserved {
			t.Fatalf("type %d reported reserved", f.Type)
		}
		if got.Type != f.Type || got.Session != f.Session || got.Gear != f.Gear {
			t.Fatalf("type %d header mismatch: %+v", f.Type, got)
		}
		if fskCtrlAckLike(f.Type) {
			if got.APP != f.APP || got.SACK != f.SACK || got.NextExp != f.NextExp || got.Length != f.Length {
				t.Fatalf("type %d ack fields: %+v", f.Type, got)
			}
		} else {
			if got.Turn != f.Turn || got.SNRCode != f.SNRCode {
				t.Fatalf("type %d turn fields: %+v", f.Type, got)
			}
		}
	}
}

func TestFSKCtrlLongRoundTripAllPurposes(t *testing.T) {
	frames := []FSKCtrlLongFrame{
		{Purpose: FSKCtrlPurposeCall, Session: 1, To: "CQ", From: "KE0CPH", Bandwidth: 1, FeatureLevel: 4, TestOnly: true},
		{Purpose: FSKCtrlPurposeAnswer, Session: 2, To: "W1AW", From: "KE0CPH-7", AgreedLevel: 3, FirstGear: 2},
		{Purpose: FSKCtrlPurposeRefusal, Session: 3, To: "W1AW/P", From: "K1A", Reason: 5},
		{Purpose: FSKCtrlPurposeStationID, Session: 4, To: "CQ", From: "KE0CPH", Kind: FSKCtrlIDKindStandalone, Final: true},
	}
	for _, f := range frames {
		bits, err := PackFSKCtrlLong(f)
		if err != nil {
			t.Fatalf("purpose %d pack: %v", f.Purpose, err)
		}
		got, err := UnpackFSKCtrlLong(bits)
		if err != nil {
			t.Fatalf("purpose %d unpack: %v", f.Purpose, err)
		}
		if got.Version != FSKCtrlVersionV070 || got.Purpose != f.Purpose || got.Session != f.Session {
			t.Fatalf("purpose %d header %+v", f.Purpose, got)
		}
		if got.From != f.From || got.To != f.To {
			t.Fatalf("purpose %d calls to=%s from=%s", f.Purpose, got.To, got.From)
		}
		switch f.Purpose {
		case FSKCtrlPurposeCall:
			if got.Bandwidth != f.Bandwidth || got.FeatureLevel != f.FeatureLevel || got.TestOnly != f.TestOnly {
				t.Fatalf("call details %+v", got)
			}
		case FSKCtrlPurposeAnswer:
			if got.AgreedLevel != f.AgreedLevel || got.FirstGear != f.FirstGear {
				t.Fatalf("answer details %+v", got)
			}
		case FSKCtrlPurposeRefusal:
			if got.Reason != f.Reason {
				t.Fatalf("refusal details %+v", got)
			}
		case FSKCtrlPurposeStationID:
			if got.Kind != f.Kind || got.Final != f.Final {
				t.Fatalf("id details %+v", got)
			}
		}
	}
}

func TestFSKCtrlACKIDInnerRoundTrip(t *testing.T) {
	inners := []FSKCtrlAckIDInner{
		{Type: FSKCtrlShortACK, APP: true, SACK: 0x15, NextExp: 3, Gear: 2, Length: 1},
		{Type: FSKCtrlShortNAK, APP: false, SACK: 0x40, NextExp: 8, Gear: 4, Length: 2},
		{Type: FSKCtrlShortBREAK, APP: true, SACK: 0x01, NextExp: 1, Gear: 1, Length: 0},
		{Type: FSKCtrlShortOVER, Turn: 9, SNRCode: FSKCtrlSNRCodeFromDB(5), Gear: 3},
		{Type: FSKCtrlShortACKOVER, Turn: 10, SNRCode: FSKCtrlSNRCodeFromDB(-2), Gear: 6},
		{Type: FSKCtrlShortSTATUS, Turn: 11, SNRCode: FSKCtrlSNRCodeFromDB(0), Gear: 1},
		{Type: FSKCtrlShortDISC, Echo: true, NextExp: 4, Gear: 2},
	}
	for _, in := range inners {
		f := FSKCtrlLongFrame{
			Purpose: FSKCtrlPurposeStationID, Session: 21, From: "KE0CPH",
			Kind: FSKCtrlIDKindACKID, Inner: in,
		}
		bits, err := PackFSKCtrlLong(f)
		if err != nil {
			t.Fatalf("inner %d pack: %v", in.Type, err)
		}
		got, err := UnpackFSKCtrlLong(bits)
		if err != nil {
			t.Fatalf("inner %d unpack: %v", in.Type, err)
		}
		if got.Kind != FSKCtrlIDKindACKID || got.Inner.Type != in.Type || got.Inner.Gear != in.Gear {
			t.Fatalf("inner %d mismatch %+v", in.Type, got.Inner)
		}
		switch {
		case fskCtrlAckLike(in.Type):
			if got.Inner.APP != in.APP || got.Inner.SACK != in.SACK || got.Inner.NextExp != in.NextExp || got.Inner.Length != in.Length {
				t.Fatalf("inner ack %+v", got.Inner)
			}
		case fskCtrlTurnLike(in.Type):
			if got.Inner.Turn != in.Turn || got.Inner.SNRCode != in.SNRCode {
				t.Fatalf("inner turn %+v", got.Inner)
			}
		case in.Type == FSKCtrlShortDISC:
			if got.Inner.Echo != in.Echo || got.Inner.NextExp != in.NextExp {
				t.Fatalf("inner disc %+v", got.Inner)
			}
		}
	}
}

func TestFSKCtrlReservedShortTypeReported(t *testing.T) {
	for _, typ := range []int{0, 1, 4, 5, 6, 10, 12, 15} {
		bits := make([]byte, fskCtrlShortPayloadBits)
		fskCtrlPutBits(bits, 0, typ, 4)
		fskCtrlPutBits(bits, 4, 99, 8)
		got, err := UnpackFSKCtrlShort(bits)
		if err != nil {
			t.Fatalf("type %d: %v", typ, err)
		}
		if !got.Reserved {
			t.Fatalf("type %d should be reserved", typ)
		}
		if _, err := PackFSKCtrlShort(FSKCtrlShortFrame{Type: typ, Session: 1}); err == nil {
			t.Fatalf("packing reserved type %d should fail", typ)
		}
	}
}

func TestFSKCtrlFieldWidthRejected(t *testing.T) {
	if _, err := PackFSKCtrlShort(FSKCtrlShortFrame{Type: FSKCtrlShortACK, Session: 1, Gear: 16}); err == nil {
		t.Fatal("gear 16 should be rejected")
	}
	if _, err := PackFSKCtrlShort(FSKCtrlShortFrame{Type: FSKCtrlShortACK, Session: 1, SACK: 128}); err == nil {
		t.Fatal("SACK 128 should be rejected")
	}
	if _, err := PackFSKCtrlShort(FSKCtrlShortFrame{Type: FSKCtrlShortACK, Session: 256, Gear: 1}); err == nil {
		t.Fatal("session 256 should be rejected")
	}
	if _, err := PackFSKCtrlShort(FSKCtrlShortFrame{Type: FSKCtrlShortOVER, Session: 1, Turn: 1, SNRCode: 64, Gear: 1}); err == nil {
		t.Fatal("SNR code 64 should be rejected")
	}
	if _, err := PackFSKCtrlLong(FSKCtrlLongFrame{Purpose: 4, Session: 1, To: "CQ", From: "KE0CPH"}); err == nil {
		t.Fatal("purpose 4 should be rejected")
	}
	if _, err := PackFSKCtrlLong(FSKCtrlLongFrame{Purpose: FSKCtrlPurposeCall, Session: 1, To: "CQ", From: "KE0CPH", FeatureLevel: 16}); err == nil {
		t.Fatal("feature_level 16 should be rejected")
	}
	if _, err := PackFSKCtrlLong(FSKCtrlLongFrame{Purpose: FSKCtrlPurposeAnswer, Session: 1, To: "W1AW", From: "KE0CPH", FirstGear: 16}); err == nil {
		t.Fatal("first_gear 16 should be rejected")
	}
	if _, err := PackFSKCtrlLong(FSKCtrlLongFrame{Purpose: FSKCtrlPurposeStationID, Session: 1, To: "CQ", From: "KE0CPH", Kind: 2}); err == nil {
		t.Fatal("station-ID kind 2 should be rejected")
	}
	if _, err := PackFSKCtrlLong(FSKCtrlLongFrame{Purpose: FSKCtrlPurposeStationID, Session: 1, To: "CQ", From: "KE0CPH", Kind: 3}); err == nil {
		t.Fatal("station-ID kind 3 should be rejected")
	}
	from, err := PackFSKCtrlCallsign("KE0CPH")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []int{2, 3} {
		payload := make([]byte, fskCtrlLongPayloadBits)
		fskCtrlPutBits(payload, 0, FSKCtrlVersionV070, 4)
		fskCtrlPutBits(payload, 4, FSKCtrlPurposeStationID, 2)
		fskCtrlPutBits(payload, 6, 7, 8)
		// Non-callsign ToRaw: reserved callsign value 0.
		fskCtrlPutBits64(payload, 14, 0, 41)
		fskCtrlPutBits64(payload, 55, from, 41)
		fskCtrlPutBits(payload, 96, kind<<6, 8)
		got, err := UnpackFSKCtrlLong(payload)
		if err != nil {
			t.Fatalf("kind %d unpack: %v", kind, err)
		}
		if !got.Reserved || got.Kind != kind {
			t.Fatalf("kind %d: %+v", kind, got)
		}
	}
	if _, err := PackFSKCtrlLong(FSKCtrlLongFrame{
		Purpose: FSKCtrlPurposeStationID, Session: 1, From: "KE0CPH", Kind: FSKCtrlIDKindACKID,
		Inner: FSKCtrlAckIDInner{Type: FSKCtrlShortACK, Gear: 1, Spare: 1},
	}); err == nil {
		t.Fatal("non-zero ACK_ID spare should be rejected")
	}
}
