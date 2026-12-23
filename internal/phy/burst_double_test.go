package phy

import (
	"testing"

	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

func TestDetectMultiCodewordBurstIsNotDouble(t *testing.T) {
	h1 := DataHeader{Type: proto.FrameDATA, Session: 4, Seq: 1}
	h2 := DataHeader{Type: proto.FrameDATA, Session: 4, Seq: 2}
	burst := EncodeDataFrame(7, h1, []byte("burst-one-payload"))
	burst = append(burst, EncodeDataFrame(7, h2, []byte("burst-two-payload"))...)
	burst = append(burst, make([]float64, 400)...)
	r := sync.Detect(burst, 0.15)
	if !r.Found {
		t.Fatal("data burst preamble not found")
	}
	if r.Double {
		t.Fatalf("multi-codeword data burst reported Double=true copy=%d peak=%.2f off=%d", r.Copy, r.Peak, r.Offset)
	}
	start2 := FrameSamples(7)
	near1 := r.Offset <= 24
	near2 := r.Offset >= start2-24 && r.Offset <= start2+24
	if !near1 && !near2 {
		t.Fatalf("data burst offset %d, want near 0 or %d", r.Offset, start2)
	}
}
