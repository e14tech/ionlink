package compress

import (
	"bytes"
	"crypto/rand"
	"testing"

	"github.com/e14tech/ionlink/internal/proto"
)

func TestDictionaryHashAndSize(t *testing.T) {
	initDict()
	if initErr != nil {
		t.Fatal(initErr)
	}
	if len(Dictionary) != proto.DictSize {
		t.Fatalf("dict size %d, want %d", len(Dictionary), proto.DictSize)
	}
	if len(Dictionary) < 8192 || len(Dictionary) > 16384 {
		t.Fatalf("dict size %d outside 8–16 KB", len(Dictionary))
	}
	if got := DictSHA256(); got != proto.DictSHA256 {
		t.Fatalf("dict sha256 %s, want %s", got, proto.DictSHA256)
	}
}

func TestRoundTripCompressedAndRaw(t *testing.T) {
	msg := []byte("From: KE0CPH\r\nTo: W1AW\r\nSubject: Winlink check-in\r\n\r\nHello, 73.\r\n")
	c, err := Compress(msg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decompress(c)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, msg) {
		t.Fatalf("round trip %q", got)
	}
}

func TestAutoSkipIncompressible(t *testing.T) {
	raw := make([]byte, 48)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	onAir, n, comp := FramePayload(raw, 63)
	if n != 48 {
		t.Fatalf("consumed %d", n)
	}
	if comp {
		t.Fatalf("expected COMP=0 for random bytes, onAir %d raw %d", len(onAir), len(raw))
	}
	if !bytes.Equal(onAir, raw) {
		t.Fatal("raw payload mutated")
	}
}

func TestWinlinkCompressionRatio(t *testing.T) {
	msg := []byte("From: KE0CPH\r\nTo: W1AW\r\nCc: ARRL\r\nSubject: Winlink check-in\r\nDate: 2026/12/19 08:30\r\nMime-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nHello, this is a Winlink B2F message. QTH Denver. Weather is clear. Please confirm frequency and mode. 73 de KE0CPH\r\n")
	c, err := Compress(msg)
	if err != nil {
		t.Fatal(err)
	}
	if len(c) >= len(msg) {
		t.Fatalf("expected compression of Winlink text, raw %d compressed %d", len(msg), len(c))
	}
	ratio := float64(len(msg)) / float64(len(c))
	t.Logf("Winlink text %d -> %d bytes (ratio %.2f)", len(msg), len(c), ratio)
	if ratio < 1.15 {
		t.Fatalf("compression ratio %.2f too low", ratio)
	}
	got, err := Decompress(c)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, msg) {
		t.Fatal("Winlink round trip")
	}

	onAir, n, comp := FramePayload(msg, 63)
	if !comp {
		t.Fatalf("expected COMP=1 for Winlink text, consumed %d onAir %d", n, len(onAir))
	}
	plain, err := Decompress(onAir)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, msg[:n]) {
		t.Fatalf("frame payload mismatch n=%d", n)
	}
}
