# IonLink

IonLink is an HF adaptive OFDM / 16-FSK ARQ modem. v0.2 adds live audio,
rig PTT/CAT, Gear 8, incremental-redundancy HARQ, optional zstd payload
compression, and an ITU-R F.1487 Watterson channel simulator.

The on-air format is specified in [SPEC.md](SPEC.md).

## Features

- 12 kHz, 16-bit mono PCM, 1,500 Hz audio centre
- 500 Hz and 2,300 Hz OFDM plus a 500 Hz 16-FSK survival gear
- Adaptive gears 0–8 with 1-RTT SNR/gear feedback
- QC-LDPC, CRC-32C, block interleaving, Chase combining, and IR-HARQ
- 80 ms up/down chirp preamble with CFO recovery
- Optional per-frame zstd compression with a pinned public dictionary
- Live sound-card audio via `malgo` (CGO) with a pure-Go stub
- PTT/CAT: XML-RPC (flrig), serial RTS/DTR, or VOX/none
- TCP TNC: command port 8300, data port 8301

## Quickstart

```bash
go test ./...
CGO_ENABLED=0 go test ./...
go run ./cmd/ionlink --version
go run ./cmd/ionlink --sim
go run ./cmd/ionlink --sim --sim-channel moderate
go run ./cmd/ionlink --call KE0CPH --bw 2300 --port 8300
```

Live radio, when CGO and a sound card are available:

```bash
go run ./cmd/ionlink --list-audio
go run ./cmd/ionlink --audio --in-dev default --out-dev default \
  --ptt-mode xmlrpc --xmlrpc-url http://127.0.0.1:12345 \
  --ptt-lead 80ms --ptt-tail 40ms --call KE0CPH
```

Encode and decode a WAV file:

```bash
go run ./cmd/ionlink --encode-wav frame.wav --gear 8 --payload "hello"
go run ./cmd/ionlink --decode-wav frame.wav
```

Headless / CI build without C audio headers:

```bash
CGO_ENABLED=0 go build -o ionlink ./cmd/ionlink
```

## Architecture

| Package | Role |
| --- | --- |
| `internal/dsp` | FFT, ICF, WOLA, WAV |
| `internal/fec` | QC-LDPC, convolutional FEC, CRC, interleaver, HARQ |
| `internal/sync` | Chirp preamble, timing, CFO |
| `internal/phy` | 16-FSK, OFDM, frame codec |
| `internal/compress` | zstd dictionary compression |
| `internal/channel` | AWGN, CFO, QRN, ITU Watterson fading |
| `internal/audio` | Live PCM (`malgo` or CGO stub) |
| `internal/rig` | XML-RPC CAT, serial PTT, VOX |
| `internal/arq` | Link state machine and PCM loopback |
| `internal/host` | TCP command and data ports |
| `cmd/ionlink` | CLI, WAV tools, simulator, optional live audio |

## Gear table

| Gear | Mode | Net rate (design) | SNR (2.5 kHz) |
| --- | --- | --- | --- |
| 0 | 500 Hz 16-FSK R=1/2 | ~70–90 bps | ~ −14 dB |
| 1 | 500 Hz BPSK R=1/2 | ~110 bps | ~ −9 dB |
| 2 | 500 Hz QPSK R=1/2 | ~220 bps | ~ −6 dB |
| 3 | 2300 Hz BPSK R=1/2 | ~570 bps | ~ −3 dB |
| 4 | 2300 Hz QPSK R=1/2 | ~1.15 kbps | ~ +1 dB |
| 5 | 2300 Hz QPSK R=3/4 | ~1.7 kbps | ~ +5 dB |
| 6 | 2300 Hz 8PSK R=3/4 | ~2.6 kbps | ~ +10 dB |
| 7 | 2300 Hz 16QAM R=3/4 | ~3.4 kbps | ~ +14 dB |
| 8 | 2300 Hz 64QAM R=1/2 | ~2.3 kbps | ~ +18 dB |

Gear 8 uses R=1/2 so 64QAM still meets the 7.5 dB PAPR and −50 dBc mask.

## Host commands

Connect a client to `127.0.0.1:8300` and send CR-terminated commands:
`MYCALL`, `BW500`, `BW2300`, `LISTEN ON|OFF`, `CONNECT <src> <dst>`,
`DISCONNECT`, `PING`, `ABORT`, `VERSION`, `BUFFER`, `GEAR`, `SNR`,
`COMP ON|OFF`, `PTT ON|OFF`, `PTTMODE`, `VFO`, `RIGMODE`.
Payload bytes use port 8301. v0.1 commands remain valid.

## License

BSD-3-Clause. Copyright Josh Ernzen (KE0CPH) / e14tech.
