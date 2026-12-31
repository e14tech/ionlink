# IonLink v0.7.0 On-Air Format (slow FSK control frames)

Audio: 12,000 Hz mono. All bit fields MSB-first; bit 0 is sent first.
This document covers the slow FSK control frames in `internal/phy`. The gear L data frame is specified at the end. Medium and fast control speeds are specified separately.

## Physical layer
16-FSK, 16 tones, 384 samples/symbol (32 ms), continuous phase, constant envelope, no postamble.
Tone k (0..15) is at 1250 + (k + 0.5) * 31.25 Hz.

| | Short | Long |
|---|---|---|
| Payload | 34 bits | 104 bits |
| CRC | CRC-16, 16 bits | CRC-24, 24 bits |
| Code | K=7 R=1/4, sent twice | K=7 R=1/2, sent three times |
| Coded bits | 448 = 112 data symbols | 804 = 201 data symbols |
| Sync symbols | 48 (start 0-23, end 136-159) | 71 (start 0-23, middle 124-147, end 249-271) |
| Total | 160 symbols, 61,440 samples, 5.1200 s | 272 symbols, 104,448 samples, 8.7040 s |

Short sync tones: start 4 8 14 11 5 12 0 7 4 7 15 6 11 7 5 9 3 6 8 3 14 10 15 1; end 12 10 2 6 1 1 12 0 1 15 8 13 4 13 12 11 9 3 6 1 1 12 8 2.
Long sync tones: start 10 0 3 11 1 0 3 3 6 1 5 7 4 7 6 10 9 1 8 0 10 8 2 5; middle 6 13 9 11 8 2 13 12 15 15 12 11 11 3 4 4 10 1 10 3 15 12 3 8; end 10 2 14 6 10 5 7 11 10 14 3 13 6 2 10 5 14 1 9 10 13 2 8.

CRC-16/CCITT-FALSE: poly 0x1021, init 0xFFFF, no final XOR. "123456789" gives 0x29B1.
CRC-24/OPENPGP: poly 0x864CFB, init 0xB704CE, MSB-first, no final XOR. "123456789" gives 0x21CF02.

Coding chain: payload + CRC; convolutional code with 6 zero tail bits (R=1/4 generators 0171 0165 0153 0133; R=1/2 generators 0171 0133); whole-codeword repetition; interleave ilv[(i*S) % N] = coded[i] with S = 277, N = 448 (short) or S = 497, N = 804 (long); 4 bits per symbol MSB-first; Gray tone = v ^ (v >> 1); CPFSK with a 4 ms raised-cosine ramp at symbol boundaries and 2 ms raised-cosine fades at the frame edges.

## Long frame payload (104 bits)
| Bits | Width | Field |
|---|---|---|
| 0..3 | 4 | version (9) |
| 4..5 | 2 | purpose: 0 call, 1 answer, 2 refusal, 3 station ID |
| 6..13 | 8 | session: random 1..255, not the previous session |
| 14..54 | 41 | to: callsign, CQ (0x1FFFFFFFFFF), or ACK_ID inner payload |
| 55..95 | 41 | from |
| 96..103 | 8 | details |
| 104..127 | 24 | CRC-24 |

details: call = bandwidth 2, feature_level 4, test_only 1, reserved 1. Answer = agreed_level 4, first_gear 4. Refusal = reason 4, reserved 4. Station ID = kind 2 (0 standalone/final, 1 ACK_ID), final 1, reserved 5.

ACK_ID inner payload in "to" (41 bits):
- ACK 2, NAK 3, BREAK 8: inner type 4, APP flag 1, SACK 7, next_exp 8, gear 4, length_code 2, spare 15.
- OVER 7, ACK_OVER 9, STATUS 11: inner type 4, turn 8, SNR code 6, zero 2, gear 4, reserved 2, spare 15.
- DISC 5: inner type 4, reserved 7, echo 1, next_exp 8, gear 4, reserved 2, spare 15.
The APP flag carries the sender's current APPSIG value in every ACK_ID carrying ACK, NAK or BREAK, including repeats.

## Station ID rules
Every station ID is a slow long frame (purpose 3). CONNECT, CONACK and a refusal already carry the callsign. After connect, each station keeps the sample time of its last transmitted ID and of the peer's last valid ID.

At 7:50 since the peer's last ID, the reply wait at the end of a transmission is 10.600 s so a long reply can fit. At 8:00 since our last ID, the next control reply or holder poll is an ACK_ID (or ID+STATUS / ID+OVER). ACK_OVER stays short. A listener that has not identified for 9:30 sends a standalone ID if the channel is quiet, and at 9:45 sends it even if the channel is busy.

An orderly disconnect is DISC+ID from the hang-up station and DISC echo + ID from the peer. The peer then answers a repeated DISC+ID for 40 s. Fade, abort, and app close send one final ID (kind 0, final 1) when the rules require it. A final ID is never answered after the session is closed.

## Short frame payload (34 bits)
Header: type 4, session 8.
- ACK 2, NAK 3, BREAK 8: APP flag 1 (bit 12), SACK 7 (bits 13..19, bit 13+k = next_exp+1+k held), next_exp 8, gear 4, length_code 2.
The APP flag carries the sender's current APPSIG value in every reply, including repeats.
- OVER 7, ACK_OVER 9, STATUS 11: turn 8, SNR code 6 (snr_db = code - 24), zero 2, gear 4, reserved 2.
Reserved types 0, 1, 4, 6, 10, 12..15 are ignored. Type 5 DISC is used only inside the ID frame.

## Callsign packing (41 bits)
Alphabet: 0 space (pad), 1..26 A..Z, 27..36 0..9. Base 1-6 chars, padded right with spaces to 6, read as base-37. Suffix code: 0 none, 1..15 -1..-15, 16..25 /0../9, 26..51 /A../Z, 52 /MM, 53 /AM, 54 /QRP. raw = suffix_code * 37^6 + base_val. 0x1FFFFFFFFFF = CQ. Values >= 512 * 37^6 (other than CQ) and 0 are reserved.
Examples: KE0CPH 0x0002E1B148E; KE0CPH-7 0x0045C9C3A0D; KE0CPH-10 0x0062765DC68; W1AW/P 0x018E04B648C.

## Streaming receiver events
The streaming receiver (`NewFSKCtrlReceiver`, `Feed`, `Flush`) reports frames without changing the wire format. Sample indices are absolute counts of samples fed since the receiver was created, starting at 0.

- `EventArriving`: the 24-symbol start group of a candidate has been seen. Length is tentative. Idle start-group thresholds are 0.1553 (short) and 0.1477 (long). `ExpectedEnd` is `Start` plus 61,440 or 104,448 samples.
- `EventCancelled`: an arriving candidate did not hold up. A cancelled long candidate can still be reported later by the full-frame idle search. A candidate whose frame was already reported is closed without `EventCancelled`.
- `EventFrame`: a CRC-good frame decoded. `SNRDB` is the calibrated estimate below.

Each physical frame produces at most one of each event. Timed-reply mode (`ArmTimedReply`) searches ±0.5 s around an expected start for both lengths; CRC decides, with no sync-score threshold.

Idle search refinement visits every sample in ±32 of a coarse peak, using sliding correlators so repeated windows are not recomputed from scratch. After a successful idle decode the receiver re-encodes the payload and scores the overlapping audio at the current start and at each copy shift (short ±56 symbols; long ±67, ±91, ±134 and ±158 symbols). The decode is dropped when a shifted alignment beats the current one by at least 0.03, or when it overlaps an already reported frame of the same length by more than half a symbol with a lower score. A dropped decode is not recorded as heard. Timed-reply decoding does not apply this copy-alignment check.

## Calibrated SNR estimate
SNR is referenced to a 2500 Hz noise bandwidth: `10 log10(mean signal power / noise power in 2500 Hz)`. The estimator uses un-normalized tone energies of the known symbols (sync symbols before decode; all symbols after a successful decode, with data tones regenerated from the payload). Those energies are measured with a periodic Hann window `w[n] = 0.5*(1-cos(2*pi*n/384))` so the 4 ms frequency ramps do not leak into the noise bins. Neighbour tones k-1, k and k+1 are left out of the noise estimate. Tone-bin SNR is converted with a Hann bin bandwidth of 46.875 Hz. Sync scoring and LLR demodulation keep the rectangular window. The estimate stays valid if the audio was filtered narrowly, because noise is measured inside the 16 tone bins. A steady carrier inside the 500 Hz band is counted as noise. Opt-in sweeps: `IONLINK_FSK_SWEEP=1 go test ./internal/phy/ -run TestFSKCtrlSweep -v -timeout 60m`.

## Burst refill
After an accepted ACK, NAK, BREAK or STATUS that advances the cumulative sequence or the held set, the sender keeps the current window and appends new codewords after the missing ones. The next burst sends every unacknowledged codeword in sequence order, then the new ones. The window never spans more than 8 sequence numbers, counting selectively acknowledged codewords that are still retained. A timeout, a duplicate answer, or an answer with no progress repeats only the missing codewords. A BREAK drains the open window and then hands over; queued bytes wait for the next turn. Control frames stay slow FSK and ProtoVersion stays 9.

## Iterative decoder fallback
`DecodeAtFSKCtrl` still runs the original soft Viterbi decoder first. Only when that CRC fails does it run a receiver-only BICM-ID decoder. A frame recovered this way is returned with `FSKCtrlResult.Iterative` set. The wire format, modulator, sync, and thresholds are unchanged.

Each symbol's 16 tone energies are divided by the hybrid noise estimate already used for LLR weighting: the larger of that symbol's 8-lowest-bin estimate and the frame median. One tone SNR `g` is estimated from the sync symbols as `sum(e_known) / sum(mean of the other tones) - 1`, then clamped to `[0.5, 20]`. Tone log-likelihoods are `log I0(2*sqrt(g*e_k))`. The demapper forms extrinsic bit LLRs by exact log-sum-exp over the Gray-mapped tones, using the a-priori log-probabilities of the other three bits. Those LLRs are deinterleaved and the repeated copies are summed. An exact log-MAP BCJR decoder for the same K=7 code, starting and ending in state 0 with the tail bits forced to 0, returns hard information bits and coded-bit a-posteriori LLRs clipped to `±50`. The prior fed back to one copy of a coded bit is that coded-bit posterior minus the copy's own demapper output, clipped to `±18` and multiplied by `0.75`. Up to 6 passes run, stopping at the first CRC pass.

Each extra pass gives noise another chance to pass CRC-16 (short) or CRC-24 (long). Callers that accept frames from timed search, where CRC is the only gate, must require the expected session ID. The slow-control decoder does not apply that session filter.

## Speed ladder wire codes
Gear labels equal the wire code: label L is wire code 0, wire code 4 is reserved, label 5 is wire code 5, and so on. Control-frame gear fields carry the wire code.

| Wire code | Label | Waveform |
| --- | --- | --- |
| 0 | L | gear L, 32-FSK R=1/4, 27 B, 221,952 samples, 18.496 s, no chirp |
| 1 | 1 | 16-FSK R=1/2, 27 B |
| 2 | 2 | 500 Hz BPSK R=1/2 |
| 3 | 3 | 500 Hz QPSK R=1/2 |
| 4 | reserved | inactive in v0.7.0 |
| 5 | 5 | 2300 Hz BPSK R=1/2 |
| 6 | 6 | 2300 Hz QPSK R=1/2 |
| 7 | 7 | QPSK R=3/4 |
| 8 | 8 | 8PSK R=3/4 |
| 9 | 9 | 16QAM R=3/4 |
| 10 | 10 | 64QAM R=3/4 |

## Gear L data frame (wire code 0)
`internal/phy` implements this frame. There is no outer header; gear L is identified by its sync pattern. Always a single-frame burst. The engine maps the decoded inner header onto gear 0.

### Physical layer
32-FSK, 32 tones, 768 samples/symbol (64 ms), 5 bits per symbol, continuous phase, constant envelope, no postamble.
Tone k (0..31) is at 1250 + (k + 0.5) * 15.625 Hz.
289 symbols, 221,952 samples, 18.4960 s.

Sync is 58 symbols in five groups. Positions are zero-based and inclusive. Sync tones are transmitted tone indices; Gray mapping is not applied to sync.

| Group | Positions | Tones |
|---|---|---|
| 1 | 0-11 | 10 25 9 1 13 22 7 28 16 29 2 21 |
| 2 | 66-77 | 31 10 4 15 2 0 17 31 27 10 18 23 |
| 3 | 139-150 | 23 15 7 1 22 8 11 30 2 30 16 24 |
| 4 | 212-222 | 28 22 11 17 30 6 1 13 9 27 21 |
| 5 | 278-288 | 8 31 0 25 16 0 23 20 15 5 12 |

The 231 data positions, in order: 12-65, 78-138, 151-211, 223-277. Sync tones are fixed for every session and are not scrambled.

CPFSK matches the slow control frames: a 4 ms raised-cosine frequency ramp centred on each symbol boundary, continuous phase, 2 ms raised-cosine amplitude fades at the frame edges, peak amplitude `0.20 * sqrt(2)`.

### Inner header, payload and CRC-32C
The information block is always 36 bytes = 288 bits:
- Byte 0: bit 7 = COMP (1 = compressed); bits 6..0 = 0x01 (DATA).
- Byte 1: session. Byte 2: seq.
- Byte 3: bits 7..6 = 0; bits 5..0 = payload byte length L (0..27).
- Byte 4: 0x00.
- Bytes 5 .. 5+L-1: payload.
- Bytes 5+L .. 8+L: CRC-32C, big-endian, covering bytes 0 .. 4+L.
- Bytes 9+L .. 35: zero padding.

CRC-32C is Castagnoli, polynomial 0x1EDC6F41. "123456789" gives 0xE3069283. The modem packs and unpacks these bytes and does not interpret COMP, session or seq. On receive, a length above 27 counts as a failed CRC. Nonzero padding is ignored. If the CRC passes but the type is not 0x01 or any reserved bit is set, the frame is returned with `Reserved` set and no payload.

### Coding chain
1. 288 information bits, MSB-first within each byte.
2. Convolutional encode K=7, R=1/4, 6 zero tail bits: 294 steps, 1,176 mother bits. Generators octal 0171, 0165, 0153, 0133.
3. Additive scrambler `x^15 + x^14 + 1`, seed 0x4A80, reset every frame. Applied to the mother bits before puncturing. First 64 bits: `0000001111110110000010000011010000110000101110001010001110010011`.
4. Puncture to 1,155 coded bits: keep all g0 and g3; keep 567 of the 588 g1/g2 bits chosen by `pos = (j * 588 + 294) / 567`. The 21 punctured positions are 13, 41, 69, ..., 573. Emit in step order: g0, then g1 if kept, then g2 if kept, then g3.
5. Interleave `ilv[(i * 713) % 1155] = coded[i]`.
6. 5 bits per data symbol, MSB first. Gray map `tone = v ^ (v >> 1)`.

On receive, after depuncturing, LLRs are negated wherever the scrambler bit is 1. Positive LLR means bit 0.

### Detection and decoding
Idle sync score is the mean, over the 58 sync symbols, of the expected tone's energy divided by the sum of the 32 tone energies. A silent symbol scores 0. Suggested idle threshold: 0.058.

Batch detection uses a coarse grid of 64 samples and -60..+60 Hz in 2.5 Hz steps, keeps local maxima at or above the threshold, then refines ±32 samples in steps of 8, ±1.25 Hz in steps of 0.25 Hz, and ±7 samples in steps of 1. Peaks within ±144 symbols of a stronger peak are suppressed. At most 8 candidates are decoded. A candidate is kept only if CRC-32C passes.

Timed search looks ±0.5 s around an expected start, takes the best candidate without the idle threshold, and lets CRC decide.

`DecodeAtGearL` runs plain soft Viterbi first. Only if that CRC fails does it run the iterative BICM-ID fallback, reusing the rate-1/4 BCJR decoder. Hybrid noise scaling uses the 16 weakest of 32 tones. Feedback is descrambled before the decoder and rescrambled afterwards. There are no repeated copies, so the prior is the extrinsic decoder output for that coded bit, clipped to ±18 and damped by 0.75, for up to 6 passes. A frame recovered this way is returned with `Iterative` set. `GearLOptions.DisableIterative` skips the fallback for that call.

### Calibrated SNR estimate
Same method as the slow control frames, with a periodic Hann window over each 768-sample symbol and a bin bandwidth of 1.5 × 15.625 = 23.4375 Hz, referenced to 2500 Hz. Sync symbols are used before decode; all symbols regenerated from the decoded block are used after a successful decode.

Opt-in sweeps: `IONLINK_FSK_SWEEP=1 go test ./internal/phy/ -run TestGearLSweep -v -timeout 60m`.
