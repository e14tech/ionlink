package channel

import (
	"math"
	"math/rand"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

// LongTraceStream is a continuous two-path Watterson path that reads
// fading gains from a LongTrace. Carrier phase, the delayed path and
// analytic-signal history persist across audio chunks. AWGN is not added.
//
// The stream starts at a deterministic seeded offset and then advances
// one sample per input sample, including silence. When the play head
// reaches the end of the periodic trace it continues at the start; gains
// stay continuous and nothing is rescaled. Independently normalised
// segments are never concatenated.
//
// Fading gains depend only on the absolute stream position, so they do
// not change when the same audio is split into different chunk sizes.
// The Hilbert transform can still make the audio itself differ slightly
// between chunkings, as with Stream.
//
// LongTraceStream is not safe for concurrent use. The underlying
// LongTrace may be shared with other streams and with FadeAt callers.
//
// A stream built from a nil trace passes audio through unchanged and does
// not apply CFO.
type LongTraceStream struct {
	tr    *LongTrace
	cfo   float64
	phase float64
	start int
	pos   int
	hist  []float64
	dline []complex128
}

// NewLongTraceStream builds a streaming channel for the named ITU preset.
// The trace is generated from seed; the start offset uses a derived
// sequence so it does not depend on later Apply calls. Unknown preset
// names mean moderate, matching NewStream.
func NewLongTraceStream(seed int64, itu string, cfoHz float64) *LongTraceStream {
	p := PresetByName(itu)
	tr := NewLongTraceITU(seed, p)
	return NewLongTraceStreamFrom(tr, seed, cfoHz)
}

// NewLongTraceStreamFrom starts a stream on an existing shared trace.
// seed selects the start offset only; the trace gains are not regenerated.
// A nil trace yields a passthrough stream: Apply returns the input chunk
// unchanged and does not apply CFO.
func NewLongTraceStreamFrom(tr *LongTrace, seed int64, cfoHz float64) *LongTraceStream {
	delay := 1
	nAudio := 1
	if tr != nil {
		delay = tr.delay
		nAudio = tr.nAudio
	}
	rng := rand.New(rand.NewSource(deriveSeed(seed, 5)))
	start := 0
	if nAudio > 0 {
		start = rng.Intn(nAudio)
	}
	return &LongTraceStream{
		tr:    tr,
		cfo:   cfoHz,
		start: start,
		pos:   start,
		dline: make([]complex128, delay),
	}
}

// StartOffset is the 12 kHz sample index where the stream began.
func (s *LongTraceStream) StartOffset() int {
	if s == nil {
		return 0
	}
	return s.start
}

// Trace is the fading trace this stream reads. It may be shared.
func (s *LongTraceStream) Trace() *LongTrace {
	if s == nil {
		return nil
	}
	return s.tr
}

// Apply fades one audio chunk and returns the same number of samples.
// A nil receiver, nil input or empty chunk returns x unchanged, matching
// Stream. A stream built from a nil trace also returns x unchanged and
// does not apply CFO. AWGN is not added.
func (s *LongTraceStream) Apply(x []float64) []float64 {
	if s == nil || len(x) == 0 {
		return x
	}
	if s.tr == nil {
		return x
	}
	buf := make([]float64, 0, len(s.hist)+len(x))
	buf = append(buf, s.hist...)
	buf = append(buf, x...)
	analytic := dsp.Hilbert(buf)
	analytic = analytic[len(s.hist):]
	if len(x) >= streamHist {
		s.hist = append([]float64(nil), x[len(x)-streamHist:]...)
	} else {
		s.hist = append(s.hist, x...)
		if len(s.hist) > streamHist {
			s.hist = s.hist[len(s.hist)-streamHist:]
		}
	}

	scale := 1 / math.Sqrt2
	w := 2 * math.Pi * s.cfo / float64(proto.SampleRate)
	out := make([]float64, len(x))
	for i, a := range analytic {
		if s.cfo != 0 {
			a *= dsp.Expj(s.phase)
			s.phase += w
		}
		h1 := s.tr.gainAt(s.tr.h1, s.pos) * complex(scale, 0)
		v := h1 * a
		delayed := s.dline[0]
		copy(s.dline, s.dline[1:])
		s.dline[len(s.dline)-1] = a
		h2 := s.tr.gainAt(s.tr.h2, s.pos) * complex(scale, 0)
		v += h2 * delayed
		out[i] = real(v)
		s.pos++
		if s.pos >= s.tr.nAudio {
			s.pos -= s.tr.nAudio
		}
	}
	return out
}
