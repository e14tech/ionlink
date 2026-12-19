// Package compress implements optional per-frame zstd payload compression
// using a pinned public dictionary (see SPEC.md). Pure Go, no CGO.
package compress

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"sync"

	"github.com/e14tech/ionlink/internal/proto"
	"github.com/klauspost/compress/zstd"
)

//go:embed dict.bin
var dictFS embed.FS

// Dictionary is the pinned static zstd dictionary.
var Dictionary []byte

var (
	once    sync.Once
	encoder *zstd.Encoder
	decoder *zstd.Decoder
	initErr error
)

func initDict() {
	once.Do(func() {
		b, err := dictFS.ReadFile("dict.bin")
		if err != nil {
			initErr = err
			return
		}
		Dictionary = b
		encoder, initErr = zstd.NewWriter(nil,
			zstd.WithEncoderConcurrency(1),
			zstd.WithEncoderLevel(zstd.SpeedDefault),
			zstd.WithEncoderDict(Dictionary),
			zstd.WithEncoderCRC(false),
			zstd.WithWindowSize(8<<10),
			zstd.WithSingleSegment(true),
		)
		if initErr != nil {
			return
		}
		decoder, initErr = zstd.NewReader(nil,
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderDicts(Dictionary),
			zstd.WithDecoderMaxWindow(1<<20),
			zstd.WithDecoderMaxMemory(1<<20),
		)
	})
}

// DictSHA256 returns the hex SHA-256 of the embedded dictionary.
func DictSHA256() string {
	initDict()
	sum := sha256.Sum256(Dictionary)
	return hex.EncodeToString(sum[:])
}

// Compress returns a zstd frame using the IonLink dictionary.
func Compress(raw []byte) ([]byte, error) {
	initDict()
	if initErr != nil {
		return nil, initErr
	}
	if len(raw) == 0 {
		return nil, nil
	}
	return encoder.EncodeAll(raw, make([]byte, 0, len(raw)+32)), nil
}

// Decompress inflates a dictionary zstd frame and rejects oversized output.
func Decompress(in []byte) ([]byte, error) {
	initDict()
	if initErr != nil {
		return nil, initErr
	}
	if len(in) == 0 {
		return nil, nil
	}
	out, err := decoder.DecodeAll(in, make([]byte, 0, proto.MaxUserLen))
	if err != nil {
		return nil, err
	}
	if len(out) > proto.MaxUserLen {
		return nil, fmt.Errorf("compress: decompressed length %d exceeds %d", len(out), proto.MaxUserLen)
	}
	return out, nil
}

// FramePayload selects on-air bytes for one ARQ frame.
// It prefers packing extra user bytes when dictionary compression shrinks
// the chunk enough to fit in maxAir. COMP is skipped whenever the compressed
// size is greater than or equal to the raw bytes that would otherwise be sent
// and compression cannot carry more user data than maxAir.
func FramePayload(user []byte, maxAir int) (onAir []byte, consumed int, comp bool) {
	if maxAir <= 0 || len(user) == 0 {
		return nil, 0, false
	}
	maxUser := len(user)
	if maxUser > proto.MaxUserLen {
		maxUser = proto.MaxUserLen
	}

	// Try to carry more user bytes than maxAir by compressing.
	for u := maxUser; u > maxAir; u-- {
		c, err := Compress(user[:u])
		if err != nil {
			break
		}
		if len(c) < u && len(c) <= maxAir {
			return c, u, true
		}
	}

	n := maxAir
	if n > len(user) {
		n = len(user)
	}
	raw := user[:n]
	c, err := Compress(raw)
	if err == nil && len(c) < len(raw) && len(c) <= maxAir {
		return c, n, true
	}
	out := make([]byte, n)
	copy(out, raw)
	return out, n, false
}
