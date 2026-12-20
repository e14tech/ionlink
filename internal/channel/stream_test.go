package channel

import (
	"math"
	"testing"

	"github.com/e14tech/ionlink/internal/proto"
)

func TestStreamWattersonChangesSignal(t *testing.T) {
	x := make([]float64, proto.SampleRate/10)
	for i := range x {
		x[i] = 0.2 * math.Sin(2*math.Pi*1500*float64(i)/float64(proto.SampleRate))
	}
	st := NewStream(3, "good", 25, proto.SampleRate)
	var y []float64
	for off := 0; off < len(x); off += 360 {
		end := off + 360
		if end > len(x) {
			end = len(x)
		}
		y = append(y, st.Apply(x[off:end])...)
	}
	if len(y) != len(x) {
		t.Fatalf("len %d want %d", len(y), len(x))
	}
	var diff float64
	for i := range x {
		d := x[i] - y[i]
		diff += d * d
	}
	if diff == 0 {
		t.Fatal("stream left the tone unchanged")
	}
}
