package phy

import (
	"testing"

	"github.com/e14tech/ionlink/internal/compress"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

func TestGear8RoundTripAndSoftDemap(t *testing.T) {
	payload := []byte("Gear8-64QAM-soft-LLR")
	frame := EncodeDataFrame(10, DataHeader{Type: proto.FrameDATA, Session: 2, Seq: 1}, payload)
	r := sync.Detect(frame, 0.15)
	if !r.Found {
		t.Fatal("preamble")
	}
	dec := DecodeDataFrame(frame[r.Offset:], 10, nil)
	if !dec.OK || string(dec.Payload) != string(payload) {
		t.Fatalf("gear 8 decode ok=%v payload=%q", dec.OK, dec.Payload)
	}
	if proto.DataOFDMSymbols(10) != 5 {
		t.Fatalf("gear 8 data symbols %d, want 5", proto.DataOFDMSymbols(10))
	}
	if proto.Gears[10].DataCar != 26 || proto.Gears[10].Reserved != 10 {
		t.Fatalf("gear 8 carriers data=%d reserved=%d", proto.Gears[10].DataCar, proto.Gears[10].Reserved)
	}
	if proto.Gears[10].Rate != "3/4" || proto.Gears[10].TxBits != 768 {
		t.Fatalf("gear 8 rate %s tx %d, want R=3/4 768 bits", proto.Gears[10].Rate, proto.Gears[10].TxBits)
	}
}

func TestCompressedFrameRoundTrip(t *testing.T) {
	payload := []byte("From: KE0CPH\r\nTo: W1AW\r\nSubject: test\r\n\r\nHello Winlink 73\r\n")
	air, _, comp := compress.FramePayload(payload, proto.MaxPayload(6))
	if !comp {
		t.Fatal("expected compression")
	}
	frame := EncodeDataFrame(6, DataHeader{Type: proto.FrameDATA, Session: 1, Seq: 1, Comp: true}, air)
	dec := DecodeDataFrame(frame, 6, nil)
	if !dec.OK {
		t.Fatal("compressed decode")
	}
	if !dec.Header.Comp {
		t.Fatal("COMP flag lost")
	}
	if string(dec.Payload) != string(payload) {
		t.Fatalf("payload %q", dec.Payload)
	}
}

func TestControlGear8(t *testing.T) {
	in := ControlFrame{Type: proto.FrameACK, Session: 3, Seq: 9, SNR: 12, Gear: 10}
	got, ok := DecodeControl(EncodeControl(in))
	if !ok {
		t.Fatal("decode")
	}
	if got.Gear != 8 {
		t.Fatalf("gear %d", got.Gear)
	}
}
