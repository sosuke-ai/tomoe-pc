package transcribe

import (
	"fmt"
	"slices"
	"strings"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"

	"github.com/sosuke-ai/tomoe-pc/internal/gpu"
)

// decoder turns one utterance into text. The Result has no Duration.
type decoder interface {
	decode(samples []float32) (*Result, error)
	close()
}

// sherpaDecoder decodes with one sherpa-onnx offline recognizer.
type sherpaDecoder struct {
	recognizer *sherpa.OfflineRecognizer
}

func (d *sherpaDecoder) decode(samples []float32) (*Result, error) {
	stream := sherpa.NewOfflineStream(d.recognizer)
	if stream == nil {
		return nil, fmt.Errorf("failed to create offline stream")
	}
	defer sherpa.DeleteOfflineStream(stream)

	stream.AcceptWaveform(sampleRate, samples)
	d.recognizer.Decode(stream)

	r := stream.GetResult()
	if r == nil {
		return &Result{}, nil
	}
	return &Result{
		Text:       strings.TrimSpace(r.Text),
		Tokens:     r.Tokens,
		Timestamps: r.Timestamps,
		Language:   r.Lang,
	}, nil
}

func (d *sherpaDecoder) close() {
	if d.recognizer != nil {
		sherpa.DeleteOfflineRecognizer(d.recognizer)
		d.recognizer = nil
	}
}

// shortClip is the longest utterance (samples) that may come back empty
// from the GPU without the CPU checking it, if the GPU still decodes
// another clip: coughs and clicks that pass for speech are short.
const shortClip = 5 * sampleRate

// gpuDecoder decodes on the GPU and moves to the CPU for good once the
// GPU stops working. sherpa-onnx reports a failed decode (another program
// took the GPU's memory, the driver was reset) as empty text, the same as
// an utterance with no words in it, so an empty result is checked: a
// short one by decoding a clip that worked before, any other on the CPU.
// Like the recognizer, it's not safe for concurrent use; gpuThread
// serializes it.
type gpuDecoder struct {
	gpu     decoder
	loadCPU func() (decoder, error)

	cpu     decoder   // set once the GPU has failed
	good    []float32 // the shortest clip the GPU found words in
	longest int       // samples in the longest clip it found words in
}

func (d *gpuDecoder) decode(samples []float32) (*Result, error) {
	if d.cpu != nil {
		return d.cpu.decode(samples)
	}
	res, err := d.gpu.decode(samples)
	if hasText(res, err) {
		if d.good == nil || len(samples) < len(d.good) {
			d.good = slices.Clone(samples)
		}
		d.longest = max(d.longest, len(samples))
		return res, nil
	}
	if err == nil && len(samples) <= min(shortClip, d.longest) && hasText(d.gpu.decode(d.good)) {
		return res, nil
	}

	cpu, loadErr := d.loadCPU()
	if loadErr != nil {
		fmt.Printf("Transcription: can't check the GPU's empty result on the CPU: %v\n", loadErr)
		return res, err
	}
	cpuRes, cpuErr := cpu.decode(samples)
	if err == nil && !hasText(cpuRes, cpuErr) {
		cpu.close() // no words in it; the GPU was right
		return res, nil
	}
	fmt.Println("Transcription: the GPU stopped working (out of memory, or the driver was reset); using the CPU until the model is next loaded")
	// The GPU recognizer is left alone: releasing one whose driver state is
	// gone can abort the process.
	d.gpu, d.cpu, d.good = nil, cpu, nil
	return cpuRes, cpuErr
}

func (d *gpuDecoder) close() {
	if d.gpu != nil {
		d.gpu.close()
	}
	if d.cpu != nil {
		d.cpu.close()
	}
}

// loadOnGPU loads a gpuDecoder with loadGPU if the GPU is usable now,
// else loadCPU's decoder: ONNX Runtime aborts the process if CUDA can't
// start, and the GPU may have gone (or filled up) since Tomoe started.
func loadOnGPU(loadGPU, loadCPU func() (decoder, error)) (decoder, error) {
	if ok, why := gpu.Usable(); !ok {
		fmt.Printf("Transcription runs on the CPU: %s\n", why)
		return loadCPU()
	}
	g, err := loadGPU()
	if err != nil {
		return nil, err
	}
	return &gpuDecoder{gpu: g, loadCPU: loadCPU}, nil
}

func hasText(r *Result, err error) bool { return err == nil && r != nil && r.Text != "" }
