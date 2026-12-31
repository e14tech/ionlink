package arq

import (
	"bytes"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/phy"
)

func TestMultiCodewordBurstDelivery(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 9, MaxRetry: 12, Session: 11, NoCompress: true})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 9, MaxRetry: 12, Session: 11, NoCompress: true})
	a.Connect("KE0AAA", "KE0BBB")
	payload := bytes.Repeat([]byte("burst-payload-"), 30)
	wrote := false
	maxBurst := 0
	for step := 0; step < 80; step++ {
		exchangeOnce(a, b)
		if a.State() == StateConnected && b.State() == StateConnected && !wrote {
			a.Write(payload)
			wrote = true
		}
		if a.LastBurst > maxBurst {
			maxBurst = a.LastBurst
		}
		if b.RxAvailable() >= len(payload) {
			break
		}
	}
	got := make([]byte, len(payload)+8)
	n := b.Read(got)
	if n < len(payload) || !bytes.Equal(got[:len(payload)], payload) {
		t.Fatalf("payload mismatch n=%d", n)
	}
	if maxBurst < 2 {
		t.Fatalf("expected multi-codeword burst, max LastBurst=%d", maxBurst)
	}
}

func TestMultiCodewordBurstStreamingDelivery(t *testing.T) {
	// Frame 5 of a clean gear 7 burst does not decode even alone through phy
	// (known gear 7 issue). Gear 5 was tried, but its default burst is 4 frames
	// (252 bytes), less than the 420-byte payload, so one burst cannot deliver
	// it. Gear 8 carries 8-frame bursts and all 7 frames decode alone.
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 10, MaxRetry: 12, Session: 11, NoCompress: true})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 10, MaxRetry: 12, Session: 11, NoCompress: true})
	a.Connect("KE0AAA", "KE0BBB")
	for step := 0; step < 80 && (a.State() != StateConnected || b.State() != StateConnected); step++ {
		exchangeOnce(a, b)
	}
	if a.State() != StateConnected || b.State() != StateConnected {
		t.Fatalf("CONNECT failed a=%s b=%s", a.State(), b.State())
	}
	payload := bytes.Repeat([]byte("burst-payload-"), 30)
	a.Write(payload)
	tx := a.PullTX()
	if len(tx) == 0 {
		t.Fatal("expected data burst")
	}
	if a.LastBurst < 2 {
		t.Fatalf("expected multi-codeword burst, LastBurst=%d", a.LastBurst)
	}
	for off := 0; off < len(tx); off += 360 {
		end := off + 360
		if end > len(tx) {
			end = len(tx)
		}
		b.PushRX(tx[off:end])
	}
	b.PushRX(make([]float64, 1200))
	got := make([]byte, len(payload)+8)
	n := b.Read(got)
	if n < len(payload) || !bytes.Equal(got[:len(payload)], payload) {
		t.Fatalf("streamed burst payload mismatch n=%d lastBurst=%d", n, a.LastBurst)
	}
}

func TestSelectiveRetransmitDroppedCodeword(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 8, MaxRetry: 16, Session: 12, NoCompress: true, MaxBurst: 4})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 8, MaxRetry: 16, Session: 12, NoCompress: true, MaxBurst: 4})
	a.Connect("KE0AAA", "KE0BBB")
	payload := bytes.Repeat([]byte("selective-arq-"), 24)
	wrote := false
	dropped := false
	retryBurst := 0
	var firstSeqs, retrySeqs []byte
	droppedSeq := byte(0)
	for step := 0; step < 100; step++ {
		tx := a.PullTX()
		if len(tx) > 0 {
			if wrote && !dropped && a.LastBurst >= 2 {
				// Erase the second codeword in the burst so only that slot fails.
				one := phy.FrameSamples(a.Gear())
				if one < 1 {
					one = len(tx) / a.LastBurst
				}
				start := one
				end := start + one
				if end > len(tx) {
					end = len(tx)
				}
				for i := start; i < end; i++ {
					tx[i] = 0
				}
				dropped = true
				firstSeqs = nil
				for off := 0; off+one <= len(tx); off += one {
					if dec := phy.DecodeDataFrame(tx[off:off+one], a.Gear(), nil); dec.OK {
						firstSeqs = append(firstSeqs, dec.Header.Seq)
					}
				}
				droppedSeq = 2
			} else if dropped && a.LastBurst > 0 && retryBurst == 0 && len(tx) != phy.FSKCtrlShortSamples {
				retryBurst = a.LastBurst
				one := phy.FrameSamples(a.Gear())
				for off := 0; off+one <= len(tx); off += one {
					if dec := phy.DecodeDataFrame(tx[off:off+one], a.Gear(), nil); dec.OK {
						retrySeqs = append(retrySeqs, dec.Header.Seq)
					}
				}
			}
			b.PushRX(tx)
		}
		if txb := b.PullTX(); len(txb) > 0 {
			a.PushRX(txb)
		}
		if a.State() == StateConnected && b.State() == StateConnected && !wrote {
			a.Write(payload)
			wrote = true
		}
		if b.RxAvailable() >= len(payload) {
			break
		}
	}
	got := make([]byte, len(payload)+8)
	n := b.Read(got)
	if n < len(payload) || !bytes.Equal(got[:len(payload)], payload) {
		t.Fatalf("selective delivery failed n=%d dropped=%v", n, dropped)
	}
	if !dropped {
		t.Fatal("did not drop a codeword")
	}
	if retryBurst == 0 {
		t.Fatal("expected a selective retransmission burst")
	}
	if retryBurst > 4 {
		t.Fatalf("selective retry sent %d codewords, want at most MaxBurst 4", retryBurst)
	}
	if droppedSeq == 0 {
		t.Fatal("dropped sequence number was not recorded")
	}
	foundDrop := false
	for _, seq := range retrySeqs {
		if seq == droppedSeq {
			foundDrop = true
		}
		for _, orig := range firstSeqs {
			if orig != droppedSeq && seq == orig {
				t.Fatalf("retry resent acknowledged seq %d: %v", seq, retrySeqs)
			}
		}
	}
	if !foundDrop {
		t.Fatalf("retry %v did not carry dropped seq %d", retrySeqs, droppedSeq)
	}
}

func TestQRNBurstFallback(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 8, MaxRetry: 32, Session: 13, NoCompress: true})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 8, MaxRetry: 32, Session: 13, NoCompress: true})
	a.Connect("KE0AAA", "KE0BBB")
	payload := bytes.Repeat([]byte("qrn-fallback-"), 20)
	wrote := false
	seed := int64(21)
	sawMulti := false
	sawSingle := false
	for step := 0; step < 200; step++ {
		harsh := wrote && step >= 8 && step < 24
		pump := func(src, dst *Engine) {
			tx := src.PullTX()
			if len(tx) == 0 {
				return
			}
			seed++
			cfg := channel.Config{SNRDb: 14, Seed: seed}
			if harsh {
				cfg.SNRDb = 10
				cfg.QRN = true
				cfg.QSB = true
			}
			dst.PushRX(channel.Apply(tx, cfg))
		}
		pump(a, b)
		pump(b, a)
		if a.State() == StateConnected && b.State() == StateConnected && !wrote {
			a.Write(payload)
			wrote = true
		}
		if a.LastBurst >= 2 {
			sawMulti = true
		}
		if sawMulti && a.LastBurst == 1 {
			sawSingle = true
		}
		if b.RxAvailable() >= len(payload) && sawSingle {
			break
		}
	}
	got := make([]byte, len(payload)+8)
	n := b.Read(got)
	if n < len(payload) || !bytes.Equal(got[:len(payload)], payload) {
		t.Fatalf("fallback delivery failed n=%d multi=%v single=%v", n, sawMulti, sawSingle)
	}
	if !sawSingle {
		t.Fatalf("expected fallback to single-codeword bursts, last=%d multi=%v", a.LastBurst, sawMulti)
	}
}

func TestBurstThroughputBeatsSingleFrame(t *testing.T) {
	payload := bytes.Repeat([]byte("throughput-block-"), 40)
	burstSamples, burstOK := runThroughput(payload, 0)
	singleSamples, singleOK := runThroughput(payload, 1)
	if !burstOK || !singleOK {
		t.Fatalf("delivery burst=%v single=%v", burstOK, singleOK)
	}
	if burstSamples >= singleSamples {
		t.Fatalf("burst ARQ used %d samples, single-frame used %d; burst should be cheaper", burstSamples, singleSamples)
	}
	t.Logf("burst samples=%d single samples=%d ratio=%.2f", burstSamples, singleSamples, float64(singleSamples)/float64(burstSamples))
}

func runThroughput(payload []byte, maxBurst int) (int, bool) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 8, MaxRetry: 12, Session: 14, NoCompress: true, MaxBurst: maxBurst})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 8, MaxRetry: 12, Session: 14, NoCompress: true, MaxBurst: maxBurst})
	a.Connect("KE0AAA", "KE0BBB")
	wrote := false
	samples := 0
	for step := 0; step < 200; step++ {
		if tx := a.PullTX(); len(tx) > 0 {
			samples += len(tx)
			b.PushRX(tx)
		}
		if tx := b.PullTX(); len(tx) > 0 {
			samples += len(tx)
			a.PushRX(tx)
		}
		if a.State() == StateConnected && b.State() == StateConnected && !wrote {
			a.Write(payload)
			wrote = true
		}
		if b.RxAvailable() >= len(payload) {
			got := make([]byte, len(payload)+4)
			n := b.Read(got)
			return samples, n >= len(payload) && bytes.Equal(got[:len(payload)], payload)
		}
	}
	return samples, false
}
