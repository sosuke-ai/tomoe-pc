package transcribe

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/toolpath"
)

// TestSegmenterFindsSpeech runs the real speech detector over a sample
// clip padded with silence, fed in uneven pieces; skipped without the
// models.
func TestSegmenterFindsSpeech(t *testing.T) {
	dir := config.ModelDir()
	vad := filepath.Join(dir, "silero_vad.onnx")
	clip := filepath.Join(dir, "sherpa-onnx-nemo-parakeet-tdt-0.6b-v3-int8", "test_wavs", "en.wav")
	for _, p := range []string{vad, clip} {
		if _, err := os.Stat(p); err != nil {
			t.Skip("models not downloaded")
		}
	}
	if _, err := toolpath.FFmpeg(); err != nil {
		t.Skip("no ffmpeg")
	}
	speech, err := readAudio16k(clip)
	if err != nil {
		t.Fatal(err)
	}
	audio := append(make([]float32, 3*sampleRate), speech...) // 3 s of silence first
	audio = append(audio, make([]float32, 2*sampleRate)...)

	seg, err := NewSegmenter(vad, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer seg.Close()
	var found []SpeechSegment
	for i := 0; i < len(audio); i += 7777 {
		found = append(found, seg.Accept(audio[i:min(i+7777, len(audio))])...)
	}
	found = append(found, seg.Flush()...)
	if len(found) == 0 {
		t.Fatal("no speech found")
	}
	first, last := found[0], found[len(found)-1]
	if first.Start < 2.8 || first.Start > 3.5 || last.End() < 6 || last.End() > 7.2 {
		t.Errorf("speech from %.2f to %.2f s, want about 3 to 6.8", first.Start, last.End())
	}
}
