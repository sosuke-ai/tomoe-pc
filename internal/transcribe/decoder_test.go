package transcribe

import (
	"errors"
	"testing"
)

// fakeDecoder finds "words" in clips whose first sample is 1, unless broken.
type fakeDecoder struct {
	broken bool
	calls  int
	closed bool
}

func (f *fakeDecoder) decode(s []float32) (*Result, error) {
	f.calls++
	if f.broken || s[0] != 1 {
		return &Result{}, nil
	}
	return &Result{Text: "words"}, nil
}

func (f *fakeDecoder) close() { f.closed = true }

func clip(seconds int, speech bool) []float32 {
	s := make([]float32, seconds*sampleRate)
	if speech {
		s[0] = 1
	}
	return s
}

func TestGPUDecoder(t *testing.T) {
	gpu := &fakeDecoder{}
	var cpus []*fakeDecoder
	d := &gpuDecoder{gpu: gpu, loadCPU: func() (decoder, error) {
		cpus = append(cpus, &fakeDecoder{})
		return cpus[len(cpus)-1], nil
	}}
	text := func(seconds int, speech bool) string {
		t.Helper()
		r, err := d.decode(clip(seconds, speech))
		if err != nil {
			t.Fatal(err)
		}
		return r.Text
	}

	// Noise before anything worked: the CPU confirms it and is released.
	if got := text(1, false); got != "" || len(cpus) != 1 || !cpus[0].closed || d.cpu != nil {
		t.Fatalf("first noise: text %q, %d CPU loads", got, len(cpus))
	}
	if text(8, true) != "words" || text(2, true) != "words" {
		t.Fatal("GPU should have decoded speech")
	}
	if len(d.good) != 2*sampleRate || d.longest != 8*sampleRate {
		t.Errorf("good clip %d samples, longest %d", len(d.good), d.longest)
	}
	// Short noise only needs the GPU to decode the good clip again.
	if got := text(1, false); got != "" || len(cpus) != 1 {
		t.Errorf("short noise: text %q, %d CPU loads, want 1", got, len(cpus))
	}
	// A long empty result is checked on the CPU even though the GPU works.
	if got := text(7, false); got != "" || len(cpus) != 2 || d.cpu != nil {
		t.Errorf("long silence: text %q, %d CPU loads, want 2", got, len(cpus))
	}
	// The GPU fails: no words are lost, and it isn't used or released again.
	gpu.broken = true
	if got := text(1, true); got != "words" || d.cpu == nil {
		t.Fatalf("after GPU failure: text %q", got)
	}
	calls := gpu.calls
	if text(9, true) != "words" || gpu.calls != calls || gpu.closed || len(cpus) != 3 {
		t.Errorf("should stay on the one CPU decoder (%d loads, GPU closed %v)", len(cpus), gpu.closed)
	}
	d.close()
	if !cpus[2].closed {
		t.Error("CPU decoder not closed")
	}
}

func TestGPUDecoderWithoutCPU(t *testing.T) {
	d := &gpuDecoder{gpu: &fakeDecoder{broken: true}, loadCPU: func() (decoder, error) { return nil, errors.New("no memory") }}
	if r, err := d.decode(clip(1, true)); err != nil || r.Text != "" {
		t.Errorf("decode = %+v, %v; want the GPU's empty result", r, err)
	}
}
