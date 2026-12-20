package proto

import (
	"strconv"
	"testing"
)

func TestGearLabel(t *testing.T) {
	if got := GearLabel(0); got != "L" {
		t.Fatalf("GearLabel(0) = %q, want L", got)
	}
	for g := 1; g <= MaxGear; g++ {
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
}
