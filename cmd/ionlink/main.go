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
	"github.com/e14tech/ionlink/internal/audio"
	"github.com/e14tech/ionlink/internal/channel"
	"github.com/e14tech/ionlink/internal/dsp"
	"github.com/e14tech/ionlink/internal/host"
	"github.com/e14tech/ionlink/internal/phy"
	"github.com/e14tech/ionlink/internal/proto"
	"github.com/e14tech/ionlink/internal/rig"
	"github.com/e14tech/ionlink/internal/sync"
)

func main() {
	version := flag.Bool("version", false, "print version and license summary, then exit")
	licenses := flag.Bool("licenses", false, "print license summary and full license texts, then exit")
	port := flag.Int("port", proto.DefaultCmdPort, "TCP command port (data port = port+1)")
	call := flag.String("call", "NOCALL", "station callsign")
	bw := flag.Int("bw", 2300, "bandwidth 500 or 2300")
	encodeWAV := flag.String("encode-wav", "", "write a modulated WAV file")
	decodeWAV := flag.String("decode-wav", "", "decode a WAV file")
	gear := flag.Int("gear", 6, "gear for --encode-wav (wire codes 0..10; 0 is gear L; 4 is reserved)")
	payload := flag.String("payload", "IonLink", "payload text for --encode-wav")
	sim := flag.Bool("sim", false, "run the built-in adaptive-gear benchmark")
	simChannel := flag.String("sim-channel", "awgn", "simulator channel: awgn, good, moderate, poor, disturbed")
	useAudio := flag.Bool("audio", true, "open live sound-card audio (default true; --audio=false for headless)")
	listAudio := flag.Bool("list-audio", false, "list capture and playback devices")
	inDev := flag.String("in-dev", "default", "capture device name, id, or default")
	outDev := flag.String("out-dev", "default", "playback device name, id, or default")
	pttMode := flag.String("ptt-mode", "vox", "PTT mode: none, vox, xmlrpc, serial")
	xmlrpcURL := flag.String("xmlrpc-url", "http://127.0.0.1:12345", "XML-RPC rig control URL")
	serialPort := flag.String("serial-port", "", "serial device for RTS/DTR PTT")
	pttLead := flag.Duration("ptt-lead", 80*time.Millisecond, "PTT lead-in before audio")
	pttTail := flag.Duration("ptt-tail", 50*time.Millisecond, "PTT tail after the last played sample")
	replyWait := flag.Duration("reply-wait", 0, "live-audio turnaround wait after a local burst (0 = v0.5 computed)")
	noCompress := flag.Bool("no-compress", false, "disable per-frame zstd compression")
	flag.Parse()

	if *version {
		printVersion(os.Stdout)
		return
	}
	if *licenses {
		printLicenses(os.Stdout)
		return
	}
	if *listAudio {
		devs, err := audio.List()
		if err != nil {
			fmt.Fprintf(os.Stderr, "list-audio: %v\n", err)
			os.Exit(1)
		}
		for _, d := range devs {
			kind := "playback"
			if d.Capture {
				kind = "capture"
			}
			def := ""
			if d.IsDefault {
				def = " default"
			}
			fmt.Printf("%s\t%s\t%s%s\n", kind, d.ID, d.Name, def)
		}
		return
	}
	if *sim {
		runSim(*simChannel)
		return
	}
	if *encodeWAV != "" {
		if !proto.GearActive(*gear) {
			fmt.Fprintf(os.Stderr, "gear must be an active wire code 0..%d (0 is L; 4 is reserved)\n", proto.MaxGear)
			os.Exit(1)
		}
		h := phy.DataHeader{Type: proto.FrameDATA, Session: 1, Seq: 1}
		frame := phy.EncodeDataFrame(*gear, h, []byte(*payload))
		if err := dsp.WriteWAV(*encodeWAV, frame); err != nil {
			fmt.Fprintf(os.Stderr, "encode-wav: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("wrote %s gear %s samples %d papr %.2f dB\n", *encodeWAV, proto.GearLabel(*gear), len(frame), phy.PAPROf(frame))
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

	mode, err := rig.ParseMode(*pttMode)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ptt-mode: %v\n", err)
		os.Exit(1)
	}
	ctrl, err := rig.Open(rig.Config{
		Mode:       mode,
		XMLRPCURL:  *xmlrpcURL,
		SerialPort: *serialPort,
		Lead:       *pttLead,
		Tail:       *pttTail,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "ptt: %v\n", err)
		os.Exit(1)
	}
	defer ctrl.Close()

	eng := arq.New(arq.Config{
		MyCall:     strings.ToUpper(*call),
		Bandwidth:  *bw,
		Listen:     true,
		LeadIn:     0, // PTT lead is applied in runAudio, not padded into PCM
		AudioDrain: 0, // do not double-count trailing silence
		AGCBlank:   time.Duration(proto.PostTXGuardMs) * time.Millisecond,
		NoCompress: *noCompress,
		ReplyWait:  *replyWait,
		LiveTiming: true,
	})
	srv, err := host.Listen(*port, *port+1, eng)
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen: %v\n", err)
		os.Exit(1)
	}
	defer srv.Close()
	srv.Rig = ctrl
	srv.PTTMode = string(mode)
	fmt.Printf("IonLink %s TNC command :%d data :%d call %s bw %d ptt %s\n", proto.Version, *port, *port+1, *call, *bw, mode)

	stopAudio := make(chan struct{})
	audioExplicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "audio" {
			audioExplicit = true
		}
	})
	if *useAudio {
		stream, err := audio.Open(audio.Config{InDev: *inDev, OutDev: *outDev, PeriodMs: audio.DefaultPeriodMs})
		if err != nil {
			// CGO_ENABLED=0 stubs and machines without a usable device stay
			// in headless mode unless the operator explicitly required audio.
			if !audio.Available() || !audioExplicit {
				fmt.Fprintf(os.Stderr, "audio: %v; continuing headless\n", err)
			} else {
				fmt.Fprintf(os.Stderr, "audio: %v\n", err)
				os.Exit(1)
			}
		} else {
			defer stream.Close()
			go runAudio(eng, stream, ctrl, *pttLead, *pttTail, stopAudio)
			fmt.Printf("live audio in=%s out=%s period %d ms\n", *inDev, *outDev, audio.DefaultPeriodMs)
		}
	}

	ch := make(chan os.Signal, 2)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	<-ch
	eng.Close()
	deadline := time.Now().Add(25 * time.Second)
	done := false
	for !done && time.Now().Before(deadline) {
		if !eng.FinalIDPending() {
			done = true
			break
		}
		select {
		case <-ch:
			_ = ctrl.SetPTT(false)
			close(stopAudio)
			return
		default:
			time.Sleep(20 * time.Millisecond)
		}
	}
	if eng.FinalIDPending() {
		fmt.Fprintf(os.Stderr, "final ID not sent; identify by hand\n")
	}
	close(stopAudio)
	_ = ctrl.SetPTT(false)
}

func runAudio(eng *arq.Engine, stream audio.Stream, ctrl rig.Controller, lead, tail time.Duration, stop <-chan struct{}) {
	rx := make([]float64, proto.SampleRate/10)
	keyed := false
	for {
		select {
		case <-stop:
			return
		default:
		}
		n, err := stream.Read(rx)
		if keyed {
			// Half-duplex: discard capture while the local burst is on air.
			n = 0
		}
		if err == nil && n > 0 {
			eng.PushRX(rx[:n])
		}
		// PullTX enforces listen-before-talk, including the replyTX exemption
		// for replies such as CONACK, ACK and NAK.
		if tx := eng.PullTX(); len(tx) > 0 {
			if !keyed {
				if err := ctrl.SetPTT(true); err != nil {
					_ = ctrl.SetPTT(false)
					eng.RadioFault()
					fmt.Fprintf(os.Stderr, "radio fault: identify by hand\n")
					return
				}
				keyed = true
				if lead > 0 {
					time.Sleep(lead)
				}
			}
			if err := stream.Write(tx); err != nil {
				_ = ctrl.SetPTT(false)
				eng.RadioFault()
				fmt.Fprintf(os.Stderr, "radio fault: identify by hand\n")
				return
			}
			// Wait until the last real sample has left the DAC, discarding
			// capture only while local audio is still playing.
			for stream.PendingPlayback() > 0 {
				_, _ = stream.Read(rx)
				time.Sleep(2 * time.Millisecond)
			}
			// Single 40–60 ms echo/AGC guard after the last real sample.
			guard := tail
			if guard < 40*time.Millisecond {
				guard = 40 * time.Millisecond
			}
			if guard > 60*time.Millisecond {
				guard = 60 * time.Millisecond
			}
			deadline := time.Now().Add(guard)
			for time.Now().Before(deadline) {
				_, _ = stream.Read(rx)
				time.Sleep(2 * time.Millisecond)
			}
			_ = ctrl.SetPTT(false)
			keyed = false
			eng.NoteTXDone()
		} else {
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func decodeFile(samples []float64) bool {
	// Slow FSK control frames have no chirp, so try them even when Detect finds none.
	if frames := phy.DecodeFSKCtrl(samples); len(frames) > 0 {
		res := frames[0]
		if res.Short != nil {
			fmt.Printf("CONTROL short type=%d session=%d\n", res.Short.Type, res.Short.Session)
			return true
		}
		if res.Long != nil {
			lf := res.Long
			if lf.Purpose == phy.FSKCtrlPurposeStationID {
				if lf.Kind == phy.FSKCtrlIDKindACKID {
					fmt.Printf("CONTROL long purpose=%d session=%d from=%s kind=%d final=%v inner=%d\n", lf.Purpose, lf.Session, lf.From, lf.Kind, lf.Final, lf.Inner.Type)
				} else {
					fmt.Printf("CONTROL long purpose=%d session=%d from=%s to=%s kind=%d final=%v\n", lf.Purpose, lf.Session, lf.From, lf.To, lf.Kind, lf.Final)
				}
				return true
			}
			fmt.Printf("CONTROL long purpose=%d session=%d from=%s to=%s\n", lf.Purpose, lf.Session, lf.From, lf.To)
			return true
		}
	}
	for _, d := range phy.DetectGearL(samples) {
		res, err := phy.DecodeAtGearL(samples, d)
		if err == nil && !res.Reserved && res.Header.Type == proto.FrameDATA {
			fmt.Printf("DATA gear=%s session=%d seq=%d payload=%q\n", proto.GearLabel(0), res.Header.Session, res.Header.Seq, res.Payload)
			return true
		}
	}
	r := sync.Detect(samples, 0.15)
	if !r.Found {
		fmt.Println("no preamble")
		return false
	}
	aligned := samples[r.Offset:]
	if r.CFOHz > 0.5 || r.CFOHz < -0.5 {
		aligned = sync.ApplyCFOCorrection(aligned, r.CFOHz)
	}
	for _, g := range proto.ActiveGears(2300) {
		if proto.IsGearL(g) {
			continue
		}
		need := phy.FrameSamples(g)
		if len(aligned) < need {
			continue
		}
		dec := phy.DecodeDataFrame(aligned[:need], g, nil)
		if dec.OK {
			fmt.Printf("DATA gear=%s session=%d seq=%d payload=%q\n", proto.GearLabel(g), dec.Header.Session, dec.Header.Seq, dec.Payload)
			return true
		}
	}
	fmt.Println("decode failed")
	return false
}

func runSim(chName string) {
	fmt.Printf("IonLink %s adaptive-gear benchmark\n", proto.Version)
	fmt.Printf("channel: %s\n", chName)

	payload := bytesRepeat([]byte("IonLink benchmark "), 16)
	a := arq.New(arq.Config{MyCall: "KE0AAA", Bandwidth: 2300, Listen: true, StartGear: 7, MaxRetry: 24, Session: 9})
	b := arq.New(arq.Config{MyCall: "KE0BBB", Bandwidth: 2300, Listen: true, StartGear: 7, MaxRetry: 24, Session: 9})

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
			switch strings.ToLower(chName) {
			case "good", "moderate", "poor", "disturbed":
				cfg.ITU = chName
				if !harsh {
					cfg.SNRDb = 22
				}
			default:
				if harsh {
					cfg.QRN = true
					cfg.QSB = true
				}
			}
			return channel.Apply(pcm, cfg)
		})
		samples += n
		if a.State() == arq.StateConnected && b.State() == arq.StateConnected && !wrote {
			a.Write(payload)
			wrote = true
			lastGear = a.Gear()
			fmt.Printf("connected at gear %s\n", proto.GearLabel(lastGear))
		}
		if g := a.Gear(); g != lastGear {
			fmt.Printf("t=%3d gear %s -> %s  snr %.1f dB  harq %d\n", step, proto.GearLabel(lastGear), proto.GearLabel(g), a.SNR(), a.HARQCombines+b.HARQCombines)
			if g < lastGear {
				sawDrop = true
			}
			lastGear = g
		}
		if b.RxAvailable() >= len(payload) && (sawDrop || strings.ToLower(chName) != "awgn") {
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
	fmt.Printf("final gear: %s  snr: %.1f dB\n", proto.GearLabel(a.Gear()), a.SNR())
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
