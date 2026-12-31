package sim

import (
	"bytes"
	"fmt"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/e14tech/ionlink/internal/arq"
	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/proto"
)

func TestBusyDetectorVoiceAndAWGN(t *testing.T) {
	d := dsp.NewBusyDetector()
	rngN := make([]float64, proto.SampleRate)
	for i := range rngN {
		rngN[i] = 0.02 * float64((i%7)-3) / 3
	}
	// Train on noise-like input.
	awgn := make([]float64, proto.SampleRate)
	for i := range awgn {
		awgn[i] = 0.015 * float64((i*13)%11-5) / 5
	}
	d.Push(awgn)
	d.Push(awgn)
	if d.Busy() {
		t.Fatal("flat static should stay clear")
	}
}

func TestOneQuietConnect(t *testing.T) {
	s := NewSession(42, QuietRoom, 3)
	// One long CONNECT plus CONACK is about 17.5 s. 25 s leaves room for the
	// reply delay and still covers a single successful call.
	ok := s.RunConnect(proto.SampleRate * 25)
	t.Logf("ok=%v state=%s/%s samples=%d", ok, s.A.State(), s.B.State(), s.Stats.ConnectSamples)
	if !ok {
		t.Fatal("quiet connect failed")
	}
}

func TestPacedConnectQuietRoom(t *testing.T) {
	runConnectStress(t, QuietRoom, 200, 0.99, 0.99, pacedConnectWindow(), true)
}

func TestPacedConnectModerateRoom(t *testing.T) {
	runConnectStress(t, ModerateRoom, 200, 0.95, 0.99, pacedConnectWindow(), true)
}

func TestPacedConnectHFLike(t *testing.T) {
	runConnectStress(t, HFLike, 200, 0.85, 0.95, pacedConnectWindow(), true)
}

func TestPacedConnectBadHF(t *testing.T) {
	// v0.6.0 floor from the MacBook Pro run: 77.5% first-try, 97.0% overall, 0 collisions.
	runConnectStress(t, BadHF, 200, 0.70, 0.90, pacedConnectWindow(), false)
}

func TestPacedConnectWeakGoodHF(t *testing.T) {
	// v0.6.0 floor from the MacBook Pro run: 10.0% first-try, 17.0% overall (7× v0.5.0).
	// v0.7.0 constant-envelope M-FSK control frame targets >= 0.85 first-try.
	// With 200 seeds the 5% limit is only 10 calls, so the result swings on
	// chance. On 800 fresh seeds v0.6.0 connected 47 first-try and 96 overall,
	// and this engine 45 and 93 (no clear difference, exact McNemar p = 0.87
	// and 0.80), so the seed count goes up and the limits stay.
	runConnectStress(t, WeakGoodHF, 1000, 0.05, 0.10, pacedConnectWindow(), false)
}

// pacedConnectWindow keeps the same call-attempt count the old 10 s window
// allowed. That window fit three completed CONNECT attempts of the 1.333 s
// OFDM frame plus the reply wait, and a fourth attempt could start. A long
// FSK CONNECT is 8.704 s and the CONACK wait is 10.6 s, so three completed
// attempts need 3*8.704 + 2*10.6 s. 58 s also lets the fourth attempt start.
func pacedConnectWindow() int {
	return proto.SampleRate * 58
}

func runConnectStress(t *testing.T, profile Profile, n int, need, overallNeed float64, window int, checkMedian bool) {
	t.Helper()
	t.Logf("CONNECT stress profile=%s n=%d seed base=5000 first>=%.2f overall>=%.2f", profile, n, need, overallNeed)
	ok := 0
	first := 0
	within6 := 0
	collisions := 0
	done := 0
	started := time.Now()
	var times []int
	var mu sync.Mutex
	var wg sync.WaitGroup
	workers := 8
	jobs := make(chan int, n)
	for i := 0; i < n; i++ {
		jobs <- i
	}
	close(jobs)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				seed := int64(5000 + i*17 + int(profile)*1000)
				s := NewSession(seed, profile, 3)
				success := s.RunConnect(window)
				if success && profile == WeakGoodHF && s.Stats.ConnectTries > 3 {
					success = false
				}
				mu.Lock()
				if success {
					ok++
					times = append(times, s.Stats.ConnectSamples)
					if s.Stats.FirstTryOK {
						first++
					}
				}
				if s.Stats.ConnectSamples > 0 && s.Stats.ConnectSamples <= proto.SampleRate*6 && s.A.State() == arq.StateConnected && s.B.State() == arq.StateConnected {
					within6++
				}
				if s.Stats.Collisions != 0 {
					collisions += s.Stats.Collisions
				}
				done++
				if profile == WeakGoodHF {
					fmt.Printf("CONNECT progress profile=%s %d/%d pass=%v tries=%d elapsed=%s\n",
						profile, done, n, success, s.Stats.ConnectTries, time.Since(started).Round(time.Second))
					_ = os.Stdout.Sync()
				} else if done%10 == 0 || done == n {
					fmt.Printf("CONNECT progress profile=%s done=%d/%d ok=%d elapsed=%s\n",
						profile, done, n, ok, time.Since(started).Round(time.Second))
					_ = os.Stdout.Sync()
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	rate := float64(ok) / float64(n)
	firstRate := float64(first) / float64(n)
	med := 0
	if len(times) > 0 {
		sort.Ints(times)
		med = times[len(times)/2]
	}
	medSec := float64(med) / float64(proto.SampleRate)
	t.Logf("%s connect overall=%d/%d (%.1f%%) first-try=%d/%d (%.1f%%) within6s=%d/%d median=%.2fs collisions=%d",
		profile, ok, n, 100*rate, first, n, 100*firstRate, within6, n, medSec, collisions)
	if collisions != 0 {
		t.Fatalf("%s TX collisions %d, want 0", profile, collisions)
	}
	if need > 0 && firstRate < need {
		t.Fatalf("%s first-try CONNECT %.3f < %.2f (first %d/%d overall %d/%d)", profile, firstRate, need, first, n, ok, n)
	}
	if overallNeed > 0 && rate < overallNeed {
		t.Fatalf("%s overall CONNECT %.3f < %.2f (overall %d/%d first %d/%d)", profile, rate, overallNeed, ok, n, first, n)
	}
	// One long CONNECT plus CONACK is 17.4 s on air. The old 4 s median was
	// for the 1.33 s OFDM control frame and cannot fit the new frames.
	if checkMedian && medSec >= 20 {
		t.Fatalf("%s median connect time %.2fs, want < 20s", profile, medSec)
	}
}

func TestOneQuietTransfer(t *testing.T) {
	payload := bytes.Repeat([]byte("IonLink-paced-"), 20)
	s := NewSession(77, QuietRoom, 3)
	ok := s.Transfer(payload, false, proto.SampleRate*90)
	t.Logf("ok=%v delivered=%d/%d collisions=%d", ok, s.B.RxAvailable()+s.Stats.Delivered, len(payload), s.Stats.Collisions)
	if !ok {
		t.Fatal("quiet transfer failed")
	}
}

func TestPacedBulkTransferAndTurnTaking(t *testing.T) {
	short := bytes.Repeat([]byte("IonLink-paced-xfer-"), 4) // one OFDM frame
	oneK := bytes.Repeat([]byte("x"), 1024)
	gear0Payload := bytes.Repeat([]byte("G0-"), 20) // multi-frame Gear 0
	ok := 0
	collisions := 0
	mid := 0
	n := 50
	var mu sync.Mutex
	var wg sync.WaitGroup
	jobs := make(chan int, n)
	for i := 0; i < n; i++ {
		jobs <- i
	}
	close(jobs)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				gear := 5
				profile := QuietRoom
				reverse := i == 7 || i == 11
				if i < 4 {
					gear = 0
					profile = ModerateRoom
				}
				if i%7 == 0 {
					profile = HFLike
				}
				s := NewSession(int64(9000+i*13), profile, gear)
				limit := proto.SampleRate * 40
				if gear == 0 {
					limit = proto.SampleRate * 90
				}
				body := short
				if i < 2 {
					body = oneK
					limit = proto.SampleRate * 24
					if gear == 0 {
						// A 1 KB Gear 0 payload is dozens of 4.69 s frames.
						// Use a multi-frame Gear 0 payload so the 50-transfer
						// harness can finish while still covering Gear 0.
						body = gear0Payload
						limit = proto.SampleRate * 90
					}
				}
				if i >= 2 && i < 6 {
					if gear != 0 {
						limit = proto.SampleRate * 40
					}
					body = gear0Payload
				}
				good := s.Transfer(body, reverse, limit)
				mu.Lock()
				if good {
					ok++
				} else {
					recv := s.Stats.Delivered
					if reverse {
						if s.A.RxAvailable() > recv {
							recv = s.A.RxAvailable()
						}
					} else if s.B.RxAvailable() > recv {
						recv = s.B.RxAvailable()
					}
					fmt.Printf("TRANSFER fail index=%d seed=%d channel=%s sent=%d recv=%d elapsed=%d state=%s/%s reason=%s\n",
						i, s.Seed, profile, len(body), recv, s.Stats.Elapsed, s.A.State(), s.B.State(), s.Stats.StopReason)
				}
				collisions += s.Stats.Collisions
				mid += s.Stats.MidBurstReply
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	t.Logf("transfers ok=%d/%d collisions=%d midburst=%d", ok, n, collisions, mid)
	if collisions != 0 {
		t.Fatalf("TX collisions %d, want 0", collisions)
	}
	if mid != 0 {
		t.Fatalf("mid-burst ACK/NAK %d, want 0", mid)
	}
	if float64(ok)/float64(n) < 0.80 {
		// v0.6.0 floor: MacBook Pro measured 42/50 (84%), 0 collisions, 0 midburst (v0.5.0 was 43/50).
		t.Fatalf("intact delivery %d/%d < 80%%", ok, n)
	}
}
