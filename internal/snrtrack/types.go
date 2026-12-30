package snrtrack

// Noise is a mean one-sided noise density snapshot. Density is in
// (audio sample units)^2/Hz. For real white noise of variance v, Density
// is v/6000. Noise power in the 2500 Hz SNR reference bandwidth is
// Density*2500.
type Noise struct {
	Density float64 // one-sided mean noise power per Hz, (audio sample units)^2/Hz
	BWHz    int     // 500 or 2300
	Valid   bool
}

// Block is one SNR measurement inside a frame. SNR values refer to 2500 Hz
// noise bandwidth: SNRDB = 10*log10(SignalPower / (NoiseDensity*2500)),
// clamped to [-30, 40].
type Block struct {
	Offset           int     // samples from the start of the frame, including its chirp if any
	Samples          int     // length of the measured interval
	SignalPower      float64 // whole-signal mean power, same audio units squared
	NoiseDensity     float64 // noise density used for this block
	SNRDB            float64 // 10*log10(SignalPower / (NoiseDensity*2500)), clamped to [-30, 40]
	Valid            bool
	DecisionDirected bool
}

// Frame is the set of block readings from one received frame. Failed is
// set by the caller when the frame did not decode.
type Frame struct {
	Failed bool // frame did not decode; set by the caller if the estimator was given no decode result
	Blocks []Block
}
