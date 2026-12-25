package transcribe

import (
	"fmt"
	"path/filepath"
	"time"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"

	"github.com/sosuke-ai/tomoe-pc/internal/sigfix"
)

// cohereThreads is the CPU threads Cohere Transcribe uses. On the CPU, 4
// threads decode 1.4x as fast as 2 but use 1.4x the CPU time, and 2 keep
// well ahead of a meeting. On the GPU the INT8 model still runs partly on
// the CPU, and 2 are the fastest of all for 0.4x the CPU time of 4.
const cohereThreads = 2

// NewCohereEngine loads Cohere Transcribe (encoder.int8.onnx,
// decoder.int8.onnx and tokens.txt in dir) for lang, on the GPU if useGPU
// (check gpu.Usable first), moving to the CPU if the GPU stops working.
// On the GPU it runs on one OS thread and is released after idle unused
// (0: kept loaded; see gpuThread). threads is the CPU threads (0 =
// cohereThreads). It returns no token
// timestamps; the live pipeline estimates word timings from the text (see
// session.SpreadWords). It takes no hotwords.
func NewCohereEngine(dir, lang string, useGPU bool, threads int, vadPath string, idle time.Duration) (Engine, error) {
	if threads <= 0 {
		threads = cohereThreads
	}
	if lang == "" {
		lang = "en"
	}
	loadCPU := func() (decoder, error) { return loadCohere(dir, lang, "cpu", threads) }
	var dec decoder
	var err error
	if useGPU {
		dec, err = newGPUThread(func() (decoder, error) {
			return loadOnGPU(func() (decoder, error) { return loadCohere(dir, lang, "cuda", threads) }, loadCPU)
		}, idle)
	} else {
		dec, err = loadCPU()
	}
	if err != nil {
		return nil, err
	}
	return &parakeetEngine{decoder: dec, vadConfig: vadModelConfig(vadPath)}, nil
}

func loadCohere(dir, lang, provider string, threads int) (decoder, error) {
	rec := sherpa.NewOfflineRecognizer(&sherpa.OfflineRecognizerConfig{
		FeatConfig: sherpa.FeatureConfig{SampleRate: sampleRate, FeatureDim: 80},
		ModelConfig: sherpa.OfflineModelConfig{
			CohereTranscribe: sherpa.OfflineCohereTranscribeModelConfig{
				Encoder:                     filepath.Join(dir, "encoder.int8.onnx"),
				Decoder:                     filepath.Join(dir, "decoder.int8.onnx"),
				Language:                    lang,
				UsePunct:                    1,
				UseInverseTextNormalization: 1,
			},
			Tokens:     filepath.Join(dir, "tokens.txt"),
			NumThreads: threads,
			Provider:   provider,
		},
		DecodingMethod: "greedy_search",
	})
	if rec == nil {
		return nil, fmt.Errorf("failed to load Cohere Transcribe from %s", dir)
	}
	sigfix.AfterSherpa()
	return &sherpaDecoder{rec}, nil
}
