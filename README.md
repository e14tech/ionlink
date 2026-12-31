# IonLink

> [!WARNING]
> **Known data-loss bug in v0.6.0.** A long message can arrive with bytes missing from the middle, with no error reported. It can happen when the link drops to a slower gear partway through a transfer. v0.4.1 and v0.5.0 contain the same code. Don't rely on these versions for anything important. A fix is planned for v0.7.0.

IonLink is an HF adaptive OFDM / FSK ARQ modem. v0.7.0 is unreleased and
changes the wire format to protocol version 8, so v0.7.0 stations cannot
talk to version 7 stations. It also tightens receive chirp lock: local-energy
CFAR, a ~300–2800 Hz RX bandpass, a −80 dBFS silence floor, and a
double-chirp guard on idle/calling control search. Control frames use a
320 ms double chirp and coherent pilot-aided OFDM-BPSK with a compact
48-bit control block, aimed at weak-signal HF paths. Turn-taking uses
HOLDER, HANDING_OVER, and LISTENER, with OVER, ACK_OVER, STATUS, and BREAK.
An idle link ends after 10 minutes unless the idle limit is set negative.
Wire code 10 remains 64-QAM R=3/4 with multi-codeword ARQ bursts. Gear
labels equal the wire code, except label L is wire code 0 and wire code 4
is reserved.

The on-air format is specified in [SPEC.md](SPEC.md). Release notes are in
[CHANGELOG.md](CHANGELOG.md).

## Features

- 12 kHz, 16-bit mono PCM, 1,500 Hz audio centre
- 500 Hz and 2,300 Hz OFDM plus a 500 Hz 16-FSK survival gear
- Pilot-aided OFDM-BPSK control frames with a 320 ms double chirp
- Half-duplex turn-taking with OVER, ACK_OVER, STATUS, and BREAK
- FFT spectral busy detector for listen-before-talk
- Adaptive gears L, 1–3 and 5–10 with 1-RTT SNR/gear feedback
- Multi-codeword ARQ bursts with selective ACK/NAK and QRN fallback
- QC-LDPC, CRC-32C, block interleaving, Chase combining, and IR-HARQ
- 160 ms up/down chirp preamble with local-energy CFAR, ~300–2800 Hz RX bandpass, and CFO recovery
- Optional per-frame zstd compression with a pinned public dictionary
- Live sound-card audio via `malgo` (CGO) with a pure-Go stub
- PTT/CAT: XML-RPC (flrig), serial RTS/DTR, or VOX/none
- TCP TNC: command port 8300, data port 8301

## Quickstart

```bash
go test -timeout 90m ./...
CGO_ENABLED=0 go test -timeout 90m ./...
go run ./cmd/ionlink --version
go run ./cmd/ionlink --licenses
go run ./cmd/ionlink --sim
go run ./cmd/ionlink --sim --sim-channel moderate
go run ./cmd/ionlink --call KE0CPH --bw 2300 --port 8300
```

Live audio is on by default. `ionlink` opens the default capture and playback
devices. Use `--audio=false` for headless or virtual-pipe operation. A
`CGO_ENABLED=0` build has no sound-card backend and stays headless.

```bash
go run ./cmd/ionlink --list-audio
go run ./cmd/ionlink --in-dev default --out-dev default \
  --ptt-mode xmlrpc --xmlrpc-url http://127.0.0.1:12345 \
  --ptt-lead 80ms --ptt-tail 50ms --call KE0CPH
go run ./cmd/ionlink --audio=false --call KE0CPH
```

Encode and decode a WAV file:

```bash
go run ./cmd/ionlink --encode-wav frame.wav --gear 10 --payload "hello"
go run ./cmd/ionlink --decode-wav frame.wav
```

Headless / CI build without C audio headers. The binary still starts, and
because live audio is unavailable it continues in headless mode:

```bash
CGO_ENABLED=0 go build -o ionlink ./cmd/ionlink
./ionlink --audio=false --call KE0CPH
```

## Architecture

| Package | Role |
| --- | --- |
| `internal/dsp` | FFT, ICF, WOLA, WAV |
| `internal/fec` | QC-LDPC, convolutional FEC, CRC, interleaver, HARQ |
| `internal/sync` | Chirp preamble, timing, CFO |
| `internal/phy` | 8/16-FSK, OFDM, frame codec |
| `internal/compress` | zstd dictionary compression |
| `internal/channel` | AWGN, CFO, QRN, ITU Watterson fading |
| `internal/audio` | Live PCM (`malgo` or CGO stub) |
| `internal/rig` | XML-RPC CAT, serial PTT, VOX |
| `internal/arq` | Link state machine and PCM loopback |
| `internal/sim` | Paced half-duplex impairment harness |
| `internal/host` | TCP command and data ports |
| `cmd/ionlink` | CLI, WAV tools, simulator, live audio by default |

## Gear table

Gear labels equal the wire code: label L is wire code 0, wire code 4 is
reserved, label 5 is wire code 5, and so on.

| Wire code | Label | Mode | Net rate (design) | SNR (2.5 kHz) |
| --- | --- | --- | --- | --- |
| 0 | L | 32-FSK R=1/4, 27 B, no chirp | ~12 bps | below −7 dB |
| 1 | 1 | 500 Hz 16-FSK R=1/2 | ~50–70 bps | ~ −14 dB |
| 2 | 2 | 500 Hz BPSK R=1/2 | ~110 bps | ~ −9 dB |
| 3 | 3 | 500 Hz QPSK R=1/2 | ~220 bps | ~ −6 dB |
| 4 | reserved | inactive in v0.7.0 | — | — |
| 5 | 5 | 2300 Hz BPSK R=1/2 | ~570 bps | ~ −3 dB |
| 6 | 6 | 2300 Hz QPSK R=1/2 | ~1.15 kbps | ~ +1 dB |
| 7 | 7 | 2300 Hz QPSK R=3/4 | ~1.7 kbps | ~ +5 dB |
| 8 | 8 | 2300 Hz 8PSK R=3/4 | ~2.6 kbps | ~ +10 dB |
| 9 | 9 | 2300 Hz 16QAM R=3/4 | ~3.4 kbps | ~ +14 dB |
| 10 | 10 | 2300 Hz 64QAM R=3/4 | ~4.5 kbps | ~ +24 dB |

Gear L is the 32-FSK survival gear. CLI, simulator, documentation, and the
TNC `GEAR` command show `L` for wire code 0. `--gear` takes the wire code.

Wire code 10 is true 64-QAM R=3/4. Ten reserved tones per data symbol keep PAPR
≤ 7.5 dB and OOB ≤ −50 dBc. On a clean channel, a 1,840-byte transfer
measured about 850 bps with single-frame ARQ and about 1,170–1,200 bps
with adaptive multi-codeword bursts at gears 9–10. Bursts fall back to one
codeword under QRN, QSB, or repeated NAKs.

## Host commands

Connect a client to `127.0.0.1:8300` and send CR-terminated commands:
`MYCALL`, `BW500`, `BW2300`, `LISTEN ON|OFF`, `CONNECT <src> <dst>`,
`DISCONNECT`, `PING` (sends STATUS when idle), `ABORT`, `VERSION`, `BUFFER`, `GEAR`, `SNR`,
`COMP ON|OFF`, `PTT ON|OFF`, `PTTMODE`, `VFO`, `RIGMODE`.
Payload bytes use port 8301. v0.1 commands remain valid.

## License

BSD-3-Clause. Copyright Josh Ernzen (KE0CPH) / e14tech.

See THIRD_PARTY_LICENSES for the licenses of components compiled into the ionlink binary, and include that file together with LICENSE when sharing a built binary. `ionlink --version` prints a short license summary, and `ionlink --licenses` prints the full list and the license texts.
