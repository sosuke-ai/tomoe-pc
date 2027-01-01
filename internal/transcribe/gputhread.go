package transcribe

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// gpuThread runs a decoder on one goroutine locked to its OS thread:
// loading, every decode, and releasing. ONNX Runtime's CUDA provider
// keeps GPU memory for each OS thread that runs a model, and its memory
// pool grows when calls arrive from different threads or at once, so a
// long-running Tomoe that let Go move decodes across threads went from
// 2.9 GB to 13.5 GB in ten days. On one thread it stays flat. Decodes
// take turns, which also makes the decoder safe for concurrent use.
//
// The decoder is released after idle without decodes while nothing holds
// it (see Hold), giving the GPU memory back between uses, and loaded
// again on the next Hold or decode.
type gpuThread struct {
	load func() (decoder, error)
	idle time.Duration // 0: never release
	jobs chan func()

	// Only the thread touches dec.
	dec decoder

	mu       sync.Mutex
	holds    int // recordings that need the model loaded
	inflight int // decodes queued or running
	last     time.Time
	timer    *time.Timer
	closed   bool
	now      func() time.Time
	users    sync.WaitGroup // callers that may still send to jobs
	fires    atomic.Int32   // release timer firings, for tests

	// Kept by the thread for callers that mustn't wait behind a decode.
	isLoaded atomic.Bool
	onCPU    atomic.Bool // the decoder runs on the CPU (no GPU, or it failed)
}

var errClosed = errors.New("transcription engine is closed")

// newGPUThread starts the thread and loads the decoder on it, returning
// load's error.
func newGPUThread(load func() (decoder, error), idle time.Duration) (*gpuThread, error) {
	t := &gpuThread{load: load, idle: idle, jobs: make(chan func()), now: time.Now}
	t.last = t.now()
	go t.run()
	var err error
	t.do(func() { err = t.ensure() })
	if err != nil {
		t.close()
		return nil, err
	}
	t.schedule()
	return t, nil
}

func (t *gpuThread) run() {
	// Never unlocked: the thread ends with the goroutine, taking ONNX
	// Runtime's per-thread state with it.
	runtime.LockOSThread()
	for f := range t.jobs {
		f()
	}
}

// enter registers a caller that will send to jobs, unless closed; it
// must call t.users.Done after.
func (t *gpuThread) enter() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.users.Add(1)
	return true
}

// do runs f on the thread and waits for it.
func (t *gpuThread) do(f func()) {
	done := make(chan struct{})
	t.jobs <- func() { defer close(done); f() }
	<-done
}

// ensure loads the decoder if it isn't loaded. On the thread only.
func (t *gpuThread) ensure() error {
	if t.dec != nil {
		return nil
	}
	dec, err := t.load()
	if err != nil {
		return err
	}
	t.dec = dec
	t.noteDecoder()
	return nil
}

// noteDecoder records whether the decoder is loaded and where it runs.
// On the thread only.
func (t *gpuThread) noteDecoder() {
	t.isLoaded.Store(t.dec != nil)
	if t.dec == nil {
		return // keeps where it last ran
	}
	g, ok := t.dec.(*gpuDecoder)
	t.onCPU.Store(!ok || g.cpu != nil)
}

func (t *gpuThread) decode(samples []float32) (*Result, error) {
	if !t.enter() {
		return nil, errClosed
	}
	defer t.users.Done()
	t.mu.Lock()
	t.inflight++
	t.mu.Unlock()

	var res *Result
	var err error
	t.do(func() {
		if err = t.ensure(); err == nil {
			res, err = t.dec.decode(samples)
			t.noteDecoder()
		}
	})

	t.mu.Lock()
	t.inflight--
	t.last = t.now()
	t.mu.Unlock()
	t.schedule()
	return res, err
}

// Hold keeps the decoder loaded until release is called, loading it now
// in the background if it was released, so the first utterance of a
// recording doesn't wait for it.
func (t *gpuThread) Hold() (release func()) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return func() {}
	}
	t.holds++
	t.mu.Unlock()
	if t.enter() {
		go func() {
			defer t.users.Done()
			t.do(func() {
				if err := t.ensure(); err != nil {
					fmt.Printf("Transcription: loading the model: %v\n", err)
				}
			})
		}()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			t.holds--
			t.last = t.now()
			t.mu.Unlock()
			t.schedule()
		})
	}
}

// schedule arms the release timer for idle after the last use, unless a
// hold or decode is under way: ending one calls schedule again.
func (t *gpuThread) schedule() {
	if t.idle <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.holds > 0 || t.inflight > 0 {
		return
	}
	wait := max(t.idle-t.now().Sub(t.last), time.Millisecond)
	if t.timer == nil {
		t.timer = time.AfterFunc(wait, t.releaseIfIdle)
	} else {
		t.timer.Reset(wait)
	}
}

// idleNow reports whether the decoder may be released. Caller holds mu.
func (t *gpuThread) idleNow() bool {
	return !t.closed && t.holds == 0 && t.inflight == 0 && t.now().Sub(t.last) >= t.idle
}

func (t *gpuThread) releaseIfIdle() {
	t.fires.Add(1)
	t.mu.Lock()
	ok := t.idleNow()
	t.mu.Unlock()
	if !ok {
		t.schedule()
		return
	}
	if !t.enter() {
		return
	}
	defer t.users.Done()
	t.do(func() {
		// Checked again on the thread: a decode or Hold may have come in.
		t.mu.Lock()
		ok := t.idleNow()
		t.mu.Unlock()
		if ok && t.dec != nil {
			t.dec.close()
			t.dec = nil
			t.noteDecoder()
			fmt.Printf("Transcription: model released after %s unused; it loads again when needed\n", t.idle)
		}
	})
}

// Loaded reports whether the decoder is loaded, without waiting for a
// decode under way.
func (t *gpuThread) Loaded() bool { return t.isLoaded.Load() }

// Device is "gpu", or "cpu" if the decoder runs on the CPU because the
// GPU wasn't usable when it loaded or failed since.
func (t *gpuThread) Device() string {
	if t.onCPU.Load() {
		return "cpu"
	}
	return "gpu"
}

func (t *gpuThread) close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	if t.timer != nil {
		t.timer.Stop()
	}
	t.mu.Unlock()
	t.users.Wait()
	t.do(func() {
		if t.dec != nil {
			t.dec.close()
			t.dec = nil
		}
		t.noteDecoder()
	})
	close(t.jobs)
}

// Hold keeps e's model loaded until release is called, if e releases its
// model when idle (a GPU engine); otherwise it does nothing. Recordings
// hold their engine from start to stop.
func Hold(e Engine) (release func()) {
	if h, ok := e.(interface{ Hold() func() }); ok {
		return h.Hold()
	}
	return func() {}
}

// Loaded reports whether e's model is in memory now. Only an engine that
// releases its model when idle (a GPU engine) can say false; the next
// transcription then loads it first.
func Loaded(e Engine) bool {
	if l, ok := e.(interface{ Loaded() bool }); ok {
		return l.Loaded()
	}
	return true
}

// Device is where e's model runs: "gpu" or "cpu".
func Device(e Engine) string {
	if d, ok := e.(interface{ Device() string }); ok {
		return d.Device()
	}
	return "cpu"
}
