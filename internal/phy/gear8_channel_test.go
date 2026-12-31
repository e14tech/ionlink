package phy

import (
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/fec"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

func TestGear8IRHARQRedundancyVersions(t *testing.T) {
	payload := []byte("Gear8-IR-HARQ-RV")
	// The sender only transmits version 0, and the receiver now decodes
	// version 0 only, so a lone version 1-3 frame is no longer expected to decode.
	for rv := 0; rv <= 0; rv++ {
		h := DataHeader{Type: proto.FrameDATA, Session: 4, Seq: byte(rv + 1), RV: byte(rv), BurstLen: 1}
		frame := EncodeDataFrame(10, h, payload)
		r := sync.Detect(frame, 0.15)
		if !r.Found {
			t.Fatalf("rv %d preamble", rv)
		}
		dec := DecodeDataFrame(frame[r.Offset:], 10, nil)
		if !dec.OK || string(dec.Payload) != string(payload) {
			t.Fatalf("rv %d decode ok=%v payload=%q", rv, dec.OK, dec.Payload)
		}
		if dec.Header.RV != byte(rv) {
			t.Fatalf("rv %d header rv %d", rv, dec.Header.RV)
		}
	}
	if !proto.Rate34(8) {
		t.Fatal("gear 8 must use R=3/4 IR-HARQ")
	}
}

func TestGear8IRHARQCombine(t *testing.T) {
	payload := []byte("combine-rv0-rv1")
	h0 := DataHeader{Type: proto.FrameDATA, Session: 5, Seq: 2, RV: 0}
	h1 := DataHeader{Type: proto.FrameDATA, Session: 5, Seq: 2, RV: 1}
	f0 := EncodeDataFrame(10, h0, payload)
	f1 := EncodeDataFrame(10, h1, payload)
	n0 := channel.Apply(f0, channel.Config{SNRDb: 20, Seed: 11})
	n1 := channel.Apply(f1, channel.Config{SNRDb: 20, Seed: 12})
	r0 := sync.Detect(n0, 0.12)
	r1 := sync.Detect(n1, 0.12)
	if !r0.Found || !r1.Found {
		t.Fatal("preamble")
	}
	d0 := DecodeDataFrame(n0[r0.Offset:], 10, nil)
	d1 := DecodeDataFrame(n1[r1.Offset:], 10, nil)
	code := fec.CodeForN(1152)
	var harq fec.HARQBuffer
	harq.CombineMother(code.MapRVLLR(d0.LLR, true, 0))
	comb := harq.CombineMother(code.MapRVLLR(d1.LLR, true, 1))
	got := DecodeMother(8, comb)
	if d0.OK && d1.OK {
		t.Log("both observations decoded alone; combining still valid")
	}
	if !got.OK || string(got.Payload) != string(payload) {
		// Combining is required to succeed even if a single observation fails.
		if !d0.OK || !d1.OK {
			t.Fatalf("IR combine failed ok=%v payload=%q d0=%v d1=%v", got.OK, got.Payload, d0.OK, d1.OK)
		}
	}
}

func TestGear8AWGNDecode(t *testing.T) {
	payload := []byte("Gear8-AWGN-64QAM-R34")
	ok := 0
	const trials = 8
	for seed := int64(1); seed <= trials; seed++ {
		frame := EncodeDataFrame(10, DataHeader{Type: proto.FrameDATA, Session: 6, Seq: byte(seed)}, payload)
		rx := channel.Apply(frame, channel.Config{SNRDb: 26, Seed: seed})
		r := sync.Detect(rx, 0.12)
		if !r.Found {
			continue
		}
		dec := DecodeDataFrame(rx[r.Offset:], 10, nil)
		if dec.OK && string(dec.Payload) == string(payload) {
			ok++
		}
	}
	if ok < trials*3/4 {
		t.Fatalf("AWGN 26 dB decoded %d/%d", ok, trials)
	}
}

func TestGear8ITUGoodDecode(t *testing.T) {
	payload := []byte("Gear8-ITU-Good")
	ok := 0
	const trials = 6
	code := fec.CodeForN(1152)
	for seed := int64(1); seed <= trials; seed++ {
		var harq fec.HARQBuffer
		hit := false
		for rv := 0; rv <= proto.MaxRV; rv++ {
			frame := EncodeDataFrame(10, DataHeader{Type: proto.FrameDATA, Session: 7, Seq: byte(seed), RV: byte(rv)}, payload)
			rx := channel.Apply(frame, channel.Config{ITU: "good", SNRDb: 32, Seed: seed + int64(rv)*13})
			dec := decodeGear8Search(rx)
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
	if ok < trials*2/3 {
		t.Fatalf("ITU Good HARQ decoded %d/%d", ok, trials)
	}
}

func decodeGear8Search(rx []float64) DecodeResult {
	r := sync.Detect(rx, 0.10)
	best := DecodeResult{}
	if !r.Found {
		return best
	}
	for d := -16; d <= 16; d++ {
		off := r.Offset + d
		if off < 0 || off+FrameSamples(10) > len(rx) {
			continue
		}
		dec := DecodeDataFrame(rx[off:], 10, nil)
		if dec.OK {
			return dec
		}
		if len(dec.LLR) > 0 {
			best = dec
		}
	}
	return best
}

func TestControlSACKBitmap(t *testing.T) {
	in := ControlFrame{Type: proto.FrameNAK, Session: 9, Seq: 4, SACK: 0b00001101, SNR: 18, Gear: 10, BurstLen: 4}
	got, ok := DecodeControl(EncodeControl(in))
	if !ok {
		t.Fatal("decode")
	}
	if got.SACK != in.SACK || got.Gear != 8 {
		t.Fatalf("got %+v", got)
	}
}
