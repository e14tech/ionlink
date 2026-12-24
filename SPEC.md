# IonLink v0.7 Wire Protocol

IonLink is an HF adaptive ARQ modem. This document specifies the v0.7 on-air
format so an independent implementation (HamMail, pat, BPQ32, RMS, or another
TNC) can encode, decode, and audit frames without reading the Go sources.
v0.7 keeps the v0.1 TCP TNC ports and command set. Control frames use a
320 ms double chirp, a compact 48-bit control block, rate-1/4 convolutional
FEC, and coherent pilot-aided OFDM-BPSK. Protocol version is 8. Data gears
are unchanged from v0.5 except for the longer 160 ms data chirp.
Operators see the survival gear as Gear L; on the wire and in TNC commands
it is encoded as integer 0. Stations on protocol version 7 cannot connect
to version 8 stations.

PCM is 16-bit signed little-endian mono at 12,000 Hz. Multi-byte integers in
FEC information blocks are packed MSB-first. Bits inside a byte are also taken
MSB-first.

## 1. Audio and timing

| Parameter | Value |
| --- | --- |
| Sample rate `Fs` | 12,000 Hz |
| Audio centre `Fc` | 1,500 Hz (FFT bin 32) |
| FFT size `N_fft` | 256 |
| Subcarrier spacing `Δf` | 46.875 Hz |
| Useful symbol `T_u` | 21.333 ms (256 samples) |
| Cyclic prefix | 64 samples (5.333 ms) |
| OFDM symbol period | 320 samples (26.667 ms, 37.5 sym/s) |
| WOLA | 8-sample raised-cosine taper |
| Bin `k` frequency | `k * 12000 / 256` Hz |

The cyclic prefix is long enough for the 2–5 ms delay spread typical of HF
NVIS and mild multipath.

Each OFDM symbol is built as an extended block of 328 samples:

1. 64-sample cyclic prefix, copied from the end of the useful symbol
2. 256-sample useful symbol
3. 8-sample cyclic suffix, copied from the start of the useful symbol

Adjacent extended symbols overlap by 8 samples. The overlap region is weighted
with a raised-cosine window and added:

```
w[i] = 0.5 * (1 - cos(π * i / 7)),  i = 0..7
```

The earlier symbol is multiplied by `w[7-i]` on its last 8 samples. The later
symbol is multiplied by `w[i]` on its first 8 samples. After overlap-add the
symbol period is again 320 samples, plus an 8-sample tail on the last symbol.
The demodulator FFT window is the 256 samples that follow the cyclic prefix,
so the taper does not enter the useful window.

### PAPR control

OFDM data symbols use selected mapping, then iterative clipping and filtering:

- Selected mapping tries 4 masks in 500 Hz mode and 8 masks in 2300 Hz mode.
  The mask that yields the lowest useful-symbol PAPR is transmitted.
- The mask index is carried in the signs of the first pilots of that symbol
  (both pilots in 500 Hz mode; the first three pilots in 2300 Hz mode).
- Each useful symbol is clipped and then filtered. The filter zeros every FFT
  bin outside the active set, including DC and the conjugate bins of unused
  carriers, and the pass ends on the inverse FFT. A clipping pass is never
  left unfiltered.
- After cyclic prefix insertion, the 8-sample raised-cosine WOLA window is
  applied at the symbol edges.
- The assembled OFDM body is then projected back onto the occupied band.
  If PAPR is still above the limit, gears 1–7 2300 Hz frames repeat
  clip-and-filter and 500 Hz frames cancel isolated peaks with a
  bandlimited pulse. Gear 8 first runs tone reservation on each data
  symbol: the waveform is clipped, data carriers and pilots are restored,
  and only the reserved tones keep the peak-reduction energy. Reserved-tone
  magnitude is limited to 1.25. A final occupied-band peak cancellation
  brings any leftover frame peak under the mask. Every such pass ends on
  the occupied-band filter. The transmitted frame does not end on a raw
  time-domain hard clip.
- v0.1 OFDM frames measure at or below 7.5 dB PAPR, and spectral energy at
  least one subcarrier outside the occupied edges is at or below −50 dBc
  relative to the in-band peak.

Gear L uses constant-envelope 16-FSK, so its PAPR is 0 dB. Control frames
use pilot-aided OFDM-BPSK with a deterministic low-PAPR pilot sequence.

## 2. Bandwidth, carriers, and pilots

Negative-frequency bins are the conjugates of the positive bins so the IFFT
output is real. Bin `256-k` holds the conjugate of bin `k`.

### 500 Hz OFDM

- Active bins 28–36 (1,312.5–1,687.5 Hz), 9 carriers, about 468 Hz occupied.
- 2 staggered pilots and 7 data carriers.
- Pilot bins for data symbol `n` (n starts at 0) are
  `28 + (n mod 9)` and `28 + ((n + 4) mod 9)`.

### 2300 Hz OFDM

- Active bins 10–54 (468.75–2,531.25 Hz), 45 carriers, about 2,156 Hz occupied.
- 9 staggered comb pilots and 36 data carriers.
- Pilot offset `s = (2 * n) mod 5`. Pilots sit at bins `10 + s + 5*k` for
  `k = 0..8`, provided the bin is inside 10..54.

### Pilot and training values

Nominal pilot signs are BPSK, `+1` or `−1`:

```
x = uint32(bin*17 + sym*31 + 1)
x ^= x << 13
x ^= x >> 17
x ^= x << 5
pilot = +1 if (x & 1) == 0, else −1
```

`sym` is the data-symbol index, starting at 0 for the first symbol after the
two training symbols.

Training symbols use Newman phases so an all-carrier training symbol stays
near 6 dB PAPR:

```
k = bin - 10
phi = π * k^2 / 45
X_train(bin) = exp(j * phi)
```

Both 500 Hz and 2300 Hz training symbols use this same phase law. Only the
active bins of the current mode are populated.

### Selected mapping

Mask `m` multiplies data carrier `i` (index within that symbol's data-bin
list, starting at 0) by `+1` or `−1`:

```
x = uint32(m+1)*0x9E3779B1 + uint32(i+3)*0x85EBCA6B
x ^= x >> 16
sign = +1 if (x & 1) == 0, else −1
```

Pilot `p` (index within that symbol's pilot list) keeps its nominal sign,
except:

```
if p < 3 and ((m >> p) & 1) == 1: pilot sign is negated
```

In 500 Hz mode only two pilots exist, so only those two bits of the mask are
observable. The receiver equalizes the pilots against the current channel
estimate and picks the mask whose signed pilots best match.

## 3. Speed ladder

v0.4 implements gears L, 1–8. Gear L is the human-facing name of the
survival gear, analogous to a vehicle's low/granny gear. Protocol frames,
header bitfields, gear indices, and TNC commands encode Gear L as integer
`0`. Host software that reads `GEAR` therefore still sees `GEAR 0`.

| Gear | Mode | Modulation | FEC | Mother N | Info bits | TX bits | Design SNR | Design net |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| L | 500 Hz | 16-FSK | R=1/2 | 576 | 288 | 576 | ~ −14 dB | ~ 50–70 bps |
| 1 | 500 Hz | OFDM BPSK | R=1/2 | 576 | 288 | 576 | ~ −9 dB | ~ 110 bps |
| 2 | 500 Hz | OFDM QPSK | R=1/2 | 576 | 288 | 576 | ~ −6 dB | ~ 220 bps |
| 3 | 2300 Hz | OFDM BPSK | R=1/2 | 1152 | 576 | 1152 | ~ −3 dB | ~ 570 bps |
| 4 | 2300 Hz | OFDM QPSK | R=1/2 | 1152 | 576 | 1152 | ~ +1 dB | ~ 1.15 kbps |
| 5 | 2300 Hz | OFDM QPSK | R=3/4 | 1152 | 576 | 768 | ~ +5 dB | ~ 1.7 kbps |
| 6 | 2300 Hz | OFDM 8PSK | R=3/4 | 1152 | 576 | 768 | ~ +10 dB | ~ 2.6 kbps |
| 7 | 2300 Hz | OFDM 16QAM | R=3/4 | 1152 | 576 | 768 | ~ +14 dB | ~ 3.4 kbps |
| 8 | 2300 Hz | OFDM 64QAM | R=3/4 | 1152 | 576 | 768 | ~ +24 dB | ~ 4.5 kbps |

SNR figures are referenced to a 2.5 kHz noise bandwidth. Gear 8 is true
64-QAM R=3/4, about 4.5 information bits per data carrier per symbol
before reserved-tone overhead. Soft demapping uses max-log LLRs over the
64-point Gray constellation. Ten reserved tones per data symbol carry
peak-reduction energy so the frame still meets PAPR ≤ 7.5 dB and
OOB ≤ −50 dBc.

R=3/4 is produced by puncturing the R=1/2 mother code. All `K` information
bits are sent, followed by the first `M/3` parity bits, where `M = N/2`. For
N=1152 that is 576 information bits plus 192 parity bits, 768 bits total. The
decoder inserts LLR 0 for every punctured bit.

OFDM data-symbol counts, including the bits needed after interleaver padding
but excluding the two training symbols:

| Gear | Data carriers | Bits/carrier | TX bits | Data symbols |
| --- | --- | --- | --- | --- |
| 1 | 7 | 1 | 576 | 83 |
| 2 | 7 | 2 | 576 | 42 |
| 3 | 36 | 1 | 1152 | 32 |
| 4 | 36 | 2 | 1152 | 16 |
| 5 | 36 | 2 | 768 | 11 |
| 6 | 36 | 3 | 768 | 8 |
| 7 | 36 | 4 | 768 | 6 |
| 8 | 26 | 6 | 768 | 5 |

Gear 8 reserves 10 of the 36 non-pilot carriers as peak-reduction tones.
The reserved set always includes occupied edge bins 10, 11, 53, and 54
when those bins are not pilots, then fills the remaining slots from the
interior data-bin list. Data bits are mapped only onto the 26 data
carriers. The receiver ignores reserved tones when forming LLRs.

The on-air OFDM body length is `(2 + data_symbols) * 320 + 8` samples. The
complete data frame adds the 960-sample chirp.

### Constellations

Bits are taken MSB-first within each carrier.

- BPSK: bit 0 → `+1`, bit 1 → `−1`.
- QPSK: bit 0 selects I, bit 1 selects Q. A 0 bit maps to `+1/√2`, a 1 bit to
  `−1/√2`.
- 8PSK: the 3-bit value `idx` is converted with Gray order
  `{0,1,3,2,6,7,5,4}`. Point `k` lies at angle `π/8 + k*π/4`.
- 16QAM: bits `(b0,b1)` set I and `(b2,b3)` set Q. Gray levels are
  `00 → +3`, `01 → +1`, `11 → −1`, `10 → −3`. Both axes are scaled by
  `1/√10`.
- 64QAM: bits `(b0,b1,b2)` set I and `(b3,b4,b5)` set Q. Gray 8-PAM levels
  are `000 → +7`, `001 → +5`, `011 → +3`, `010 → +1`, `110 → −1`,
  `111 → −3`, `101 → −5`, `100 → −7`. Both axes are scaled by `1/√42`.

### FSK

M-FSK tones are spaced evenly across 1,250–1,750 Hz:

```
spacing = 500 / M Hz
f(tone) = 1250 + (tone + 0.5) * spacing,  tone = 0..M-1
```

A bits-per-symbol value `v` selects tone `v XOR (v >> 1)` (Gray coding).
Goertzel demodulation is carrier-phase invariant.

Gear L uses 16-FSK (`M = 16`, 31.25 Hz spacing). Symbols are 384 samples
(32 ms), so `Δf = 1/T = 31.25 Hz` and the tones are strictly orthogonal.
The 576-bit mother codeword occupies 144 symbols. The FSK body is scaled to
the same RMS as the chirp and OFDM gears (`0.20`); each tone is a sine of
peak `0.20 * sqrt(2)`.

Control frames use coherent pilot-aided OFDM-BPSK on the existing
12 kHz / 256-pt / 64-sample CP numerology. See section 7.

## 4. Preamble, sync, and CFO

Data bursts begin with a 160 ms preamble of 1,920 samples. Control bursts
repeat that 160 ms chirp twice (320 ms, 3,840 samples).

2300 Hz mode (default):

- 80 ms linear up-chirp, 960 samples, 1,000 Hz → 2,000 Hz
- 80 ms linear down-chirp, 960 samples, 2,000 Hz → 1,000 Hz

500 Hz mode keeps the 500 Hz sweep:

- 80 ms linear up-chirp, 960 samples, 1,250 Hz → 1,750 Hz
- 80 ms linear down-chirp, 960 samples, 1,750 Hz → 1,250 Hz

The instantaneous phase of a chirp of `N` samples from `f0` to `f1` is

```
t = n / 12000
T = N / 12000
k = (f1 - f0) / T
phase(n) = 2π * (f0*t + 0.5*k*t^2)
sample(n) = A * sin(phase(n))
```

The two halves are concatenated and the 1,920-sample preamble is scaled to
the burst RMS. Receive audio is bandpassed to approximately 300–2800 Hz
before chirp search. After that bandpass, buffers quieter than −80 dBFS
(`0.0001` RMS) are ignored. The detector soft-clips QRN (`±3.5 × 1.4826 × median(|x|)`),
CFAR-normalises `|corr|^2` by the larger of `median / ln(2)` and the local
80 ms window noise estimate, and combines chirp halves before thresholding.
The start lock is the strongest correlation peak.
An earlier peak replaces it only when it lies within 24 samples (2 ms) and
is at least 70% of the maximum. Data frames require `S2 ≥ 15`. Control frames combine
four half-chirps and require `S4 ≥ 22`. A later single-chirp lock is rewound
to copy #1 only when the earlier copy has `S2 ≥ 15`, the pair meets `S4`,
and `(ratio ≥ 0.15 && rho ≥ 0.05) || rho ≥ 0.20`, where `rho` is the weaker
half's local-energy correlation. While listening for control, a single-chirp
lock is accepted only after the 320 ms copy-#2 window, with `Peak ≥ 120` and
at least 10% of the chirp's 300–2800 Hz energy in the following 160 ms.
If that lock is copy #2 of a preamble whose start was clipped by up to
160 ms, the decoder retries the body one chirp earlier and fills any
missing copy-#1 samples with silence.
Coarse CFO is `d × B / (2 × N_half)` and is refined over `±2.5 Hz` in
`0.15 Hz` steps.

OFDM data frames follow the preamble with **two training symbols**. Every
active carrier of those symbols carries the known Newman value. The receiver
divides the received bin by the known training value and averages the two
symbols to form the initial per-bin channel estimate. Later data symbols
refresh the estimate from pilots and interpolate linearly in frequency
between neighbouring pilots, with a 0.85/0.15 blend against the previous
estimate.

After coarse CFO correction, residual CFO is refined from the phase between
the two identical training symbols, using only in-band carriers:

```
cfo = angle * 12000 / (2π * 320)
```

A positive receive CFO produces a positive angle. The estimate wraps at
±18.75 Hz. The receiver then mixes the burst by `−cfo` before the training
FFTs. Short buffers that do not yet hold both training symbols still use
the cyclic-prefix estimate.

Gear L has no training symbols. Its 16-FSK body starts immediately after the
chirp. Control frames start the OFDM-BPSK body immediately after the 320 ms
double chirp.

## 5. FEC, interleaving, CRC, and HARQ

### QC-LDPC

Mother codes are quasi-cyclic LDPC, rate 1/2. The base matrix has 12 rows and
24 columns. A non-negative entry is the right circulant shift of a `Z × Z`
identity. Entry `−1` means the `Z × Z` zero block.

| Use | N | K | Lifting Z |
| --- | --- | --- | --- |
| 500 Hz and Gear L | 576 | 288 | 24 |
| 2300 Hz | 1152 | 576 | 48 |

Columns 0–11 are information columns. Columns 12–23 are parity columns. The
parity half is dual-diagonal with identity circulants, so encoding is
systematic: solve `H_p p = H_u u` over GF(2).

Information-column shifts for `Z = 24`, N = 576. Each row lists columns 0–23.
`-` means no edge.

```
 0:  0  -  4  -  4  -  -  -  8 14  -  -  0  -  -  -  -  -  -  -  -  -  -  -
 1: 12  -  -  -  -  -  -  -  -  -  4  2  0  0  -  -  -  -  -  -  -  -  -  -
 2:  -  -  -  -  0  -  0  -  -  -  -  -  -  0  0  -  -  -  -  -  -  -  -  -
 3:  - 22  -  2  -  2  -  -  -  6 12  -  -  -  0  0  -  -  -  -  -  -  -  -
 4:  - 10  -  -  -  -  -  -  -  -  -  -  -  -  -  0  0  -  -  -  -  -  -  -
 5:  -  -  -  -  - 22  - 22  -  -  -  -  -  -  -  -  0  0  -  -  -  -  -  -
 6: 20  - 20  -  -  -  0  - 12  -  4  -  -  -  -  -  -  0  0  -  -  -  -  -
 7:  -  -  8  -  -  -  -  -  -  -  - 18  -  -  -  -  -  -  0  0  -  -  -  -
 8:  -  -  -  - 16  - 20  -  -  -  -  -  -  -  -  -  -  -  -  0  0  -  -  -
 9:  - 18  - 18  -  -  - 22  4  -  -  2  -  -  -  -  -  -  -  -  0  0  -  -
10:  -  -  -  6  -  -  -  -  - 18  -  -  -  -  -  -  -  -  -  -  -  0  0  -
11:  -  -  -  -  - 14  - 18  -  -  -  -  -  -  -  -  -  -  -  -  -  -  0  0
```

Information-column shifts for `Z = 48`, N = 1152:

```
 0:  0  - 28  - 28  -  -  -  8 38  -  -  0  -  -  -  -  -  -  -  -  -  -  -
 1: 36  -  -  -  -  -  -  -  -  - 28 26  0  0  -  -  -  -  -  -  -  -  -  -
 2:  -  -  -  - 24  - 24  -  -  -  -  -  -  0  0  -  -  -  -  -  -  -  -  -
 3:  - 22  -  2  -  2  -  -  - 30 12  -  -  -  0  0  -  -  -  -  -  -  -  -
 4:  - 10  -  -  -  -  -  -  -  -  -  -  -  -  -  0  0  -  -  -  -  -  -  -
 5:  -  -  -  -  - 46  - 46  -  -  -  -  -  -  -  -  0  0  -  -  -  -  -  -
 6: 44  - 44  -  -  - 24  - 36  -  4  -  -  -  -  -  -  0  0  -  -  -  -  -
 7:  -  - 32  -  -  -  -  -  -  -  - 42  -  -  -  -  -  -  0  0  -  -  -  -
 8:  -  -  -  - 40  - 20  -  -  -  -  -  -  -  -  -  -  -  -  0  0  -  -  -
 9:  - 18  - 18  -  -  - 46 28  -  - 26  -  -  -  -  -  -  -  -  0  0  -  -
10:  -  -  -  6  -  -  -  -  - 18  -  -  -  -  -  -  -  -  -  -  -  0  0  -
11:  -  -  -  -  - 14  - 42  -  -  -  -  -  -  -  -  -  -  -  -  -  -  0  0
```

A circulant shift `s` connects base row `i`, offset `r`, to variable
`j*Z + (r + s) mod Z` and check `i*Z + r`.

Decoding is normalised min-sum, normalisation factor 0.80, on LLRs where a
positive value means bit 0. The v0.1 decoder runs up to 40 iterations and
stops early when every parity check is satisfied.

### Interleaver

Coded bits are written row-wise and read column-wise. The column count is 16
for Gear L and `data_carriers * bits_per_carrier` for OFDM gears. The
interleaver pads with zeros to a whole number of rows. The receiver discards
the pad after deinterleaving. OFDM modulation may add further zero bits so
the padded stream fills the last data symbol; those filler bits are not part
of the LDPC codeword.

### CRC

Every data frame ends with CRC-32C (Castagnoli), polynomial `0x1EDC6F41`, as
implemented by Go `hash/crc32` with `crc32.Castagnoli`. The CRC covers the
header and payload and is appended big-endian.

Control frames use CRC-16/CCITT-FALSE: polynomial `0x1021`, initial value
`0xFFFF`, no final XOR, MSB-first.

### Chase combining

If CRC fails, the receiver stores the deinterleaved LLRs of that observation.
A retransmission of the same gear is added LLR-wise and decoded again. The
first NAK asks for a same-gear retransmission so this combining can run. A
second failure, or an SNR well below the current gear floor, steps the gear
down and starts a new codeword. v0.1 does not use incremental redundancy.

Combining gain is typically +3 to +4.8 dB when two independent observations
are both below the single-pass threshold.

### Incremental redundancy

Rate 3/4 gears (5–7) use four redundancy versions of the mother codeword.
Let `P = M/3`.

| RV | Transmitted bits |
| --- | --- |
| 0 | info `[0:K]` plus parity `[0:P]` |
| 1 | parity `[P:M]` plus info `[0 : TxLen−(M−P)]` |
| 2 | parity `[0:M]` plus info `[0 : TxLen−M]` |
| 3 | info `[0:K]` plus parity `[P:2P]` |

RV0 and RV1 together cover every mother bit. The receiver maps each
observation onto the mother LLR vector and adds overlapping positions
(Chase combining of a repeated RV). Rate 1/2 gears already send the full
mother word, so every RV is the same codeword and combining is Chase only.
Gears 5–8 use IR-HARQ.

The first transmission uses RV0. A same-gear NAK advances the RV. A gear
change resets to RV0.

The length-byte RV bits are transmitted as zero. The receiver recovers the
redundancy version by trying RV0–RV3. That keeps every RV of a frame on
one mother codeword so LLR combining is valid.

## 6. Data frame layout

```
[ 160 ms chirp preamble ]
[ OFDM: 2 training symbols ]     Gear L omits training symbols
[ modulated, interleaved LDPC codeword ]
```

The LDPC information block is:

| Field | Size |
| --- | --- |
| Type | 1 byte. Bits 6–0 are the type (`0x01` = DATA). Bit 7 is COMP. |
| Session | 1 byte |
| Sequence | 1 byte |
| Length/RV | 1 byte. Bits 5–0 are the on-air payload length (0–63). Bits 7–6 are reserved and transmitted as 0; the RV is recovered by puncture search. |
| Gear/burst | 1 byte. Bits 3–0 are the gear (0–8). Gear L is encoded as integer 0. Bits 6–4 are the number of frames still to come after this one in the same burst (0–7). Bit 7 is reserved 0. |
| Payload | `length` on-air bytes |
| CRC-32C | 4 bytes |
| Zero pad | to K bits |

COMP=0 means the payload bytes are user data. COMP=1 means the payload is a
zstd frame produced with the IonLink dictionary in Appendix A. The receiver
inflates that frame before delivery. A transmitter shall set COMP=0 whenever
the compressed size is greater than or equal to the raw bytes that would
otherwise be sent and compression cannot carry more user data than the
on-air maximum. Decompressed output is limited to 512 bytes.

The gear byte lets a receiver resynchronise after the peer steps down.
Maximum on-air payload is `K/8 − 5 − 4` bytes: 27 bytes for gears L–2 and
63 bytes for gears 3–8. Compression may carry more than that many user
bytes when the zstd frame still fits.

Sequence numbers are 8-bit and increment for each new payload. A repeated
sequence is acknowledged again and is not delivered twice.

## 7. Control frames

CONNECT, CONACK, ACK, NAK, DISC, ID, OVER, BREAK, ACK_OVER, and STATUS. Type `0x14` (PING) is reserved and ignored if received.
are coherent pilot-aided OFDM-BPSK bursts. Including the 320 ms double chirp a 2300 Hz
control frame lasts:

```
3,840 + 38 × 320 = 16,000 samples = 1,333 ms
```

The 32-bit payload is:

| Bits | Field |
| --- | --- |
| 0–3 | Type nibble (see below) |
| 4–11 | Session |
| 12–19 | Arg: SACK for ACK/NAK/BREAK/CONACK; Seq for PING and DISC; turn number for OVER, ACK_OVER, and STATUS; else 0 |
| 20–23 | SNR code, 2 dB steps, `snr = code*2 − 16` (−16…+14 dB) |
| 24–27 | Gear field: recommended next gear, OVER first-burst gear, ACK_OVER receive gear, or STATUS answer limit |
| 28–31 | Protocol version 8, except ACK, NAK, BREAK, and DISC, which carry the next expected sequence number modulo 16 |

Type nibbles:

| Type | Nibble | Host value |
| --- | --- | --- |
| CONNECT | 0 | `0x10` |
| CONACK | 1 | `0x11` |
| ACK | 2 | `0x12` |
| NAK | 3 | `0x13` |
| PING (reserved) | 4 | `0x14` |
| DISC | 5 | `0x15` |
| ID | 6 | `0x16` |
| OVER | 7 | `0x17` |
| BREAK | 8 | `0x18` |
| ACK_OVER | 9 | `0x19` |
| STATUS | 11 | `0x1B` |

Nibble 10 (`0x1A`) is unused. DATA is carried in data frames, not as a
control type.

The 32 bits are followed by CRC-16 (`fec.CRC16Bits(payload[0:32])`). The
48-bit block is encoded with the constraint-length-7 rate-1/4 convolutional
code, generators octal `171, 165, 153, 133`, plus 6 tail bits, producing
216 coded bits. Those bits are interleaved with 18 columns
(`fec.Interleave(coded, 18)`).

2300 Hz control OFDM uses 18 active bins with stride 2: `[16, 18, …, 50]`
(750–2,343.75 Hz). The body is 38 OFDM symbols: 30 data + 8 pilots at
indices `0, 5, 10, 15, 20, 25, 30, 35`. The 30 × 18 = 540 BPSK symbols are
a 2.5× repetition of the 216 interleaved bits with a +6 bin cyclic shift
per pass. 500 Hz mode uses bins 28..36 and twice as many symbols.

The receiver soft-clips QRN, estimates a delay-domain denoised channel from
pilots (`|τ| > 3.5 ms` taps zeroed), removes residual CFO from the
pilot-to-pilot phase slope, interpolates `H` between pilots, MRC-combines
soft bits, clips LLRs to `±12`, deinterleaves, and Viterbi-decodes.
Positive LLR means bit 0. Failed frames whose preamble `S4 ≥ 18` may be
Chase-combined with up to four observations from the last 10 s.

Callsigns are not packed into the 48-bit control word. A listener that accepts
CONNECT answers with CONACK using the session id from the caller. Host
software already knows the local and remote callsigns from the TNC command
port.

ACK, NAK, and BREAK carry measured SNR, the recommended next gear, and the
next expected sequence number modulo 16. That sequence is the 1-RTT
acknowledgement path. A DISC with Seq 1 is an echo of the peer's DISC.
DISC and its echo also carry the next expected sequence, so each side can
finish its delivered count.
In ACK, NAK, and BREAK, SACK bit `i` means the frame `i` places after the next
expected one is held. Bit 0 is always 0 in a reply to data and 1 in the answer
was used for a PING answer. Type `0x14` is reserved and a received PING is ignored. The CONACK arg is always
at least 1.

OVER gives the next turn. Its arg is the turn number being given. Its gear
is the gear for the first burst: if this station has decoded data from the
other station this session, the lower of its SNR choice and one above the
last gear that decoded; otherwise the lower of its SNR choice and its own
current gear.

ACK_OVER confirms a handoff. Its arg is the same turn number. Its gear is
the gear this station can receive.

STATUS polls an idle holder, or asks the listener to name a gear when a
re-cut is not yet safe. Its arg is the turn number the sender holds. Its
gear is the highest gear the answer may name.

A station sends the SNR it measures and chooses gears from that measurement.
The SNR the other station reports is kept separately.

A transmitter follows a lower recommended gear at once. After two tries in
a row without progress it may also take one `stepDown`. The gear goes up
only after new data is confirmed. Frames already sent are not re-cut under
the same sequence numbers unless the last answer was fresh, answered the
latest transmission, and had SACK 0. Otherwise the sender sends STATUS and
keeps the current gear until the answer arrives. After any gear change a
transmission carries only `DefaultBurst` of the new gear.

## 8. ARQ behaviour

States: `DISC`, `CALLING`, `CONNECTED`, `DISCONNECTING`.

A connected station that receives DISC clears queued transmit audio, echoes
DISC, and enters `DISC`. A disconnect request does not cut in on a frame
being received or an answer being waited for. The station that started
teardown leaves `DISCONNECTING` when that echo arrives, and retransmits DISC
if the reply window expires. It sends at most 4 DISC frames and gives up
after 60 s.

A station accepts CONNECT only in `DISC`. CONNECT while connected never
resets the session. CONACK is repeated only for the same session, still
turn 0, while this station is listening and no data has been sent or
received. A connected station that hears no valid frame for 150 s ends the
session.

Turn states are `HOLDER`, `HANDING_OVER`, and `LISTENER`. The caller holds
turn 0 after CONNECT. Each OVER gives turn N+1, modulo 256. At most one
station holds the turn. Only the holder, or a station handing the turn
over, starts or repeats a transmission. DISC is the exception. A station
sends OVER only when every frame it has sent is confirmed. A station that
has sent OVER for turn N never takes the turn back by itself.

- A TX burst carries 1–8 data codewords back-to-back. Each codeword is a
  complete data frame with its own chirp, training symbols, sequence number,
  and burst-length field.
- Nominal burst size is 1 on gears L–2, 2 on gears 3–4, 4 on gears 5–6, and
  8 on gears 7–8.
- The receiver holds out-of-order codewords and delivers user bytes in
  sequence order. Clean codewords are acknowledged in the SACK bitmap;
  only missing or failed codewords are retransmitted, with HARQ combining
  per sequence number. Soft bits are never combined across gears. After
  data decodes at a new gear, soft bits from other gears are cleared.
- The receiver replies about 110 ms after the computed end of the burst.
  Gears 0–2 always count as one frame. If nothing decoded and the burst
  length is unknown, the receiver stays silent.
- CONNECT is retried by the caller until CONACK arrives or the retry limit
  expires.
- The CONNECT caller becomes HOLDER on CONACK. The responder is LISTENER.
  A caller with data sends it. A caller with none hands over once after
  800 ms.
- A holder that has finished sending data passes the turn once. A holder
  that got the turn and has nothing to send keeps it, and sends STATUS
  after 5 s, then 10 s, then every 20 s. The answer is ACK, or BREAK if
  the other station has data. An idle STATUS never changes the gear.
- HANDING_OVER repeats the same OVER after a 7 s wait, paused while a
  frame is locked. ACK_OVER, STATUS, or in-window data with this turn
  confirms the handoff. There is no try limit; 150 s of silence ends it.
- A listener accepts OVER only for the next turn number, and only once.
  With data waiting it sends that data at the gear in the OVER. With none
  it sends ACK_OVER. The first transmission must fit in 5.12 s; otherwise
  ACK_OVER goes first.
- A holder that hears OVER with the turn it holds resends whatever it is
  waiting on. It does not change gear from a repeated OVER.
- BREAK counts only while waiting for an answer. The holder first gets
  everything it has sent confirmed, then sends OVER.
- After a first-time data burst the sender uses a short wait of reply
  airtime plus 0.9 s. OVER, STATUS, and any burst that repeats a frame
  use a 7 s wait. When a wait expires, the caller adds 0–250 ms and the
  other station adds 250–600 ms, from a seeded random source.
- After 10 minutes with no host data in either direction, the holder ends
  the link. The listener does so at 11 minutes if it has not. In the Go
  config, 0 or an empty idle limit means the default 10 minutes, and a
  negative value means never.
- When a session ends the host is told delivered, unknown, and unsent
  byte counts from the uncompressed host stream, before `BUFFER 0` and
  `DISCONNECTED`.
- A host that wants queued data delivered waits for `BUFFER 0` before
  `DISCONNECT`.
- Data resends use puncture version 0 for now. The receiver combines
  only version 0, and only for the same sequence number, gear, and frame
  size.
- The idle limit defaults to 10 minutes. In the Go config, 0 or an empty
  value means that default, and a negative value means never.

Transmit lead-in, audio drain, and receive AGC blanking are local timer
settings. They pad or ignore PCM around a burst and do not change the on-air
bits.

## 9. Host TNC interface

Two TCP ports, in the same style as VARA and ARDOP:

- Command port, default `8300`: ASCII lines terminated by CR, LF, or CRLF.
- Data port, default `8301`: raw payload bytes.

Commands:

| Command | Action |
| --- | --- |
| `MYCALL <call>` | Set station callsign |
| `BW500` / `BW2300` | Select bandwidth |
| `LISTEN ON\|OFF` | Accept inbound CONNECT |
| `CONNECT <src> <dst>` | Start a session |
| `DISCONNECT` | Orderly teardown |
| `PING` | Send STATUS now if this station holds the turn and is idle; otherwise `ERR PING` |
| `ABORT` | Drop the session immediately |
| `VERSION` | Report `VERSION 0.7.0-dev` |
| `GEAR` / `SNR` / `BUFFER` | Report current gear, SNR, or queue depth. `GEAR` reports integer 0–8; Gear L is `GEAR 0`. |
| `COMP ON\|OFF` | Enable or disable per-frame compression |
| `PTT ON\|OFF` | Key or unkey the configured PTT controller |
| `PTTMODE` | Report or set `NONE`, `VOX`, `XMLRPC`, or `SERIAL` |
| `VFO` / `RIGMODE` | Read CAT frequency or mode when XML-RPC is configured |

Successful commands other than `VERSION` reply `OK`. Unknown commands reply
`ERR UNKNOWN`.

Asynchronous status lines:

```
CONNECTED <call>
DELIVERED <n>
UNKNOWN <n>
UNSENT <n>
DISCONNECTED
PTT ON
PTT OFF
BUSY ON
BUSY OFF
BUFFER <n>
SNR <dB>
GEAR <0..8>   (Gear L is reported as 0)
COMP <0|1>
```

The command and data ports are separate sockets, so a host must wait before it
writes. Bytes are accepted only after `CONNECT` returns `OK`, or after
`CONNECTED` for an incoming call, and are sent once the session is
`CONNECTED`. Bytes written at any other time are discarded. The data port
reports no error for this; the only sign is a `BUFFER 0` line. Bytes received
from the peer are written to the data port.

`CONNECT` replies `ERR CONNECT session in progress` while another session is
open or closing.

A host may integrate the TNC by moving PCM itself, or start `ionlink` to open
the default sound card. Live audio is the default; `--audio=false` selects
headless mode. `CGO_ENABLED=0` builds have no audio backend and stay headless.
Live capture and playback use 20–40 ms periods. `--sim`, `--list-audio`, and
`--version` do not open audio devices.
`--ptt-lead` keys the radio before audio, `--ptt-tail` holds PTT after the
burst, and the receiver blanks AGC recovery samples after local transmit.

## 10. Compression dictionary

The zstd dictionary is the 12,371-byte file `internal/compress/dict.bin`.
Its SHA-256 is:

```
f3b9808263fcea0886a53f32ea21292c10ff950bec6ea47d6fe104adb8a34769
```

Dictionary ID `0x494C4B32`. The algorithm is Zstandard as implemented by
the public `github.com/klauspost/compress/zstd` codec, using that exact
dictionary. Independent implementations must use the same bytes; the hash
above is the public check required for an auditable compressed emission.

## 11. ITU Watterson simulator

The simulator implements a two-path complex Rayleigh channel. Each path is
an independent Gaussian-spectrum fading process. ITU-R F.1487 presets:

| Preset | Delay | Doppler spread |
| --- | --- | --- |
| Good | 0.5 ms | 0.1 Hz |
| Moderate | 1.0 ms | 0.5 Hz |
| Poor | 2.0 ms | 1.0 Hz |
| Disturbed | 2.0 ms | 2.5 Hz |

The paced harness in `internal/sim` uses those Watterson presets as the
HF multipath model. An HF profile applies one Watterson process and one
AWGN pass calibrated to 2.5 kHz. Extra QSB, room-echo taps, and a second
AWGN pass are not stacked on top of Watterson. `WeakGoodHF` is ITU Good
at −10…−13 dB with QRN off, ±30 ppm clock drift, and ±25 Hz CFO.

