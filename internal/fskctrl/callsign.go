package fskctrl

import (
	"fmt"
	"strings"
	"unicode"
)

const callAlphabet = " ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

var p37_6 = pow37_6()

func alphabetIndex(c byte) int {
	switch {
	case c == ' ':
		return 0
	case c >= 'A' && c <= 'Z':
		return int(c-'A') + 1
	case c >= '0' && c <= '9':
		return int(c-'0') + 27
	default:
		return -1
	}
}

func isBaseChar(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// PackCallsign encodes a station callsign into 41 bits. CQ is not accepted;
// use PackTo for the destination field.
func PackCallsign(s string) (uint64, error) {
	raw, err := packCallsign(s, false)
	return raw, err
}

// PackTo encodes a destination: a callsign or the special value CQ.
func PackTo(s string) (uint64, error) {
	return packCallsign(s, true)
}

func packCallsign(s string, allowCQ bool) (uint64, error) {
	if s == "" {
		return 0, fmt.Errorf("empty callsign")
	}
	for _, r := range s {
		if r > unicode.MaxASCII {
			return 0, fmt.Errorf("invalid callsign %q", s)
		}
	}
	up := strings.ToUpper(s)
	if strings.HasPrefix(up, " ") {
		return 0, fmt.Errorf("leading space in callsign")
	}
	up = strings.TrimRight(up, " ")
	if up == "" {
		return 0, fmt.Errorf("empty callsign")
	}
	if strings.Contains(up, " ") {
		return 0, fmt.Errorf("internal space in callsign")
	}
	if up == "CQ" {
		if allowCQ {
			return CQRaw, nil
		}
		return 0, fmt.Errorf("CQ is not a station callsign")
	}

	base, suffix, err := splitCallsign(up)
	if err != nil {
		return 0, err
	}
	if len(base) < 1 || len(base) > 6 {
		return 0, fmt.Errorf("callsign base %q must be 1-6 characters", base)
	}
	for i := 0; i < len(base); i++ {
		if !isBaseChar(base[i]) {
			return 0, fmt.Errorf("invalid base character in %q", s)
		}
	}
	code, err := suffixCode(suffix)
	if err != nil {
		return 0, err
	}
	padded := base
	for len(padded) < 6 {
		padded += " "
	}
	var baseVal uint64
	for i := 0; i < 6; i++ {
		idx := alphabetIndex(padded[i])
		if idx < 0 {
			return 0, fmt.Errorf("invalid callsign %q", s)
		}
		baseVal = baseVal*37 + uint64(idx)
	}
	return uint64(code)*p37_6 + baseVal, nil
}

func splitCallsign(up string) (base, suffix string, err error) {
	switch {
	case strings.HasSuffix(up, "/MM"):
		return up[:len(up)-3], "/MM", nil
	case strings.HasSuffix(up, "/AM"):
		return up[:len(up)-3], "/AM", nil
	case strings.HasSuffix(up, "/QRP"):
		return up[:len(up)-4], "/QRP", nil
	}
	if i := strings.LastIndexByte(up, '/'); i >= 0 {
		if i == 0 || i != len(up)-2 {
			return "", "", fmt.Errorf("unsupported callsign suffix in %q", up)
		}
		return up[:i], up[i:], nil
	}
	if i := strings.LastIndexByte(up, '-'); i >= 0 {
		if i == 0 || i == len(up)-1 {
			return "", "", fmt.Errorf("unsupported callsign suffix in %q", up)
		}
		return up[:i], up[i:], nil
	}
	return up, "", nil
}

func suffixCode(suffix string) (int, error) {
	if suffix == "" {
		return 0, nil
	}
	switch suffix {
	case "/MM":
		return 52, nil
	case "/AM":
		return 53, nil
	case "/QRP":
		return 54, nil
	}
	if len(suffix) == 2 && suffix[0] == '/' {
		c := suffix[1]
		if c >= '0' && c <= '9' {
			return 16 + int(c-'0'), nil
		}
		if c >= 'A' && c <= 'Z' {
			return 26 + int(c-'A'), nil
		}
		return 0, fmt.Errorf("unsupported callsign suffix %q", suffix)
	}
	if len(suffix) >= 2 && suffix[0] == '-' {
		n := 0
		for i := 1; i < len(suffix); i++ {
			if suffix[i] < '0' || suffix[i] > '9' {
				return 0, fmt.Errorf("unsupported callsign suffix %q", suffix)
			}
			n = n*10 + int(suffix[i]-'0')
			if n > 15 {
				return 0, fmt.Errorf("unsupported callsign suffix %q", suffix)
			}
		}
		if n < 1 || n > 15 {
			return 0, fmt.Errorf("unsupported callsign suffix %q", suffix)
		}
		// Reject non-canonical forms such as -07.
		if suffix != fmt.Sprintf("-%d", n) {
			return 0, fmt.Errorf("unsupported callsign suffix %q", suffix)
		}
		return n, nil
	}
	return 0, fmt.Errorf("unsupported callsign suffix %q", suffix)
}

// UnpackCallsign decodes a 41-bit callsign value. CQ is returned as "CQ".
func UnpackCallsign(raw uint64) (string, error) {
	if raw == CQRaw {
		return "CQ", nil
	}
	if raw == 0 || raw >= 512*p37_6 {
		return "", fmt.Errorf("reserved callsign value 0x%X", raw)
	}
	if raw > CQRaw {
		return "", fmt.Errorf("callsign value exceeds 41 bits")
	}
	suf := int(raw / p37_6)
	baseVal := raw % p37_6
	if suf > 54 {
		return "", fmt.Errorf("reserved suffix code %d", suf)
	}
	var chars [6]byte
	for i := 5; i >= 0; i-- {
		idx := int(baseVal % 37)
		baseVal /= 37
		chars[i] = callAlphabet[idx]
	}
	base := strings.TrimRight(string(chars[:]), " ")
	if base == "" {
		return "", fmt.Errorf("empty callsign base")
	}
	// Interior spaces are not produced by a well-formed encode, but reject them.
	if strings.Contains(strings.TrimRight(string(chars[:]), " "), " ") {
		return "", fmt.Errorf("invalid callsign padding")
	}
	sufStr, err := suffixString(suf)
	if err != nil {
		return "", err
	}
	return base + sufStr, nil
}

func suffixString(code int) (string, error) {
	switch {
	case code == 0:
		return "", nil
	case code >= 1 && code <= 15:
		return fmt.Sprintf("-%d", code), nil
	case code >= 16 && code <= 25:
		return fmt.Sprintf("/%c", '0'+byte(code-16)), nil
	case code >= 26 && code <= 51:
		return fmt.Sprintf("/%c", 'A'+byte(code-26)), nil
	case code == 52:
		return "/MM", nil
	case code == 53:
		return "/AM", nil
	case code == 54:
		return "/QRP", nil
	default:
		return "", fmt.Errorf("reserved suffix code %d", code)
	}
}
