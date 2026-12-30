package fskctrl

import "testing"

func TestShortRoundTripAllTypes(t *testing.T) {
	frames := []ShortFrame{
		{Type: ShortACK, Session: 7, APP: true, SACK: 0x2A, NextExp: 9, Gear: 3, Length: 1},
		{Type: ShortNAK, Session: 8, APP: false, SACK: 0x7F, NextExp: 255, Gear: 15, Length: 3},
		{Type: ShortBREAK, Session: 9, APP: true, SACK: 1, NextExp: 0, Gear: 0, Length: 0},
		{Type: ShortOVER, Session: 10, Turn: 4, SNRCode: SNRCodeFromDB(-8), Gear: 2},
		{Type: ShortACKOVER, Session: 11, Turn: 200, SNRCode: SNRCodeFromDB(12), Gear: 7},
		{Type: ShortSTATUS, Session: 12, Turn: 1, SNRCode: SNRCodeFromDB(39), Gear: 8},
	}
	for _, f := range frames {
		bits, err := PackShort(f)
		if err != nil {
			t.Fatalf("type %d pack: %v", f.Type, err)
		}
		got, err := UnpackShort(bits)
		if err != nil {
			t.Fatalf("type %d unpack: %v", f.Type, err)
		}
		if got.Reserved {
			t.Fatalf("type %d reported reserved", f.Type)
		}
		if got.Type != f.Type || got.Session != f.Session || got.Gear != f.Gear {
			t.Fatalf("type %d header mismatch: %+v", f.Type, got)
		}
		if ackLike(f.Type) {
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

func TestLongRoundTripAllPurposes(t *testing.T) {
	frames := []LongFrame{
		{Purpose: PurposeCall, Session: 1, To: "CQ", From: "KE0CPH", Bandwidth: 1, FeatureLevel: 4, TestOnly: true},
		{Purpose: PurposeAnswer, Session: 2, To: "W1AW", From: "KE0CPH-7", AgreedLevel: 3, FirstGear: 2},
		{Purpose: PurposeRefusal, Session: 3, To: "W1AW/P", From: "K1A", Reason: 5},
		{Purpose: PurposeStationID, Session: 4, To: "CQ", From: "KE0CPH", Kind: IDKindStandalone, Final: true},
	}
	for _, f := range frames {
		bits, err := PackLong(f)
		if err != nil {
			t.Fatalf("purpose %d pack: %v", f.Purpose, err)
		}
		got, err := UnpackLong(bits)
		if err != nil {
			t.Fatalf("purpose %d unpack: %v", f.Purpose, err)
		}
		if got.Version != VersionV070 || got.Purpose != f.Purpose || got.Session != f.Session {
			t.Fatalf("purpose %d header %+v", f.Purpose, got)
		}
		if got.From != f.From || got.To != f.To {
			t.Fatalf("purpose %d calls to=%s from=%s", f.Purpose, got.To, got.From)
		}
		switch f.Purpose {
		case PurposeCall:
			if got.Bandwidth != f.Bandwidth || got.FeatureLevel != f.FeatureLevel || got.TestOnly != f.TestOnly {
				t.Fatalf("call details %+v", got)
			}
		case PurposeAnswer:
			if got.AgreedLevel != f.AgreedLevel || got.FirstGear != f.FirstGear {
				t.Fatalf("answer details %+v", got)
			}
		case PurposeRefusal:
			if got.Reason != f.Reason {
				t.Fatalf("refusal details %+v", got)
			}
		case PurposeStationID:
			if got.Kind != f.Kind || got.Final != f.Final {
				t.Fatalf("id details %+v", got)
			}
		}
	}
}

func TestACKIDInnerRoundTrip(t *testing.T) {
	inners := []AckIDInner{
		{Type: ShortACK, APP: true, SACK: 0x15, NextExp: 3, Gear: 2, Length: 1},
		{Type: ShortNAK, APP: false, SACK: 0x40, NextExp: 8, Gear: 4, Length: 2},
		{Type: ShortBREAK, APP: true, SACK: 0x01, NextExp: 1, Gear: 1, Length: 0},
		{Type: ShortOVER, Turn: 9, SNRCode: SNRCodeFromDB(5), Gear: 3},
		{Type: ShortACKOVER, Turn: 10, SNRCode: SNRCodeFromDB(-2), Gear: 6},
		{Type: ShortSTATUS, Turn: 11, SNRCode: SNRCodeFromDB(0), Gear: 1},
		{Type: ShortDISC, Echo: true, NextExp: 4, Gear: 2},
	}
	for _, in := range inners {
		f := LongFrame{
			Purpose: PurposeStationID, Session: 21, From: "KE0CPH",
			Kind: IDKindACKID, Inner: in,
		}
		bits, err := PackLong(f)
		if err != nil {
			t.Fatalf("inner %d pack: %v", in.Type, err)
		}
		got, err := UnpackLong(bits)
		if err != nil {
			t.Fatalf("inner %d unpack: %v", in.Type, err)
		}
		if got.Kind != IDKindACKID || got.Inner.Type != in.Type || got.Inner.Gear != in.Gear {
			t.Fatalf("inner %d mismatch %+v", in.Type, got.Inner)
		}
		switch {
		case ackLike(in.Type):
			if got.Inner.APP != in.APP || got.Inner.SACK != in.SACK || got.Inner.NextExp != in.NextExp || got.Inner.Length != in.Length {
				t.Fatalf("inner ack %+v", got.Inner)
			}
		case turnLike(in.Type):
			if got.Inner.Turn != in.Turn || got.Inner.SNRCode != in.SNRCode {
				t.Fatalf("inner turn %+v", got.Inner)
			}
		case in.Type == ShortDISC:
			if got.Inner.Echo != in.Echo || got.Inner.NextExp != in.NextExp {
				t.Fatalf("inner disc %+v", got.Inner)
			}
		}
	}
}

func TestReservedShortTypeReported(t *testing.T) {
	for _, typ := range []int{0, 1, 4, 5, 6, 10, 12, 15} {
		bits := make([]byte, ShortPayloadBits)
		putBits(bits, 0, typ, 4)
		putBits(bits, 4, 99, 8)
		got, err := UnpackShort(bits)
		if err != nil {
			t.Fatalf("type %d: %v", typ, err)
		}
		if !got.Reserved {
			t.Fatalf("type %d should be reserved", typ)
		}
		if _, err := PackShort(ShortFrame{Type: typ, Session: 1}); err == nil {
			t.Fatalf("packing reserved type %d should fail", typ)
		}
	}
}

func TestFieldWidthRejected(t *testing.T) {
	if _, err := PackShort(ShortFrame{Type: ShortACK, Session: 1, Gear: 16}); err == nil {
		t.Fatal("gear 16 should be rejected")
	}
	if _, err := PackShort(ShortFrame{Type: ShortACK, Session: 1, SACK: 128}); err == nil {
		t.Fatal("SACK 128 should be rejected")
	}
	if _, err := PackShort(ShortFrame{Type: ShortACK, Session: 256, Gear: 1}); err == nil {
		t.Fatal("session 256 should be rejected")
	}
	if _, err := PackShort(ShortFrame{Type: ShortOVER, Session: 1, Turn: 1, SNRCode: 64, Gear: 1}); err == nil {
		t.Fatal("SNR code 64 should be rejected")
	}
	if _, err := PackLong(LongFrame{Purpose: 4, Session: 1, To: "CQ", From: "KE0CPH"}); err == nil {
		t.Fatal("purpose 4 should be rejected")
	}
	if _, err := PackLong(LongFrame{Purpose: PurposeCall, Session: 1, To: "CQ", From: "KE0CPH", FeatureLevel: 16}); err == nil {
		t.Fatal("feature_level 16 should be rejected")
	}
	if _, err := PackLong(LongFrame{Purpose: PurposeAnswer, Session: 1, To: "W1AW", From: "KE0CPH", FirstGear: 16}); err == nil {
		t.Fatal("first_gear 16 should be rejected")
	}
	if _, err := PackLong(LongFrame{Purpose: PurposeStationID, Session: 1, To: "CQ", From: "KE0CPH", Kind: 2}); err == nil {
		t.Fatal("station-ID kind 2 should be rejected")
	}
	if _, err := PackLong(LongFrame{Purpose: PurposeStationID, Session: 1, To: "CQ", From: "KE0CPH", Kind: 3}); err == nil {
		t.Fatal("station-ID kind 3 should be rejected")
	}
	if _, err := PackLong(LongFrame{
		Purpose: PurposeStationID, Session: 1, From: "KE0CPH", Kind: IDKindACKID,
		Inner: AckIDInner{Type: ShortACK, Gear: 1, Spare: 1},
	}); err == nil {
		t.Fatal("non-zero ACK_ID spare should be rejected")
	}
}
