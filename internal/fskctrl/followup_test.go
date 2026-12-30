package fskctrl

import (
	"math"
	"testing"
)

func TestSearchTimedBothLengthsAndBoundaries(t *testing.T) {
	half := timedSearchHalfWindow
	cases := []struct {
		length Length
		pay    []byte
		start  int
	}{
		{LengthShort, goldenShortPayload(), 9000},
		{LengthLong, goldenLongPayload(), 11000},
	}
	for _, tc := range cases {
		audio, err := Modulate(tc.length, tc.pay)
		if err != nil {
			t.Fatal(err)
		}
		buf := concatLead(make([]float64, tc.start), audio)
		try := func(expected int, wantOK bool) {
			t.Helper()
			got, err := SearchTimed(buf, tc.length, expected)
			if wantOK {
				if err != nil {
					t.Fatalf("%s expected %d: %v", tc.length, expected, err)
				}
				if absInt(got.Start-tc.start) > 2 {
					t.Fatalf("%s expected %d: start %d, want %d", tc.length, expected, got.Start, tc.start)
				}
				if !bitsEqual(got.Payload, tc.pay) {
					t.Fatalf("%s expected %d: payload mismatch", tc.length, expected)
				}
				if got.Start < expected-half || got.Start > expected+half {
					t.Fatalf("%s refined start %d outside window around %d", tc.length, got.Start, expected)
				}
			} else if err == nil {
				t.Fatalf("%s expected %d: frame outside window was reported at %d", tc.length, expected, got.Start)
			}
		}
		try(tc.start-int(0.3*float64(SampleRate)), true)
		try(tc.start+int(0.3*float64(SampleRate)), true)
		try(tc.start-half+8, true)
		try(tc.start+half-8, true)
		try(tc.start-half-400, false)
		try(tc.start+half+400, false)
	}
}

func TestACKIDSpareBitsIgnoredOnReceive(t *testing.T) {
	from, err := PackCallsign("KE0CPH")
	if err != nil {
		t.Fatal(err)
	}
	inner := AckIDInner{Type: ShortACK, APP: true, SACK: 0x15, NextExp: 3, Gear: 2, Length: 1}
	raw, err := packInner(inner)
	if err != nil {
		t.Fatal(err)
	}
	bits := make([]byte, CallsignBits)
	putBits64(bits, 0, raw, CallsignBits)
	for i := 26; i < 41; i++ {
		bits[i] = 1
	}
	payload := make([]byte, LongPayloadBits)
	putBits(payload, 0, VersionV070, 4)
	putBits(payload, 4, PurposeStationID, 2)
	putBits(payload, 6, 21, 8)
	putBits64(payload, 14, getBits64(bits, 0, CallsignBits), 41)
	putBits64(payload, 55, from, 41)
	putBits(payload, 96, IDKindACKID<<6, 8)

	got, err := UnpackLong(payload)
	if err != nil {
		t.Fatal(err)
	}
	if got.Inner.Spare != 0 {
		t.Fatalf("spare = %d, want 0", got.Inner.Spare)
	}
	if got.Inner.Type != ShortACK || !got.Inner.APP || got.Inner.SACK != 0x15 || got.Inner.NextExp != 3 || got.Inner.Gear != 2 || got.Inner.Length != 1 {
		t.Fatalf("inner changed: %+v", got.Inner)
	}

	clean, err := PackLong(LongFrame{Purpose: PurposeStationID, Session: 21, From: "KE0CPH", Kind: IDKindACKID, Inner: inner})
	if err != nil {
		t.Fatal(err)
	}
	gotClean, err := UnpackLong(clean)
	if err != nil {
		t.Fatal(err)
	}
	if gotClean.Inner != got.Inner {
		t.Fatalf("spare bits changed unpack: %+v vs %+v", got.Inner, gotClean.Inner)
	}
}

func TestReceivedStationIDKindsReserved(t *testing.T) {
	from, err := PackCallsign("KE0CPH")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []int{2, 3} {
		payload := make([]byte, LongPayloadBits)
		putBits(payload, 0, VersionV070, 4)
		putBits(payload, 4, PurposeStationID, 2)
		putBits(payload, 6, 7, 8)
		putBits64(payload, 14, CQRaw, 41)
		putBits64(payload, 55, from, 41)
		putBits(payload, 96, kind<<6, 8)
		got, err := UnpackLong(payload)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Reserved || got.Kind != kind {
			t.Fatalf("kind %d: %+v", kind, got)
		}
	}
}

func TestDetectCapIsPerThirtySeconds(t *testing.T) {
	var dets []Detection
	for win := 0; win < 3; win++ {
		base := win * detectCapWindow
		for i := 0; i < 10; i++ {
			dets = append(dets, Detection{
				Length: LengthShort,
				Start:  base + 1000 + i*2000,
				Score:  0.20 + float64(i)*0.01,
			})
		}
	}
	got := capDetectionsPerWindow(dets)
	if len(got) != 24 {
		t.Fatalf("kept %d detections, want 24", len(got))
	}
	counts := map[int]int{}
	minScore := map[int]float64{}
	for _, d := range got {
		bin := d.Start / detectCapWindow
		counts[bin]++
		if _, ok := minScore[bin]; !ok || d.Score < minScore[bin] {
			minScore[bin] = d.Score
		}
	}
	for win := 0; win < 3; win++ {
		if counts[win] != 8 {
			t.Fatalf("window %d kept %d, want 8", win, counts[win])
		}
		if minScore[win] < 0.22-1e-9 {
			t.Fatalf("window %d kept a weak candidate score %.2f", win, minScore[win])
		}
	}
}

func TestFrequencyRefineUsesCoarseBase(t *testing.T) {
	pay := goldenShortPayload()
	ch, err := EncodeChain(LengthShort, pay)
	if err != nil {
		t.Fatal(err)
	}
	audio := ModulateTones(ch.Tones, 23)
	dets := Detect(audio)
	found := false
	for _, d := range dets {
		if d.Length == LengthShort && math.Abs(d.FreqHz-23) <= 2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("CFO 23 Hz not recovered: %+v", dets)
	}
}
