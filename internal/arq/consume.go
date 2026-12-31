package arq

import (
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
	syncx "github.com/e14tech/ionlink/internal/sync"
)

func (e *Engine) clearPreBurst() {
	e.preBurst = syncx.PreBurstNoise{}
	e.preBurstOK = false
}

func (e *Engine) applyChirpSNR(r syncx.Result) {
	if e.holdSNROn {
		e.snr = e.holdSNR
		e.snrValid = true
		e.emitSNROnce()
		return
	}
	if r.SNRValid {
		e.snr = r.SNRDb
		e.snrValid = true
		e.emitSNROnce()
		return
	}
	// SNRDb is a placeholder. Keep the previous valid localSNR. If there is
	// none, leave SNR unknown and do not change gear from this observation.
}

// emitSNROnce reports at most one SNR event for the data frame now locked.
// A later preamble refresh may update the stored value, and emits only when
// the first detection had no valid SNR.
func (e *Engine) emitSNROnce() {
	if e.snrEventSent {
		return
	}
	e.snrEventSent = true
	e.emit("SNR " + ftoa(e.snr))
}

func (e *Engine) insideBurstChirp(offset int) bool {
	if !e.rxBurstActive {
		return false
	}
	at := e.rxBufStart() + int64(offset)
	if e.decodedInsideBurst(at) {
		return true
	}
	if e.rxLastDecodeAbs != 0 && e.rxBurstGear >= 0 {
		want := e.rxLastDecodeAbs + int64(phy.FrameSamples(e.rxBurstGear))
		d := at - want
		if d < 0 {
			d = -d
		}
		if d <= slotTolSamples {
			return true
		}
	}
	if e.rxBurstLastEnd > 0 {
		d := at - e.rxBurstLastEnd
		if d < 0 {
			d = -d
		}
		if d <= slotTolSamples {
			return true
		}
	}
	return false
}

func (e *Engine) detectDataChirp() syncx.Result {
	win := e.rxPCM
	maxWin := proto.SampleRate * 2
	if len(win) > maxWin {
		win = win[:maxWin]
	}
	var cands []syncx.Result
	if e.preBurstOK && e.rxBurstActive {
		cands = syncx.DetectCandidatesInsideBurst(win, 0.18, 4, e.preBurst)
	} else {
		cands = syncx.DetectCandidates(win, 0.18, 4)
	}
	var r syncx.Result
	for _, c := range cands {
		if c.Found && !c.Double && !e.chirpInFSKGuard(c.Offset) {
			r = c
			break
		}
	}
	if !r.Found && len(cands) > 0 && !cands[0].Double && !e.chirpInFSKGuard(cands[0].Offset) {
		r = cands[0]
	}
	if e.rxBulk {
		var d syncx.Result
		if e.preBurstOK && e.rxBurstActive {
			d = syncx.DetectInsideBurst(win, 0.18, e.preBurst)
		} else {
			d = syncx.Detect(win, 0.18)
		}
		if d.Found && !d.Double && !e.chirpInFSKGuard(d.Offset) && (!r.Found || d.Offset <= r.Offset+proto.ChirpHalfSamp) {
			r = d
		}
	}
	if !r.Found {
		return r
	}
	if e.preBurstOK && e.insideBurstChirp(r.Offset) {
		var in syncx.Result
		if e.rxBulk {
			in = syncx.DetectInsideBurst(win, 0.18, e.preBurst)
		} else if len(cands) > 0 {
			in = r
		}
		if in.Found {
			r = in
		}
	}
	for step := 0; step < 6 && r.Offset > proto.ChirpSamples; step++ {
		end := r.Offset - proto.ChirpHalfSamp/2
		if end < proto.ChirpSamples {
			break
		}
		var pre syncx.Result
		if e.preBurstOK && e.rxBurstActive {
			pre = syncx.DetectInsideBurst(win[:end], 0.18, e.preBurst)
		} else {
			pre = syncx.Detect(win[:end], 0.18)
		}
		if !pre.Found || pre.Double || pre.Offset+proto.ChirpSamples > r.Offset {
			break
		}
		if !spacingPrefersEarlier(pre, r) && r.Peak >= 40 && (pre.Peak < 40 || pre.Peak < 0.25*r.Peak) {
			break
		}
		r = pre
	}
	return r
}

func (e *Engine) lookingForData() bool {
	if e.state != StateConnected {
		return false
	}
	if e.turn == turnHolder {
		return false
	}
	return e.canReceiveData() || e.canConfirmHandoff()
}

func (e *Engine) applyGearLSNR(d phy.GearLDetection) {
	if e.holdSNROn {
		e.snr = e.holdSNR
		e.snrValid = true
		e.emitSNROnce()
		return
	}
	if d.SNRValid {
		e.snr = d.SNRDB
		e.snrValid = true
		e.emitSNROnce()
		return
	}
	// Keep the previous valid local SNR, the same rule as applyChirpSNR.
}

func (e *Engine) gearLResultToDecode(res phy.GearLResult) phy.DecodeResult {
	h := phy.DataHeader{
		Type:       res.Header.Type,
		Session:    res.Header.Session,
		Seq:        res.Header.Seq,
		Length:     byte(res.Header.Length),
		Comp:       res.Header.Comp,
		Gear:       0,
		FramesLeft: 0,
		BurstLen:   0,
	}
	user, ok := phy.ExpandPayload(h, res.Payload)
	return phy.DecodeResult{
		Header:  h,
		Payload: user,
		Air:     append([]byte(nil), res.Payload...),
		OK:      ok && !res.Reserved && res.Header.Type == proto.FrameDATA,
		Gear:    0,
	}
}

func (e *Engine) gearLAcceptable(res phy.GearLResult) bool {
	if res.Reserved || res.Header.Type != proto.FrameDATA {
		return false
	}
	if e.state != StateConnected || res.Header.Session != e.session {
		return false
	}
	return true
}

func (e *Engine) gearLSearchBlocked() bool {
	// A held control-frame guard blocks a new gear L search. A false FSK
	// candidate from gear L tones is not a completed control frame.
	if e.fskLock && e.lastFSKEnd > 0 {
		at := e.rxBufStart()
		if at+48 < e.lastFSKEnd {
			return true
		}
	}
	return false
}

func (e *Engine) tryDecodeGearL(samples []float64) (phy.GearLResult, int, bool) {
	if e.gearLSearchBlocked() {
		return phy.GearLResult{}, 0, false
	}
	if len(e.rxGearLHold) >= phy.GearLSamples {
		samples = e.rxGearLHold
	}
	if len(samples) < phy.GearLSamples {
		return phy.GearLResult{}, 0, false
	}
	cands := phy.DetectGearL(samples)
	for _, d := range cands {
		if e.lastFSKEnd > 0 && e.chirpInFSKGuard(d.Start) {
			continue
		}
		res, err := phy.DecodeAtGearL(samples, d)
		if err != nil {
			e.noteFailedGearL(d)
			continue
		}
		if e.gearLAcceptable(res) {
			return res, d.Start + phy.GearLSamples, true
		}
	}
	return phy.GearLResult{}, 0, false
}

func (e *Engine) noteFailedGearL(d phy.GearLDetection) {
	if !e.canReceiveData() {
		return
	}
	e.rxDecodeAbs = e.rxBufStart() + int64(d.Start)
	e.noteRXBurst(phy.DecodeResult{Gear: 0, Header: phy.DataHeader{Gear: 0, Session: e.session}})
	e.rxBurstKnown = true
	e.rxBurstGear = 0
	e.rxLastLeft = 0
	e.noteBurstTiming(0, 0)
	e.setRXLock(false)
	e.rxLockGearL = false
}

func (e *Engine) acceptGearL(res phy.GearLResult, need int) {
	e.snrEventSent = false
	e.applyGearLSNR(res.GearLDetection)
	dec := e.gearLResultToDecode(res)
	if !dec.OK {
		return
	}
	e.incomingG = 0
	e.rxExpectGear = -1
	e.markFrameEnd(phy.GearLSamples)
	frameEnd := e.samplesNow()
	e.acceptData(dec)
	e.clearFSKInsideData(e.rxLockAbs, frameEnd)
	e.setRXLock(false)
	e.clearRXPCM()
	e.rxGearLHold = nil
}

func (e *Engine) trimGearLRX() {
	if e.rxLockChirp || e.rxLockGearL {
		return
	}
	keep := phy.GearLSamples + proto.SampleRate
	if len(e.rxPCM) > keep {
		e.discardRX(len(e.rxPCM) - keep)
	}
}

func (e *Engine) trimIdleRX() {
	// The FSK receiver keeps its own ring, so a held FSK lock does not need
	// this buffer. A data chirp lock still keeps its audio.
	if e.rxLockChirp || e.rxLockGearL {
		return
	}
	keep := chirpPreRollSamples + proto.ChirpSamples
	if keep < proto.SampleRate/5 {
		keep = proto.SampleRate / 5
	}
	if e.lastFSKEnd > 0 {
		// detectDataChirp searches only the first 2 s. Keep back to the end
		// of the last control frame only while that span still fits there.
		fromEnd := e.rxSamples - e.lastFSKEnd + int64(chirpPreRollSamples)
		if fromEnd > 0 && fromEnd <= int64(proto.SampleRate*2) {
			if fromEnd > int64(keep) {
				keep = int(fromEnd)
			}
		} else {
			e.lastFSKEnd = 0
		}
	}
	if len(e.rxPCM) > proto.SampleRate && len(e.rxPCM) > keep {
		e.discardRX(len(e.rxPCM) - keep)
	}
}

func (e *Engine) consumeRX() {
	e.handleFSKEvents()
	// FSK control decode uses its own sample ring. Data chirp search stays
	// independent so a false arriving notice cannot hide a data frame.
	if !e.lookingForData() {
		if !e.rxLockChirp && !e.rxLockGearL {
			e.trimIdleRX()
		}
		return
	}
	for iter := 0; iter < 64; iter++ {
		if e.rxLock && e.rxLockGearL {
			if e.consumeGearLLock() {
				continue
			}
			return
		}
		if !e.rxLock && (e.gear == 0 || e.rxExpectGear == 0) && len(e.rxPCM) >= phy.GearLSamples/4 && !e.gearLSearchBlocked() {
			e.setRXLock(true)
			e.rxLockGearL = true
			e.rxLockChirp = false
			e.rxLockOff = 0
			e.rxLockAbs = e.rxBufStart()
		}
		if len(e.rxPCM) < proto.ChirpSamples+chirpPreRollSamples {
			if len(e.rxPCM) < proto.ChirpSamples+64 {
				return
			}
		}
		if e.rxScanLen > len(e.rxPCM) {
			e.rxScanLen = 0
		}
		before := len(e.rxPCM)

		var (
			aligned []float64
			peak    int
		)
		if e.rxLock && e.rxLockChirp {
			weakEnergy := e.rxLockEnergy > 0 && e.rxLockEnergy < 0.002
			if weakEnergy {
				if e.rxScanLen == 0 || len(e.rxPCM) >= e.rxScanLen+proto.ChirpHalfSamp {
					e.rxScanLen = len(e.rxPCM)
					r := syncx.Detect(e.rxPCM, 0.18)
					if r.Found && !r.Double && chirpEnergy(e.rxPCM, r.Offset) > e.rxLockEnergy*4 && r.Offset > e.rxLockOff+proto.ChirpHalfSamp {
						lockOff := e.rxLockOff
						e.setRXLock(false)
						e.dropReleasedWeakLock(lockOff, r.Offset)
						e.rxTriedLen = 0
						e.rxWaitLen = 0
						continue
					}
				}
			} else if e.rxLockPeak > 0 && e.rxLockPeak < 40 {
				if r := syncx.DetectCandidates(e.rxPCM, 0.18, 3); len(r) > 0 && r[0].Found && !r[0].Double && r[0].Peak >= 20 && r[0].Peak > e.rxLockPeak+4 {
					lockOff := e.rxLockOff
					e.setRXLock(false)
					e.dropReleasedWeakLock(lockOff, r[0].Offset)
					e.rxTriedLen = 0
					e.rxWaitLen = 0
					continue
				}
			}
			if e.rxLockOff+e.minDecodeSamples() > len(e.rxPCM) &&
				len(e.rxPCM) <= maxRXKeep() {
				return
			}
			if !e.rxBulk {
				if len(e.rxPCM) < e.rxLockOff+e.minDecodeSamples() {
					return
				}
				if e.rxTriedLen == len(e.rxPCM) {
					return
				}
				if e.rxTriedLen > 0 && !e.decodeLengthReady(0) {
					return
				}
				e.rxTriedLen = len(e.rxPCM)
			}
			aligned = e.rxPCM
			if absf(e.rxLockCFO) > 0.5 {
				aligned = syncx.ApplyCFOCorrection(aligned, e.rxLockCFO)
			}
			peak = e.rxLockOff
		} else {
			// Slow FSK control has no chirp, but its tones can still trip the
			// data-chirp detector. Do not take a chirp lock while a control
			// frame is arriving.
			if !e.rxBulk && e.rxScanLen > 0 && len(e.rxPCM) < e.rxScanLen+proto.ChirpHalfSamp {
				return
			}
			e.rxScanLen = len(e.rxPCM)
			r := e.detectDataChirp()
			if res, need, ok := e.tryDecodeGearL(e.rxGearLHold); ok {
				chirpOK := false
				if r.Found && !e.chirpInFSKGuard(r.Offset) {
					n := e.minDecodeSamples()
					if r.Offset >= 0 && r.Offset+n <= len(e.rxPCM) {
						aligned := e.rxPCM
						if absf(r.CFOHz) > 0.5 {
							aligned = syncx.ApplyCFOCorrection(aligned, r.CFOHz)
						}
						dec := phy.DecodeDataFrame(aligned[r.Offset:], 1, nil)
						if !dec.OK {
							for _, g := range e.rxCandidateGears() {
								needG := phy.FrameSamples(g)
								if r.Offset+needG <= len(aligned) {
									dec = phy.DecodeDataFrame(aligned[r.Offset:r.Offset+needG], g, nil)
									if dec.OK && dec.Header.Session == e.session {
										chirpOK = true
										break
									}
								}
							}
						} else if dec.Header.Session == e.session {
							chirpOK = true
						}
					}
				}
				if !chirpOK {
					e.setRXLock(true)
					e.rxLockGearL = true
					e.rxLockChirp = false
					e.rxLockOff = res.Start
					e.rxLockAbs = e.rxBufStart() + int64(res.Start)
					e.acceptGearL(res, need)
					continue
				}
			}
			if !r.Found {
				e.rxPendLen = 0
				e.trimGearLRX()
				return
			}
			if !e.rxBulk {
				if e.rxPendLen == 0 || absInt(r.Offset-e.rxPendOff) > 32 {
					e.rxPendOff = r.Offset
					e.rxPendLen = len(e.rxPCM)
					return
				}
				if len(e.rxPCM) < e.rxPendLen+proto.ChirpHalfSamp {
					return
				}
			}
			e.rxPendLen = 0
			if len(e.rxPCM) > maxRXKeep() {
				keep := maxRXKeep() - proto.SampleRate/2
				if keep < proto.ChirpSamples*2 {
					keep = proto.ChirpSamples * 2
				}
				if len(e.rxPCM) > keep {
					e.discardRX(len(e.rxPCM) - keep)
					continue
				}
			}
			if r.Offset < 0 || r.Offset >= len(e.rxPCM) {
				return
			}
			if e.chirpInFSKGuard(r.Offset) {
				// Control-frame tones can look like a chirp. Do not let a
				// rejected candidate leave the buffer past the 2 s search window.
				e.trimIdleRX()
				return
			}
			// Decide inside-burst before the pre-roll slice moves rxBufStart.
			inside := e.insideBurstChirp(r.Offset) || (e.rxBurstActive && e.rxBurstDecoded)
			chirpAbs := e.rxBufStart() + int64(r.Offset)
			start := r.Offset - chirpPreRollSamples
			if start < 0 {
				start = 0
			}
			e.rxPCM = e.rxPCM[start:]
			if inside {
				if e.preBurstOK {
					if in := syncx.DetectInsideBurst(e.rxPCM, 0.18, e.preBurst); in.Found {
						inAbs := e.rxBufStart() + int64(in.Offset)
						d := inAbs - chirpAbs
						if d < 0 {
							d = -d
						}
						// Use the inside-burst estimate only for this same chirp.
						if d <= 48 {
							r.SNRDb, r.SNRValid = in.SNRDb, in.SNRValid
						} else {
							r.SNRValid = false
						}
					} else {
						r.SNRValid = false
					}
				} else {
					// No saved pre-burst noise: a measurement here would use the
					// previous frame's payload as the noise gap.
					r.SNRValid = false
				}
			} else if r.PreBurstNoise.Valid() {
				e.preBurst = r.PreBurstNoise
				e.preBurstOK = true
			}
			e.snrEventSent = false
			e.applyChirpSNR(r)

			aligned = e.rxPCM
			if absf(r.CFOHz) > 0.5 {
				aligned = syncx.ApplyCFOCorrection(aligned, r.CFOHz)
			}
			peak = r.Offset - start
			if peak < 0 {
				peak = 0
			}
			if peak > len(aligned) {
				return
			}
			e.setRXLock(true)
			e.rxLockChirp = true
			e.rxLockOff = peak
			e.rxLockAbs = e.rxBufStart() + int64(peak)
			e.rxLockCFO = r.CFOHz
			e.rxLockPeak = r.Peak
			e.rxLockDouble = false
			e.rxLockBW = r.BW
			e.rxLockEnergy = chirpEnergy(e.rxPCM, peak)
			e.rxLockInside = inside
			e.rxWaitLen = 0
			e.rxTriedLen = 0
			e.rxScanLen = 0
			e.rxPreambleOK = false
		}

		if e.rxLock && e.rxLockChirp && !e.rxBulk && !e.rxPreambleOK && len(e.rxPCM) >= e.rxLockOff+proto.ChirpSamples {
			wStart := e.rxLockOff - chirpPreRollSamples
			if wStart < 0 {
				wStart = 0
			}
			wSpan := proto.ChirpSamples + proto.ChirpHalfSamp/2
			wEnd := e.rxLockOff + wSpan
			if wEnd > len(e.rxPCM) {
				wEnd = len(e.rxPCM)
			}
			if wEnd-wStart >= proto.ChirpSamples {
				var r syncx.Result
				if e.preBurstOK && e.rxBurstActive {
					r = syncx.DetectInsideBurst(e.rxPCM[wStart:wEnd], 0.18, e.preBurst)
				} else {
					r = syncx.Detect(e.rxPCM[wStart:wEnd], 0.18)
				}
				if r.Found && !r.Double {
					r.Offset += wStart
					off := r.Offset
					if off > chirpPreRollSamples {
						e.rxPCM = e.rxPCM[off-chirpPreRollSamples:]
						off = chirpPreRollSamples
					}
					if absInt(off-e.rxLockOff) > 1 || absf(r.CFOHz-e.rxLockCFO) > 0.5 || r.BW != e.rxLockBW {
						e.rxTriedLen = 0
						e.rxTriedGears = 0
						e.rxFailHave = false
						e.rxFailDec = phy.DecodeResult{}
					}
					e.rxLockOff = off
					e.rxLockAbs = e.rxBufStart() + int64(off)
					e.rxLockCFO = r.CFOHz
					e.rxLockPeak = r.Peak
					e.rxLockBW = r.BW
					e.rxLockEnergy = chirpEnergy(e.rxPCM, off)
					// Refresh may update timing and CFO. Apply the same
					// inside-burst SNR rule decided at the initial lock.
					if e.rxLockInside {
						if e.preBurstOK {
							in := syncx.DetectInsideBurst(e.rxPCM, 0.18, e.preBurst)
							if in.Found && absInt(in.Offset-off) <= 48 {
								r.SNRDb, r.SNRValid = in.SNRDb, in.SNRValid
							} else {
								r.SNRValid = false
							}
						} else {
							r.SNRValid = false
						}
					}
					// Refresh may replace the stored SNR. Emit only if the first
					// detection of this frame had no valid value.
					e.applyChirpSNR(r)
				}
			}
			e.rxPreambleOK = true
			continue
		}

		if len(e.rxGearLHold) >= phy.GearLSamples || len(e.rxPCM) >= phy.GearLSamples {
			if res, gneed, gok := e.tryDecodeGearL(e.rxPCM); gok {
				e.setRXLock(true)
				e.rxLockGearL = true
				e.rxLockChirp = false
				e.rxLockOff = res.Start
				e.rxLockAbs = e.rxBufStart() + int64(res.Start)
				e.acceptGearL(res, gneed)
				continue
			}
		}
		dec, need, ready := e.decodeDataSearch(aligned, peak)
		if ready && !dec.OK && e.rxBulk {
			if r := syncx.Detect(e.rxPCM, 0.18); r.Found && !r.Double {
				aligned2 := e.rxPCM
				if absf(r.CFOHz) > 0.5 {
					aligned2 = syncx.ApplyCFOCorrection(e.rxPCM, r.CFOHz)
				}
				if r.Offset >= 0 && r.Offset < len(aligned2) {
					dec2, need2, ready2 := e.decodeDataSearch(aligned2, r.Offset)
					if ready2 && dec2.OK {
						dec, need, ready = dec2, need2, ready2
						peak = r.Offset
						e.rxLockAbs = e.rxBufStart() + int64(r.Offset)
					}
				}
			}
		}
		redetectLen := e.longestInBandFrame()
		if e.rxBurstDecoded && e.rxBurstGear >= 0 {
			redetectLen = phy.FrameSamples(e.rxBurstGear)
		}
		if ready && !dec.OK && !e.rxBulk && !e.rxRedetected && len(e.rxPCM) >= e.rxLockOff+redetectLen {
			e.rxRedetected = true
			wS := max(0, peak-proto.ChirpHalfSamp/2)
			wE := min(len(e.rxPCM), peak+proto.ChirpSamples+chirpPreRollSamples)
			if r := syncx.Detect(e.rxPCM[wS:wE], 0.18); r.Found && !r.Double {
				r.Offset += wS
				if absInt(r.Offset-peak) > 2 || absf(r.CFOHz-e.rxLockCFO) > 0.5 || r.BW != e.rxLockBW {
					e.rxLockOff = r.Offset
					e.rxLockAbs = e.rxBufStart() + int64(r.Offset)
					e.rxLockCFO = r.CFOHz
					e.rxLockPeak = r.Peak
					e.rxLockBW = r.BW
					e.rxTriedLen = 0
					e.rxTriedGears = 0
					e.rxFailHave = false
					e.rxFailDec = phy.DecodeResult{}
					continue
				}
			}
		}
		if ready && dec.OK && dec.Header.Type == proto.FrameDATA {
			if e.state != StateConnected || dec.Header.Session != e.session || (!e.canReceiveData() && !e.canConfirmHandoff()) {
				e.setRXLock(false)
				e.discardRX(need)
				continue
			}
			e.markFrameEnd(need)
			frameEnd := e.rxBufStart() + int64(need)
			e.acceptData(dec)
			e.clearFSKInsideData(e.rxLockAbs, frameEnd)
			e.setRXLock(false)
			e.discardRX(need)
			continue
		}
		maxObsLen := e.longestInBandFrame()
		if !ready {
			if len(aligned) > peak+maxObsLen+proto.SampleRate/5 {
				drop := peak + proto.ChirpSamples
				if drop > len(e.rxPCM) {
					drop = len(e.rxPCM)
				}
				e.discardRX(drop)
				e.setRXLock(false)
				e.rxTriedLen = 0
				continue
			}
			if len(aligned) > maxRXKeep()-proto.SampleRate/2 {
				drop := peak + proto.ChirpSamples/2
				if drop < 1 {
					drop = proto.ChirpSamples / 2
				}
				e.discardRX(drop)
				e.setRXLock(false)
				e.rxWaitLen = 0
				continue
			}
			if ready && e.dataBurstEnded(aligned, peak, need-peak) {
				// fall through
			} else if e.rxBulk || len(e.rxPCM) <= e.rxWaitLen {
				// fall through
			} else {
				e.rxWaitLen = len(e.rxPCM)
				e.rxTriedLen = len(e.rxPCM)
				return
			}
		} else if e.state == StateConnected && !e.dataBurstEnded(aligned, peak, need-peak) && len(aligned) < peak+e.longestInBandFrame() {
			e.rxWaitLen = len(e.rxPCM)
			e.rxTriedLen = len(e.rxPCM)
			return
		} else {
			e.rxWaitLen = 0
		}
		if dec.OK && dec.Header.Type == proto.FrameDATA {
			if e.state != StateConnected || dec.Header.Session != e.session || (!e.canReceiveData() && !e.canConfirmHandoff()) {
				e.setRXLock(false)
				e.discardRX(need)
				continue
			}
			e.markFrameEnd(need)
			frameEnd := e.rxBufStart() + int64(need)
			e.acceptData(dec)
			e.clearFSKInsideData(e.rxLockAbs, frameEnd)
			e.setRXLock(false)
			e.discardRX(need)
			continue
		}
		e.setRXLock(false)
		e.noteRXBurst(dec)
		drop := peak + proto.ChirpSamples
		if e.rxLockPeak > 0 && e.rxLockPeak < 10 {
			drop = peak + proto.ChirpSamples/2
		}
		if drop < proto.ChirpSamples/2 {
			drop = proto.ChirpSamples / 2
		}
		if drop > len(e.rxPCM) {
			drop = len(e.rxPCM)
		}
		e.discardRX(drop)
		if e.rxBulk {
			e.clearRXPCM()
			return
		}
		if len(e.rxPCM) >= before {
			return
		}
	}
}

func (e *Engine) consumeGearLLock() bool {
	need := phy.GearLSamples
	if len(e.rxGearLHold) < need && len(e.rxPCM) < need {
		if !e.rxLockHolding() {
			e.setRXLock(false)
			e.rxLockGearL = false
			return true
		}
		return false
	}
	if e.rxLockOff < 0 || need > len(e.rxPCM) {
		e.setRXLock(false)
		return true
	}
	src := e.rxGearLHold
	if len(src) < phy.GearLSamples {
		src = e.rxPCM
	}
	dets := phy.DetectGearL(src)
	var d phy.GearLDetection
	found := false
	for _, c := range dets {
		c.Start += 0
		if e.chirpInFSKGuard(c.Start) {
			continue
		}
		d = c
		found = true
		break
	}
	if !found {
		d = phy.GearLDetection{Start: e.rxLockOff}
	}
	res, err := phy.DecodeAtGearL(src, d)
	if err == nil && e.gearLAcceptable(res) {
		e.acceptGearL(res, d.Start+phy.GearLSamples)
		return true
	}
	if found {
		e.noteFailedGearL(d)
	}
	if !e.rxLockHolding() {
		e.setRXLock(false)
		drop := e.rxLockOff + phy.GearLSamples
		if drop > len(e.rxPCM) {
			drop = len(e.rxPCM)
		}
		if drop > 0 {
			e.discardRX(drop)
		}
		return true
	}
	return false
}
