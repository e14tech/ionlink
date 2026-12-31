// Package sim is a paced, block-based half-duplex audio bus for IonLink
// real-world impairment tests. Time is virtual and deterministic.
package sim

import (
	"math"
	"math/rand"
	"time"

	"github.com/e14tech/ionlink/internal/arq"
	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

// Profile selects an impairment mix.
type Profile int

const (
	QuietRoom Profile = iota
	ModerateRoom
	HFLike
	BadHF
	WeakGoodHF
)

func (p Profile) String() string {
	switch p {
	case ModerateRoom:
		return "moderate-room"
	case HFLike:
		return "hf-like"
	case BadHF:
		return "bad-hf"
	case WeakGoodHF:
		return "weak-good-hf"
	default:
		return "quiet-room"
	}
}

// Clock is a virtual sample clock shared by both engines.
type Clock struct {
	t time.Time
}

func NewClock() *Clock {
	return &Clock{t: time.Unix(1_700_000_000, 0)}
}

func (c *Clock) Now() time.Time { return c.t }

func (c *Clock) Advance(samples int) {
	if samples <= 0 {
		return
	}
	c.t = c.t.Add(time.Duration(samples) * time.Second / time.Duration(proto.SampleRate))
}

// Stats records collisions and mid-burst replies.
type Stats struct {
	Collisions     int
	MidBurstReply  int
	ConnectTries   int
	FirstTryOK     bool
	ConnectSamples int
	Delivered      int
	Wanted         int
	Elapsed        int
	StopReason     string
}

// Session is two engines on a paced half-duplex bus.
type Session struct {
	A, B     *arq.Engine
	Clk      *Clock
	RNG      *rand.Rand
	Profile  Profile
	Seed     int64
	period   int
	aPlay    []float64
	bPlay    []float64
	aLat     []float64
	bLat     []float64
	aTXOn    bool
	bTXOn    bool
	aTail    []float64
	bTail    []float64
	aPPM     float64
	bPPM     float64
	aGain    float64
	bGain    float64
	aEcho    []float64
	bEcho    []float64
	agcN     int
	snr      float64
	aPath    *channel.Stream
	bPath    *channel.Stream
	Stats    Stats
	gear0Len int
	bRec     []float64
}

// NewSession builds two live-timing engines on a virtual clock.
func NewSession(seed int64, profile Profile, gear int) *Session {
	clk := NewClock()
	rng := rand.New(rand.NewSource(seed))
	cfg := func(call string) arq.Config {
		return arq.Config{
			MyCall: call, Bandwidth: 2300, Listen: true, StartGear: gear,
			MaxRetry: 16, Session: byte(1 + seed%200), NoCompress: true,
			LiveTiming: true, ReplyWait: 1700 * time.Millisecond,
			Now: clk.Now, AGCBlank: proto.SampleRate * proto.PostTXGuardMs / 1000,
		}
	}
	start := gear
	if start <= 0 {
		start = 5
	}
	s := &Session{
		A: arq.New(cfg("KE0AAA")), B: arq.New(cfg("KE0BBB")),
		Clk: clk, RNG: rng, Profile: profile, Seed: seed,
		period: proto.SampleRate * 30 / 1000,
		aPPM:   ppmFor(rng, profile), bPPM: ppmFor(rng, profile),
		aGain: 1, bGain: 1,
		gear0Len: phy.FrameSamples(1),
	}
	s.snr = sessionSNR(rng, profile)
	if itu, cfo := hfPathParams(rng, profile); itu != "" {
		horizon := proto.SampleRate * 12
		s.aPath = channel.NewStream(seed+1, itu, cfo, horizon)
		s.bPath = channel.NewStream(seed+2, itu, cfo, horizon)
	}
	if gear <= 0 {
		s.A.ForceGear(1)
		s.B.ForceGear(1)
	}
	return s
}

func sessionSNR(rng *rand.Rand, p Profile) float64 {
	switch p {
	case ModerateRoom:
		return 12
	case HFLike:
		// Spec #5 AWGN is 0–25 dB in 2.5 kHz. HF-like sits in the lower half.
		return 6 + rng.Float64()*12
	case BadHF:
		return -6 + rng.Float64()*4 // −6…−2 dB
	case WeakGoodHF:
		return -13 + rng.Float64()*3 // −13…−10 dB
	default:
		return 22
	}
}

func hfPathParams(rng *rand.Rand, p Profile) (itu string, cfo float64) {
	switch p {
	case HFLike:
		itu = "moderate"
		if rng.Float64() < 0.3 {
			itu = "good"
		}
		cfo = rng.Float64()*20 - 10
	case BadHF:
		itu = "poor"
		cfo = rng.Float64()*20 - 10
	case WeakGoodHF:
		itu = "good"
		cfo = 25
		if rng.Intn(2) == 0 {
			cfo = -25
		}
	}
	return itu, cfo
}

func ppm(rng *rand.Rand) float64 {
	return ppmFor(rng, QuietRoom)
}

func ppmFor(rng *rand.Rand, p Profile) float64 {
	lo, span := 50.0, 50.0
	if p == BadHF {
		lo, span = 30.0, 20.0 // ±30–50 ppm
	}
	if p == WeakGoodHF {
		return signedPPM(rng, 30)
	}
	v := lo + rng.Float64()*span
	if rng.Intn(2) == 0 {
		return -v
	}
	return v
}

func signedPPM(rng *rand.Rand, mag float64) float64 {
	if rng.Intn(2) == 0 {
		return -mag
	}
	return mag
}

// RunConnect attempts one CONNECT and reports first-try success.
func (s *Session) RunConnect(maxSamples int) bool {
	s.A.Connect("KE0AAA", "KE0BBB")
	s.Stats.ConnectTries = 1
	start := 0
	elapsed := 0
	for elapsed < maxSamples {
		s.step()
		elapsed += s.period
		if s.A.State() == arq.StateConnected && s.B.State() == arq.StateConnected {
			s.Stats.ConnectSamples = elapsed - start
			s.Stats.FirstTryOK = s.A.Retries() == 0
			s.Stats.ConnectTries = s.A.Retries() + 1
			return true
		}
		if s.A.State() == arq.StateCalling {
			// Count a retry if the caller re-sends CONNECT after the first burst.
		}
		if s.A.State() == arq.StateDisc {
			s.Stats.ConnectTries = s.A.Retries() + 1
			return false
		}
	}
	s.Stats.ConnectTries = s.A.Retries() + 1
	ok := s.A.State() == arq.StateConnected && s.B.State() == arq.StateConnected
	if ok {
		s.Stats.FirstTryOK = s.A.Retries() == 0
	}
	return ok
}

// Transfer writes payload on A and optionally B for OVER/BREAK swaps.
func (s *Session) Transfer(payload []byte, reverse bool, maxSamples int) bool {
	s.Stats.StopReason = ""
	s.Stats.Elapsed = 0
	if !s.RunConnect(proto.SampleRate * 25) {
		s.Stats.StopReason = "connect failed"
		s.Stats.Delivered = 0
		s.Stats.Wanted = 0
		return false
	}
	// Drain the CONACK tail so the first data burst is not captured while
	// the responder is still keyed.
	for i := 0; i < 40 && (len(s.aPlay) > 0 || len(s.bPlay) > 0 || s.aTXOn || s.bTXOn); i++ {
		s.step()
	}
	s.A.Write(payload)
	if reverse {
		s.B.Write(payload)
	}
	elapsed := 0
	gotA, gotB := 0, 0
	stall := 0
	buf := make([]byte, len(payload)+8)
	for elapsed < maxSamples {
		s.step()
		elapsed += s.period
		progress := s.B.RxAvailable() + s.A.RxAvailable()
		if progress > gotA+gotB {
			stall = 0
		} else {
			stall += s.period
		}
		// Gear 0 frames are 4.69 s, and the ACK/retry gap between frames can
		// exceed one frame plus a control reply. 20 s covers that gap.
		stallLimit := proto.SampleRate * 20
		if stall > stallLimit {
			s.Stats.Elapsed = elapsed
			s.Stats.StopReason = "stall"
			s.Stats.Wanted = len(payload)
			s.Stats.Delivered = s.B.RxAvailable()
			if reverse {
				s.Stats.Delivered = s.A.RxAvailable()
			}
			return false
		}
		if n := s.B.RxAvailable(); n > gotB {
			gotB = n
		}
		if reverse {
			if n := s.A.RxAvailable(); n > gotA {
				gotA = n
			}
		}
		done := s.B.RxAvailable() >= len(payload)
		if reverse {
			done = done && s.A.RxAvailable() >= len(payload)
		}
		if done {
			n := s.B.Read(buf)
			s.Stats.Delivered = n
			s.Stats.Wanted = len(payload)
			s.Stats.Elapsed = elapsed
			if reverse {
				s.Stats.Delivered = s.A.RxAvailable()
			}
			if n < len(payload) || string(buf[:len(payload)]) != string(payload) {
				s.Stats.StopReason = "content mismatch"
				return false
			}
			if reverse {
				n = s.A.Read(buf)
				s.Stats.Delivered = n
				if n < len(payload) || string(buf[:len(payload)]) != string(payload) {
					s.Stats.StopReason = "content mismatch"
					return false
				}
			}
			s.Stats.StopReason = "ok"
			return true
		}
	}
	s.Stats.Wanted = len(payload)
	s.Stats.Elapsed = elapsed
	s.Stats.Delivered = s.B.RxAvailable()
	if reverse {
		s.Stats.Delivered = s.A.RxAvailable()
	}
	s.Stats.StopReason = "time limit"
	return false
}

func (s *Session) step() {
	// 80 ms PTT lead is modelled as delayed playback start via latency queues.
	aTX := s.A.PullTX()
	bTX := s.B.PullTX()
	if len(aTX) > 0 && len(bTX) > 0 {
		s.Stats.Collisions++
	}
	if len(aTX) > 0 {
		if s.bTXOn && len(aTX) == controlLen() {
			// IRS/ISS reply while peer still keyed.
			s.Stats.Collisions++
			if len(s.bPlay) > s.gear0Len/2 {
				s.Stats.MidBurstReply++
			}
		}
		if s.Profile == WeakGoodHF && !s.aTXOn {
			s.aPlay = append(s.aPlay, make([]float64, proto.SampleRate*80/1000)...)
		}
		s.aPlay = append(s.aPlay, aTX...)
		s.aTXOn = true
		s.Stats.ConnectTries += 0
	}
	if len(bTX) > 0 {
		if s.aTXOn && len(bTX) == controlLen() {
			if len(s.aPlay) > s.gear0Len/2 {
				s.Stats.MidBurstReply++
			}
		}
		if s.Profile == WeakGoodHF && !s.bTXOn {
			s.bPlay = append(s.bPlay, make([]float64, proto.SampleRate*80/1000)...)
		}
		s.bPlay = append(s.bPlay, bTX...)
		s.bTXOn = true
	}

	n := s.period
	jitterP := 0.04
	if s.Profile == BadHF {
		jitterP = 0.05 + s.RNG.Float64()*0.05 // 5–10%
	}
	if s.Profile == WeakGoodHF {
		jitterP = 0.05
	}
	if s.RNG.Float64() < jitterP {
		n = proto.SampleRate * (20 + s.RNG.Intn(21)) / 1000
	}
	aChunk := take(&s.aPlay, n)
	bChunk := take(&s.bPlay, n)
	if len(aChunk) == 0 {
		if s.aTXOn {
			s.A.NoteTXDone()
		}
		s.aTXOn = false
	}
	if len(bChunk) == 0 {
		if s.bTXOn {
			s.B.NoteTXDone()
		}
		s.bTXOn = false
	}

	// Occasional dropped/duplicated periods.
	if s.RNG.Float64() < 0.01 {
		// Drop a short 3 ms slice rather than an entire period so a
		// first-try CONNECT is not erased by one missing 30 ms block.
		glitch := proto.SampleRate * 3 / 1000
		if len(aChunk) > glitch {
			off := s.RNG.Intn(len(aChunk) - glitch)
			for i := 0; i < glitch; i++ {
				aChunk[off+i] = 0
			}
		}
		if len(bChunk) > glitch {
			off := s.RNG.Intn(len(bChunk) - glitch)
			for i := 0; i < glitch; i++ {
				bChunk[off+i] = 0
			}
		}
	} else if s.RNG.Float64() < 0.01 {
		// Duplicate a short slice rather than the whole period so symbol
		// timing is not stretched by 20–40 ms.
		dup := proto.SampleRate * 2 / 1000
		if len(aChunk) > dup {
			off := s.RNG.Intn(len(aChunk) - dup)
			aChunk = append(aChunk[:off+dup], aChunk[off:]...)
		}
		if len(bChunk) > dup {
			off := s.RNG.Intn(len(bChunk) - dup)
			bChunk = append(bChunk[:off+dup], bChunk[off:]...)
		}
	}

	aMic := s.capture(bChunk, aChunk, &s.aTail, s.aPPM, &s.aGain, true)
	bMic := s.capture(aChunk, bChunk, &s.bTail, s.bPPM, &s.bGain, false)

	// Half-duplex capture gating while keyed, matching runAudio.
	if !s.aTXOn && len(aMic) > 0 {
		s.A.PushRX(aMic)
	}
	if !s.bTXOn && len(bMic) > 0 {
		s.B.PushRX(bMic)
	}
	s.Clk.Advance(n)
}

func controlLen() int {
	return proto.CtrlChirpSamples + proto.CtrlBodySamples(2300)
}

func take(q *[]float64, n int) []float64 {
	if len(*q) == 0 {
		return nil
	}
	if n > len(*q) {
		n = len(*q)
	}
	out := append([]float64(nil), (*q)[:n]...)
	*q = (*q)[n:]
	return out
}

func (s *Session) capture(far, local []float64, tail *[]float64, ppmOff float64, gain *float64, aSide bool) []float64 {
	n := len(far)
	if len(local) > n {
		n = len(local)
	}
	if n == 0 {
		n = s.period
	}
	out := make([]float64, n)
	path := far
	if s.hfPath() {
		st := s.bPath
		if !aSide {
			st = s.aPath
		}
		if len(far) > 0 {
			path = st.Apply(far)
		} else if st != nil {
			_ = st.Apply(make([]float64, n))
			path = nil
		}
	} else {
		if len(path) > 0 {
			path = s.impairFar(path, aSide)
		}
		path = s.holdEchoTail(path, n, aSide)
	}
	copy(out, path)
	return s.finishCapture(out, local, tail, ppmOff, gain)
}

func (s *Session) finishCapture(out, local []float64, tail *[]float64, ppmOff float64, gain *float64) []float64 {
	n := len(out)
	if n == 0 {
		n = s.period
	}

	// Local TX leak + decay tail after playback ends.
	leakDb := -10 - s.RNG.Float64()*15
	if s.Profile == WeakGoodHF {
		leakDb = -15 - s.RNG.Float64()*10 // −15…−25 dB
	}
	leak := math.Pow(10, leakDb/20)
	for i := 0; i < len(local) && i < len(out); i++ {
		out[i] += leak * local[i]
	}
	if len(local) > 0 {
		decayMs := 20 + s.RNG.Intn(41)
		if s.Profile == WeakGoodHF {
			decayMs = 20 + s.RNG.Intn(21) // 20–40 ms
		}
		decayN := proto.SampleRate * decayMs / 1000
		*tail = make([]float64, decayN)
		for i := 0; i < decayN; i++ {
			src := local[len(local)-1]
			if len(local) > 0 {
				src = local[len(local)-1] * math.Exp(-float64(i)/float64(decayN/3+1))
			}
			(*tail)[i] = leak * src
		}
	} else if len(*tail) > 0 {
		m := len(*tail)
		if m > len(out) {
			m = len(out)
		}
		for i := 0; i < m; i++ {
			out[i] += (*tail)[i]
		}
		*tail = (*tail)[m:]
	}

	// Mic AGC / gain swing. Noise is added after gain, with sigma scaled by
	// the same gain, so the labeled SNR does not drift with AGC.
	s.agcN += n
	target := 1.0
	switch s.Profile {
	case QuietRoom:
		target = 0.90 + s.RNG.Float64()*0.15
	case ModerateRoom:
		target = 0.4 + s.RNG.Float64()*1.2
	case WeakGoodHF:
		target = 1.0
	default:
		target = 0.3 + s.RNG.Float64()*1.5
	}
	attack := proto.SampleRate * (20 + s.RNG.Intn(81)) / 1000
	if attack < 1 {
		attack = 1
	}
	*gain += (target - *gain) * float64(n) / float64(attack)
	for i := range out {
		out[i] *= *gain
	}

	if ppmOff != 0 {
		out = resamplePPM(out, ppmOff)
	}
	s.addNoiseGain(out, *gain)
	return out
}

func (s *Session) holdEchoTail(path []float64, n int, aSide bool) []float64 {
	tail := &s.bEcho
	if !aSide {
		tail = &s.aEcho
	}
	out := make([]float64, n)
	copy(out, *tail)
	for i := 0; i < len(path) && i < n; i++ {
		out[i] += path[i]
	}
	var next []float64
	if len(*tail) > n {
		next = append(next, (*tail)[n:]...)
	}
	if len(path) > n {
		need := len(path) - n
		if len(next) < need {
			grown := make([]float64, need)
			copy(grown, next)
			next = grown
		}
		for i := 0; i < need; i++ {
			next[i] += path[n+i]
		}
	}
	*tail = next
	return out
}

func (s *Session) hfPath() bool {
	return s.aPath != nil
}

func (s *Session) impairFar(x []float64, aSide bool) []float64 {
	echoes := roomEchoes(s.RNG, s.Profile)
	_ = aSide
	return applyEchoes(x, echoes)
}

func (s *Session) addNoise(x []float64) {
	s.addNoiseGain(x, 1)
}

func (s *Session) addNoiseGain(x []float64, gain float64) {
	snr := s.snr
	if snr == 0 && s.Profile == QuietRoom {
		snr = 22
	}
	// Single AWGN pass, calibrated to 2.5 kHz BW against the nominal 0.20 TX RMS
	// so silent chunks do not invent a huge noise floor.
	if gain <= 0 {
		gain = 1
	}
	sigma := gain * 0.20 / math.Pow(10, snr/20) * math.Sqrt(6000.0/2500.0)
	for i := range x {
		x[i] += s.RNG.NormFloat64() * sigma
	}
	// QRN impulses 0–2/sec, 1–5 ms, +10 to +20 dB above the nominal signal.
	rate := 2.0
	maxBoost := 20.0
	if s.Profile == QuietRoom {
		rate = 0.4
		maxBoost = 12
	}
	minBoost := 10.0
	minWidthMs, widthSpanMs := 1, 5
	if s.Profile == BadHF {
		rate = 0.5 + s.RNG.Float64()*1.0 // 0.5–1.5 /sec
		minBoost = 8
		maxBoost = 14
		minWidthMs, widthSpanMs = 1, 4
	}
	if s.Profile == WeakGoodHF {
		rate = 0
	}
	if s.RNG.Float64() < rate*float64(len(x))/float64(proto.SampleRate) {
		width := proto.SampleRate * (minWidthMs + s.RNG.Intn(widthSpanMs)) / 1000
		start := 0
		if len(x) > width {
			start = s.RNG.Intn(len(x) - width + 1)
		}
		boost := minBoost + s.RNG.Float64()*(maxBoost-minBoost)
		amp := 0.20 * math.Pow(10, boost/20)
		if s.Profile == BadHF {
			// Spec: impulse level is relative to the noise floor, not TX RMS.
			amp = sigma * math.Pow(10, boost/20)
		}
		for i := 0; i < width && start+i < len(x); i++ {
			x[start+i] += (s.RNG.Float64()*2 - 1) * amp
		}
	}
}

func roomEchoes(rng *rand.Rand, p Profile) []channel.Echo {
	n := 3 + rng.Intn(4)
	if p == QuietRoom {
		n = 3
	}
	out := make([]channel.Echo, n)
	for i := 0; i < n; i++ {
		gain := -6 - rng.Float64()*9
		if p == QuietRoom {
			gain = -12 - rng.Float64()*6
		}
		out[i] = channel.Echo{
			DelayMs: 2 + rng.Float64()*13,
			GainDb:  gain,
		}
	}
	return out
}

func applyEchoes(x []float64, echoes []channel.Echo) []float64 {
	maxDelay := 0
	for _, e := range echoes {
		d := int(e.DelayMs*float64(proto.SampleRate)/1000 + 0.5)
		if d > maxDelay {
			maxDelay = d
		}
	}
	out := make([]float64, len(x)+maxDelay)
	copy(out, x)
	for _, e := range echoes {
		d := int(e.DelayMs*float64(proto.SampleRate)/1000 + 0.5)
		if d < 1 {
			continue
		}
		g := math.Pow(10, e.GainDb/20)
		for i := 0; i < len(x); i++ {
			out[i+d] += g * x[i]
		}
	}
	return out
}

func resamplePPM(x []float64, ppm float64) []float64 {
	if len(x) == 0 || ppm == 0 {
		return x
	}
	ratio := 1 + ppm*1e-6
	n := int(float64(len(x))/ratio + 0.5)
	if n < 1 {
		n = 1
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		src := float64(i) * ratio
		j := int(src)
		frac := src - float64(j)
		if j+1 < len(x) {
			out[i] = x[j]*(1-frac) + x[j+1]*frac
		} else if j < len(x) {
			out[i] = x[j]
		}
	}
	return out
}
