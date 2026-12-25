package transcribe

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// threadDecoder records the OS thread and overlap of each call.
type threadDecoder struct {
	mu      sync.Mutex
	threads map[int]bool
	active  atomic.Int32
	overlap atomic.Bool
	closed  atomic.Bool
	calls   atomic.Int32
}

func (d *threadDecoder) note() {
	d.mu.Lock()
	d.threads[osThreadID()] = true
	d.mu.Unlock()
}

func (d *threadDecoder) decode(s []float32) (*Result, error) {
	d.note()
	if d.active.Add(1) > 1 {
		d.overlap.Store(true)
	}
	time.Sleep(time.Millisecond)
	d.active.Add(-1)
	d.calls.Add(1)
	return &Result{Text: "words"}, nil
}

func (d *threadDecoder) close() { d.note(); d.closed.Store(true) }

type loads struct {
	mu   sync.Mutex
	decs []*threadDecoder
	tids map[int]bool
}

func (l *loads) load() (decoder, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tids[osThreadID()] = true
	d := &threadDecoder{threads: map[int]bool{}}
	l.decs = append(l.decs, d)
	return d, nil
}

func (l *loads) count() int { l.mu.Lock(); defer l.mu.Unlock(); return len(l.decs) }
func (l *loads) last() *threadDecoder {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.decs[len(l.decs)-1]
}

func newLoads() *loads { return &loads{tids: map[int]bool{}} }

func TestGPUThreadOneThreadNoOverlap(t *testing.T) {
	l := newLoads()
	th, err := newGPUThread(l.load, 0)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ { // mic and speakers, and then some
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if r, err := th.decode(make([]float32, 160)); err != nil || r.Text != "words" {
					t.Errorf("decode = %v, %v", r, err)
				}
			}
		}()
	}
	wg.Wait()
	th.close()
	d := l.last()
	if l.count() != 1 || d.calls.Load() != 160 {
		t.Fatalf("%d loads, %d decodes; want 1, 160", l.count(), d.calls.Load())
	}
	if d.overlap.Load() {
		t.Error("decodes overlapped")
	}
	all := map[int]bool{}
	for tid := range d.threads {
		all[tid] = true
	}
	for tid := range l.tids {
		all[tid] = true
	}
	if osThreadID() != 0 && len(all) != 1 {
		t.Errorf("load, decodes and close ran on %d OS threads, want 1", len(all))
	}
	if !d.closed.Load() {
		t.Error("close didn't release the decoder")
	}
	if _, err := th.decode(make([]float32, 160)); !errors.Is(err, errClosed) {
		t.Errorf("decode after close: %v", err)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestGPUThreadReleasesWhenIdle(t *testing.T) {
	l := newLoads()
	const idle = 60 * time.Millisecond
	th, err := newGPUThread(l.load, idle)
	if err != nil {
		t.Fatal(err)
	}
	defer th.close()

	waitFor(t, "release after idle", func() bool { return !th.loaded() })
	if !l.last().closed.Load() {
		t.Fatal("released decoder wasn't closed")
	}
	// The next decode loads it again.
	if _, err := th.decode(make([]float32, 160)); err != nil || l.count() != 2 || !th.loaded() {
		t.Fatalf("decode after release: %v, %d loads", err, l.count())
	}

	// A hold keeps it loaded past idle, and loads it if it was released.
	waitFor(t, "second release", func() bool { return !th.loaded() })
	release := th.Hold()
	waitFor(t, "load on hold", func() bool { return th.loaded() })
	// An utterance, then a silence longer than idle while still recording.
	if _, err := th.decode(make([]float32, 160)); err != nil {
		t.Fatal(err)
	}
	fires := th.fires.Load()
	time.Sleep(3 * idle)
	if n := th.fires.Load() - fires; n > 1 {
		t.Errorf("release timer fired %d times while held; it shouldn't spin", n)
	}
	if !th.loaded() || l.count() != 3 {
		t.Fatalf("held: loaded %v, %d loads; want true, 3", th.loaded(), l.count())
	}
	release()
	release() // twice is harmless
	waitFor(t, "release after the hold ends", func() bool { return !th.loaded() })
	if l.count() != 3 {
		t.Errorf("%d loads, want 3", l.count())
	}
}

func TestGPUThreadKeepsLoadedWithoutIdle(t *testing.T) {
	l := newLoads()
	th, err := newGPUThread(l.load, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer th.close()
	time.Sleep(50 * time.Millisecond)
	if !th.loaded() {
		t.Error("released with idle 0")
	}
}

func TestGPUThreadLoadError(t *testing.T) {
	_, err := newGPUThread(func() (decoder, error) { return nil, errors.New("no model") }, time.Minute)
	if err == nil || err.Error() != "no model" {
		t.Errorf("err = %v", err)
	}
}

func TestHoldOnEngine(t *testing.T) {
	l := newLoads()
	th, err := newGPUThread(l.load, 0)
	if err != nil {
		t.Fatal(err)
	}
	e := &parakeetEngine{decoder: th}
	defer e.Close()
	release := Hold(e)
	th.mu.Lock()
	holds := th.holds
	th.mu.Unlock()
	if holds != 1 {
		t.Fatalf("holds = %d", holds)
	}
	release()
	// An engine without a releasable model: nothing to hold.
	Hold(&parakeetEngine{decoder: &fakeDecoder{}})()
}
