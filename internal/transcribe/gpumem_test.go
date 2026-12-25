package transcribe

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/gpu"
)

// gpuMiB is the GPU memory nvidia-smi shows for this process.
func gpuMiB(t *testing.T) int {
	t.Helper()
	out, err := exec.Command("nvidia-smi", "--query-compute-apps=pid,used_memory", "--format=csv,noheader,nounits").Output()
	if err != nil {
		t.Fatalf("nvidia-smi: %v", err)
	}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, ",")
		if len(f) == 2 && strings.TrimSpace(f[0]) == strconv.Itoa(os.Getpid()) {
			n, _ := strconv.Atoi(strings.TrimSpace(f[1]))
			return n
		}
	}
	return 0
}

// TestGPUMemoryStaysFlat is the regression test for GPU memory growing
// with the OS threads decodes ran on (2.9 GB to 13.5 GB over ten days):
// Cohere Transcribe on the GPU, decoding clips of 1–30 s from two
// goroutines at once (mic and speakers) and from new OS threads, must
// stay within a few MiB of where it settles; once idle it must release
// the model and give the memory back. It needs an NVIDIA GPU, the GPU
// libraries on LD_LIBRARY_PATH and the downloaded model, so it only runs
// with TOMOE_GPU_TEST=1. It uses the sample WAVs shipped with the models.
func TestGPUMemoryStaysFlat(t *testing.T) {
	if os.Getenv("TOMOE_GPU_TEST") != "1" {
		t.Skip("set TOMOE_GPU_TEST=1 to run on the GPU")
	}
	if ok, why := gpu.Usable(); !ok {
		t.Skipf("GPU not usable: %s", why)
	}
	dirs, _ := filepath.Glob(filepath.Join(config.ModelDir(), "sherpa-onnx-cohere-transcribe-*"))
	if len(dirs) == 0 {
		t.Skip("Cohere Transcribe not downloaded")
	}
	var speech []float32
	wavs, _ := filepath.Glob(filepath.Join(config.ModelDir(), "*", "test_wavs", "*.wav"))
	for _, p := range wavs {
		if w := sherpa.ReadWave(p); w != nil && w.SampleRate == sampleRate {
			speech = append(speech, w.Samples...)
		}
	}
	if len(speech) < 10*sampleRate {
		t.Skip("not enough sample audio")
	}
	clip := func(secs, off int) []float32 {
		s := make([]float32, secs*sampleRate)
		for i := range s {
			s[i] = speech[(off+i)%len(speech)]
		}
		return s
	}

	const idle = 5 * time.Second
	e, err := NewCohereEngine(dirs[0], "en", true, 0, "", idle)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	release := Hold(e)
	decode := func(secs, off int) {
		if r, err := e.TranscribeDirect(clip(secs, off)); err != nil || r.Text == "" {
			t.Errorf("%ds clip: %v, %q", secs, err, r.Text)
		}
	}
	t.Logf("loaded: %d MiB", gpuMiB(t))

	// Settle: the longest clip a meeting sends, then a short one.
	decode(30, 0)
	decode(2, 1)
	settled := gpuMiB(t)
	t.Logf("settled: %d MiB", settled)

	peak := settled
	for round := 1; round <= 30; round++ {
		var wg sync.WaitGroup
		for j := 0; j < 2; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if round%5 == 0 { // a fresh OS thread, as a long-running Go program uses many
					runtime.LockOSThread()
				}
				decode(1+(round*7919+j*13)%30, round*31337+j)
			}()
		}
		wg.Wait()
		peak = max(peak, gpuMiB(t))
	}
	t.Logf("after 60 clips from two goroutines at once: %d MiB, peak %d", gpuMiB(t), peak)
	if peak > settled+64 {
		t.Errorf("GPU memory grew from %d to %d MiB", settled, peak)
	}

	release()
	deadline := time.Now().Add(idle + 30*time.Second)
	for e.(*parakeetEngine).decoder.(*gpuThread).loaded() && time.Now().Before(deadline) {
		time.Sleep(time.Second)
	}
	time.Sleep(time.Second)
	held := gpuMiB(t)
	t.Logf("released after %s idle: %d MiB still held", idle, held)
	if held > settled/4 {
		t.Errorf("released model still holds %d MiB (settled at %d)", held, settled)
	}

	release = Hold(e)
	defer release()
	decode(10, 7)
	t.Logf("loaded again: %d MiB", gpuMiB(t))
}
