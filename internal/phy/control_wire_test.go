package phy

import (
	"testing"

	"github.com/e14tech/ionlink/internal/proto"
)

func TestControlTypesSurviveWire(t *testing.T) {
	types := []byte{
		proto.FrameCONNECT, proto.FrameCONACK, proto.FrameACK, proto.FrameNAK,
		proto.FrameBREAK, proto.FrameDISC, proto.FramePING, proto.FrameOVER,
	}
	for _, ty := range types {
		in := ControlFrame{Type: ty, Session: 9, Seq: 17, SACK: 0x05, SNR: 6, Gear: 3, Extra: proto.ProtoVersion}
		if ty == proto.FrameDISC {
			in.Seq = 1
		}
		out, ok := DecodeControl(EncodeControlBW(in, 2300))
		if !ok {
			t.Fatalf("type %d did not decode", ty)
		}
		if out.Type != ty || out.Session != 9 || out.Gear != 3 || out.SNR != 6 {
			t.Fatalf("type %d header changed: %+v", ty, out)
		}
		switch ty {
		case proto.FrameACK, proto.FrameNAK, proto.FrameBREAK:
			if out.Seq != 17&15 {
				t.Fatalf("type %d Seq %d, want %d", ty, out.Seq, 17&15)
			}
			if out.SACK != 0x05 {
				t.Fatalf("type %d SACK %d", ty, out.SACK)
			}
		case proto.FrameDISC:
			if out.Seq != 1 {
				t.Fatalf("DISC echo mark %d", out.Seq)
			}
			if out.Extra != proto.ProtoVersion {
				t.Fatalf("DISC version %d", out.Extra)
			}
		case proto.FramePING:
			if out.Seq != 17 {
				t.Fatalf("PING Seq %d", out.Seq)
			}
			if out.Extra != proto.ProtoVersion {
				t.Fatalf("PING version %d", out.Extra)
			}
		case proto.FrameCONNECT, proto.FrameCONACK, proto.FrameOVER:
			if out.Extra != proto.ProtoVersion {
				t.Fatalf("type %d version %d", ty, out.Extra)
			}
			if ty == proto.FrameCONACK && out.SACK != 0x05 {
				t.Fatalf("CONACK arg %d", out.SACK)
			}
		}
	}
}
