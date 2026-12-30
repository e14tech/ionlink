package fskctrl

import "fmt"

// Short types.
const (
	ShortACK     = 2
	ShortNAK     = 3
	ShortDISC    = 5
	ShortOVER    = 7
	ShortBREAK   = 8
	ShortACKOVER = 9
	ShortSTATUS  = 11
)

// Long purposes.
const (
	PurposeCall      = 0
	PurposeAnswer    = 1
	PurposeRefusal   = 2
	PurposeStationID = 3
)

// Station ID kinds.
const (
	IDKindStandalone = 0
	IDKindACKID      = 1
)

// ShortFrame is a 34-bit slow short control payload.
type ShortFrame struct {
	Type     int
	Session  int
	Reserved bool // set on unpack for reserved types and type 5
	APP      bool
	SACK     int
	NextExp  int
	Gear     int
	Length   int
	Turn     int
	SNRCode  int
	SNRDB    int
}

// AckIDInner is the 41-bit payload carried in "to" when purpose=3 and kind=1.
type AckIDInner struct {
	Type     int
	APP      bool
	SACK     int
	NextExp  int
	Gear     int
	Length   int
	Turn     int
	SNRCode  int
	SNRDB    int
	Echo     bool
	Spare    int
	Reserved bool
}

// LongFrame is a 104-bit slow long control payload.
type LongFrame struct {
	Version      int
	Purpose      int
	Session      int
	To           string
	From         string
	ToRaw        uint64
	FromRaw      uint64
	Bandwidth    int
	FeatureLevel int
	TestOnly     bool
	AgreedLevel  int
	FirstGear    int
	Reason       int
	Kind         int
	Final        bool
	Inner        AckIDInner
	Reserved     bool
}

func shortTypeReserved(t int) bool {
	switch t {
	case ShortACK, ShortNAK, ShortOVER, ShortBREAK, ShortACKOVER, ShortSTATUS:
		return false
	default:
		return true
	}
}

func ackLike(t int) bool {
	return t == ShortACK || t == ShortNAK || t == ShortBREAK
}

func turnLike(t int) bool {
	return t == ShortOVER || t == ShortACKOVER || t == ShortSTATUS
}

// PackShort packs a short-frame payload into 34 MSB-first bits.
func PackShort(f ShortFrame) ([]byte, error) {
	if err := checkWidth("type", f.Type, 4); err != nil {
		return nil, err
	}
	if shortTypeReserved(f.Type) {
		return nil, fmt.Errorf("short type %d is reserved", f.Type)
	}
	if err := checkWidth("session", f.Session, 8); err != nil {
		return nil, err
	}
	bits := make([]byte, ShortPayloadBits)
	putBits(bits, 0, f.Type, 4)
	putBits(bits, 4, f.Session, 8)
	switch {
	case ackLike(f.Type):
		if f.APP {
			bits[12] = 1
		}
		if err := checkWidth("SACK", f.SACK, 7); err != nil {
			return nil, err
		}
		if err := checkWidth("next_exp", f.NextExp, 8); err != nil {
			return nil, err
		}
		if err := checkWidth("gear", f.Gear, 4); err != nil {
			return nil, err
		}
		if err := checkWidth("length_code", f.Length, 2); err != nil {
			return nil, err
		}
		putBits(bits, 13, f.SACK, 7)
		putBits(bits, 20, f.NextExp, 8)
		putBits(bits, 28, f.Gear, 4)
		putBits(bits, 32, f.Length, 2)
	case turnLike(f.Type):
		if err := checkWidth("turn", f.Turn, 8); err != nil {
			return nil, err
		}
		code := f.SNRCode
		if err := checkWidth("SNR code", code, 6); err != nil {
			return nil, err
		}
		if err := checkWidth("gear", f.Gear, 4); err != nil {
			return nil, err
		}
		putBits(bits, 12, f.Turn, 8)
		putBits(bits, 20, code, 6)
		// bits 26..27 zero
		putBits(bits, 28, f.Gear, 4)
		// bits 32..33 reserved zero
	}
	return bits, nil
}

// UnpackShort unpacks a 34-bit short payload. Reserved types, including type 5,
// are reported with Reserved set and a nil error.
func UnpackShort(bits []byte) (ShortFrame, error) {
	if len(bits) != ShortPayloadBits {
		return ShortFrame{}, fmt.Errorf("short payload length %d, want %d", len(bits), ShortPayloadBits)
	}
	f := ShortFrame{
		Type:    getBits(bits, 0, 4),
		Session: getBits(bits, 4, 8),
	}
	if shortTypeReserved(f.Type) {
		f.Reserved = true
		return f, nil
	}
	switch {
	case ackLike(f.Type):
		f.APP = bits[12]&1 != 0
		f.SACK = getBits(bits, 13, 7)
		f.NextExp = getBits(bits, 20, 8)
		f.Gear = getBits(bits, 28, 4)
		f.Length = getBits(bits, 32, 2)
	case turnLike(f.Type):
		f.Turn = getBits(bits, 12, 8)
		f.SNRCode = getBits(bits, 20, 6)
		f.SNRDB = SNRDBFromCode(f.SNRCode)
		f.Gear = getBits(bits, 28, 4)
	}
	return f, nil
}

func packInner(in AckIDInner) (uint64, error) {
	if err := checkWidth("inner type", in.Type, 4); err != nil {
		return 0, err
	}
	bits := make([]byte, CallsignBits)
	putBits(bits, 0, in.Type, 4)
	switch {
	case ackLike(in.Type):
		if in.APP {
			bits[4] = 1
		}
		if err := checkWidth("SACK", in.SACK, 7); err != nil {
			return 0, err
		}
		if err := checkWidth("next_exp", in.NextExp, 8); err != nil {
			return 0, err
		}
		if err := checkWidth("gear", in.Gear, 4); err != nil {
			return 0, err
		}
		if err := checkWidth("length_code", in.Length, 2); err != nil {
			return 0, err
		}
		if in.Spare != 0 {
			return 0, fmt.Errorf("ACK_ID spare must be 0")
		}
		putBits(bits, 5, in.SACK, 7)
		putBits(bits, 12, in.NextExp, 8)
		putBits(bits, 20, in.Gear, 4)
		putBits(bits, 24, in.Length, 2)
		// spare bits 26..40 stay 0
	case turnLike(in.Type):
		if err := checkWidth("turn", in.Turn, 8); err != nil {
			return 0, err
		}
		code := in.SNRCode
		if err := checkWidth("SNR code", code, 6); err != nil {
			return 0, err
		}
		if err := checkWidth("gear", in.Gear, 4); err != nil {
			return 0, err
		}
		if in.Spare != 0 {
			return 0, fmt.Errorf("ACK_ID spare must be 0")
		}
		putBits(bits, 4, in.Turn, 8)
		putBits(bits, 12, code, 6)
		putBits(bits, 20, in.Gear, 4)
		// spare bits 26..40 stay 0
	case in.Type == ShortDISC:
		if err := checkWidth("next_exp", in.NextExp, 8); err != nil {
			return 0, err
		}
		if err := checkWidth("gear", in.Gear, 4); err != nil {
			return 0, err
		}
		if in.Spare != 0 {
			return 0, fmt.Errorf("ACK_ID spare must be 0")
		}
		if in.Echo {
			bits[11] = 1
		}
		putBits(bits, 12, in.NextExp, 8)
		putBits(bits, 20, in.Gear, 4)
		// spare bits 26..40 stay 0
	default:
		return 0, fmt.Errorf("ACK_ID inner type %d is reserved", in.Type)
	}
	return getBits64(bits, 0, CallsignBits), nil
}

func unpackInner(raw uint64) (AckIDInner, error) {
	bits := make([]byte, CallsignBits)
	putBits64(bits, 0, raw, CallsignBits)
	in := AckIDInner{Type: getBits(bits, 0, 4)}
	switch {
	case ackLike(in.Type):
		in.APP = bits[4]&1 != 0
		in.SACK = getBits(bits, 5, 7)
		in.NextExp = getBits(bits, 12, 8)
		in.Gear = getBits(bits, 20, 4)
		in.Length = getBits(bits, 24, 2)
		// spare bits ignored on receive
	case turnLike(in.Type):
		in.Turn = getBits(bits, 4, 8)
		in.SNRCode = getBits(bits, 12, 6)
		in.SNRDB = SNRDBFromCode(in.SNRCode)
		in.Gear = getBits(bits, 20, 4)
	case in.Type == ShortDISC:
		in.Echo = bits[11]&1 != 0
		in.NextExp = getBits(bits, 12, 8)
		in.Gear = getBits(bits, 20, 4)
	default:
		in.Reserved = true
	}
	return in, nil
}

// PackLong packs a long-frame payload into 104 MSB-first bits.
func PackLong(f LongFrame) ([]byte, error) {
	version := f.Version
	if version == 0 {
		version = VersionV070
	}
	if version != VersionV070 {
		return nil, fmt.Errorf("version %d, want %d", version, VersionV070)
	}
	if err := checkWidth("purpose", f.Purpose, 2); err != nil {
		return nil, err
	}
	if err := checkWidth("session", f.Session, 8); err != nil {
		return nil, err
	}
	fromRaw := f.FromRaw
	if f.From != "" {
		var err error
		fromRaw, err = PackCallsign(f.From)
		if err != nil {
			return nil, fmt.Errorf("from: %w", err)
		}
	} else if fromRaw == 0 {
		return nil, fmt.Errorf("from callsign required")
	} else if _, err := UnpackCallsign(fromRaw); err != nil {
		return nil, fmt.Errorf("from: %w", err)
	} else if fromRaw == CQRaw {
		return nil, fmt.Errorf("from cannot be CQ")
	}

	var toRaw uint64
	switch f.Purpose {
	case PurposeStationID:
		if err := checkWidth("kind", f.Kind, 2); err != nil {
			return nil, err
		}
		if f.Kind != IDKindStandalone && f.Kind != IDKindACKID {
			return nil, fmt.Errorf("station-ID kind %d is reserved", f.Kind)
		}
		if f.Kind == IDKindACKID {
			var err error
			toRaw, err = packInner(f.Inner)
			if err != nil {
				return nil, err
			}
		} else {
			var err error
			toRaw, err = packToField(f)
			if err != nil {
				return nil, err
			}
		}
	default:
		var err error
		toRaw, err = packToField(f)
		if err != nil {
			return nil, err
		}
	}

	details := 0
	switch f.Purpose {
	case PurposeCall:
		if err := checkWidth("bandwidth", f.Bandwidth, 2); err != nil {
			return nil, err
		}
		if err := checkWidth("feature_level", f.FeatureLevel, 4); err != nil {
			return nil, err
		}
		details = f.Bandwidth << 6
		details |= f.FeatureLevel << 2
		if f.TestOnly {
			details |= 1 << 1
		}
	case PurposeAnswer:
		if err := checkWidth("agreed_level", f.AgreedLevel, 4); err != nil {
			return nil, err
		}
		if err := checkWidth("first_gear", f.FirstGear, 4); err != nil {
			return nil, err
		}
		details = f.AgreedLevel<<4 | f.FirstGear
	case PurposeRefusal:
		if err := checkWidth("reason", f.Reason, 4); err != nil {
			return nil, err
		}
		details = f.Reason << 4
	case PurposeStationID:
		if err := checkWidth("kind", f.Kind, 2); err != nil {
			return nil, err
		}
		details = f.Kind << 6
		if f.Kind == IDKindStandalone && f.Final {
			details |= 1 << 5
		}
	}

	bits := make([]byte, LongPayloadBits)
	putBits(bits, 0, version, 4)
	putBits(bits, 4, f.Purpose, 2)
	putBits(bits, 6, f.Session, 8)
	putBits64(bits, 14, toRaw, 41)
	putBits64(bits, 55, fromRaw, 41)
	putBits(bits, 96, details, 8)
	return bits, nil
}

func packToField(f LongFrame) (uint64, error) {
	if f.To != "" {
		raw, err := PackTo(f.To)
		if err != nil {
			return 0, fmt.Errorf("to: %w", err)
		}
		return raw, nil
	}
	if f.ToRaw == 0 {
		return 0, fmt.Errorf("to callsign required")
	}
	if f.ToRaw == CQRaw {
		return CQRaw, nil
	}
	if _, err := UnpackCallsign(f.ToRaw); err != nil {
		return 0, fmt.Errorf("to: %w", err)
	}
	return f.ToRaw, nil
}

// UnpackLong unpacks a 104-bit long payload.
func UnpackLong(bits []byte) (LongFrame, error) {
	if len(bits) != LongPayloadBits {
		return LongFrame{}, fmt.Errorf("long payload length %d, want %d", len(bits), LongPayloadBits)
	}
	f := LongFrame{
		Version: getBits(bits, 0, 4),
		Purpose: getBits(bits, 4, 2),
		Session: getBits(bits, 6, 8),
		ToRaw:   getBits64(bits, 14, 41),
		FromRaw: getBits64(bits, 55, 41),
	}
	details := getBits(bits, 96, 8)
	from, err := UnpackCallsign(f.FromRaw)
	if err != nil {
		return LongFrame{}, fmt.Errorf("from: %w", err)
	}
	if from == "CQ" {
		return LongFrame{}, fmt.Errorf("from cannot be CQ")
	}
	f.From = from

	switch f.Purpose {
	case PurposeCall:
		f.Bandwidth = details >> 6
		f.FeatureLevel = (details >> 2) & 15
		f.TestOnly = details&2 != 0
	case PurposeAnswer:
		f.AgreedLevel = details >> 4
		f.FirstGear = details & 15
	case PurposeRefusal:
		f.Reason = details >> 4
	case PurposeStationID:
		f.Kind = details >> 6
		f.Final = details&0x20 != 0
	}

	if f.Purpose == PurposeStationID && f.Kind == IDKindACKID {
		inner, err := unpackInner(f.ToRaw)
		if err != nil {
			return LongFrame{}, err
		}
		f.Inner = inner
		if inner.Reserved {
			f.Reserved = true
		}
	} else {
		to, err := UnpackCallsign(f.ToRaw)
		if err != nil {
			return LongFrame{}, fmt.Errorf("to: %w", err)
		}
		f.To = to
	}
	if f.Purpose == PurposeStationID && f.Kind != IDKindStandalone && f.Kind != IDKindACKID {
		f.Reserved = true
	}
	return f, nil
}
