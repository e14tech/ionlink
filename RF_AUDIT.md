# IonLink RF / DSP audit

This note records the v0.3.1 acoustic air-modem shakedown and the v0.4.0
RF/DSP code review. Wire parameters are in [SPEC.md](SPEC.md). Release
history is in [CHANGELOG.md](CHANGELOG.md).

## Acoustic air-modem shakedown (v0.3.1)

Two laptops played IonLink through speakers and captured with the local
microphone across a room.

Verified:

- Both stations transmitted audible CONNECT chirps.
- Both detectors locked the 80 ms preamble and emitted `SNR`.

Failed:

- Neither station decoded the other's CONNECT control frame.
- Control FSK used 16 tones at 31.25 Hz with 3 ms symbols. A 3 ms Goertzel
  window has a 333 Hz main lobe, more than ten times the tone spacing, and
  3 ms is shorter than 5–15 ms room echo and 2–5 ms HF delay spread.
- Gear 0 used 20 ms symbols at 31.25 Hz (`1/T = 50 Hz > 31.25 Hz`), so
  those tones were not orthogonal either.
- Live `--audio` called `PullTX()` about every 5 ms. The ARQ engine treated
  two idle polls as a reply timeout, so a caller retransmitted CONNECT
  after ~10 ms and never listened for CONACK.
- `consumeRX()` emitted `SNR` on every 30 ms chunk while a frame body was
  still arriving.

v0.3.1 itself fixed a live-audio `Detect` bounds panic on a 9,120-sample
capture buffer. That crash fix did not address the control-FSK or
turnaround-timer failures above.

## v0.4.0 fixes

Shipped together in this release:

- Control frames: 8-FSK, 62.5 Hz spacing, 16 ms symbols (`Δf = 1/T`).
- Gear 0: 16-FSK, 32 ms symbols, strictly orthogonal 31.25 Hz tones.
- Live ARQ reply wait: 4 s wall clock. Loopback tests keep the fast
  two-poll retry.
- Streaming RX: one `SNR` per frame, chirp lock across 30 ms chunks,
  wider control timing search, false-lock recovery.
- Half-duplex live audio discards capture during TX; capture queue ≈ 8 s.
- `fineCFO`: CP correlation sign was inverted (`+3 Hz` estimated as
  `−3 Hz`), so `syncCorrect` doubled residual CFO. The Schmidl-Cox
  conjugate order is restored.
- `Detect`: global search replaces a local lock only when `gpeak > peak`.
  A valid `0.45` lock is no longer overwritten by a `0.08` candidate.
- `DemodOFDM`: each subcarrier's LLR noise variance is weighted by the
  MMSE post-equalization term `nv / (|H_k|² + ε)` so faded 16/64-QAM
  carriers do not inject overconfident LLRs.
- `ConvDecode`: traceback starts at state 0 because `ConvEncode` appends
  6 zero tail bits.
- ARQ/HARQ hygiene: sequence 0 is valid on wrap; `rxHARQ` / `rxFail` reset
  on CONNECT; ACK/NAK/DISC/DATA session IDs are checked; a 500 Hz station
  cannot climb above gear 2; HARQ keys stay inside the current burst
  window.
- Gear 8 `cirInterpolate` fits 16 taps (~1.33 ms) from all occupied bins
  instead of 8 taps (~0.67 ms) from 9 pilots. Data `timingDeltas` search
  ±24 samples (2 ms).

## Verified clean

- Chirp preamble timing and coarse CFO over the existing ±200 Hz tests.
- LDPC mother codes, CRC-32C, and the rate-1/4 control convolutional code
  generators.
- OFDM PAPR / spectral-mask limits on gears 1–8.
- 500 Hz stations already clamped gear on `SetBandwidth`; decode-time
  updates are now clamped as well.

## Future / operational notes

- FCC §97.119: the station operator remains responsible for identifying
  every 10 minutes and at the end of a communication. IonLink control
  frames do not carry callsigns; host software must send ID.
- Sample-clock ppm: live sound cards can drift tens of ppm. v0.4.0
  corrects carrier CFO from the chirp and the OFDM cyclic prefix. Unreleased
  v0.7.0 changes the wire format and estimates leftover data-frame CFO from
  the two training symbols. Neither
  tracks a continuous sample-rate error across a long session. Watch
  decode failures that grow with burst length on mismatched clocks.
- Room-echo OFDM: gears 1–8 still rely on the 5.33 ms cyclic prefix.
  Indoor delay spreads of 10–15 ms can exceed that prefix; the ARQ loop
  should gear-shift toward Gear 0 when OFDM frames fail.
- Independent implementations must use the v0.4.0 control and Gear 0
  timings. v0.3.x control frames are not compatible.
