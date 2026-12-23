package phy

import (
	"math"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

func TestTrainCFOSignAndRange(t *testing.T) {
	for _, gear := range []int{1, 4} {
		frame := EncodeDataFrame(gear, DataHeader{Type: proto.FrameDATA, Session: 1, Seq: 1}, []byte("train-cfo"))
		body := frame[proto.ChirpSamples:]
		mode := ModeForGear(gear)
		for _, cfo := range []float64{-17, -12, -6, 0, 6, 12, 17} {
			shifted := channel.Apply(body, channel.Config{CFOHz: cfo, NoAWGN: true, Seed: 1})
			got := trainCFO(shifted, mode)
			if math.Abs(got-cfo) > 1.5 {
				t.Fatalf("gear %d trainCFO(%+.0f Hz) = %+.2f Hz, want same sign and within 1.5 Hz", gear, cfo, got)
			}
			if cfo != 0 && math.Signbit(got) != math.Signbit(cfo) {
				t.Fatalf("gear %d trainCFO(%+.0f Hz) sign %+.2f", gear, cfo, got)
			}
		}
	}
}

func TestTrainCFOBeatsFineCFOOnRoomEcho(t *testing.T) {
	payload := []byte("echo-cfo")
	frame := EncodeDataFrame(1, DataHeader{Type: proto.FrameDATA, Session: 2, Seq: 1}, payload)
	const want = 4.0
	var trainSSE, fineSSE float64
	seeds := []int64{3, 5, 7, 11, 13, 17, 19, 23}
	for _, seed := range seeds {
		impaired := channel.ApplyAcoustic(frame, channel.RoomEchoes(), 12, want, 0, seed)
		det := sync.Detect(impaired, 0.10)
		if !det.Found {
			t.Fatalf("seed %d: preamble not found", seed)
		}
		body := impaired[det.Offset+proto.ChirpSamples:]
		if len(body) < 2*proto.SymbolLen {
			t.Fatalf("seed %d: short body", seed)
		}
		train := trainCFO(body, ModeForGear(1))
		fine := fineCFO(body)
		trainSSE += (train - want) * (train - want)
		fineSSE += (fine - want) * (fine - want)
	}
	n := float64(len(seeds))
	trainRMS := math.Sqrt(trainSSE / n)
	fineRMS := math.Sqrt(fineSSE / n)
	t.Logf("gear 1 room-echo CFO rms: trainCFO %.2f Hz fineCFO %.2f Hz", trainRMS, fineRMS)
	if trainRMS >= fineRMS {
		t.Fatalf("trainCFO rms %.2f Hz, fineCFO rms %.2f Hz; trainCFO should be tighter", trainRMS, fineRMS)
	}
	if trainRMS > 6 {
		t.Fatalf("trainCFO rms %.2f Hz, want well below the fineCFO echo error", trainRMS)
	}
}
