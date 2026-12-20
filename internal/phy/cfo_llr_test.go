package phy

import (
	"math"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestFineCFOSignAt3Hz(t *testing.T) {
	payload := []byte("cfo-sign")
	frame := EncodeDataFrame(4, DataHeader{Type: proto.FrameDATA, Session: 1, Seq: 1}, payload)
	body := frame[proto.ChirpSamples:]
	for _, cfo := range []float64{3, -3} {
		shifted := channel.Apply(body, channel.Config{CFOHz: cfo, NoAWGN: true, Seed: 1})
		got := fineCFO(shifted)
		if math.Abs(got-cfo) > 1.0 {
			t.Fatalf("fineCFO(%+.0f Hz) = %+.2f Hz, want same sign and ~%.0f Hz", cfo, got, cfo)
		}
	}
}

func TestFineCFOCorrectionCancelsResidual(t *testing.T) {
	payload := []byte("cfo-cancel")
	frame := EncodeDataFrame(4, DataHeader{Type: proto.FrameDATA, Session: 1, Seq: 1}, payload)
	shifted := channel.Apply(frame, channel.Config{CFOHz: 3, NoAWGN: true, Seed: 2})
	body := shifted[proto.ChirpSamples:]
	cfo := fineCFO(body)
	corr := syncCorrect(body, cfo)
	remain := fineCFO(corr)
	if math.Abs(remain) > 1.0 {
		t.Fatalf("residual CFO %.2f Hz after correcting %.2f Hz", remain, cfo)
	}
	dec := DecodeDataFrame(shifted, 4, nil)
	if !dec.OK || string(dec.Payload) != string(payload) {
		t.Fatalf("decode after +3 Hz CFO failed ok=%v payload=%q", dec.OK, dec.Payload)
	}
}
