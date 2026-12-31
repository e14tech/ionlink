package proto

import (
	"strconv"
	"testing"
)

func TestGearLabel(t *testing.T) {
	if got := GearLabel(0); got != "L" {
		t.Fatalf("GearLabel(0) = %q, want L", got)
	}
	if got := GearLabel(4); got != "reserved" {
		t.Fatalf("GearLabel(4) = %q, want reserved", got)
	}
	for _, g := range []int{1, 2, 3, 5, 6, 7, 8, 9, 10} {
		want := strconv.Itoa(g)
		if got := GearLabel(g); got != want {
			t.Fatalf("GearLabel(%d) = %q, want %q", g, got, want)
		}
	}
	if got := GearLabel(-1); got != "-1" {
		t.Fatalf("GearLabel(-1) = %q, want -1", got)
	}
	if got := GearLabel(9); got != "9" {
		t.Fatalf("GearLabel(9) = %q, want 9", got)
	}
	if got := GearLabel(11); got != "11" {
		t.Fatalf("GearLabel(11) = %q, want 11", got)
	}
}

func TestGearLadderWireCodes(t *testing.T) {
	if MaxGear != 10 {
		t.Fatalf("MaxGear = %d, want 10", MaxGear)
	}
	if len(Gears) != 11 {
		t.Fatalf("len(Gears) = %d, want 11", len(Gears))
	}
	want := []struct {
		idx    int
		label  string
		active bool
		wave   string
		ofdm   bool
		burst  int
		pay    int
		mod    string
	}{
		{0, "L", true, WaveGearL, false, 1, 27, "32-FSK"},
		{1, "1", true, WaveFSK16, false, 1, 27, "16-FSK"},
		{2, "2", true, WaveOFDM, true, 1, 27, "BPSK"},
		{3, "3", true, WaveOFDM, true, 1, 27, "QPSK"},
		{4, "reserved", false, WaveReserved, false, 1, 0, ""},
		{5, "5", true, WaveOFDM, true, 2, 63, "BPSK"},
		{6, "6", true, WaveOFDM, true, 2, 63, "QPSK"},
		{7, "7", true, WaveOFDM, true, 4, 63, "QPSK"},
		{8, "8", true, WaveOFDM, true, 4, 63, "8PSK"},
		{9, "9", true, WaveOFDM, true, 8, 63, "16QAM"},
		{10, "10", true, WaveOFDM, true, 8, 63, "64QAM"},
	}
	for _, w := range want {
		g := Gears[w.idx]
		if g.Index != w.idx {
			t.Fatalf("Gears[%d].Index = %d", w.idx, g.Index)
		}
		if g.Label != w.label || GearLabel(w.idx) != w.label {
			t.Fatalf("label %d = %q / %q, want %q", w.idx, g.Label, GearLabel(w.idx), w.label)
		}
		if g.Active != w.active || GearActive(w.idx) != w.active {
			t.Fatalf("active %d = %v, want %v", w.idx, g.Active, w.active)
		}
		if g.Wave != w.wave {
			t.Fatalf("wave %d = %q, want %q", w.idx, g.Wave, w.wave)
		}
		if g.OFDM != w.ofdm {
			t.Fatalf("OFDM %d = %v, want %v", w.idx, g.OFDM, w.ofdm)
		}
		if DefaultBurst(w.idx) != w.burst {
			t.Fatalf("DefaultBurst(%d) = %d, want %d", w.idx, DefaultBurst(w.idx), w.burst)
		}
		if MaxPayload(w.idx) != w.pay {
			t.Fatalf("MaxPayload(%d) = %d, want %d", w.idx, MaxPayload(w.idx), w.pay)
		}
		if w.mod != "" && g.Mod != w.mod {
			t.Fatalf("mod %d = %q, want %q", w.idx, g.Mod, w.mod)
		}
	}
	if MaxPayload(11) != 0 || MaxPayload(-1) != 0 {
		t.Fatal("invalid MaxPayload should be 0")
	}
	if GearLabel(0) == "0" {
		t.Fatal("GearLabel(0) must not return 0")
	}

	if NextGear(3, 2300) != 5 || PrevGear(5, 2300) != 3 {
		t.Fatalf("ladder skip 4: next(3)=%d prev(5)=%d", NextGear(3, 2300), PrevGear(5, 2300))
	}
	if NextGear(3, 500) != 3 || PrevGear(0, 500) != 0 {
		t.Fatal("500 Hz ladder ends")
	}
	if NextGear(1, 2300) != 2 || PrevGear(1, 2300) != 0 {
		t.Fatal("step around 16-FSK")
	}
	if StepGear(3, 2300, 1) != 5 || StepGear(5, 2300, -1) != 3 {
		t.Fatal("StepGear skip reserved")
	}

	for _, g := range []int{-1, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 15} {
		c500 := ClampGear(g, 500)
		c2300 := ClampGear(g, 2300)
		if c500 == 4 || c2300 == 4 {
			t.Fatalf("ClampGear(%d) returned reserved 4", g)
		}
		if !GearActive(c500) || !GearActive(c2300) {
			t.Fatalf("ClampGear(%d) inactive %d / %d", g, c500, c2300)
		}
		if c500 > 3 {
			t.Fatalf("500 Hz ClampGear(%d) = %d, want <= 3", g, c500)
		}
	}
	if ClampGear(4, 2300) != 3 {
		t.Fatalf("ClampGear(4) = %d, want 3", ClampGear(4, 2300))
	}
	if ClampGear(11, 2300) != 10 {
		t.Fatalf("ClampGear(11) = %d, want 10", ClampGear(11, 2300))
	}

	got500 := ActiveGears(500)
	want500 := []int{0, 1, 2, 3}
	if len(got500) != len(want500) {
		t.Fatalf("ActiveGears(500) = %v", got500)
	}
	for i := range want500 {
		if got500[i] != want500[i] {
			t.Fatalf("ActiveGears(500) = %v, want %v", got500, want500)
		}
	}
	got2300 := ActiveGears(2300)
	want2300 := []int{0, 1, 2, 3, 5, 6, 7, 8, 9, 10}
	if len(got2300) != len(want2300) {
		t.Fatalf("ActiveGears(2300) = %v", got2300)
	}
	for i := range want2300 {
		if got2300[i] != want2300[i] {
			t.Fatalf("ActiveGears(2300) = %v, want %v", got2300, want2300)
		}
	}
}
