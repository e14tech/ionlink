package arq

import (
	"bytes"
	"math/rand"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/fec"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func burstSeqs(pcm []float64, gear int) []byte {
	one := phy.FrameSamples(gear)
	var seqs []byte
	for off := 0; off+one <= len(pcm); off += one {
		dec := phy.DecodeDataFrame(pcm[off:off+one], gear, nil)
		if dec.OK {
			seqs = append(seqs, dec.Header.Seq)
		}
	}
	return seqs
}

func spoilFrames(pcm []float64, gear int, idx ...int) []float64 {
	one := phy.FrameSamples(gear)
	out := append([]float64(nil), pcm...)
	for _, i := range idx {
		from := i * one
		to := from + one
		if from < 0 || from >= len(out) {
			continue
		}
		if to > len(out) {
			to = len(out)
		}
		out = spoilBody(out, from+proto.ChirpSamples, to)
	}
	return out
}

func pullData(t *testing.T, e *Engine, now *time.Time) []float64 {
	t.Helper()
	var pcm []float64
	for i := 0; i < 80 && len(pcm) == 0; i++ {
		pcm = e.PullTX()
		if len(pcm) == 0 {
			e.PushRX(make([]float64, 360))
			*now = now.Add(30 * time.Millisecond)
		}
	}
	if len(pcm) == 0 {
		t.Fatal("no transmission")
	}
	e.NoteTXDone()
	return pcm
}

func windowSeqs(e *Engine) []byte {
	var s []byte
	for _, cw := range e.burst {
		s = append(s, cw.seq)
	}
	return s
}

func unackedSeqs(e *Engine) []byte {
	var s []byte
	for _, cw := range e.burst {
		if !cw.ack {
			s = append(s, cw.seq)
		}
	}
	return s
}

func heldSeqs(e *Engine) map[byte]bool {
	m := map[byte]bool{}
	for _, cw := range e.burst {
		if cw.ack {
			m[cw.seq] = true
		}
	}
	return m
}

func checkWindow(t *testing.T, e *Engine) {
	t.Helper()
	if len(e.burst) > proto.MaxBurst {
		t.Fatalf("window has %d codewords", len(e.burst))
	}
	if len(e.burst) > 0 && e.windowSpan() > proto.MaxBurst {
		t.Fatalf("window span %d", e.windowSpan())
	}
	if e.LastBurst > proto.MaxBurst {
		t.Fatalf("burst %d frames", e.LastBurst)
	}
}

func sentThisTX(e *Engine) []txCodeword {
	var fr []txCodeword
	for _, w := range e.burst {
		if !w.ack {
			fr = append(fr, w)
		}
	}
	if e.LastBurst > 0 && len(fr) > e.LastBurst {
		fr = fr[:e.LastBurst]
	}
	return fr
}

func acceptTX(rx *Engine, tx *Engine, drop map[byte]bool) {
	gear := tx.txGear
	frame := phy.FrameSamples(gear)
	rx.rxLockAbs = 1000
	fr := sentThisTX(tx)
	for i, w := range fr {
		at := int64(1000 + i*frame)
		rx.rxDecodeAbs = at
		if drop[w.seq] {
			rx.noteRXBurst(phy.DecodeResult{Gear: gear, LLR: []float64{0}})
			continue
		}
		user, ok := phy.ExpandPayload(phy.DataHeader{Comp: w.comp}, w.air)
		if !ok {
			user = w.user
		}
		h := phy.DataHeader{
			Type: proto.FrameDATA, Session: tx.session, Seq: w.seq,
			Comp: w.comp, FramesLeft: byte(len(fr) - 1 - i), BurstIdx: byte(i), Gear: byte(gear),
		}
		rx.acceptData(phy.DecodeResult{OK: true, Gear: gear, Header: h, Payload: user})
	}
	if rx.rxOpen {
		rx.closeRXBurst()
	}
}

func replyFrame(t *testing.T, e *Engine) ctrlFrame {
	t.Helper()
	cf, ok := decodeCtrlPCM(e.txPCM)
	if !ok {
		t.Fatal("no control reply")
	}
	e.txPCM, e.replyTX = nil, false
	return cf
}

func TestRefillFastGearsDroppedBlocks(t *testing.T) {
	for _, gear := range []int{9, 10} {
		t.Run("gear"+itoa(gear), func(t *testing.T) {
			tx, rx, now := pairEngines(gear)
			file := payloadN(proto.MaxPayload(gear)*12, byte(gear))
			tx.Write(file)
			burst := pullData(t, tx, now)
			if tx.LastBurst < 4 {
				t.Fatalf("first burst %d frames", tx.LastBurst)
			}
			bad := spoilFrames(burst, gear, 1, 3)
			feedLive(rx, now, append(bad, make([]float64, proto.SampleRate)...))
			nak := rx.PullTX()
			if len(nak) == 0 {
				t.Fatal("no NAK")
			}
			feedLive(tx, now, append(nak, make([]float64, proto.SampleRate)...))
			next := pullData(t, tx, now)
			seqs := burstSeqs(next, gear)
			if len(seqs) < 3 {
				t.Fatalf("refill burst seqs %v window %v", seqs, windowSeqs(tx))
			}
			if seqs[0] != 2 || seqs[1] != 4 {
				t.Fatalf("missing blocks not first: %v", seqs)
			}
			if seqs[2] <= 8 {
				t.Fatalf("new blocks did not follow missing: %v", seqs)
			}
			feedLive(rx, now, append(next, make([]float64, 2*proto.SampleRate)...))
			for round := 0; round < 30 && rx.RxAvailable() < len(file); round++ {
				rep := rx.PullTX()
				if len(rep) == 0 {
					feedLive(rx, now, make([]float64, 2*proto.SampleRate))
					rep = rx.PullTX()
				}
				if len(rep) == 0 {
					if rx.RxAvailable() >= len(file) {
						break
					}
					t.Fatalf("no reply while finishing rx=%d hold=%d seq=%d", rx.RxAvailable(), len(rx.rxHold), rx.rxSeq)
				}
				feedLive(tx, now, append(rep, make([]float64, proto.SampleRate)...))
				pcm := tx.PullTX()
				if len(pcm) == 0 {
					continue
				}
				tx.NoteTXDone()
				if _, ctrl := decodeCtrlPCM(pcm); ctrl {
					feedLive(rx, now, pcm)
					continue
				}
				feedLive(rx, now, append(pcm, make([]float64, proto.SampleRate)...))
			}
			got := make([]byte, rx.RxAvailable())
			n := rx.Read(got)
			if n != len(file) || !bytes.Equal(got, file) {
				t.Fatalf("file mismatch n=%d want %d", n, len(file))
			}
		})
	}
}

func TestRefillRandomLossExactBytes(t *testing.T) {
	seeds := []int64{1, 2, 3, 4, 5, 7, 8, 9, 11, 13, 17, 19, 23, 29, 31, 37, 41, 43, 47, 53}
	for _, seed := range seeds {
		for _, compress := range []bool{false, true} {
			for _, chunked := range []bool{false, true} {
				name := "seed" + itoa(int(seed))
				if compress {
					name += "-comp"
				}
				if chunked {
					name += "-chunk"
				}
				t.Run(name, func(t *testing.T) {
					rng := rand.New(rand.NewSource(seed + int64(b2i(compress))*100 + int64(b2i(chunked))*200))
					tx := New(Config{MyCall: "A", Bandwidth: 2300, StartGear: 9, Session: 9, NoCompress: !compress, Compress: compress, IdleLimit: -1, RandSeed: seed})
					rx := New(Config{MyCall: "B", Bandwidth: 2300, StartGear: 9, Session: 9, NoCompress: !compress, Compress: compress, IdleLimit: -1, RandSeed: seed + 1})
					tx.state, rx.state = StateConnected, StateConnected
					tx.setTurn(turnHolder)
					rx.setTurn(turnListener)
					tx.session, rx.session = 9, 9
					tx.ForceGear(9)
					rx.ForceGear(9)
					payload := payloadN(400, byte(seed))
					if chunked {
						tx.Write(payload[:120])
					} else {
						tx.Write(payload)
					}
					wrote := 120
					if !chunked {
						wrote = len(payload)
					}
					dropLeft := 12
					finished := false
					for round := 0; round < 80; round++ {
						if chunked && wrote < len(payload) && rng.Intn(3) == 0 {
							n := 40
							if wrote+n > len(payload) {
								n = len(payload) - wrote
							}
							tx.Write(payload[wrote : wrote+n])
							wrote += n
						}
						prevMissingSeqs := unackedSeqs(tx)
						tx.maybeSendData()
						if cf, ok := decodeCtrlPCM(tx.txPCM); ok {
							tx.txPCM = nil
							if cf.Type == proto.FrameSTATUS {
								rx.handleControl(cf)
								if len(rx.txPCM) > 0 {
									tx.handleControl(replyFrame(t, rx))
								}
							}
							continue
						}
						if len(tx.txPCM) == 0 {
							if tx.outstanding() == 0 && len(tx.txData) == 0 && wrote == len(payload) && bytes.Equal(rx.rxData, payload) {
								finished = true
								break
							}
							continue
						}
						checkWindow(t, tx)
						held := heldSeqs(tx)
						sent := sentThisTX(tx)
						if len(sent) == 0 {
							t.Fatalf("empty send burst=%v last=%d outstanding=%d pcm=%d await=%v", windowSeqs(tx), tx.LastBurst, tx.outstanding(), len(tx.txPCM), tx.awaitAck)
						}
						tx.txPCM = nil
						assertMissingThenNew(t, sent, prevMissingSeqs, held)
						drop := map[byte]bool{}
						if dropLeft > 0 {
							for _, w := range sent {
								if rng.Float64() < 0.35 {
									drop[w.seq] = true
								}
							}
							dropLeft--
						}
						acceptTX(rx, tx, drop)
						cf := replyFrame(t, rx)
						if dropLeft > 0 && rng.Float64() < 0.15 {
							tx.awaitAck = false
							tx.handleNoAnswer()
							continue
						}
						tx.handleControl(cf)
						if !bytes.HasPrefix(payload[:wrote], rx.rxData) && !bytes.HasPrefix(rx.rxData, payload[:min(len(rx.rxData), wrote)]) {
							if len(rx.rxData) > 0 && !bytes.Equal(rx.rxData, payload[:len(rx.rxData)]) {
								t.Fatalf("delivered prefix mismatch %d", len(rx.rxData))
							}
						}
					}
					if chunked && wrote < len(payload) {
						tx.Write(payload[wrote:])
					}
					for round := 0; round < 40 && !bytes.Equal(rx.rxData, payload); round++ {
						prevMissingSeqs := unackedSeqs(tx)
						held := heldSeqs(tx)
						tx.maybeSendData()
						if cf, ok := decodeCtrlPCM(tx.txPCM); ok {
							tx.txPCM = nil
							if cf.Type == proto.FrameSTATUS {
								rx.handleControl(cf)
								if len(rx.txPCM) > 0 {
									tx.handleControl(replyFrame(t, rx))
								}
							}
							continue
						}
						if len(tx.txPCM) == 0 && tx.outstanding() == 0 && len(tx.txData) == 0 {
							break
						}
						if len(sentThisTX(tx)) == 0 {
							continue
						}
						checkWindow(t, tx)
						assertMissingThenNew(t, sentThisTX(tx), prevMissingSeqs, held)
						tx.txPCM = nil
						acceptTX(rx, tx, nil)
						if len(rx.txPCM) == 0 {
							continue
						}
						tx.handleControl(replyFrame(t, rx))
					}
					if !bytes.Equal(rx.rxData, payload) {
						t.Fatalf("final bytes %d want %d outstanding %d txData %d", len(rx.rxData), len(payload), tx.outstanding(), len(tx.txData))
					}
					_ = finished
				})
			}
		}
	}
}

func b2i(v bool) int {
	if v {
		return 1
	}
	return 0
}

func seqIn(list []byte, seq byte) bool {
	for _, s := range list {
		if s == seq {
			return true
		}
	}
	return false
}

func assertMissingThenNew(t *testing.T, sent []txCodeword, prevMissing []byte, held map[byte]bool) {
	t.Helper()
	sawNew := false
	for _, w := range sent {
		if held[w.seq] {
			t.Fatalf("resent held seq %d", w.seq)
		}
		if seqIn(prevMissing, w.seq) {
			if sawNew {
				t.Fatalf("missing seq %d sent after a new codeword", w.seq)
			}
			continue
		}
		sawNew = true
	}
}

func TestRefillWindowAndWrap(t *testing.T) {
	t.Run("wrap", func(t *testing.T) {
		tx, rx, _ := pairEngines(9)
		tx.seq = 252
		rx.rxSeq = 252
		tx.Write(payloadN(proto.MaxPayload(9)*10, 1))
		tx.maybeSendData()
		if tx.burst[0].seq != 253 {
			t.Fatalf("first seq %d", tx.burst[0].seq)
		}
		drop := map[byte]bool{0: true, 2: true}
		acceptTX(rx, tx, drop)
		tx.handleControl(replyFrame(t, rx))
		tx.maybeSendData()
		checkWindow(t, tx)
		seqs := unackedSeqs(tx)
		if len(seqs) < 2 || seqs[0] != 0 {
			t.Fatalf("wrap refill %v", seqs)
		}
	})
	t.Run("full-window", func(t *testing.T) {
		tx, rx, _ := pairEngines(9)
		tx.Write(payloadN(proto.MaxPayload(9)*16, 2))
		tx.maybeSendData()
		drop := map[byte]bool{1: true}
		acceptTX(rx, tx, drop)
		tx.handleControl(replyFrame(t, rx))
		before := len(tx.burst)
		tx.maybeSendData()
		if len(tx.burst) != before {
			t.Fatalf("full window grew from %d to %d", before, len(tx.burst))
		}
		if tx.outstanding() != 1 {
			t.Fatalf("outstanding %d", tx.outstanding())
		}
	})
	t.Run("partial-advance", func(t *testing.T) {
		tx, rx, _ := pairEngines(9)
		tx.Write(payloadN(proto.MaxPayload(9)*16, 3))
		tx.maybeSendData()
		acceptTX(rx, tx, map[byte]bool{1: true, 2: true})
		tx.handleControl(replyFrame(t, rx))
		tx.maybeSendData()
		checkWindow(t, tx)
		if tx.windowSpan() > proto.MaxBurst {
			t.Fatal("span exceeded 8")
		}
	})
	t.Run("maxburst", func(t *testing.T) {
		tx, rx, _ := pairEngines(9)
		tx.cfg.MaxBurst = 3
		tx.Write(payloadN(proto.MaxPayload(9)*10, 4))
		tx.maybeSendData()
		if tx.LastBurst > 3 {
			t.Fatalf("MaxBurst ignored: %d", tx.LastBurst)
		}
		acceptTX(rx, tx, map[byte]bool{tx.burst[0].seq: true})
		tx.handleControl(replyFrame(t, rx))
		tx.maybeSendData()
		if tx.LastBurst > 3 {
			t.Fatalf("refill MaxBurst %d", tx.LastBurst)
		}
		checkWindow(t, tx)
	})
	t.Run("500hz", func(t *testing.T) {
		tx, rx, _ := pairEngines(3)
		tx.Write(payloadN(proto.MaxPayload(3)*8, 5))
		tx.maybeSendData()
		if tx.LastBurst > 2 {
			t.Fatalf("500 Hz burst %d", tx.LastBurst)
		}
		acceptTX(rx, tx, map[byte]bool{1: true})
		tx.handleControl(replyFrame(t, rx))
		tx.maybeSendData()
		if tx.LastBurst > 2 {
			t.Fatalf("500 Hz refill %d", tx.LastBurst)
		}
		checkWindow(t, tx)
	})
}

func TestRefillTimeoutAndDuplicateReply(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		tx, _, _ := pairEngines(9)
		tx.Write(payloadN(proto.MaxPayload(9)*12, 6))
		tx.maybeSendData()
		first := unackedSeqs(tx)
		n := len(tx.burst)
		tx.awaitAck = false
		tx.refillOK = false
		tx.handleNoAnswer()
		tx.maybeSendData()
		if len(tx.burst) != n {
			t.Fatalf("timeout appended: %d -> %d", n, len(tx.burst))
		}
		if !bytes.Equal(unackedSeqs(tx), first) {
			t.Fatalf("timeout changed seqs %v vs %v", unackedSeqs(tx), first)
		}
	})
	t.Run("duplicate", func(t *testing.T) {
		tx, rx, _ := pairEngines(9)
		tx.Write(payloadN(proto.MaxPayload(9)*12, 7))
		tx.maybeSendData()
		acceptTX(rx, tx, map[byte]bool{1: true})
		cf := replyFrame(t, rx)
		tx.handleControl(cf)
		burst := append([]txCodeword(nil), tx.burst...)
		seq := tx.seq
		tx.handleControl(cf)
		if tx.seq != seq || len(tx.burst) != len(burst) {
			t.Fatal("duplicate answer changed the window")
		}
	})
	t.Run("status-after-lost-reply", func(t *testing.T) {
		tx, rx, _ := pairEngines(9)
		tx.Write(payloadN(proto.MaxPayload(9)*12, 8))
		tx.maybeSendData()
		acceptTX(rx, tx, map[byte]bool{1: true, 3: true})
		_ = replyFrame(t, rx)
		tx.awaitAck = false
		tx.handleNoAnswer()
		tx.queueSTATUS(tx.gear, false)
		st, ok := decodeCtrlPCM(tx.txPCM)
		if !ok || st.Type != proto.FrameSTATUS {
			t.Fatalf("STATUS %+v", st)
		}
		tx.txPCM = nil
		rx.handleControl(st)
		ans := replyFrame(t, rx)
		tx.handleControl(ans)
		if !tx.burstOpen() {
			tx.maybeSendData()
		}
		checkWindow(t, tx)
		seqs := unackedSeqs(tx)
		if len(seqs) < 2 || seqs[0] != 1 || seqs[1] != 3 {
			t.Fatalf("STATUS refill %v", seqs)
		}
	})
	t.Run("no-progress-retries", func(t *testing.T) {
		tx, rx, _ := pairEngines(7)
		tx.Write(payloadN(proto.MaxPayload(7)*6, 9))
		tx.maybeSendData()
		acceptTX(rx, tx, map[byte]bool{tx.burst[0].seq: true})
		cf := replyFrame(t, rx)
		tx.handleControl(cf)
		tx.maybeSendData()
		acceptTX(rx, tx, map[byte]bool{tx.burst[0].seq: true})
		cf = replyFrame(t, rx)
		retries := tx.retries
		tries := tx.tries
		tx.handleControl(cf)
		if tx.tries <= tries && tx.retries < retries {
			t.Fatal("no-progress answer reset retry counters")
		}
		if tx.retries == 0 && retries != 0 && tx.tries == 0 {
			t.Fatal("retries cleared with no progress")
		}
	})
}

func TestRefillHARQMapping(t *testing.T) {
	t.Run("refilled-slots", func(t *testing.T) {
		tx, rx, _ := pairEngines(7)
		rx.rxSeq = 2
		rx.rxHold[4] = payloadN(8, 4)
		rx.rxHold[6] = payloadN(8, 6)
		rx.rxHold[7] = payloadN(8, 7)
		rx.rxHold[8] = payloadN(8, 8)
		tx.seq = 8
		tx.gear, tx.txGear = 5, 5
		tx.burst = []txCodeword{
			{seq: 3, user: payloadN(8, 3), air: payloadN(8, 3), sent: true},
			{seq: 4, user: payloadN(8, 4), air: payloadN(8, 4), sent: true, ack: true},
			{seq: 5, user: payloadN(8, 5), air: payloadN(8, 5), sent: true},
			{seq: 6, user: payloadN(8, 6), air: payloadN(8, 6), sent: true, ack: true},
			{seq: 7, user: payloadN(8, 7), air: payloadN(8, 7), sent: true, ack: true},
			{seq: 8, user: payloadN(8, 8), air: payloadN(8, 8), sent: true, ack: true},
		}
		tx.txData = payloadN(proto.MaxPayload(7)*4, 9)
		tx.refillOK = true
		tx.maybeSendData()
		pcm := tx.txPCM
		if len(pcm) == 0 {
			t.Fatal("no refilled burst")
		}
		seqs := burstSeqs(pcm, 5)
		if len(seqs) < 4 || seqs[0] != 3 || seqs[1] != 5 || seqs[2] != 9 || seqs[3] != 10 {
			t.Fatalf("refilled seqs %v window %v", seqs, windowSeqs(tx))
		}
		one := phy.FrameSamples(7)
		rx.rxLockAbs = 1000
		for i, seq := range []byte{3, 5, 9, 10} {
			frame := pcm[i*one : (i+1)*one]
			at := int64(1000 + i*one)
			rx.rxDecodeAbs = at
			rx.rxLockAbs = at
			if seq == 3 || seq == 9 {
				bad := spoilBody(frame, proto.ChirpSamples, len(frame))
				dec := phy.DecodeDataFrame(bad, 7, nil)
				if len(dec.LLR) == 0 {
					t.Fatalf("seq %d failed frame had no LLR ok=%v", seq, dec.OK)
				}
				rx.noteRXBurst(phy.DecodeResult{Gear: 7, LLR: dec.LLR})
				continue
			}
			dec := phy.DecodeDataFrame(frame, 7, nil)
			if !dec.OK {
				t.Fatalf("seq %d did not decode", seq)
			}
			rx.acceptData(dec)
		}
		if hb := rx.rxHARQ[3]; hb == nil {
			t.Fatal("soft bits for seq 3 missing")
		}
		if _, wrong := rx.rxHARQ[1]; wrong {
			t.Fatal("soft bits filed under seq 1")
		}
		if _, held := rx.rxHold[5]; !held && rx.rxSeq < 5 {
			t.Fatal("decoded seq 5 was not kept")
		}
	})
	t.Run("contradiction-discards", func(t *testing.T) {
		_, rx, _ := pairEngines(7)
		rx.rxSeq = 2
		rx.startBurstRX()
		rx.rxBurstGear = 5
		rx.rxBurstDecoded = true
		rx.rxGuessed[3] = true
		rx.rxHARQ[3] = &fec.HARQBuffer{Passes: 1, Gear: 7}
		rx.rxSeen = []rxBurstSeen{{seq: 3, slot: 0, left: 3}, {seq: 9, slot: 1, left: 0}}
		rx.reconcileBurstList()
		if rx.rxHARQ[3] != nil || rx.rxGuessed[3] {
			t.Fatal("guessed bits kept after contradictory mapping")
		}
		if len(rx.rxBurstList) > 0 {
			if !rx.listFitsSeen(rx.rxBurstList) {
				t.Fatalf("kept a list that does not fit every decoded frame: %v", rx.rxBurstList)
			}
			if rx.rxBurstList[0] != 3 || (len(rx.rxBurstList) > 1 && rx.rxBurstList[1] == 9 && rx.rxSeen[1].left == 0 && len(rx.rxBurstList) != 2) {
				t.Fatalf("wrong list after contradiction: %v", rx.rxBurstList)
			}
		}
		if !rx.rxListAmbiguous && len(rx.rxBurstList) == 0 {
			t.Fatal("contradictory mapping was neither ambiguous nor given a fitting list")
		}
	})
	t.Run("framesleft-change", func(t *testing.T) {
		_, rx, _ := pairEngines(7)
		frame := phy.EncodeDataFrame(7, phy.DataHeader{Type: proto.FrameDATA, Session: 7, Seq: 1, FramesLeft: 1}, payloadN(8, 1))
		bad := spoilBody(frame, proto.ChirpSamples, len(frame))
		dec := phy.DecodeDataFrame(bad, 7, nil)
		if len(dec.LLR) == 0 {
			t.Fatal("no LLR from the failed frame")
		}
		p := softPend{gear: 5, llr: dec.LLR}

		rx.startBurstRX()
		rx.rxBurstGear = 5
		rx.combineSoft(1, p, false)
		if hb := rx.rxHARQ[1]; hb == nil || hb.Passes != 1 {
			t.Fatal("unknown FramesLeft did not store the first copy")
		}
		if _, ok := rx.rxHARQLeft[1]; ok {
			t.Fatal("unknown FramesLeft wrote a stored value")
		}
		rx.combineSoft(1, p, false)
		if hb := rx.rxHARQ[1]; hb == nil || hb.Passes != 2 {
			t.Fatal("unknown FramesLeft discarded bits instead of combining")
		}

		rx.rxHARQLeft[1] = 1
		rx.rxWholeList = false
		rx.combineSoft(1, p, false)
		if hb := rx.rxHARQ[1]; hb == nil || hb.Passes != 3 {
			t.Fatal("unconfirmed list discarded bits")
		}
		if rx.rxHARQLeft[1] != 1 {
			t.Fatal("unconfirmed list changed the stored FramesLeft")
		}

		rx.rxBurstList = []byte{1, 2}
		rx.rxWholeList = true
		rx.rxHARQLeft[1] = 1
		rx.combineSoft(1, p, false)
		if hb := rx.rxHARQ[1]; hb == nil || hb.Passes != 4 {
			t.Fatal("equal confirmed FramesLeft discarded bits")
		}

		rx.rxBurstList = []byte{1}
		rx.rxWholeList = true
		rx.combineSoft(1, p, false)
		if hb := rx.rxHARQ[1]; hb == nil || hb.Passes != 1 {
			t.Fatal("confirmed FramesLeft change did not discard earlier bits")
		}
		if rx.rxHARQLeft[1] != 0 {
			t.Fatalf("stored FramesLeft %d, want 0", rx.rxHARQLeft[1])
		}

		tx, rx2, now := pairEngines(7)
		pay := payloadN(proto.MaxPayload(7)*2, 4)
		tx.Write(pay)
		burst := pullData(t, tx, now)
		one := phy.FrameSamples(7)
		bad = spoilBody(burst, one+proto.ChirpSamples, len(burst))
		feedLive(rx2, now, append(bad, make([]float64, proto.SampleRate)...))
		nak := rx2.PullTX()
		if len(nak) == 0 {
			t.Fatal("no NAK after the partial burst")
		}
		feedLive(tx, now, append(nak, make([]float64, proto.SampleRate)...))
		resend := pullData(t, tx, now)
		feedLive(rx2, now, append(resend, make([]float64, proto.SampleRate)...))
		got := make([]byte, len(pay)+4)
		n := rx2.Read(got)
		if n < len(pay) || !bytes.Equal(got[:len(pay)], pay) {
			t.Fatalf("seq 2 was not delivered, n=%d rxSeq=%d", n, rx2.rxSeq)
		}
	})
	t.Run("cleared-after-delivery", func(t *testing.T) {
		tx, rx, now := pairEngines(7)
		tx.Write(payloadN(proto.MaxPayload(7), 1))
		burst := pullData(t, tx, now)
		feedLive(rx, now, append(burst, make([]float64, proto.SampleRate)...))
		if _, ok := rx.rxHARQ[1]; ok {
			t.Fatal("HARQ kept after delivery")
		}
		rx.resetRXSession()
		if len(rx.rxHARQ) != 0 {
			t.Fatal("HARQ kept after reset")
		}
	})
}

func TestRefillGearChange(t *testing.T) {
	t.Run("no-refill-while-dropping", func(t *testing.T) {
		tx, rx, _ := pairEngines(7)
		tx.Write(payloadN(proto.MaxPayload(7)*8, 1))
		tx.maybeSendData()
		orig := windowSeqs(tx)
		acceptTX(rx, tx, map[byte]bool{1: true})
		cf := replyFrame(t, rx)
		cf.Gear = 6
		tx.handleControl(cf)
		if tx.awaitStatus {
			st, ok := decodeCtrlPCM(tx.txPCM)
			if !ok || st.Type != proto.FrameSTATUS {
				t.Fatalf("drop did not send STATUS: %+v ok=%v", st, ok)
			}
			tx.txPCM = nil
			rx.handleControl(st)
			ans := replyFrame(t, rx)
			ans.Gear = 6
			tx.handleControl(ans)
		}
		if len(tx.txPCM) == 0 {
			tx.maybeSendData()
		}
		if tx.gear != 6 {
			t.Fatalf("drop landed on gear %d, want multi-frame wire 6", tx.gear)
		}
		for _, cw := range tx.burst {
			if !seqIn(orig, cw.seq) {
				t.Fatalf("new codeword %d added while dropping, window %v", cw.seq, windowSeqs(tx))
			}
		}
		if tx.LastBurst > 0 {
			for _, w := range sentThisTX(tx) {
				if !seqIn(orig, w.seq) {
					t.Fatalf("drop burst sent new seq %d", w.seq)
				}
			}
		}
	})
	t.Run("resegment-order", func(t *testing.T) {
		tx, rx, _ := pairEngines(6)
		want := payloadN(80, 2)
		tx.Write(want)
		tx.maybeSendData()
		acceptTX(rx, tx, map[byte]bool{1: true, 2: true})
		_ = replyFrame(t, rx)
		rx.rxHold = map[byte][]byte{}
		rx.rxSeq = 0
		tx.handleControl(ctrlFrame{Type: proto.FrameNAK, Session: 7, Seq: 1, SACK: 0, Gear: 2})
		if tx.awaitStatus {
			tx.txPCM = nil
			tx.handleControl(ctrlFrame{Type: proto.FrameNAK, Session: 7, Seq: 1, SACK: 0, Gear: 2})
		}
		var got []byte
		rebuilt := false
		for _, cw := range tx.burst {
			got = append(got, cw.user...)
			if len(cw.air) <= proto.MaxPayload(2) {
				rebuilt = true
			}
		}
		got = append(got, tx.txData...)
		if !bytes.Equal(got, want) {
			t.Fatalf("resegment byte stream mismatch got %d want %d", len(got), len(want))
		}
		if !rebuilt {
			t.Fatal("resegmentation did not rebuild codewords to the lower gear payload size")
		}
	})
	t.Run("drop-that-fits", func(t *testing.T) {
		tx, rx, _ := pairEngines(8)
		tx.Write(payloadN(proto.MaxPayload(8)*4, 3))
		tx.maybeSendData()
		first := append([]txCodeword(nil), tx.burst...)
		acceptTX(rx, tx, map[byte]bool{1: true})
		cf := replyFrame(t, rx)
		cf.Gear = 7
		tx.handleControl(cf)
		if tx.gear != 7 {
			t.Fatalf("gear %d", tx.gear)
		}
		if tx.burst[0].seq != first[0].seq || !bytes.Equal(tx.burst[0].user, first[0].user) {
			t.Fatal("fitting drop rebuilt existing codewords")
		}
	})
	t.Run("upward-during-partial", func(t *testing.T) {
		tx, rx, _ := pairEngines(7)
		tx.Write(payloadN(proto.MaxPayload(7)*6, 4))
		tx.maybeSendData()
		acceptTX(rx, tx, map[byte]bool{1: true})
		cf := replyFrame(t, rx)
		cf.Gear = 9
		tx.handleControl(cf)
		if tx.gear != 7 {
			t.Fatalf("climbed during partial loss to %d", tx.gear)
		}
		tx.queueSTATUS(7, false)
		tx.txPCM = nil
		tx.awaitStatus = true
		tx.awaitAck = true
		tx.lastSACK = 0
		tx.handleControl(ctrlFrame{Type: proto.FrameNAK, Session: 7, Seq: cf.Seq, SACK: cf.SACK, Gear: 9})
		if tx.gear != 7 {
			t.Fatalf("STATUS answer raised gear to %d", tx.gear)
		}
	})
	t.Run("repeated-partial-still-drops", func(t *testing.T) {
		tx, rx, _ := pairEngines(7)
		tx.Write(payloadN(proto.MaxPayload(7)*2, 5))
		tx.maybeSendData()
		for i := 0; i < 4; i++ {
			acceptTX(rx, tx, map[byte]bool{1: true})
			cf := replyFrame(t, rx)
			tx.handleControl(cf)
			if tx.awaitStatus || tx.gear < 7 {
				break
			}
			tx.maybeSendData()
		}
		if tx.gear >= 7 && !tx.awaitStatus {
			t.Fatal("repeated partial loss did not drop gear")
		}
	})
}

func TestRefillBreakDrainsAndHandover(t *testing.T) {
	t.Run("drain-then-over", func(t *testing.T) {
		tx, rx, _ := pairEngines(9)
		tx.Write(payloadN(proto.MaxPayload(9)*12, 1))
		tx.maybeSendData()
		acceptTX(rx, tx, map[byte]bool{1: true, 2: true})
		cf := replyFrame(t, rx)
		cf.Type = proto.FrameBREAK
		tx.handleControl(cf)
		if !tx.breakWanted {
			t.Fatal("BREAK was not remembered")
		}
		tx.Write(payloadN(20, 9))
		tx.maybeSendData()
		for _, cw := range tx.burst {
			if !cw.sent {
				t.Fatal("new codeword added after BREAK")
			}
		}
		acceptTX(rx, tx, nil)
		tx.handleControl(replyFrame(t, rx))
		if tx.unacked() > 0 {
			acceptTX(rx, tx, nil)
			if len(rx.txPCM) > 0 {
				tx.handleControl(replyFrame(t, rx))
			}
		}
		if tx.turn != turnHanding && !tx.overSent {
			tx.maybeSendOver()
		}
		if !tx.overSent && tx.turn != turnHanding {
			t.Fatal("OVER was not queued after the window drained")
		}
		if tx.breakWanted {
			t.Fatal("remembered BREAK was not cleared")
		}
	})
	t.Run("complete-on-ack", func(t *testing.T) {
		tx, rx, _ := pairEngines(7)
		tx.Write(payloadN(proto.MaxPayload(7)*2, 2))
		tx.maybeSendData()
		acceptTX(rx, tx, map[byte]bool{1: true})
		cf := replyFrame(t, rx)
		cf.Type = proto.FrameBREAK
		tx.handleControl(cf)
		tx.maybeSendData()
		acceptTX(rx, tx, nil)
		ans := replyFrame(t, rx)
		ans.Type = proto.FrameACK
		tx.handleControl(ans)
		if !tx.overSent && tx.turn != turnHanding {
			t.Fatal("ACK completing the window did not honour remembered BREAK")
		}
	})
	t.Run("complete-on-idle-status", func(t *testing.T) {
		tx, _, _ := pairEngines(7)
		tx.breakWanted = true
		tx.statusIdle = true
		tx.awaitStatus = true
		tx.awaitAck = true
		tx.handleControl(ctrlFrame{Type: proto.FrameACK, Session: 7, Seq: 1, Gear: 7})
		if !tx.overSent && tx.turn != turnHanding {
			t.Fatal("idle STATUS completion did not honour remembered BREAK")
		}
	})
	t.Run("complete-on-status", func(t *testing.T) {
		tx, _, _ := pairEngines(7)
		tx.breakWanted = true
		tx.awaitStatus = true
		tx.awaitAck = true
		tx.handleControl(ctrlFrame{Type: proto.FrameACK, Session: 7, Seq: 1, Gear: 7})
		if !tx.overSent && tx.turn != turnHanding {
			t.Fatal("STATUS completion did not honour remembered BREAK")
		}
	})
	t.Run("next-turn-and-disconnect", func(t *testing.T) {
		var lines []string
		now := time.Unix(1000, 0)
		tx := liveEngine(&now, "A", 7, &lines)
		rx := liveEngine(&now, "B", 7, nil)
		tx.state, rx.state = StateConnected, StateConnected
		tx.setTurn(turnHolder)
		rx.setTurn(turnListener)
		tx.session, rx.session = 7, 7
		tx.ForceGear(7)
		rx.ForceGear(7)
		pay := payloadN(proto.MaxPayload(7)*4, 3)
		tx.Write(pay)
		tx.maybeSendData()
		acceptTX(rx, tx, map[byte]bool{1: true})
		cf := replyFrame(t, rx)
		cf.Type = proto.FrameBREAK
		tx.handleControl(cf)
		tx.maybeSendData()
		before := tx.LastBurst
		tx.Disconnect()
		if !tx.discWanted && tx.state != StateDisconnecting {
			t.Fatal("disconnect did not start")
		}
		tx.txPCM = nil
		tx.maybeSendData()
		if len(tx.txPCM) > 0 && tx.txKind == txData {
			t.Fatal("disconnect sent new data")
		}
		_ = before
		tx.reportEnd()
		found := false
		for _, ln := range lines {
			if len(ln) >= 9 && ln[:9] == "DELIVERED" {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing byte reports: %v", lines)
		}
	})
}

func TestRefillStationIDPriority(t *testing.T) {
	tx, rx, now := pairEngines(9)
	tx.peer, rx.peer = "B", "A"
	tx.lastOwnID = tx.samplesNow() - secSamples(proto.IDDueSec+1)
	tx.lastOwnIDSet = true
	tx.Write(payloadN(proto.MaxPayload(9)*12, 4))
	tx.maybeSendData()
	acceptTX(rx, tx, map[byte]bool{2: true, 4: true})
	tx.handleControl(replyFrame(t, rx))
	pcm := tx.PullTX()
	if len(pcm) == 0 {
		tx.maybeSendData()
		pcm = tx.txPCM
	}
	st, ok := decodeCtrlPCM(pcm)
	if !ok || st.Type != proto.FrameSTATUS {
		t.Fatalf("ID due did not send STATUS, ok=%v cf=%+v kind=%d", ok, st, tx.txKind)
	}
	tx.NoteTXDone()
	feedLive(rx, now, append(pcm, make([]float64, 3*proto.SampleRate)...))
	if len(rx.txPCM) == 0 {
		rx.PullTX()
	}
	if len(rx.txPCM) == 0 {
		t.Fatalf("no STATUS answer st=%+v turn=%v sess=%d", st, rx.turn, rx.session)
	}
	ans := replyFrame(t, rx)
	tx.handleControl(ans)
	if len(tx.txPCM) == 0 {
		tx.maybeSendData()
	}
	seqs := unackedSeqs(tx)
	if len(seqs) < 2 || seqs[0] != 2 || seqs[1] != 4 {
		t.Fatalf("after ID, burst window %v", seqs)
	}
	foundNew := false
	for _, s := range seqs {
		if s > 8 {
			foundNew = true
		}
	}
	if !foundNew {
		t.Fatalf("after ID, no new codewords: %v", seqs)
	}
}
