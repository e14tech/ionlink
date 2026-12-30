package fskctrl

import "testing"

func TestCallsignExamples(t *testing.T) {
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
		got, err := PackCallsign(tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.in, err)
		}
		if got != tc.raw {
			t.Fatalf("%s packed 0x%011X, want 0x%011X", tc.in, got, tc.raw)
		}
		back, err := UnpackCallsign(got)
		if err != nil {
			t.Fatalf("%s unpack: %v", tc.in, err)
		}
		if back != tc.in {
			t.Fatalf("%s unpacked %q", tc.in, back)
		}
	}
	cq, err := PackTo("CQ")
	if err != nil {
		t.Fatal(err)
	}
	if cq != CQRaw {
		t.Fatalf("CQ = 0x%X", cq)
	}
	s, err := UnpackCallsign(CQRaw)
	if err != nil || s != "CQ" {
		t.Fatalf("unpack CQ: %q %v", s, err)
	}
}

func TestCallsignRoundTrip(t *testing.T) {
	calls := []string{
		"K1A", "W1AW", "KE0CPH", "VE3ABC", "2E0ABC",
		"KE0CPH-1", "KE0CPH-15", "W1AW/0", "W1AW/9",
		"W1AW/A", "W1AW/Z", "W1AW/MM", "W1AW/AM", "W1AW/QRP",
		"ke0cph",
	}
	for _, c := range calls {
		raw, err := PackCallsign(c)
		if err != nil {
			t.Fatalf("%s: %v", c, err)
		}
		back, err := UnpackCallsign(raw)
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

func TestInvalidCallsignsRejected(t *testing.T) {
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
		if _, err := PackCallsign(c); err == nil {
			t.Fatalf("%q should be rejected", c)
		}
	}
	if _, err := UnpackCallsign(0); err == nil {
		t.Fatal("raw 0 should be invalid")
	}
	if _, err := UnpackCallsign(512 * pow37_6()); err == nil {
		t.Fatal("raw >= 512*37^6 should be invalid")
	}
}
