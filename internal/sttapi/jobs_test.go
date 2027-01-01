package sttapi

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/transcribe"
)

// secondSegmenter ends a segment after every second of audio.
type secondSegmenter struct {
	pos, start int
	cur        []float32
	closed     bool
}

func (s *secondSegmenter) Accept(x []float32) []transcribe.SpeechSegment {
	var out []transcribe.SpeechSegment
	for _, v := range x {
		s.cur = append(s.cur, v)
		s.pos++
		if len(s.cur) == sampleRate {
			out = append(out, transcribe.SpeechSegment{Start: float64(s.start) / sampleRate, Samples: s.cur})
			s.cur, s.start = nil, s.pos
		}
	}
	return out
}

func (s *secondSegmenter) Flush() []transcribe.SpeechSegment {
	if len(s.cur) == 0 {
		return nil
	}
	seg := transcribe.SpeechSegment{Start: float64(s.start) / sampleRate, Samples: s.cur}
	s.cur = nil
	return []transcribe.SpeechSegment{seg}
}

func (s *secondSegmenter) Close() { s.closed = true }

// rawOf writes seconds of raw audio, or fails with err.
func rawOf(seconds float64, err error) func(context.Context, string, string, time.Duration) (float64, error) {
	return func(_ context.Context, src, dst string, maxDur time.Duration) (float64, error) {
		if _, serr := os.Stat(src); serr != nil {
			return 0, serr // the upload must exist while decoding
		}
		if err != nil {
			return 0, err
		}
		if seconds > maxDur.Seconds() {
			return 0, errTooLong
		}
		n := int(seconds * sampleRate)
		b := make([]byte, 2*n)
		for i := 0; i < n; i++ {
			binary.LittleEndian.PutUint16(b[2*i:], uint16(int16(1000)))
		}
		return seconds, os.WriteFile(dst, b, 0o600)
	}
}

// segEngine answers each segment with its length in samples, after gate.
type segEngine struct {
	fakeEngine
	mu    sync.Mutex
	order []string
	hold  chan struct{}
}

func (e *segEngine) TranscribeDirect(s []float32) (*transcribe.Result, error) {
	if e.hold != nil {
		<-e.hold
	}
	e.mu.Lock()
	e.order = append(e.order, "job")
	e.mu.Unlock()
	return &transcribe.Result{Text: "seg"}, nil
}

func jobServer(eng transcribe.Engine, decode func(context.Context, string, string, time.Duration) (float64, error)) *Server {
	s := &Server{Engines: fakeSet{"en": eng}}
	s.decodeToRaw = decode
	s.newSegmenter = func() (segmenter, error) { return &secondSegmenter{}, nil }
	return s
}

func getJob(t *testing.T, h http.Handler, id string) (int, jobView) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/v1/jobs/"+id, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var v jobView
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	return rec.Code, v
}

func waitJob(t *testing.T, h http.Handler, id string, state string) jobView {
	t.Helper()
	var v jobView
	waitFor(t, func() bool { _, v = getJob(t, h, id); return v.State == state })
	return v
}

func TestJobRunsToTheEnd(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir()) // to check for leftovers in it
	s := jobServer(&segEngine{}, rawOf(3.5, nil))
	h := s.Handler()
	rec, m := post(t, h, "/v1/jobs?lang=en", "audio/mpeg", []byte("mp3 bytes"))
	if rec.Code != 202 || m["state"] != "queued" || m["id"] == "" {
		t.Fatalf("%d %v", rec.Code, m)
	}
	id := m["id"].(string)
	v := waitJob(t, h, id, jobDone)
	if v.Duration != 3.5 || v.DoneSeconds != 3.5 || len(v.Segments) != 4 || v.Text == nil ||
		*v.Text != "seg seg seg seg" || v.Language != "en" ||
		v.Segments[3] != (Segment{Start: 3, End: 3.5, Text: "seg"}) {
		t.Errorf("%+v", v)
	}
	// Temp files are gone.
	if ents, _ := os.ReadDir(os.TempDir()); len(ents) > 0 {
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), "tomoe-job-") {
				t.Errorf("left behind: %s", e.Name())
			}
		}
	}
	// Removing a finished job.
	req := httptest.NewRequest(http.MethodDelete, "/v1/jobs/"+id, nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Errorf("delete: %d", rr.Code)
	}
	if code, _ := getJob(t, h, id); code != 404 {
		t.Errorf("after delete: %d", code)
	}
}

func TestJobProgressAndCancel(t *testing.T) {
	eng := &segEngine{hold: make(chan struct{})}
	s := jobServer(eng, rawOf(30, nil))
	h := s.Handler()
	_, m := post(t, h, "/v1/jobs", "audio/wav", []byte("RIFF"))
	id := m["id"].(string)
	eng.hold <- struct{}{} // one segment done
	eng.hold <- struct{}{}
	waitFor(t, func() bool { _, v := getJob(t, h, id); return v.DoneSeconds >= 1 })
	_, v := getJob(t, h, id)
	if v.State != jobRunning || v.Duration != 30 || v.Text != nil {
		t.Errorf("mid-job: %+v", v)
	}
	req := httptest.NewRequest(http.MethodDelete, "/v1/jobs/"+id, nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"cancelled"`) {
		t.Errorf("cancel: %d %s", rr.Code, rr.Body.String())
	}
	close(eng.hold)
	v = waitJob(t, h, id, jobCancelled)
	if v.DoneSeconds >= 30 {
		t.Errorf("cancelled job ran to the end: %+v", v)
	}
}

func TestDictationGoesFirstDuringAJob(t *testing.T) {
	// Every job segment waits for hold; a dictation clip sent mid-job must
	// be answered before the job's next segment.
	eng := &segEngine{hold: make(chan struct{})}
	s := jobServer(eng, rawOf(10, nil))
	s.Engines = fakeSet{"en": eng}
	h := s.Handler()
	_, m := post(t, h, "/v1/jobs", "audio/wav", []byte("RIFF"))
	id := m["id"].(string)
	eng.hold <- struct{}{} // first segment runs
	waitFor(t, func() bool { _, v := getJob(t, h, id); return v.DoneSeconds >= 1 })
	// The job is now waiting on hold inside its second segment, holding the
	// engine; the clip queues behind it, then must beat the third.
	done := make(chan int, 1)
	go func() {
		rec, _ := post(t, h, "/v1/transcribe", "audio/wav", wav(16000, 1, 160))
		eng.mu.Lock()
		eng.order = append(eng.order, "clip")
		eng.mu.Unlock()
		done <- rec.Code
	}()
	waitFor(t, func() bool { return s.dictWaiting.Load() == 1 })
	eng.hold <- struct{}{} // second segment finishes; the clip goes next
	if c := <-done; c != 200 {
		t.Fatalf("clip: %d", c)
	}
	close(eng.hold)
	waitJob(t, h, id, jobDone)
	eng.mu.Lock()
	defer eng.mu.Unlock()
	if strings.Join(eng.order[:3], ",") != "job,job,clip" {
		t.Errorf("order %v", eng.order)
	}
}

func TestJobErrors(t *testing.T) {
	s := jobServer(&segEngine{}, rawOf(1, errors.New("ffmpeg couldn't read it: junk")))
	s.MaxJobBytes = 100
	h := s.Handler()

	_, m := post(t, h, "/v1/jobs", "audio/ogg", []byte("junk"))
	v := waitJob(t, h, m["id"].(string), jobFailed)
	if !strings.Contains(v.Error, "junk") {
		t.Errorf("failed job: %+v", v)
	}
	if rec, _ := post(t, h, "/v1/jobs", "audio/ogg", make([]byte, 200)); rec.Code != 413 {
		t.Errorf("over the byte cap: %d", rec.Code)
	}
	if rec, _ := post(t, h, "/v1/jobs", "text/plain", []byte("x")); rec.Code != 415 {
		t.Errorf("type: %d", rec.Code)
	}
	if rec, _ := post(t, h, "/v1/jobs?lang=fr", "audio/ogg", []byte("x")); rec.Code != 400 {
		t.Errorf("lang: %d", rec.Code)
	}
	if rec, _ := post(t, h, "/v1/jobs", "audio/ogg", nil); rec.Code != 400 {
		t.Errorf("empty: %d", rec.Code)
	}
	if code, _ := getJob(t, h, "nope"); code != 404 {
		t.Errorf("unknown id: %d", code)
	}

	long := jobServer(&segEngine{}, rawOf(20, nil))
	long.MaxJobDuration = 10 * time.Second
	_, m = post(t, long.Handler(), "/v1/jobs", "audio/ogg", []byte("x"))
	if v := waitJob(t, long.Handler(), m["id"].(string), jobFailed); !strings.Contains(v.Error, "too large") {
		t.Errorf("too long: %+v", v)
	}

	noVAD := &Server{Engines: fakeSet{"en": &segEngine{}}}
	if rec, _ := post(t, noVAD.Handler(), "/v1/jobs", "audio/ogg", []byte("x")); rec.Code != 503 {
		t.Errorf("no speech detector: %d", rec.Code)
	}
}

func TestJobQueueFull(t *testing.T) {
	eng := &segEngine{hold: make(chan struct{})}
	s := jobServer(eng, rawOf(2, nil))
	s.MaxJobs = 2
	h := s.Handler()
	for i := 0; i < 2; i++ {
		if rec, m := post(t, h, "/v1/jobs", "audio/ogg", []byte("x")); rec.Code != 202 {
			t.Fatalf("job %d: %d %v", i, rec.Code, m)
		}
	}
	rec, _ := post(t, h, "/v1/jobs", "audio/ogg", []byte("x"))
	if rec.Code != 503 || rec.Header().Get("Retry-After") != "1" {
		t.Errorf("third job: %d", rec.Code)
	}
	close(eng.hold)
}

func TestOldJobsAreRemoved(t *testing.T) {
	s := jobServer(&segEngine{}, rawOf(1, nil))
	h := s.Handler()
	_, m := post(t, h, "/v1/jobs", "audio/ogg", []byte("x"))
	id := m["id"].(string)
	waitJob(t, h, id, jobDone)
	s.JobRetention = time.Nanosecond
	time.Sleep(time.Millisecond)
	s.removeOld()
	if code, _ := getJob(t, h, id); code != 404 {
		t.Errorf("old job still there: %d", code)
	}
}

func TestStopCancelsJobs(t *testing.T) {
	eng := &segEngine{hold: make(chan struct{})}
	s := jobServer(eng, rawOf(30, nil))
	dir := t.TempDir()
	stop, err := s.Serve(dir + "/stt.sock")
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	_, m := post(t, h, "/v1/jobs", "audio/ogg", []byte("x"))
	_, m2 := post(t, h, "/v1/jobs", "audio/ogg", []byte("x"))
	eng.hold <- struct{}{}
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("stop returned while a segment still ran")
	case <-time.After(50 * time.Millisecond):
	}
	close(eng.hold)
	<-stopped
	for _, id := range []string{m["id"].(string), m2["id"].(string)} {
		if _, v := getJob(t, h, id); v.State != jobCancelled {
			t.Errorf("%s after stop: %+v", id, v)
		}
	}
}

func TestCancelDuringDecode(t *testing.T) {
	decoding := make(chan struct{})
	s := jobServer(&segEngine{}, func(ctx context.Context, _, _ string, _ time.Duration) (float64, error) {
		close(decoding)
		<-ctx.Done() // a long ffmpeg run, stopped by the cancel
		return 0, ctx.Err()
	})
	h := s.Handler()
	_, m := post(t, h, "/v1/jobs", "audio/ogg", []byte("x"))
	id := m["id"].(string)
	<-decoding
	req := httptest.NewRequest(http.MethodDelete, "/v1/jobs/"+id, nil)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if v := waitJob(t, h, id, jobCancelled); v.Error != "" {
		t.Errorf("%+v", v)
	}
}

// flakyEngine fails its second segment.
type flakyEngine struct {
	segEngine
	n int
}

func (e *flakyEngine) TranscribeDirect(s []float32) (*transcribe.Result, error) {
	e.n++
	if e.n == 2 {
		return nil, errors.New("decoder hiccup")
	}
	return &transcribe.Result{Text: "seg"}, nil
}

func TestOneFailedSegmentDoesntFailTheJob(t *testing.T) {
	s := jobServer(&flakyEngine{}, rawOf(3, nil))
	h := s.Handler()
	_, m := post(t, h, "/v1/jobs", "audio/ogg", []byte("x"))
	v := waitJob(t, h, m["id"].(string), jobDone)
	if len(v.Segments) != 2 || v.DoneSeconds != 3 || v.Segments[1].Start != 2 {
		t.Errorf("%+v", v)
	}

	broken := jobServer(&fakeEngine{err: errors.New("engine gone")}, rawOf(2, nil))
	_, m = post(t, broken.Handler(), "/v1/jobs", "audio/ogg", []byte("x"))
	if v := waitJob(t, broken.Handler(), m["id"].(string), jobFailed); !strings.Contains(v.Error, "engine gone") {
		t.Errorf("every segment failing: %+v", v)
	}
}

func TestUploadCutOffByStop(t *testing.T) {
	s := jobServer(&segEngine{}, rawOf(1, nil))
	stop, err := s.Serve(t.TempDir() + "/stt.sock")
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	pr, pw := io.Pipe()
	code := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/v1/jobs", pr)
		req.Header.Set("Content-Type", "audio/ogg")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		code <- rec.Code
	}()
	_, _ = pw.Write([]byte("first part"))
	stop()
	// More data wakes the reader, which sees the stop; the handler may
	// stop reading, so the write must not block the test.
	go func() { _, _ = pw.Write([]byte("second part")); _ = pw.Close() }()
	if c := <-code; c != 503 {
		t.Errorf("upload during stop: %d, want 503", c)
	}
	_ = pr.Close()
	s.jobs.mu.Lock()
	n := len(s.jobs.byID)
	s.jobs.mu.Unlock()
	if n != 0 {
		t.Errorf("%d jobs registered after stop", n)
	}
	if rec, _ := post(t, h, "/v1/jobs", "audio/ogg", []byte("x")); rec.Code != 503 {
		t.Errorf("job after stop: %d", rec.Code)
	}
}
