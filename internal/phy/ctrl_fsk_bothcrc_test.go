package phy

import "testing"

func TestFSKCtrlBothCRCReportsDuplicate(t *testing.T) {
	rx := NewFSKCtrlReceiver()
	short := FSKCtrlResult{FSKCtrlDetection: FSKCtrlDetection{Length: FSKCtrlLengthShort, Start: 50, Score: 0.18}}
	long := FSKCtrlResult{FSKCtrlDetection: FSKCtrlDetection{Length: FSKCtrlLengthLong, Start: 50, Score: 0.20}}
	rx.emitFrame(short)
	if len(rx.events) != 1 || rx.events[0].Duplicate {
		t.Fatalf("first frame %+v", rx.events)
	}
	rx.emitFrame(long)
	if len(rx.events) != 2 {
		t.Fatalf("later opposite length was dropped: %+v", rx.events)
	}
	if !rx.events[1].Duplicate {
		t.Fatal("later frame was not marked duplicate")
	}
	if rx.events[1].Length != FSKCtrlLengthLong {
		t.Fatal("long frame missing")
	}
}
