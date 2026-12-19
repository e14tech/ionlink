//go:build linux

package rig

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

const (
	tiocmGet = 0x5415
	tiocmSet = 0x5418
	tiocmDTR = 0x002
	tiocmRTS = 0x004
)

type serialPTT struct {
	f    *os.File
	mask int
	on   bool
}

func openSerial(path, line string) (Controller, error) {
	if path == "" {
		return nil, fmt.Errorf("serial PTT requires --serial-port")
	}
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	mask := tiocmRTS
	if strings.EqualFold(line, "dtr") {
		mask = tiocmDTR
	}
	s := &serialPTT{f: f, mask: mask}
	_ = s.SetPTT(false)
	return s, nil
}

func (s *serialPTT) Name() string { return "serial" }

func (s *serialPTT) Close() error {
	_ = s.SetPTT(false)
	return s.f.Close()
}

func (s *serialPTT) SetPTT(on bool) error {
	bits, err := s.modemBits()
	if err != nil {
		return err
	}
	if on {
		bits |= s.mask
	} else {
		bits &^= s.mask
	}
	if err := s.setModemBits(bits); err != nil {
		return err
	}
	s.on = on
	return nil
}

func (s *serialPTT) GetPTT() (bool, error) {
	bits, err := s.modemBits()
	if err != nil {
		return s.on, err
	}
	return bits&s.mask != 0, nil
}

func (s *serialPTT) GetVFO() (string, error) {
	return "", fmt.Errorf("serial PTT has no CAT VFO read")
}

func (s *serialPTT) GetMode() (string, error) {
	return "", fmt.Errorf("serial PTT has no CAT mode read")
}

func (s *serialPTT) modemBits() (int, error) {
	var bits int
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, s.f.Fd(), uintptr(tiocmGet), uintptr(unsafe.Pointer(&bits)))
	if errno != 0 {
		return 0, errno
	}
	return bits, nil
}

func (s *serialPTT) setModemBits(bits int) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, s.f.Fd(), uintptr(tiocmSet), uintptr(unsafe.Pointer(&bits)))
	if errno != 0 {
		return errno
	}
	return nil
}
