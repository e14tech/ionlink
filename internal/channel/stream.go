package channel

import (
	"math"
	"math/rand"

	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

// Stream is a continuous ITU-R F.1487 Watterson path with optional CFO.
// Fading, delay, and carrier phase persist across audio chunks so a paced
// bus does not restart the channel every 20–40 ms.
type Stream struct {
	rng     *rand.Rand
	delay   int
	doppler float64
	cfo     float64
	phase   float64
	g1i     []float64
	g1q     []float64
	g2i     []float64
	g2q     []float64
	pos     int
	hist    []float64
	dline   []complex128
}

const streamHist = 2048

// NewStream builds a streaming Watterson channel for the named ITU preset.
func NewStream(seed int64, itu string, cfoHz float64, horizonSamples int) *Stream {
	p := PresetByName(itu)
	if horizonSamples < proto.SampleRate*8 {
		horizonSamples = proto.SampleRate * 8
	}
	rng := rand.New(rand.NewSource(seed))
	delay := int(p.DelayMs*float64(proto.SampleRate)/1000.0 + 0.5)
	if delay < 1 {
		delay = 1
	}
	s := &Stream{
		rng:     rng,
		delay:   delay,
		doppler: p.DopplerHz,
		cfo:     cfoHz,
		dline:   make([]complex128, delay),
	}
	s.extend(horizonSamples)
	return s
}

func (s *Stream) extend(n int) {
	g1i, g1q := complexGaussProcess(n, s.rng, s.doppler)
	g2i, g2q := complexGaussProcess(n, s.rng, s.doppler)
	s.g1i = append(s.g1i, g1i...)
	s.g1q = append(s.g1q, g1q...)
	s.g2i = append(s.g2i, g2i...)
	s.g2q = append(s.g2q, g2q...)
}

// Apply fades one audio chunk. AWGN is not added here.
func (s *Stream) Apply(x []float64) []float64 {
	if s == nil || len(x) == 0 {
		return x
	}
	if s.pos+len(x) > len(s.g1i) {
		s.extend(proto.SampleRate * 8)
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
		h1 := complex(s.g1i[s.pos], s.g1q[s.pos]) * complex(scale, 0)
		v := h1 * a
		delayed := s.dline[0]
		copy(s.dline, s.dline[1:])
		s.dline[len(s.dline)-1] = a
		h2 := complex(s.g2i[s.pos], s.g2q[s.pos]) * complex(scale, 0)
		v += h2 * delayed
		out[i] = real(v)
		s.pos++
	}
	return out
}
