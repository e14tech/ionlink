// Package rig provides PTT and basic CAT control for IonLink.
// Modes: xmlrpc (flrig-compatible), serial RTS/DTR, vox, and none.
package rig

import (
	"fmt"
	"strings"
	"time"
)

// Mode selects the PTT backend.
type Mode string

const (
	ModeNone   Mode = "none"
	ModeVOX    Mode = "vox"
	ModeXMLRPC Mode = "xmlrpc"
	ModeSerial Mode = "serial"
)

// ParseMode normalises a CLI or TNC mode string.
func ParseMode(s string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "none", "off":
		return ModeNone, nil
	case "vox":
		return ModeVOX, nil
	case "xmlrpc", "flrig", "rigctl":
		return ModeXMLRPC, nil
	case "serial", "rts", "dtr", "com":
		return ModeSerial, nil
	default:
		return "", fmt.Errorf("unknown PTT mode %q", s)
	}
}

// Config selects the controller.
type Config struct {
	Mode       Mode
	XMLRPCURL  string
	SerialPort string
	SerialLine string // rts or dtr
	Lead       time.Duration
	Tail       time.Duration
}

// Controller keys the radio and optionally reads CAT state.
type Controller interface {
	SetPTT(on bool) error
	GetPTT() (bool, error)
	GetVFO() (string, error)
	GetMode() (string, error)
	Close() error
	Name() string
}

// Open builds a controller for cfg. VOX and none never touch hardware.
func Open(cfg Config) (Controller, error) {
	if cfg.XMLRPCURL == "" {
		cfg.XMLRPCURL = "http://127.0.0.1:12345"
	}
	if cfg.SerialLine == "" {
		cfg.SerialLine = "rts"
	}
	switch cfg.Mode {
	case ModeXMLRPC:
		return newXMLRPC(cfg.XMLRPCURL), nil
	case ModeSerial:
		return openSerial(cfg.SerialPort, cfg.SerialLine)
	default:
		return nopController{name: string(cfg.Mode)}, nil
	}
}

type nopController struct {
	name string
	on   bool
}

func (n nopController) SetPTT(on bool) error  { n.on = on; return nil }
func (n nopController) GetPTT() (bool, error) { return n.on, nil }
func (n nopController) GetVFO() (string, error) {
	return "", fmt.Errorf("CAT not available in %s mode", n.name)
}
func (n nopController) GetMode() (string, error) {
	return "", fmt.Errorf("CAT not available in %s mode", n.name)
}
func (n nopController) Close() error { return nil }
func (n nopController) Name() string {
	if n.name == "" {
		return "none"
	}
	return n.name
}
