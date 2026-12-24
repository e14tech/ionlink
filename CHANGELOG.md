# Changelog

All notable IonLink releases are recorded here. Wire-format details live in
[SPEC.md](SPEC.md).

## v0.7.0 — unreleased

RX false-chirp-lock fix, plus the ARQ changes below. Protocol version is 8.
v0.7.0 stations cannot talk to protocol version 7 stations.

- Chirp CFAR normalises each 80 ms window against `max(globalMedian, localEnergy)`,
  with matched-chirp energy subtracted and local noise scaled by `1.60` so
  stationary bandpassed AWGN stays at the original CFAR floor. Clock ticks,
  taps, and QRN bursts in a quiet room no longer inflate S2/S4. Stationary
  AWGN and WeakGoodHF keep the same lock floor down to −60 dBFS.
- A later single-chirp lock is treated as copy #2 of a control preamble only
  when the earlier copy still looks like a chirp: `prev.s2 ≥ 15`, the pair
  sum meets `S4`, and `(ratio ≥ 0.15 && rho ≥ 0.05) || rho ≥ 0.20`. `ratio`
  is the earlier/later S2 ratio. `rho` is the weaker half's local-energy
  correlation on a 0–2 scale. A faint first copy or a room-echo frame with
  no lead-in still rewinds to copy #1. OFDM sidelobes on a data burst do not.
- After the double-chirp window, idle/calling/ACK-wait still accept a strong
  surviving single-copy control chirp (`Peak ≥ 120`) when the 160 ms window
  after the chirp holds at least 10% of the chirp's 300–2800 Hz energy.
  A lone chirp followed by silence is rejected. Rumble well below the
  passband (tested at 60 and 100 Hz) is also rejected; strong rumble near
  the band edge can still lock, for example 280+410 Hz at the test level
  and 150+280 Hz at twice that level.
- A control frame whose start is clipped by up to 160 ms still decodes:
  a single-chirp lock is retried as copy #2, with missing copy-#1 audio
  filled by silence.
- OFDM data frames estimate leftover frequency error from the two identical
  training symbols instead of the short guard interval. Echoes and noise
  were throwing the old estimate off by 11–13 Hz rms on the 500 Hz gears.
  In 160 simulated transfers started at gear 3 with a 40 s limit, 127
  delivered, against 107 for v0.6.0 on the same seeds (quiet room 93
  against 86 of 100, HF-like 34 against 21 of 60).
- Capture audio is bandpassed to ~300–2800 Hz before the busy detector and
  `sync.Detect`, stripping room rumble and the IC-7410 18–300 Hz USB-D skirt.
- Dead-silence chirp search is gated at −80 dBFS (`0.0001` RMS) after the RX
  bandpass, so DC offset or 60 Hz hum cannot bypass the floor. Real −58 dBFS
  HF audio still detects.
- In idle, calling, and ACK-wait, a weak or unaccompanied single-chirp
  (`Double == false`) detect does not take `rxLock`, assert `BUSY ON`, emit
  idle `SNR`, pause `callWait`, or starve outgoing CONNECT.

Known limits:

- If copy #1 survives but copy #2 and the body fade, the single chirp can
  be rejected. With copy #2 and the body 10 dB down it connected 3/3; at
  15 dB down it connected 0/3.
- A lone chirp followed by in-band noise or another station's data can still
  take the lock for about 0.9 s.
- In a noisy room with acoustic coupling, the busy detector can stay on most
  of the time and delay outgoing connects. In one 12.1 s room recording it
  was busy for about 10.4 s. v0.6.0 was slightly worse on the same clip, so
  this is not a regression. A redesign is still needed.
- On HF multipath, a data burst can still occasionally be reported as
  `Double=true`. In a test of 1,440 bursts, 9 were: 4 through the first-copy
  check and 5 with `Copy=0` through another path.
- Transfers started at gear 3 still failed in all 8 bad-HF and noisy-room
  simulator runs we tried. v0.5.0 and v0.6.0 fail the same 8, so this
  isn't new.
- The receiver can send its NAK while the sender is still transmitting,
  when the first codeword of a longer burst fails. v0.6.0 does this too.
- After a reply timeout the sender repeats the burst at the same gear and
  does not step down.
- One failed control-frame search can hold up a 30 ms audio chunk for about
  8–9 s. That was measured on a busy 8-core Linux machine and hasn't been
  timed elsewhere. v0.6.0 does this too.
- A sample slip that lands exactly between the two training symbols is
  handled worse than before at most gears. Slips inside the first training
  symbol are handled better.
- `trainCFO` can't correct a leftover offset of 18.75 Hz or more after
  chirp correction. In 3,980 simulated chirps the largest leftover error
  was about 15 Hz, on the worst fading channel tested.

ARQ and host changes in this unreleased version:

- Bytes could go missing from the middle of a long message with no error,
  after a drop to a slower gear. v0.4.1, v0.5.0, and v0.6.0 contain the
  same code.
- ACK, NAK, and BREAK now carry the next expected sequence number, modulo 16.
- Hang-up retries in both roles, and ends within 60 s.
- A connected session with a silent peer ends after 150 s.
- CONNECT is accepted only when idle.
- Data-port bytes are accepted only after CONNECT has been sent or a call
  has been received.
- PTT events now cover control frames.
- Turn-taking uses HOLDER, HANDING_OVER, and LISTENER. OVER carries a
  turn number. ACK_OVER (`0x19`) confirms a handoff. STATUS (`0x1B`)
  polls an idle holder and asks for a safe gear before a re-cut.
  Frame code `0x1A` is unused. Protocol version is 8.
- Reply timing uses the computed burst end. OVER and STATUS waits are
  7 s. A silent session ends after 150 s. Teardown gives up after 60 s.
- DISC carries the next expected sequence. A session end reports
  delivered, unknown, and unsent byte counts.
- Measured SNR and reported SNR are kept apart. The receiver no longer
  steps its own sending gear on a NAK.
- A lost OVER is repeated after the 7 s wait.
- Data resends use one puncture version for now.
- Data headers carry frames still to come, not burst length minus one.
  Protocol version stays 8.
- Host PING sends STATUS when the station is idle. A received PING frame
  is ignored.

Known limits of the ARQ changes:

- Two stations that call each other within about 0.3 s never connect.
- Idle listening uses more CPU than v0.6.0.
- IonLink does not send a station ID, so the operator must identify.
- Long messages can still stall on a weaker signal. In simulated calls
  over a recorded 30 m band noise loop with simulated room echoes added
  on top of the recorded radio noise, 1 KB messages arrived whole in
  9 of 10 runs at 20 dB SNR and 4 of 10 at 10 dB (the test gives up
  after 20 s without progress), never with wrong bytes. Without echoes,
  the same test finished 10 of 10 at 20 dB and 10 of 10 at 10 dB, with
  no wrong bytes. Short 76-byte messages arrived in 89 of 90 runs at
  5 to 20 dB.

## v0.6.0 — 2026-12-20

Wire-breaking weak-signal HF control and PHY.

- Protocol version 6. Control payload is 32 bits plus CRC-16 (48-bit block).
- Control FEC is rate-1/4 K=7 (216 coded bits) with an 18-column interleaver.
- Control body is coherent pilot-aided OFDM-BPSK (38 symbols, 1,333 ms with
  the 320 ms double chirp).
- Data preamble is 160 ms; control preamble is 320 ms. 2300 Hz chirps sweep
  1,000–2,000 Hz. Detection uses QRN soft-clipping, CFAR, and 4-half-chirp
  combining.
- Repeated control frames Chase-combine in a 4-entry, 10 s ring.
- ReplyWait no longer double-counts TX air time after `NoteTXDone`.
  `TurnaroundMs = 350`, `ReplyMarginMs = 220`.
- Gear L demodulation uses a QRN clipper and a median noise floor. CONNECT
  or CONACK SNR below 0 dB starts the session in Gear 0.
- Gear L 16-FSK body is RMS-normalized to `0.20`, matching the chirp and
  OFDM gears.
- Chirp start lock keeps the strongest peak. It steps back to a far earlier
  peak only when that peak is at least 95% of the maximum, and to an earlier
  ray within 2 ms only when that ray is at least 70% of the peak.
- A silent peer mid-transfer disconnects after `MaxRetry` ACK timeouts.

v0.5.0 stations cannot decode v0.6.0 control frames.

## v0.5.0 — 2026-12-20

Wire-breaking first-try CONNECT, ISS/IRS turn-taking, and live-audio deaf-window fix.

v0.4.2 still double-counted the post-TX deaf window: `runAudio` discarded mic
audio for the burst length plus a 250 ms tail, then `AGCBlank` discarded
another 290 ms. Peer CONACK arrived 250–400 ms after TX, inside that ~790 ms
blind window. `maybeCloseRXBurst` also used the local default Gear 3 length
instead of an incoming Gear 0 frame, so ACK/NAK could fire ~1 s into a 4.7 s
Gear 0 burst.

- Control frames send the 80 ms up/down chirp twice (160 ms). The detector
  locks on either copy and computes the body offset.
- Control FEC is rate-1/2 K=7 (generators 171, 133). The 8-FSK body is 47
  symbols (752 ms). A control burst is 10,944 samples (912 ms).
- The 4-bit control reserved field carries protocol version 5. Types `OVER`
  (`0x17`) and `BREAK` (`0x18`) implement ISS/IRS token passing.
- The caller becomes ISS on CONACK; the responder is IRS. Only ISS runs
  retry timers. IRS replies after decode and may BREAK only in that slot.
- `DetectCandidates` returns multiple chirp peaks from a rolling correlation.
- A 512-pt FFT busy detector (300–2800 Hz, 10 ms hop, 300 ms hang) gates
  listen-before-talk.
- Live RX starts after the last played sample plus a single 50 ms guard.
- `ReplyWait` starts at `NoteTXDone()` and covers burst airtime plus the
  reply frame.
- `internal/sim` is a paced half-duplex impairment harness with Quiet Room,
  Moderate Room, HF-like, Bad HF, and WeakGoodHF profiles. HF paths apply
  ITU-R F.1487 Watterson multipath once, with no extra QSB or room-echo
  stack, and a single 2.5 kHz AWGN pass. Bad HF is Mid-Latitude Poor at
  −2…−6 dB. WeakGoodHF is the quiet QRP/DX path: ITU Good, −10…−13 dB,
  no QRN, ±30 ppm, and ±25 Hz CFO.

## v0.4.2 — 2026-12-20

Live-audio ReplyWait collision and listen-before-talk.

v0.4.1 started the 4 s live turnaround when `PullTX()` handed PCM to the
sound card, so a long control or data burst could consume most of the
reply window before the local audio finished draining. Two stations could
then retry CONNECT or DATA while the peer was still transmitting.

- `Engine.NoteTXDone()` restarts ReplyWait after the live drain loop
  finishes and PTT is released.
- While `rxLock` is held (capped at 6 s), `PullTX()` does not retry or
  start a new burst, and the ReplyWait timer stays paused so stations
  listen before talking.
- Default live `ReplyWait` is 6 s (`--reply-wait`). Default `--ptt-tail`
  is 250 ms so OS audio pipelines finish draining before RX is unmuted.

## v0.4.1 — 2026-12-20

Cosmetic rename of the survival gear from Gear 0 to Gear L, analogous to a
vehicle's low/granny gear.

- CLI output, `--sim` output, help text, `README.md`, and `SPEC.md` display
  Gear L and the ladder `L, 1–8`.
- Protocol frames, bitfields, gear indices, `--gear 0`, and the TNC TCP
  protocol still use integer `0`. `GEAR` status and query lines remain
  `GEAR 0` so host software such as HamMail and pat does not break.
- `proto.GearLabel` returns `L` for gear 0 and the decimal digit for gears
  1–8.

## v0.4.0 — 2026-12-19

Wire-breaking control and Gear L FSK timing update.

Live two-laptop acoustic tests of v0.3.1 showed both stations detecting each
other's 80 ms chirp (`SNR`) while neither decoded the following CONNECT.
Control frames used 16-FSK at 31.25 Hz tone spacing with 3 ms symbols. A
3 ms Goertzel window has a 333 Hz main lobe, more than ten times the tone
spacing, and 3 ms is shorter than both 5–15 ms room echo and 2–5 ms HF
delay spread. Inter-symbol interference smeared the control body.

v0.4.0 changes:

- Control frames are 8-FSK, 8 tones at 62.5 Hz, 16 ms symbols (192 samples).
  `Δf = 1/T`, so the tones are strictly orthogonal. The rate-1/4
  convolutional control code is unchanged (280 coded bits plus 2 pad bits,
  94 symbols). A control burst is 19,008 samples (1,584 ms) including the
  chirp.
- Gear L 16-FSK symbols are 32 ms (384 samples) so 31.25 Hz spacing is also
  strictly orthogonal.
- `ModulateFSK` / `DemodFSK` take the tone count and Gray-code 4-, 8-, or
  16-FSK. Demodulation is carrier-phase invariant.
- Live `--audio` mode polls `PullTX()` about every 5 ms. The ARQ engine
  treated two idle polls as a reply timeout, so a caller retransmitted
  CONNECT after ~10 ms and never listened for CONACK. Live mode now waits a
  4 s wall-clock turnaround. Loopback tests keep the fast two-poll retry.
- Streaming RX emits `SNR` once per detected frame, holds a chirp lock
  while 30 ms chunks arrive, searches a wider timing window under multipath
  and room echo, and does not drop a real chirp that follows a false lock.
- Half-duplex live audio discards capture while transmitting. The capture
  queue holds about 8 s so a Gear L or control burst is not truncated.
- Acoustic room-echo, HF multipath, and 30 ms streaming tests cover
  CONNECT → CONACK → multi-frame data → DISCONNECT.
- `fineCFO` sign restored so +3 Hz residual CFO is cancelled, not doubled.
- `Detect` global search replaces a local lock only when the new peak is
  stronger.
- OFDM LLRs use per-subcarrier MMSE noise variance.
- Control Viterbi traceback starts at state 0 after the 6-bit tail.
- ARQ checks session IDs, treats sequence 0 as valid on wrap, resets HARQ
  maps on CONNECT, and keeps 500 Hz stations at gear 2 or below.
- Gear 8 CIR interpolation uses 16 taps; data timing search covers ±2 ms.
- Connected data RX NAKs a failed frame after a short quiet tail instead of
  waiting for the 1.58 s control window. Two failed bursts step down two
  gears toward Gear L.
- `ionlink` opens live audio by default. `--audio=false` selects headless
  mode. `CGO_ENABLED=0` builds fall back to headless when the audio stub
  cannot open a device. `--sim`, `--list-audio`, and `--version` do not open
  audio devices.
- A weak chirp lock yields when a stronger preamble arrives, and DISC is
  echoed so the station that started teardown can leave DISCONNECTING.

See [RF_AUDIT.md](RF_AUDIT.md) for the acoustic shakedown and DSP review
notes.

v0.3.1 stations cannot decode v0.4.0 control frames.

## v0.3.1 — 2026-12-19

Live-audio chirp `Detect` bounds fix.

On a 9,120-sample live capture buffer the local-refine loop indexed
`corrDn[lo]` without the empty-window clamp used by the coarse search. That
produced an 8,641-lag correlation and panicked. The down-chirp window is
now shared and clamped, `consumeRX` guards offset slicing, and streaming
regression tests cover 30 ms chunks and the 9,120-sample buffer that
crashed live capture.

Acoustic shakedown after this fix still found the 3 ms control-FSK and
5 ms `PullTX()` retry bugs corrected in v0.4.0: chirps were heard, control
frames were not decoded, and a live caller did not wait a radio turnaround
before retrying CONNECT.

## v0.3.0 — 2026-12-19

- Gear 8 is true 64-QAM R=3/4 with reserved-tone PAPR control.
- Multi-codeword ARQ bursts (1–8) with selective ACK/NAK bitmaps.
- IR-HARQ redundancy versions RV0–RV3 on rate-3/4 gears.
- Burst size falls back to one codeword under QRN, QSB, or repeated NAKs.

## v0.2.0 — 2026-12-19

- Live sound-card audio via `malgo`, with a `CGO_ENABLED=0` stub.
- PTT/CAT: XML-RPC (flrig), serial RTS/DTR, and VOX/none.
- Gear 8 introduced as 64-QAM.
- Incremental-redundancy HARQ, dictionary zstd compression, and the
  ITU-R F.1487 two-path Watterson simulator.
- TCP TNC ports remain compatible with v0.1.

## v0.1.0 — 2026-12-19

First public modem:

- 12 kHz OFDM and 16-FSK PHY, chirp sync, QC-LDPC, CRC, and Chase HARQ.
- Adaptive gears L, 1–7 and stop-and-wait ARQ.
- TCP TNC command port 8300 and data port 8301.
- CLI encode/decode, simulator, and wire specification.
