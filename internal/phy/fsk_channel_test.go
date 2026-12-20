package phy

import (
	"math"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

func TestControlFSKOrthogonalAndLong(t *testing.T) {
	df := 500.0 / float64(proto.CtrlFSKTones)
	tsym := float64(proto.CtrlSymSamp) / float64(proto.SampleRate)
	if math.Abs(df-1/tsym) > 1e-9 {
		t.Fatalf("control FSK not orthogonal: Δf=%.4f Hz, 1/T=%.4f Hz", df, 1/tsym)
	}
	if proto.CtrlSymSamp < 192 {
		t.Fatalf("control symbol %d samples, want at least 16 ms", proto.CtrlSymSamp)
	}
	gdf := 500.0 / float64(proto.Gear0FSKTones)
	gtsym := float64(proto.Gear0SymSamp) / float64(proto.SampleRate)
	if math.Abs(gdf-1/gtsym) > 1e-9 {
		t.Fatalf("gear 0 FSK not orthogonal: Δf=%.4f Hz, 1/T=%.4f Hz", gdf, 1/gtsym)
	}
}

func TestControlDecodeRoomEchoAndHFMultipath(t *testing.T) {
	in := ControlFrame{Type: proto.FrameCONNECT, Session: 21, Seq: 0, SNR: 4, Gear: 3}
	clean := EncodeControl(in)

	room := channel.ApplyAcoustic(clean, channel.RoomEchoes(), 8, 12, 40, 7)
	if !decodeControlAligned(t, room, in) {
		t.Fatal("control decode failed on room echo")
	}

	hf := channel.Apply(clean, channel.Config{
		SNRDb: 6, CFOHz: 18, Seed: 11, Watterson: true, DelayMs: 4, Doppler: 0.6,
	})
	if !decodeControlAligned(t, hf, in) {
		t.Fatal("control decode failed on 4 ms HF multipath")
	}

	low := channel.AWGNOnly(clean, -2, 5)
	if !decodeControlAligned(t, low, in) {
		t.Fatal("control decode failed at low SNR")
	}
}

func TestGear0DecodeRoomEcho(t *testing.T) {
	payload := []byte("gear0-room")
	frame := EncodeDataFrame(0, DataHeader{Type: proto.FrameDATA, Session: 2, Seq: 1}, payload)
	impaired := channel.ApplyAcoustic(frame, channel.RoomEchoes(), 10, 8, 30, 9)
	r := sync.Detect(impaired, 0.12)
	if !r.Found {
		t.Fatal("gear 0 preamble")
	}
	need := FrameSamples(0)
	ok := false
	for _, d := range []int{0, -8, 8, -16, 16, -32, 32, -48, 48, -64, 64} {
		off := r.Offset + d
		if off < 0 || off+need > len(impaired) {
			continue
		}
		aligned := impaired[off:]
		if r.CFOHz > 0.5 || r.CFOHz < -0.5 {
			aligned = sync.ApplyCFOCorrection(impaired, r.CFOHz)[off:]
		}
		dec := DecodeDataFrame(aligned[:need], 0, nil)
		if dec.OK && string(dec.Payload) == string(payload) {
			ok = true
			break
		}
	}
	if !ok {
		t.Fatal("gear 0 decode failed on room echo")
	}
}

func decodeControlAligned(t *testing.T, samples []float64, want ControlFrame) bool {
	t.Helper()
	r := sync.Detect(samples, 0.10)
	if !r.Found {
		t.Log("preamble not found")
		return false
	}
	need := ControlSamples()
	aligned := samples
	if r.CFOHz > 0.5 || r.CFOHz < -0.5 {
		aligned = sync.ApplyCFOCorrection(samples, r.CFOHz)
	}
	for d := -240; d <= 240; d += 4 {
		off := r.Offset + d
		if off < 0 || off+need > len(aligned) {
			continue
		}
		got, ok := DecodeControl(aligned[off : off+need])
		if ok && got.Type == want.Type && got.Session == want.Session && got.Gear == want.Gear {
			return true
		}
	}
	return false
}
