package phy

import (
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/fec"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

func TestGear8CIRMultipathModerate(t *testing.T) {
	payload := []byte("gear8-cir")
	ok := 0
	code := fec.CodeForN(1152)
	for seed := int64(1); seed <= 6; seed++ {
		var harq fec.HARQBuffer
		hit := false
		for rv := 0; rv <= proto.MaxRV; rv++ {
			frame := EncodeDataFrame(10, DataHeader{Type: proto.FrameDATA, Session: 2, Seq: byte(seed), RV: byte(rv)}, payload)
			impaired := channel.Apply(frame, channel.Config{ITU: "moderate", SNRDb: 30, Seed: seed + int64(rv)*11})
			dec := decodeGear8Search(impaired)
			if dec.OK && string(dec.Payload) == string(payload) {
				hit = true
				break
			}
			if len(dec.LLR) == 0 {
				continue
			}
			comb := harq.CombineMother(code.MapRVLLR(dec.LLR, true, rv))
			got := DecodeMother(8, comb)
			if got.OK && string(got.Payload) == string(payload) {
				hit = true
				break
			}
		}
		if hit {
			ok++
		}
	}
	if ok < 1 {
		t.Fatalf("gear 8 ITU Moderate HARQ decode %d/6", ok)
	}
}

func TestGear4ITUModerateTimingSearch(t *testing.T) {
	payload := []byte("g4-mod")
	ok := 0
	for seed := int64(1); seed <= 6; seed++ {
		frame := EncodeDataFrame(6, DataHeader{Type: proto.FrameDATA, Session: 3, Seq: byte(seed)}, payload)
		impaired := channel.Apply(append(frame, make([]float64, 64)...), channel.Config{ITU: "moderate", SNRDb: 18, Seed: seed})
		r := sync.Detect(impaired, 0.10)
		if !r.Found {
			continue
		}
		need := FrameSamples(6)
		for _, d := range []int{0, -4, 4, -8, 8, -12, 12, -16, 16, -24, 24} {
			off := r.Offset + d
			if off < 0 || off+need > len(impaired) {
				continue
			}
			aligned := impaired
			if r.CFOHz > 0.5 || r.CFOHz < -0.5 {
				aligned = sync.ApplyCFOCorrection(impaired, r.CFOHz)
			}
			if off+need > len(aligned) {
				continue
			}
			dec := DecodeDataFrame(aligned[off:off+need], 6, nil)
			if dec.OK && string(dec.Payload) == string(payload) {
				ok++
				break
			}
		}
	}
	if ok < 3 {
		t.Fatalf("gear 4 ITU Moderate decode %d/6", ok)
	}
}

func TestOFDMDecodeAt3HzCFO(t *testing.T) {
	payload := []byte("ofdm-3hz")
	for _, gear := range []int{3, 6, 9, 10} {
		frame := EncodeDataFrame(gear, DataHeader{Type: proto.FrameDATA, Session: 1, Seq: 1}, payload)
		shifted := channel.Apply(frame, channel.Config{CFOHz: 3, NoAWGN: true, Seed: 4})
		dec := DecodeDataFrame(shifted, gear, nil)
		if !dec.OK || string(dec.Payload) != string(payload) {
			t.Fatalf("gear %d +3 Hz CFO decode failed", gear)
		}
		shifted = channel.Apply(frame, channel.Config{CFOHz: -3, NoAWGN: true, Seed: 5})
		dec = DecodeDataFrame(shifted, gear, nil)
		if !dec.OK || string(dec.Payload) != string(payload) {
			t.Fatalf("gear %d -3 Hz CFO decode failed", gear)
		}
	}
}
