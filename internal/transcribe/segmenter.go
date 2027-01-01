package transcribe

import (
	"fmt"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"

	"github.com/sosuke-ai/tomoe-pc/internal/sigfix"
)

// SpeechSegment is one stretch of speech a Segmenter found.
type SpeechSegment struct {
	Start   float64 // seconds from the start of the audio
	Samples []float32
}

// End is where the segment ends, in seconds from the start of the audio.
func (s SpeechSegment) End() float64 { return s.Start + float64(len(s.Samples))/sampleRate }

// Segmenter splits 16 kHz audio fed to it in pieces into stretches of
// speech, with the same speech detector and settings as TranscribeSamples,
// so audio of any length can be transcribed a segment at a time without
// holding all of it. Not safe for concurrent use.
type Segmenter struct {
	vad     *sherpa.VoiceActivityDetector
	window  int
	pending []float32
}

// NewSegmenter loads the speech detector model at vadPath. maxSpeech > 0
// splits speech longer than that many seconds (TranscribeSamples uses 30).
func NewSegmenter(vadPath string, maxSpeech float32) (*Segmenter, error) {
	cfg := vadModelConfig(vadPath)
	if cfg == nil {
		return nil, fmt.Errorf("no speech detector model")
	}
	if maxSpeech > 0 {
		cfg.SileroVad.MaxSpeechDuration = maxSpeech
	}
	vad := sherpa.NewVoiceActivityDetector(cfg, 60.0)
	if vad == nil {
		return nil, fmt.Errorf("failed to create the speech detector (check %s)", vadPath)
	}
	sigfix.AfterSherpa()
	return &Segmenter{vad: vad, window: cfg.SileroVad.WindowSize}, nil
}

// Accept feeds the next samples and returns the segments that ended in
// them.
func (s *Segmenter) Accept(samples []float32) []SpeechSegment {
	s.pending = append(s.pending, samples...)
	n := len(s.pending) / s.window * s.window
	for i := 0; i < n; i += s.window {
		s.vad.AcceptWaveform(s.pending[i : i+s.window])
	}
	s.pending = append(s.pending[:0], s.pending[n:]...)
	return s.drain()
}

// Flush ends the audio and returns the segments still open.
func (s *Segmenter) Flush() []SpeechSegment {
	s.vad.Flush()
	return s.drain()
}

func (s *Segmenter) drain() []SpeechSegment {
	var out []SpeechSegment
	for !s.vad.IsEmpty() {
		seg := s.vad.Front()
		s.vad.Pop()
		if len(seg.Samples) == 0 {
			continue
		}
		out = append(out, SpeechSegment{
			Start:   float64(seg.Start) / sampleRate,
			Samples: append([]float32(nil), seg.Samples...),
		})
	}
	return out
}

// Close releases the speech detector.
func (s *Segmenter) Close() {
	if s.vad != nil {
		sherpa.DeleteVoiceActivityDetector(s.vad)
		s.vad = nil
	}
}
