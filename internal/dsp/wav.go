package dsp

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
)

const wavSampleRate = 12000

// WriteWAV writes 12 kHz 16-bit signed mono PCM. Samples are in approximately [-1, 1].
func WriteWAV(path string, samples []float64) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return WriteWAVWriter(f, samples, wavSampleRate)
}

// WriteWAVWriter writes a WAV stream to w.
func WriteWAVWriter(w io.Writer, samples []float64, sampleRate int) error {
	n := len(samples)
	dataBytes := n * 2
	// RIFF header
	hdr := make([]byte, 44)
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(36+dataBytes))
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16) // PCM chunk size
	binary.LittleEndian.PutUint16(hdr[20:22], 1)  // PCM
	binary.LittleEndian.PutUint16(hdr[22:24], 1)  // mono
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(hdr[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(hdr[32:34], 2)  // block align
	binary.LittleEndian.PutUint16(hdr[34:36], 16) // bits
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], uint32(dataBytes))
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	buf := make([]byte, 2)
	for _, s := range samples {
		v := s
		if v > 1 {
			v = 1
		} else if v < -1 {
			v = -1
		}
		iv := int16(math.Round(v * 32767))
		binary.LittleEndian.PutUint16(buf, uint16(iv))
		if _, err := w.Write(buf); err != nil {
			return err
		}
	}
	return nil
}

// ReadWAV reads a 16-bit PCM WAV file and returns mono samples in [-1, 1] plus sample rate.
func ReadWAV(path string) ([]float64, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	return ReadWAVReader(f)
}

// ReadWAVReader parses a WAV from r.
func ReadWAVReader(r io.Reader) ([]float64, int, error) {
	hdr := make([]byte, 12)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return nil, 0, err
	}
	if string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return nil, 0, fmt.Errorf("dsp: not a RIFF/WAVE file")
	}
	var (
		sampleRate    int
		bitsPerSample int
		channels      int
		audioFormat   int
		data          []byte
	)
	for {
		chunkHdr := make([]byte, 8)
		if _, err := io.ReadFull(r, chunkHdr); err != nil {
			if err == io.EOF {
				break
			}
			return nil, 0, err
		}
		id := string(chunkHdr[0:4])
		size := binary.LittleEndian.Uint32(chunkHdr[4:8])
		payload := make([]byte, size)
		if _, err := io.ReadFull(r, payload); err != nil {
			return nil, 0, err
		}
		if size%2 == 1 {
			// pad byte
			var pad [1]byte
			_, _ = io.ReadFull(r, pad[:])
		}
		switch id {
		case "fmt ":
			if len(payload) < 16 {
				return nil, 0, fmt.Errorf("dsp: short fmt chunk")
			}
			audioFormat = int(binary.LittleEndian.Uint16(payload[0:2]))
			channels = int(binary.LittleEndian.Uint16(payload[2:4]))
			sampleRate = int(binary.LittleEndian.Uint32(payload[4:8]))
			bitsPerSample = int(binary.LittleEndian.Uint16(payload[14:16]))
		case "data":
			data = payload
		}
	}
	if audioFormat != 1 {
		return nil, 0, fmt.Errorf("dsp: only PCM WAV is supported")
	}
	if bitsPerSample != 16 {
		return nil, 0, fmt.Errorf("dsp: only 16-bit WAV is supported")
	}
	if channels < 1 {
		return nil, 0, fmt.Errorf("dsp: invalid channel count")
	}
	nframes := len(data) / (2 * channels)
	out := make([]float64, nframes)
	for i := 0; i < nframes; i++ {
		// Mix to mono by averaging channels.
		var acc float64
		for c := 0; c < channels; c++ {
			off := (i*channels + c) * 2
			iv := int16(binary.LittleEndian.Uint16(data[off : off+2]))
			acc += float64(iv) / 32768.0
		}
		out[i] = acc / float64(channels)
	}
	return out, sampleRate, nil
}

// FloatToPCM16 converts float samples in [-1, 1] to little-endian 16-bit PCM bytes.
func FloatToPCM16(samples []float64) []byte {
	out := make([]byte, len(samples)*2)
	for i, s := range samples {
		v := s
		if v > 1 {
			v = 1
		} else if v < -1 {
			v = -1
		}
		iv := int16(math.Round(v * 32767))
		binary.LittleEndian.PutUint16(out[i*2:], uint16(iv))
	}
	return out
}

// PCM16ToFloat converts little-endian 16-bit PCM bytes to float samples.
func PCM16ToFloat(pcm []byte) []float64 {
	n := len(pcm) / 2
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		iv := int16(binary.LittleEndian.Uint16(pcm[i*2:]))
		out[i] = float64(iv) / 32768.0
	}
	return out
}
