package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/e14tech/ionlink/internal/arq"
	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/host"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/sync"
)

func main() {
	version := flag.Bool("version", false, "print version and exit")
	port := flag.Int("port", proto.DefaultCmdPort, "TCP command port (data port = port+1)")
	call := flag.String("call", "NOCALL", "station callsign")
	bw := flag.Int("bw", 2300, "bandwidth 500 or 2300")
	encodeWAV := flag.String("encode-wav", "", "write a modulated WAV file")
	decodeWAV := flag.String("decode-wav", "", "decode a WAV file")
	gear := flag.Int("gear", 4, "gear for --encode-wav (0..7)")
	payload := flag.String("payload", "IonLink", "payload text for --encode-wav")
	sim := flag.Bool("sim", false, "run the built-in adaptive-gear benchmark")
	flag.Parse()

	if *version {
		fmt.Printf("IonLink %s\n", proto.Version)
		return
	}
	if *sim {
		runSim()
		return
	}
	if *encodeWAV != "" {
		h := phy.DataHeader{Type: proto.FrameDATA, Session: 1, Seq: 1}
		frame := phy.EncodeDataFrame(*gear, h, []byte(*payload))
		if err := dsp.WriteWAV(*encodeWAV, frame); err != nil {
			fmt.Fprintf(os.Stderr, "encode-wav: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("wrote %s gear %d samples %d papr %.2f dB\n", *encodeWAV, *gear, len(frame), phy.PAPROf(frame))
		return
	}
	if *decodeWAV != "" {
		samples, sr, err := dsp.ReadWAV(*decodeWAV)
		if err != nil {
			fmt.Fprintf(os.Stderr, "decode-wav: %v\n", err)
			os.Exit(1)
		}
		if sr != proto.SampleRate {
			fmt.Fprintf(os.Stderr, "decode-wav: sample rate %d, want %d\n", sr, proto.SampleRate)
			os.Exit(1)
		}
		if !decodeFile(samples) {
			os.Exit(2)
		}
		return
	}

	eng := arq.New(arq.Config{MyCall: strings.ToUpper(*call), Bandwidth: *bw, Listen: true})
	srv, err := host.Listen(*port, *port+1, eng)
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen: %v\n", err)
		os.Exit(1)
	}
	defer srv.Close()
	fmt.Printf("IonLink %s TNC command :%d data :%d call %s bw %d\n", proto.Version, *port, *port+1, *call, *bw)

	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	<-ch
}

func decodeFile(samples []float64) bool {
	r := sync.Detect(samples, 0.15)
	if !r.Found {
		fmt.Println("no preamble")
		return false
	}
	aligned := samples[r.Offset:]
	if r.CFOHz > 0.5 || r.CFOHz < -0.5 {
		aligned = sync.ApplyCFOCorrection(aligned, r.CFOHz)
	}
	if cf, ok := phy.DecodeControl(aligned); ok {
		fmt.Printf("CONTROL type=0x%02x session=%d seq=%d snr=%d gear=%d\n", cf.Type, cf.Session, cf.Seq, cf.SNR, cf.Gear)
		return true
	}
	for g := 0; g <= 7; g++ {
		need := phy.FrameSamples(g)
		if len(aligned) < need {
			continue
		}
		dec := phy.DecodeDataFrame(aligned[:need], g, nil)
		if dec.OK {
			fmt.Printf("DATA gear=%d session=%d seq=%d payload=%q\n", g, dec.Header.Session, dec.Header.Seq, dec.Payload)
			return true
		}
	}
	fmt.Println("decode failed")
	return false
}

func runSim() {
	fmt.Printf("IonLink %s adaptive-gear benchmark\n", proto.Version)
	fmt.Println("channel: AWGN + QRN impulse bursts + QSB fading")

	payload := bytesRepeat([]byte("IonLink benchmark "), 16)
	a := arq.New(arq.Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 5, MaxRetry: 24, Session: 9})
	b := arq.New(arq.Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 5, MaxRetry: 24, Session: 9})

	a.Connect("KE0AAA", "KE0BBB")
	seed := int64(1)
	start := time.Now()
	wrote := false
	sawDrop := false
	lastGear := a.Gear()
	samples := 0

	for step := 0; step < 500; step++ {
		snr := 16.0
		harsh := wrote && !sawDrop
		if harsh {
			snr = 7
		}
		n := exchangeCount(a, b, func(pcm []float64) []float64 {
			seed++
			cfg := channel.Config{SNRDb: snr, Seed: seed, Doppler: 0.4}
			if harsh {
				cfg.QRN = true
				cfg.QSB = true
			}
			return channel.Apply(pcm, cfg)
		})
		samples += n
		if a.State() == arq.StateConnected && b.State() == arq.StateConnected && !wrote {
			a.Write(payload)
			wrote = true
			lastGear = a.Gear()
			fmt.Printf("connected at gear %d\n", lastGear)
		}
		if g := a.Gear(); g != lastGear {
			fmt.Printf("t=%3d gear %d -> %d  snr %.1f dB  harq %d\n", step, lastGear, g, a.SNR(), a.HARQCombines+b.HARQCombines)
			if g < lastGear {
				sawDrop = true
			}
			lastGear = g
		}
		if b.RxAvailable() >= len(payload) && sawDrop {
			break
		}
	}

	got := make([]byte, len(payload)+16)
	n := b.Read(got)
	elapsed := time.Since(start).Seconds()
	ok := n >= len(payload) && string(got[:len(payload)]) == string(payload)
	air := float64(samples) / float64(proto.SampleRate)
	bps := 0.0
	if air > 0 {
		bps = float64(n*8) / air
	}
	fmt.Printf("HARQ combines: %d\n", a.HARQCombines+b.HARQCombines)
	fmt.Printf("final gear: %d  snr: %.1f dB\n", a.Gear(), a.SNR())
	fmt.Printf("received %d bytes  match=%v\n", n, ok)
	fmt.Printf("on-air samples: %d  duration: %.2f s  net: %.0f bps\n", samples, air, bps)
	fmt.Printf("wall time: %.2f s\n", elapsed)
	if !ok {
		fmt.Println("benchmark: payload mismatch or incomplete")
		os.Exit(1)
	}
	fmt.Println("benchmark: payload delivered intact")
}

func bytesRepeat(b []byte, n int) []byte {
	out := make([]byte, 0, len(b)*n)
	for i := 0; i < n; i++ {
		out = append(out, b...)
	}
	return out
}

func exchangeCount(a, b *arq.Engine, impair func([]float64) []float64) int {
	n := 0
	if tx := a.PullTX(); len(tx) > 0 {
		b.PushRX(impair(tx))
		n += len(tx)
	}
	if tx := b.PullTX(); len(tx) > 0 {
		a.PushRX(impair(tx))
		n += len(tx)
	}
	return n
}
