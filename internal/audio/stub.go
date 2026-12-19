//go:build !cgo

package audio

// Available reports whether live audio is compiled in.
func Available() bool { return false }

// List returns an error when the malgo backend is not compiled in.
func List() ([]DeviceInfo, error) {
	return nil, ErrUnavailable
}

// Open fails on the pure-Go stub.
func Open(cfg Config) (Stream, error) {
	_ = clampPeriod(cfg.PeriodMs)
	return nil, ErrUnavailable
}
