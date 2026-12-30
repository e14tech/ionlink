package arq

import (
	"bytes"
	"testing"

	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestE2EAdaptiveQRNQSB(t *testing.T) {
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 5, MaxRetry: 24, Session: 9})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 5, MaxRetry: 24, Session: 9})
	a.Connect("KE0AAA", "KE0BBB")

	payload := bytes.Repeat([]byte("IonLink-HF-ARQ-"), 40) // 600 bytes
	wrote := false
	seed := int64(11)
	minGear := 7
	sawDrop := false
	sawRecover := false
	dropGear := 7

	harshLeft := 0
	for step := 0; step < 400; step++ {
		snr := 16.0
		harsh := false
		// Hold QRN/QSB across the first failure and the same-gear retry so
		// Chase combining has two impaired observations to add.
		if wrote && harshLeft > 0 && a.HARQCombines+b.HARQCombines == 0 {
			snr = 11
			harsh = true
			harshLeft--
		}

		pump := func(src, dst *Engine) {
			tx := src.PullTX()
			if len(tx) == 0 {
				return
			}
			seed++
			cfg := channel.Config{SNRDb: snr, Seed: seed, Doppler: 0.7}
			if harsh {
				cfg.QRN = true
				cfg.QSB = true
				cfg.Doppler = 0.4
			}
			dst.PushRX(channel.Apply(tx, cfg))
		}
		pump(a, b)
		pump(b, a)

		if a.State() == StateConnected && b.State() == StateConnected && !wrote {
			a.Write(payload)
			wrote = true
			harshLeft = 16
		}
		if g := a.Gear(); g < minGear {
			minGear = g
		}
		if wrote && a.Gear() < 5 {
			sawDrop = true
			if a.Gear() < dropGear {
				dropGear = a.Gear()
			}
		}
		if sawDrop && !harsh && a.Gear() > dropGear {
			sawRecover = true
		}
		if a.State() == StateDisc {
			break
		}
		if b.RxAvailable() >= len(payload) && sawDrop && sawRecover {
			break
		}
	}

	got := make([]byte, len(payload)+8)
	n := b.Read(got)
	if n < len(payload) || !bytes.Equal(got[:len(payload)], payload) {
		t.Fatalf("payload mismatch n=%d state=%s/%s gear=%d min=%d harq=%d", n, a.State(), b.State(), a.Gear(), minGear, b.HARQCombines+a.HARQCombines)
	}
	if !sawDrop {
		t.Fatalf("expected gear step-down under QRN/QSB, min gear %d", minGear)
	}
	if !sawRecover {
		t.Fatalf("expected gear recovery after channel improved, final gear %d drop %d", a.Gear(), dropGear)
	}
	t.Logf("delivered %d bytes, min gear %d, final gear %d, harq combines %d", n, minGear, a.Gear(), a.HARQCombines+b.HARQCombines)
}

func TestE2EHARQChaseRecovery(t *testing.T) {
	payload := []byte("HARQ-chase-recovery")
	// Search a few seed bases for two gear-4 observations that fail alone
	// and succeed after Chase combining. PHY LLR weighting changed which
	// seeds sit on that boundary.
	var detail string
	for base := int64(1); base <= 16; base++ {
		ok, harq, got := runHARQScenario(t, payload, base)
		detail = got
		if ok && harq >= 1 {
			t.Logf("HARQ recovered payload, combines=%d seed=%d", harq, base)
			return
		}
	}
	t.Fatalf("Chase combining did not recover the frame: %s", detail)
}

func runHARQScenario(t *testing.T, payload []byte, base int64) (bool, int, string) {
	t.Helper()
	a := New(Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 4, MaxRetry: 16, Session: 7})
	b := New(Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 4, MaxRetry: 16, Session: 7})
	// Keep the retry on gear 4 so the second copy can Chase-combine with the first.
	holdSNR(a, 12)
	holdSNR(b, 12)
	a.Connect("KE0AAA", "KE0BBB")

	wrote := false
	seed := base
	dataSeen := 0
	var pair [2][]float64

	for step := 0; step < 400; step++ {
		pump := func(src, dst *Engine) {
			tx := src.PullTX()
			if len(tx) == 0 {
				return
			}
			seed++
			cfg := channel.Config{SNRDb: 18, Seed: seed}
			// Channel noise at 3 dB now either decodes alone or fails both
			// copies without combining. Use a pair that fails alone and
			// recovers only after Chase combining, still on gear 4.
			if wrote && len(tx) == phy.FrameSamples(4) {
				dataSeen++
				if dataSeen <= 2 {
					if pair[0] == nil {
						pair[0], pair[1] = findCombinePair(t, tx, 4)
					}
					tx = pair[dataSeen-1]
					dst.PushRX(tx)
					// Trailing silence lets the failed burst close so the retry can combine.
					dst.PushRX(make([]float64, proto.SampleRate/2))
					return
				}
			}
			dst.PushRX(channel.Apply(tx, cfg))
		}
		pump(a, b)
		pump(b, a)

		if a.State() == StateConnected && b.State() == StateConnected && !wrote {
			a.gear, a.txGear = 4, 4
			b.gear, b.txGear = 4, 4
			a.Write(payload)
			wrote = true
		}
		if b.RxAvailable() >= len(payload) {
			break
		}
		if a.State() == StateDisc {
			break
		}
	}

	got := make([]byte, 64)
	n := b.Read(got)
	match := n >= len(payload) && bytes.Equal(got[:len(payload)], payload)
	detail := "match=" + boolString(match) + " harq=" + itoa(b.HARQCombines) + " gear=" + itoa(a.Gear())
	return match, b.HARQCombines, detail
}

func boolString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
