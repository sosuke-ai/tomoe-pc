package transcribe

import "time"

// Result holds the transcription output.
type Result struct {
	Text       string
	Tokens     []string
	Timestamps []float32
	Duration   float64 // audio duration in seconds
	Language   string  // detected language code
	// Segments are the stretches of speech the text came from, in order,
	// with times from the start of the audio. Engines that don't split
	// the audio leave it empty.
	Segments []Segment
}

// Segment is one stretch of speech in a Result.
type Segment struct {
	Start, End float64 // seconds from the start of the audio
	Text       string
}

// Engine wraps speech recognition capabilities.
type Engine interface {
	// TranscribeSamples transcribes raw float32 PCM audio at 16kHz.
	// Uses VAD segmentation if configured.
	TranscribeSamples(samples []float32) (*Result, error)

	// TranscribeDirect transcribes pre-segmented audio without VAD.
	// Use this when audio has already been segmented (e.g., by the live pipeline).
	TranscribeDirect(samples []float32) (*Result, error)

	// TranscribeFile transcribes an audio file (WAV, FLAC, or OGG).
	TranscribeFile(path string) (*Result, error)

	// Close releases all native resources.
	Close()
}

// Config holds paths and settings for creating an Engine.
type Config struct {
	EncoderPath    string
	DecoderPath    string
	JoinerPath     string
	TokensPath     string
	VADPath        string
	UseGPU         bool
	NumThreads     int
	DecodingMethod string  // "greedy_search" or "modified_beam_search"
	MaxActivePaths int     // used with modified_beam_search
	HotwordsFile   string  // path to hotwords file (one word/phrase per line)
	HotwordsScore  float32 // boost score for hotwords (e.g. 1.5)
	// Model is the transcription model setting (config
	// transcription.model). NewEngineSetFromConfig uses the model it
	// picks for the default language, if downloaded, in place of the
	// paths above.
	Model string
	// GPUIdle is how long a model on the GPU may go unused, with no
	// recording holding it (see Hold), before it's released; it loads
	// again when needed. 0 keeps it loaded.
	GPUIdle time.Duration
}
