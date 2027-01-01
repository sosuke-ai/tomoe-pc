package transcribe

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/sosuke-ai/tomoe-pc/internal/toolpath"
)

// writeWAV writes n samples of 16-bit mono PCM at rate.
func writeWAV(t *testing.T, path string, rate uint32, n int) {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+2*n))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), rate, rate * 2, uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(2*n))
	b.Write(make([]byte, 2*n))
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadAudio16kResamples(t *testing.T) {
	dir := t.TempDir()
	at16 := filepath.Join(dir, "a.wav")
	writeWAV(t, at16, 16000, 16000)
	s, err := readAudio16k(at16)
	if err != nil || len(s) != 16000 {
		t.Fatalf("16 kHz: %d samples, %v", len(s), err)
	}

	if _, err := toolpath.FFmpeg(); err != nil {
		t.Skip("no ffmpeg")
	}
	// One second at 24 kHz must come back as one second at 16 kHz, not
	// 24000 samples read as 1.5 s.
	at24 := filepath.Join(dir, "b.wav")
	writeWAV(t, at24, 24000, 24000)
	s, err = readAudio16k(at24)
	if err != nil || len(s) < 15900 || len(s) > 16100 {
		t.Fatalf("24 kHz: %d samples, %v; want about 16000", len(s), err)
	}
}
