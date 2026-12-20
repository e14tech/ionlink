// Package audio provides live sound-card I/O for IonLink.
// The malgo backend is compiled only when CGO is enabled. CGO_ENABLED=0
// builds use the stub so headless CI and pure-Go tests still compile.
package audio

import "errors"

// PeriodMs is the target device period. Values are clamped to 20–40 ms.
const (
	MinPeriodMs     = 20
	MaxPeriodMs     = 40
	DefaultPeriodMs = 30
)

// ErrUnavailable is returned by the CGO_ENABLED=0 stub.
var ErrUnavailable = errors.New("live audio requires CGO and a working sound card (build without CGO_ENABLED=0)")

// DeviceInfo describes one capture or playback endpoint.
type DeviceInfo struct {
	ID        string
	Name      string
	Capture   bool
	Playback  bool
	IsDefault bool
}

// Config selects devices and period.
type Config struct {
	InDev    string
	OutDev   string
	PeriodMs int
}

func clampPeriod(ms int) int {
	if ms <= 0 {
		return DefaultPeriodMs
	}
	if ms < MinPeriodMs {
		return MinPeriodMs
	}
	if ms > MaxPeriodMs {
		return MaxPeriodMs
	}
	return ms
}

// Stream is a started full-duplex (or paired) 12 kHz PCM path.
type Stream interface {
	Read(buf []float64) (int, error)
	Write(buf []float64) error
	Close() error
	// PendingPlayback is the number of samples queued but not yet played.
	PendingPlayback() int
}
