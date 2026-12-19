# IonLink

IonLink is a pure-Go HF adaptive OFDM / 16-FSK ARQ modem. v0.1 is a
standard-library-only implementation intended as an open, auditable
counterpart to closed HF data modems.

The on-air format is specified in [SPEC.md](SPEC.md).

## Features

- 12 kHz, 16-bit mono PCM, 1,500 Hz audio centre
- 500 Hz and 2,300 Hz OFDM plus a 500 Hz 16-FSK survival gear
- Adaptive gears 0–7 with 1-RTT SNR/gear feedback
- QC-LDPC, CRC-32C, block interleaving, and Chase-combining HARQ
- 80 ms up/down chirp preamble with CFO recovery
- 242 ms control frames for CONNECT, ACK, NAK, and gear changes
- TCP TNC: command port 8300, data port 8301
- No cgo and no third-party Go modules

## Quickstart

```bash
go test ./...
go run ./cmd/ionlink --version
go run ./cmd/ionlink --sim
go run ./cmd/ionlink --call KE0CPH --bw 2300 --port 8300
```

Encode and decode a WAV file:

```bash
go run ./cmd/ionlink --encode-wav frame.wav --gear 4 --payload "hello"
go run ./cmd/ionlink --decode-wav frame.wav
```

Build a static binary:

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
| `internal/channel` | AWGN, CFO, QRN, Watterson/Rayleigh fading |
| `internal/arq` | Link state machine and PCM loopback |
| `internal/host` | TCP command and data ports |
| `cmd/ionlink` | CLI, WAV tools, and the adaptive-gear benchmark |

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

Gear 8 (64QAM) is reserved for v0.2.

## Host commands

Connect a client to `127.0.0.1:8300` and send CR-terminated commands:
`MYCALL`, `BW500`, `BW2300`, `LISTEN ON|OFF`, `CONNECT <src> <dst>`,
`DISCONNECT`, `PING`, `ABORT`, `VERSION`. Payload bytes use port 8301.

## v0.2 roadmap

- Live audio via `malgo`
- Rig control (PTT, frequency)
- Gear 8 64QAM
- Incremental-redundancy HARQ

## License

BSD-3-Clause. Copyright Josh Ernzen (KE0CPH) / e14tech.
