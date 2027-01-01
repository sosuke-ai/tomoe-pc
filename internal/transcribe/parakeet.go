package transcribe

import (
	"fmt"
	"os"
	"strings"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"

	"github.com/sosuke-ai/tomoe-pc/internal/sigfix"
)

const sampleRate = 16000

// parakeetEngine implements Engine using sherpa-onnx offline recognition.
type parakeetEngine struct {
	decoder   decoder
	vadConfig *sherpa.VadModelConfig
}

// NewEngine creates a transcription engine with the given config.
func NewEngine(cfg Config) (Engine, error) {
	numThreads := cfg.NumThreads
	if numThreads <= 0 {
		numThreads = 4
	}

	decodingMethod := "greedy_search"
	if cfg.DecodingMethod != "" {
		decodingMethod = cfg.DecodingMethod
	}

	recognizerConfig := &sherpa.OfflineRecognizerConfig{
		FeatConfig: sherpa.FeatureConfig{
			SampleRate: sampleRate,
			FeatureDim: 80,
		},
		ModelConfig: sherpa.OfflineModelConfig{
			Transducer: sherpa.OfflineTransducerModelConfig{
				Encoder: cfg.EncoderPath,
				Decoder: cfg.DecoderPath,
				Joiner:  cfg.JoinerPath,
			},
			Tokens:     cfg.TokensPath,
			NumThreads: numThreads,
			Provider:   "cpu", // set per load below
			ModelType:  "nemo_transducer",
		},
		DecodingMethod: decodingMethod,
		MaxActivePaths: cfg.MaxActivePaths,
		HotwordsFile:   cfg.HotwordsFile,
		HotwordsScore:  cfg.HotwordsScore,
	}

	load := func(provider string, threads int) (decoder, error) {
		c := *recognizerConfig
		c.ModelConfig.Provider, c.ModelConfig.NumThreads = provider, threads
		recognizer := sherpa.NewOfflineRecognizer(&c)
		if recognizer == nil {
			return nil, fmt.Errorf("failed to create offline recognizer (check model paths and provider)")
		}
		// ONNX Runtime installs a SIGSEGV handler without SA_ONSTACK, which
		// conflicts with Go's signal handling. Fix it after initialization.
		sigfix.AfterSherpa()
		return &sherpaDecoder{recognizer}, nil
	}

	var dec decoder
	var err error
	if cfg.UseGPU {
		dec, err = newGPUThread(func() (decoder, error) {
			return loadOnGPU(func() (decoder, error) { return load("cuda", 1) },
				func() (decoder, error) { return load("cpu", numThreads) })
		}, cfg.GPUIdle)
	} else {
		dec, err = load("cpu", numThreads)
	}
	if err != nil {
		return nil, err
	}
	return &parakeetEngine{decoder: dec, vadConfig: vadModelConfig(cfg.VADPath)}, nil
}

// vadModelConfig is the speech detector TranscribeSamples segments with,
// or nil without a model.
func vadModelConfig(path string) *sherpa.VadModelConfig {
	if path == "" {
		return nil
	}
	return &sherpa.VadModelConfig{
		SileroVad: sherpa.SileroVadModelConfig{
			Model:              path,
			Threshold:          0.5,
			MinSilenceDuration: 0.5,
			MinSpeechDuration:  0.25,
			WindowSize:         512,
			MaxSpeechDuration:  30.0,
		},
		SampleRate: sampleRate,
		NumThreads: 1,
		Provider:   "cpu",
	}
}

// TranscribeSamples transcribes raw float32 PCM audio at 16kHz.
// Uses VAD to segment audio if configured.
func (e *parakeetEngine) TranscribeSamples(samples []float32) (*Result, error) {
	if len(samples) == 0 {
		return &Result{}, nil
	}

	duration := float64(len(samples)) / float64(sampleRate)

	// If VAD is configured, segment audio first
	if e.vadConfig != nil {
		return e.transcribeWithVAD(samples, duration)
	}

	// Direct transcription without VAD
	return e.transcribeDirect(samples, duration)
}

// TranscribeDirect transcribes pre-segmented audio without VAD.
func (e *parakeetEngine) TranscribeDirect(samples []float32) (*Result, error) {
	if len(samples) == 0 {
		return &Result{}, nil
	}
	duration := float64(len(samples)) / float64(sampleRate)
	return e.transcribeDirect(samples, duration)
}

// TranscribeFile transcribes an audio file (WAV, FLAC, or OGG).
// Non-WAV formats are converted to WAV via ffmpeg before transcription.
func (e *parakeetEngine) TranscribeFile(path string) (*Result, error) {
	if !IsSupportedFormat(path) {
		return nil, fmt.Errorf("unsupported audio format: %s", path)
	}

	wavPath := path
	if needsConversion(path) {
		converted, err := convertToWAV(path)
		if err != nil {
			return nil, fmt.Errorf("converting %s to WAV: %w", path, err)
		}
		defer func() { _ = os.Remove(converted) }()
		wavPath = converted
	}

	wave := sherpa.ReadWave(wavPath)
	if wave == nil {
		return nil, fmt.Errorf("failed to read audio file: %s", wavPath)
	}

	return e.TranscribeSamples(wave.Samples)
}

// Hold keeps the model loaded until release is called (see the package's
// Hold).
func (e *parakeetEngine) Hold() (release func()) {
	if h, ok := e.decoder.(interface{ Hold() func() }); ok {
		return h.Hold()
	}
	return func() {}
}

// Loaded reports whether the model is in memory now (see the package's
// Loaded).
func (e *parakeetEngine) Loaded() bool {
	if l, ok := e.decoder.(interface{ Loaded() bool }); ok {
		return l.Loaded()
	}
	return true
}

// Device is where the model runs (see the package's Device).
func (e *parakeetEngine) Device() string {
	if d, ok := e.decoder.(interface{ Device() string }); ok {
		return d.Device()
	}
	return "cpu"
}

// Close releases all native resources.
func (e *parakeetEngine) Close() {
	e.decoder.close()
}

// transcribeDirect transcribes audio samples without VAD segmentation.
func (e *parakeetEngine) transcribeDirect(samples []float32, duration float64) (*Result, error) {
	r, err := e.decoder.decode(samples)
	if err != nil {
		return nil, err
	}
	r.Duration = duration
	if r.Text != "" {
		r.Segments = []Segment{{Start: 0, End: duration, Text: r.Text}}
	}
	return r, nil
}

// transcribeWithVAD segments audio using Silero VAD, then transcribes each segment.
func (e *parakeetEngine) transcribeWithVAD(samples []float32, duration float64) (*Result, error) {
	vad := sherpa.NewVoiceActivityDetector(e.vadConfig, 60.0)
	if vad == nil {
		return nil, fmt.Errorf("failed to create VAD (check model path)")
	}
	defer sherpa.DeleteVoiceActivityDetector(vad)
	sigfix.AfterSherpa()

	// Feed audio to VAD in windows
	windowSize := e.vadConfig.SileroVad.WindowSize
	for i := 0; i+windowSize <= len(samples); i += windowSize {
		vad.AcceptWaveform(samples[i : i+windowSize])
	}
	vad.Flush()

	// Collect all speech segments
	var texts []string
	var allTokens []string
	var allTimestamps []float32
	var lang string
	var segments []Segment

	for !vad.IsEmpty() {
		segment := vad.Front()
		vad.Pop()

		if len(segment.Samples) == 0 {
			continue
		}

		r, err := e.decoder.decode(segment.Samples)
		if err != nil || r.Text == "" {
			continue
		}
		texts = append(texts, r.Text)
		start := float64(segment.Start) / sampleRate
		segments = append(segments, Segment{
			Start: start,
			End:   start + float64(len(segment.Samples))/sampleRate,
			Text:  r.Text,
		})
		allTokens = append(allTokens, r.Tokens...)
		allTimestamps = append(allTimestamps, r.Timestamps...)
		if lang == "" {
			lang = r.Language
		}
	}

	return &Result{
		Text:       strings.Join(texts, " "),
		Tokens:     allTokens,
		Timestamps: allTimestamps,
		Duration:   duration,
		Language:   lang,
		Segments:   segments,
	}, nil
}
