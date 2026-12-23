package sync

import (
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
)

func TestDetectFaintFirstCopyRewindsToCopy1(t *testing.T) {
	pad := 240
	buf := append(make([]float64, pad), Preamble(0.04)...)
	buf = append(buf, Preamble(0.25)...)
	buf = append(buf, make([]float64, 200)...)
	r := Detect(buf, 0.12)
	if !r.Found {
		t.Fatal("faint first copy not found")
	}
	if !r.Double {
		t.Fatal("faint first copy should still mark Double=true")
	}
	if absInt(r.Offset-pad) > 12 {
		t.Fatalf("faint first copy offset %d, want near %d (copy %d)", r.Offset, pad, r.Copy)
	}
}

func TestDetectRoomEchoNoLeadInKeepsCopy1(t *testing.T) {
	clean := DoublePreamble(0.25)
	room := channel.ApplyAcoustic(clean, channel.RoomEchoes(), 8, 12, 40, 7)
	r := Detect(room, 0.10)
	if !r.Found {
		t.Fatal("room-echo control preamble not found")
	}
	if !r.Double {
		t.Fatal("room-echo control with no lead-in should stay Double=true")
	}
	if r.Offset > 80 {
		t.Fatalf("room-echo offset %d, want copy #1 near the start", r.Offset)
	}
}
