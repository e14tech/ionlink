//go:build !linux

package rig

import "fmt"

func openSerial(path, line string) (Controller, error) {
	_, _ = path, line
	return nil, fmt.Errorf("serial RTS/DTR PTT is implemented on Linux")
}
