package sttapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/transcribe"
)

// fakeEngine returns the number of samples as text, after gate (if set)
// lets it.
type fakeEngine struct {
	mu      sync.Mutex
	calls   int
	gate    chan struct{}
	started chan struct{}
	err     error
	res     *transcribe.Result
}

func (f *fakeEngine) TranscribeSamples(s []float32) (*transcribe.Result, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.started != nil {
		f.started <- struct{}{}
	}
	if f.gate != nil {
		<-f.gate
	}
	if f.err != nil {
		return nil, f.err
	}
	if f.res != nil {
		return f.res, nil
	}
	return &transcribe.Result{Text: "hello world", Segments: []transcribe.Segment{
		{Start: 0.5, End: 1.25, Text: "hello"}, {Start: 1.5, End: 1.9, Text: "world"},
	}}, nil
}
func (f *fakeEngine) TranscribeDirect(s []float32) (*transcribe.Result, error) {
	return f.TranscribeSamples(s)
}
func (f *fakeEngine) TranscribeFile(string) (*transcribe.Result, error) { return nil, errors.New("no") }
func (f *fakeEngine) Close()                                            {}

type fakeSet map[string]transcribe.Engine

func (s fakeSet) Get(l string) transcribe.Engine {
	if e, ok := s[l]; ok {
		return e
	}
	return s["en"]
}
func (s fakeSet) Languages() []string {
	var l []string
	for k := range s {
		l = append(l, k)
	}
	return l
}
func (s fakeSet) DefaultLang() string { return "en" }

// wav makes a 16-bit PCM WAV of n samples.
func wav(rate uint32, channels uint16, n int) []byte {
	var b bytes.Buffer
	data := n * 2 * int(channels)
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+data))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), channels, rate,
		rate * uint32(channels) * 2, channels * 2, uint16(16)} {
		if err := binary.Write(&b, binary.LittleEndian, v); err != nil {
			panic(err)
		}
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(data))
	for i := 0; i < n*int(channels); i++ {
		_ = binary.Write(&b, binary.LittleEndian, int16(i%2*16384))
	}
	return b.Bytes()
}

func post(t *testing.T, h http.Handler, path, ctype string, body []byte) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("%s: not JSON: %q", path, rec.Body.String())
	}
	return rec, m
}

func TestTranscribeWAV(t *testing.T) {
	en := &fakeEngine{}
	s := &Server{Engines: fakeSet{"en": en, "bn": &fakeEngine{}}, Version: "1.2.3"}
	rec, m := post(t, s.Handler(), "/v1/transcribe?lang=en", "audio/wav", wav(16000, 1, 32000))
	if rec.Code != 200 {
		t.Fatalf("status %d: %v", rec.Code, m)
	}
	var r Response
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	if r.Text != "hello world" || r.Language != "en" || r.Duration != 2 || len(r.Segments) != 2 ||
		r.Segments[0] != (Segment{Start: 0.5, End: 1.25, Text: "hello"}) {
		t.Errorf("response %+v", r)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type %q", ct)
	}
}

func TestTranscribeNoSpeech(t *testing.T) {
	s := &Server{Engines: fakeSet{"en": &fakeEngine{res: &transcribe.Result{}}}}
	rec, _ := post(t, s.Handler(), "/v1/transcribe", "audio/wav", wav(16000, 1, 1600))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"segments":[]`) ||
		!strings.Contains(rec.Body.String(), `"text":""`) {
		t.Errorf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestTranscribeOneSegmentWhenEngineGivesNone(t *testing.T) {
	s := &Server{Engines: fakeSet{"en": &fakeEngine{res: &transcribe.Result{Text: "hi", Language: "en"}}}}
	rec, _ := post(t, s.Handler(), "/v1/transcribe", "audio/wav", wav(16000, 1, 8000))
	var r Response
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	if len(r.Segments) != 1 || r.Segments[0] != (Segment{Start: 0, End: 0.5, Text: "hi"}) {
		t.Errorf("%+v", r)
	}
}

func TestOtherFormatsGoThroughFFmpeg(t *testing.T) {
	var got []byte
	s := &Server{Engines: fakeSet{"en": &fakeEngine{}}}
	s.init()
	s.decodeFFmpeg = func(_ context.Context, a []byte, _ time.Duration) ([]float32, error) {
		got = a
		return make([]float32, 16000), nil
	}
	for _, c := range []struct {
		ctype string
		body  []byte
	}{
		{"audio/webm;codecs=opus", []byte("webm bytes")},
		{"audio/ogg", []byte("ogg")},
		{"audio/mpeg", []byte("mp3")},
		{"audio/wav", wav(44100, 2, 100)}, // not 16 kHz mono: ffmpeg resamples
	} {
		got = nil
		rec, m := post(t, s.Handler(), "/v1/transcribe", c.ctype, c.body)
		if rec.Code != 200 || !bytes.Equal(got, c.body) {
			t.Errorf("%s: %d %v (ffmpeg got %d bytes)", c.ctype, rec.Code, m, len(got))
		}
	}
}

func TestTranscribeErrors(t *testing.T) {
	s := &Server{Engines: fakeSet{"en": &fakeEngine{}, "bn": &fakeEngine{}}, MaxBytes: 1000, MaxDuration: time.Second}
	h := s.Handler()
	cases := []struct {
		name, path, ctype string
		body              []byte
		want              int
		msg               string
	}{
		{"language", "/v1/transcribe?lang=fr", "audio/wav", wav(16000, 1, 10), 400, "available: bn, en"},
		{"type", "/v1/transcribe", "text/plain", []byte("x"), 415, "Content-Type"},
		{"no type", "/v1/transcribe", "", []byte("x"), 415, "Content-Type"},
		{"empty", "/v1/transcribe", "audio/wav", nil, 400, "empty body"},
		{"not wav", "/v1/transcribe", "audio/wav", []byte("hello there, not a wav"), 400, "RIFF"},
		{"bytes", "/v1/transcribe", "audio/wav", make([]byte, 2000), 413, "too large"},
	}
	for _, c := range cases {
		rec, m := post(t, h, c.path, c.ctype, c.body)
		if rec.Code != c.want || !strings.Contains(m["error"].(string), c.msg) {
			t.Errorf("%s: %d %v, want %d %q", c.name, rec.Code, m, c.want, c.msg)
		}
	}

	long := &Server{Engines: fakeSet{"en": &fakeEngine{}}, MaxDuration: time.Second}
	rec, m := post(t, long.Handler(), "/v1/transcribe", "audio/wav", wav(16000, 1, 17000))
	if rec.Code != 413 {
		t.Errorf("over 1 s: %d %v", rec.Code, m)
	}

	req := httptest.NewRequest(http.MethodGet, "/v1/transcribe", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 405 || rr.Header().Get("Allow") != "POST" {
		t.Errorf("GET transcribe: %d", rr.Code)
	}

	failing := &Server{Engines: fakeSet{"en": &fakeEngine{err: errors.New("boom")}}}
	rec, m = post(t, failing.Handler(), "/v1/transcribe", "audio/wav", wav(16000, 1, 100))
	if rec.Code != 500 || !strings.Contains(m["error"].(string), "boom") {
		t.Errorf("engine error: %d %v", rec.Code, m)
	}
}

func TestBusyAnswers503(t *testing.T) {
	en := &fakeEngine{gate: make(chan struct{}), started: make(chan struct{}, 10)}
	s := &Server{Engines: fakeSet{"en": en}, Waiting: 2}
	h := s.Handler()
	body := wav(16000, 1, 160)

	codes := make(chan int, 3)
	for i := 0; i < 3; i++ { // one running, two waiting
		go func() {
			rec, _ := post(t, h, "/v1/transcribe", "audio/wav", body)
			codes <- rec.Code
		}()
	}
	<-en.started
	waitFor(t, func() bool { return len(s.slots) == 3 })
	rec, m := post(t, h, "/v1/transcribe", "audio/wav", body)
	if rec.Code != 503 || rec.Header().Get("Retry-After") != "1" {
		t.Errorf("fourth request: %d %v", rec.Code, m)
	}
	close(en.gate)
	for i := 0; i < 3; i++ {
		if c := <-codes; c != 200 {
			t.Errorf("queued request: %d", c)
		}
	}
	if en.calls != 3 {
		t.Errorf("%d transcriptions, want 3", en.calls)
	}
	if len(s.slots) != 0 || len(s.run) != 0 {
		t.Errorf("slots %d, run %d left taken", len(s.slots), len(s.run))
	}
}

func TestTimeoutAnswers504AndKeepsTheEngineBusy(t *testing.T) {
	en := &fakeEngine{gate: make(chan struct{}), started: make(chan struct{}, 1)}
	s := &Server{Engines: fakeSet{"en": en}, Timeout: 50 * time.Millisecond}
	rec, m := post(t, s.Handler(), "/v1/transcribe", "audio/wav", wav(16000, 1, 160))
	if rec.Code != 504 {
		t.Fatalf("%d %v", rec.Code, m)
	}
	// The transcription still runs, holding the engine, until it's done.
	if len(s.run) != 1 {
		t.Error("engine freed while a transcription still runs")
	}
	close(en.gate)
	waitFor(t, func() bool { return len(s.run) == 0 && len(s.slots) == 0 })
}

func TestHealth(t *testing.T) {
	s := &Server{Engines: fakeSet{"en": &fakeEngine{}, "bn": &fakeEngine{}}, Version: "1.2.3"}
	req := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	var h health
	if err := json.Unmarshal(rec.Body.Bytes(), &h); err != nil || rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	want := health{OK: true, API: 1, Version: "1.2.3", Device: "cpu", Languages: []string{"bn", "en"},
		DefaultLanguage: "en", Loaded: true}
	if h.OK != want.OK || h.API != want.API || h.Version != want.Version || h.Device != want.Device ||
		strings.Join(h.Languages, ",") != "bn,en" || h.DefaultLanguage != "en" || !h.Loaded {
		t.Errorf("health %+v", h)
	}
}

func TestDecodeWAV(t *testing.T) {
	s, err := decodeWAV(wav(16000, 1, 4))
	if err != nil || len(s) != 4 || s[1] != 0.5 {
		t.Errorf("%v %v", s, err)
	}
	// A streaming writer's size of 0: the rest of the file.
	b := wav(16000, 1, 4)
	binary.LittleEndian.PutUint32(b[40:], 0)
	if s, err := decodeWAV(b); err != nil || len(s) != 4 {
		t.Errorf("size 0: %v %v", s, err)
	}
	if _, err := decodeWAV(wav(48000, 1, 4)); !errors.Is(err, errNeedsFFmpeg) {
		t.Errorf("48 kHz: %v", err)
	}
	if _, err := decodeWAV(wav(16000, 1, 4)[:36]); err == nil {
		t.Error("no data chunk: no error")
	}
}

func TestServeOnSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "stt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "tomoe", "stt.sock")
	s := &Server{Engines: fakeSet{"en": &fakeEngine{}}}
	stop, err := s.Serve(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("socket mode %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Dir(path)); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", fi.Mode().Perm())
	}
	if _, err := (&Server{Engines: s.Engines}).Serve(path); err == nil {
		t.Error("a second server on a live socket: no error")
	}
	c := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	resp, err := c.Post("http://tomoe/v1/transcribe?lang=en", "audio/wav", bytes.NewReader(wav(16000, 1, 160)))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), "hello world") {
		t.Errorf("%d %s", resp.StatusCode, b)
	}
	stop()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("socket left behind after stop")
	}
	// A stale socket file is replaced.
	ln, _ := net.Listen("unix", path)
	ul := ln.(*net.UnixListener)
	ul.SetUnlinkOnClose(false)
	_ = ln.Close()
	stop2, err := (&Server{Engines: s.Engines}).Serve(path)
	if err != nil {
		t.Fatalf("stale socket: %v", err)
	}
	stop2()
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("timed out")
}

func TestEmptyWAVIs400(t *testing.T) {
	s := &Server{Engines: fakeSet{"en": &fakeEngine{}}}
	rec, m := post(t, s.Handler(), "/v1/transcribe", "audio/wav", wav(16000, 1, 0))
	if rec.Code != 400 || !strings.Contains(m["error"].(string), "no audio") {
		t.Errorf("%d %v", rec.Code, m)
	}
}

func TestNothingStartsAfterStop(t *testing.T) {
	// One transcription runs; another waits for the engine. stop() must
	// wait for the first, and the second must never start.
	en := &fakeEngine{gate: make(chan struct{}), started: make(chan struct{}, 2)}
	s := &Server{Engines: fakeSet{"en": en}}
	dir, err := os.MkdirTemp("", "stt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	stop, err := s.Serve(filepath.Join(dir, "stt.sock"))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	codes := make(chan int, 2)
	go func() { rec, _ := post(t, h, "/v1/transcribe", "audio/wav", wav(16000, 1, 160)); codes <- rec.Code }()
	<-en.started
	go func() { rec, _ := post(t, h, "/v1/transcribe", "audio/wav", wav(16000, 1, 160)); codes <- rec.Code }()
	waitFor(t, func() bool { return len(s.slots) == 2 })

	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	if c := <-codes; c != 503 {
		t.Errorf("waiting request: %d, want 503", c)
	}
	select {
	case <-stopped:
		t.Fatal("stop returned while a transcription still ran")
	case <-time.After(50 * time.Millisecond):
	}
	close(en.gate)
	<-stopped
	if c := <-codes; c != 200 {
		t.Errorf("running request: %d", c)
	}
	if en.calls != 1 {
		t.Errorf("%d transcriptions, want 1", en.calls)
	}
}

func TestTimeoutGrowsWithTheClip(t *testing.T) {
	// 50 ms base + a 1 s clip: a transcription taking 300 ms still answers.
	en := &fakeEngine{gate: make(chan struct{})}
	s := &Server{Engines: fakeSet{"en": en}, Timeout: 50 * time.Millisecond}
	go func() { time.Sleep(300 * time.Millisecond); close(en.gate) }()
	rec, m := post(t, s.Handler(), "/v1/transcribe", "audio/wav", wav(16000, 1, 16000))
	if rec.Code != 200 {
		t.Fatalf("%d %v", rec.Code, m)
	}
}
