//go:build cgo

package audio

import (
	"fmt"
	"strings"
	"sync"

	"github.com/e14tech/ionlink/internal/proto"
	"github.com/gen2brain/malgo"
)

// Available reports whether live audio is compiled in.
func Available() bool { return true }

func withContext(fn func(*malgo.AllocatedContext) error) error {
	ctx, err := malgo.InitContext(nil, malgo.ContextConfig{}, func(string) {})
	if err != nil {
		return err
	}
	defer func() {
		_ = ctx.Uninit()
		ctx.Free()
	}()
	return fn(ctx)
}

// List enumerates capture and playback devices.
func List() ([]DeviceInfo, error) {
	var out []DeviceInfo
	err := withContext(func(ctx *malgo.AllocatedContext) error {
		caps, err := ctx.Devices(malgo.Capture)
		if err != nil {
			return err
		}
		plays, err := ctx.Devices(malgo.Playback)
		if err != nil {
			return err
		}
		for _, d := range caps {
			out = append(out, DeviceInfo{ID: d.ID.String(), Name: d.Name(), Capture: true, IsDefault: d.IsDefault != 0})
		}
		for _, d := range plays {
			out = append(out, DeviceInfo{ID: d.ID.String(), Name: d.Name(), Playback: true, IsDefault: d.IsDefault != 0})
		}
		return nil
	})
	return out, err
}

func findDevice(ctx *malgo.AllocatedContext, kind malgo.DeviceType, want string) (*malgo.DeviceID, error) {
	if want == "" || strings.EqualFold(want, "default") {
		return nil, nil
	}
	devs, err := ctx.Devices(kind)
	if err != nil {
		return nil, err
	}
	wantLower := strings.ToLower(want)
	for i := range devs {
		id := devs[i].ID.String()
		name := devs[i].Name()
		if strings.EqualFold(id, want) || strings.Contains(strings.ToLower(name), wantLower) {
			cp := devs[i].ID
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("audio device %q not found", want)
}

type malgoStream struct {
	ctx     *malgo.AllocatedContext
	capDev  *malgo.Device
	playDev *malgo.Device

	mu     sync.Mutex
	rx     []float64
	tx     []float64
	closed bool
}

// Open starts 12 kHz mono capture and playback with a 20–40 ms period.
func Open(cfg Config) (Stream, error) {
	period := clampPeriod(cfg.PeriodMs)
	ctx, err := malgo.InitContext(nil, malgo.ContextConfig{}, func(string) {})
	if err != nil {
		return nil, err
	}
	s := &malgoStream{ctx: ctx}

	inID, err := findDevice(ctx, malgo.Capture, cfg.InDev)
	if err != nil {
		_ = ctx.Uninit()
		ctx.Free()
		return nil, err
	}
	outID, err := findDevice(ctx, malgo.Playback, cfg.OutDev)
	if err != nil {
		_ = ctx.Uninit()
		ctx.Free()
		return nil, err
	}

	capCfg := malgo.DefaultDeviceConfig(malgo.Capture)
	capCfg.Capture.Format = malgo.FormatS16
	capCfg.Capture.Channels = 1
	capCfg.SampleRate = uint32(proto.SampleRate)
	capCfg.PeriodSizeInMilliseconds = uint32(period)
	if inID != nil {
		capCfg.Capture.DeviceID = inID.Pointer()
	}
	playCfg := malgo.DefaultDeviceConfig(malgo.Playback)
	playCfg.Playback.Format = malgo.FormatS16
	playCfg.Playback.Channels = 1
	playCfg.SampleRate = uint32(proto.SampleRate)
	playCfg.PeriodSizeInMilliseconds = uint32(period)
	if outID != nil {
		playCfg.Playback.DeviceID = outID.Pointer()
	}

	capDev, err := malgo.InitDevice(ctx.Context, capCfg, malgo.DeviceCallbacks{
		Data: func(_, in []byte, frames uint32) {
			s.pushCapture(in, frames)
		},
	})
	if err != nil {
		_ = ctx.Uninit()
		ctx.Free()
		return nil, err
	}
	playDev, err := malgo.InitDevice(ctx.Context, playCfg, malgo.DeviceCallbacks{
		Data: func(out, _ []byte, frames uint32) {
			s.pullPlayback(out, frames)
		},
	})
	if err != nil {
		capDev.Uninit()
		_ = ctx.Uninit()
		ctx.Free()
		return nil, err
	}
	s.capDev = capDev
	s.playDev = playDev
	if err := capDev.Start(); err != nil {
		s.Close()
		return nil, err
	}
	if err := playDev.Start(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *malgoStream) pushCapture(in []byte, frames uint32) {
	n := int(frames)
	if n*2 > len(in) {
		n = len(in) / 2
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	for i := 0; i < n; i++ {
		v := int16(uint16(in[2*i]) | uint16(in[2*i+1])<<8)
		s.rx = append(s.rx, float64(v)/32768.0)
	}
	// Bound the capture queue to about 8 seconds so a Gear 0 or control
	// burst plus turnaround is not truncated while the reader is in TX.
	max := proto.SampleRate * 8
	if len(s.rx) > max {
		s.rx = s.rx[len(s.rx)-max:]
	}
}

func (s *malgoStream) pullPlayback(out []byte, frames uint32) {
	n := int(frames)
	if n*2 > len(out) {
		n = len(out) / 2
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := 0; i < n; i++ {
		var sample float64
		if i < len(s.tx) {
			sample = s.tx[i]
		}
		if sample > 1 {
			sample = 1
		}
		if sample < -1 {
			sample = -1
		}
		v := int16(sample * 32767)
		out[2*i] = byte(v)
		out[2*i+1] = byte(v >> 8)
	}
	if len(s.tx) > n {
		s.tx = s.tx[n:]
	} else {
		s.tx = s.tx[:0]
	}
}

func (s *malgoStream) Read(buf []float64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, fmt.Errorf("audio stream closed")
	}
	n := copy(buf, s.rx)
	s.rx = s.rx[n:]
	return n, nil
}

func (s *malgoStream) Write(buf []float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("audio stream closed")
	}
	s.tx = append(s.tx, buf...)
	return nil
}

func (s *malgoStream) PendingPlayback() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.tx)
}

func (s *malgoStream) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	if s.capDev != nil {
		s.capDev.Uninit()
	}
	if s.playDev != nil {
		s.playDev.Uninit()
	}
	if s.ctx != nil {
		_ = s.ctx.Uninit()
		s.ctx.Free()
	}
	return nil
}
