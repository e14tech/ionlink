package dsp

import "math"

// ICF applies Iterative Clipping and Filtering to a real OFDM time-domain buffer.
// clipDB is the clip threshold above RMS (typically 6.5). bins [binLo, binHi]
// are retained; all other FFT bins of each nfft-sized block are zeroed.
// The buffer length should be a multiple of nfft, or the tail is left unfiltered.
func ICF(samples []float64, nfft int, clipDB float64, passes int, binLo, binHi int) {
	if nfft <= 0 || nfft&(nfft-1) != 0 || passes <= 0 {
		return
	}
	rms := RMS(samples)
	if rms == 0 {
		return
	}
	limit := rms * math.Pow(10, clipDB/20)
	nblocks := len(samples) / nfft
	buf := make([]complex128, nfft)
	for p := 0; p < passes; p++ {
		Clip(samples, limit)
		for b := 0; b < nblocks; b++ {
			off := b * nfft
			for i := 0; i < nfft; i++ {
				buf[i] = complex(samples[off+i], 0)
			}
			FFT(buf)
			for k := 0; k < nfft; k++ {
				// Keep conjugate-symmetric occupied bins (positive and negative).
				pos := k
				if pos > nfft/2 {
					pos = nfft - pos
				}
				if pos < binLo || pos > binHi {
					if k != 0 { // always drop DC; Nyquist too
						buf[k] = 0
					} else {
						buf[k] = 0
					}
				}
			}
			IFFT(buf)
			for i := 0; i < nfft; i++ {
				samples[off+i] = real(buf[i])
			}
		}
		// Refresh clip limit from the filtered RMS so later passes stay near clipDB.
		rms = RMS(samples)
		if rms == 0 {
			return
		}
		limit = rms * math.Pow(10, clipDB/20)
	}
}

// ICFSymbol applies ICF to one OFDM useful symbol (length nfft) in place.
// The last operation is always the frequency-domain filter and IFFT.
func ICFSymbol(sym []float64, clipDB float64, passes int, binLo, binHi int) {
	ICF(sym, len(sym), clipDB, passes, binLo, binHi)
}

// CancelPeaks reduces isolated peaks by subtracting a bandlimited pulse.
// The correction stays inside [binLo, binHi], so a following Bandlimit is
// optional. limit is an absolute amplitude, not a dB value.
func CancelPeaks(x []float64, limit float64, binLo, binHi, maxPeaks int) {
	if limit <= 0 || len(x) == 0 || maxPeaks <= 0 {
		return
	}
	const half = 64
	kern := make([]float64, 2*half+1)
	kern[half] = 1
	Bandlimit(kern, binLo, binHi)
	center := kern[half]
	if center == 0 {
		return
	}
	for i := range kern {
		kern[i] /= center
	}
	for n := 0; n < maxPeaks; n++ {
		peakAt := 0
		peak := 0.0
		for i, v := range x {
			a := v
			if a < 0 {
				a = -a
			}
			if a > peak {
				peak = a
				peakAt = i
			}
		}
		if peak <= limit {
			return
		}
		excess := x[peakAt] - math.Copysign(limit, x[peakAt])
		for k := -half; k <= half; k++ {
			j := peakAt + k
			if j < 0 || j >= len(x) {
				continue
			}
			x[j] -= excess * kern[k+half]
		}
	}
}

// Bandlimit projects a real buffer onto the occupied FFT bins [binLo, binHi]
// of an nfft=256 OFDM grid. The buffer is transformed, out-of-band bins are
// zeroed, and the inverse transform is written back. No time-domain clip follows.
func Bandlimit(x []float64, binLo, binHi int) {
	if len(x) == 0 {
		return
	}
	// Pad so the brick-wall impulse response does not wrap into the frame.
	// A 500 Hz passband rings for many samples.
	pad := 4096
	n := NextPow2(len(x) + 2*pad)
	spec := make([]complex128, n)
	for i, v := range x {
		spec[pad+i] = complex(v, 0)
	}
	FFT(spec)
	// Occupied OFDM edges on the 256-point grid, mapped onto this FFT.
	scale := float64(n) / 256.0
	// Cut halfway into the unused bins beside the occupied edges so the
	// edge carriers themselves stay inside the flat passband.
	lo := (float64(binLo) - 0.5) * scale
	hi := (float64(binHi) + 0.5) * scale
	for k := 0; k < n; k++ {
		pos := float64(k)
		if k > n/2 {
			pos = float64(n - k)
		}
		if pos < lo || pos > hi {
			spec[k] = 0
		}
	}
	IFFT(spec)
	for i := range x {
		x[i] = real(spec[pad+i])
	}
}

// ICFSymbolOS applies oversampled iterative clipping and filtering.
// The symbol is transformed to os× length by spectral zero-padding, clipped,
// then projected back onto the occupied bins. os must be a power of two.
func ICFSymbolOS(sym []float64, clipDB float64, passes, os, binLo, binHi int) {
	n := len(sym)
	if n == 0 || os < 1 || passes <= 0 {
		return
	}
	if os == 1 {
		ICF(sym, n, clipDB, passes, binLo, binHi)
		return
	}
	N := n * os
	spec := make([]complex128, n)
	up := make([]complex128, N)
	for p := 0; p < passes; p++ {
		rms := RMS(sym)
		if rms == 0 {
			return
		}
		limit := rms * math.Pow(10, clipDB/20)
		// Oversample.
		for i := 0; i < n; i++ {
			spec[i] = complex(sym[i], 0)
		}
		FFT(spec)
		for i := range up {
			up[i] = 0
		}
		half := n / 2
		for k := 0; k <= half; k++ {
			up[k] = spec[k]
		}
		for k := 1; k < half; k++ {
			up[N-k] = spec[n-k]
		}
		IFFT(up)
		// IFFT already divides by N, but the spectrum was copied from an
		// n-point FFT (unnormalized). Scale so the os-rate samples match
		// the original symbol amplitude: n-point IFFT would divide by n,
		// and the N-point grid has os times as many bins, so multiply by os.
		for i := 0; i < N; i++ {
			up[i] *= complex(float64(os), 0)
		}
		for i := 0; i < N; i++ {
			re := real(up[i])
			if re > limit {
				re = limit
			} else if re < -limit {
				re = -limit
			}
			up[i] = complex(re, 0)
		}
		FFT(up)
		// Keep occupied bins, mapped onto the oversampled grid (same bin index
		// for the low positive frequencies and their conjugates).
		filtered := make([]complex128, n)
		for k := 0; k < n; k++ {
			pos := k
			if pos > n/2 {
				pos = n - pos
			}
			if pos >= binLo && pos <= binHi {
				if k <= half {
					filtered[k] = up[k]
				} else {
					filtered[k] = up[N-(n-k)]
				}
			}
		}
		IFFT(filtered)
		for i := 0; i < n; i++ {
			sym[i] = real(filtered[i])
		}
	}
}
