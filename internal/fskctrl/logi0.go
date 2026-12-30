package fskctrl

import "math"

// logI0 returns log(I0(x)). I0 is even, so the argument is taken in absolute
// value. The approximation stays finite for large |x|.
func logI0(x float64) float64 {
	if math.IsNaN(x) {
		return x
	}
	if x < 0 {
		x = -x
	}
	if math.IsInf(x, 1) {
		return x
	}
	if x == 0 {
		return 0
	}
	if x < 3.75 {
		// Abramowitz & Stegun 9.8.1
		t := x / 3.75
		t2 := t * t
		i0 := 1.0 + t2*(3.5156229+t2*(3.0899424+t2*(1.2067492+t2*(0.2659732+t2*(0.0360768+t2*0.0045813)))))
		return math.Log(i0)
	}
	// Abramowitz & Stegun 9.8.2: I0(x) ≈ exp(x)/sqrt(x) * p(3.75/x)
	t := 3.75 / x
	p := 0.39894228 + t*(0.01328592+t*(0.00225319+t*(-0.00157565+t*(0.00916281+t*(-0.02057706+t*(0.02635537+t*(-0.01647633+t*0.00392377)))))))
	if p < 1e-300 {
		p = 1e-300
	}
	return x - 0.5*math.Log(x) + math.Log(p)
}
