// Package sttapi lets other programs of the user's transcribe audio clips
// with the daemon's loaded model (turned on by [dictation] api), so a
// dictation feature elsewhere, such as battosai's web UI, doesn't load a
// second copy of it.
//
// It is HTTP/1.1 over the Unix socket $XDG_RUNTIME_DIR/tomoe/stt.sock,
// mode 0600 in a 0700 directory, so only the user's own processes can
// connect; there is no other auth. API version 1 (docs/dictation-api.md):
//
//	GET  /v1/health                → {"ok":true,"api":1,"version":…,"device":"gpu"|"cpu",
//	                                  "languages":[…],"default_language":…,"loaded":bool}
//	POST /v1/transcribe?lang=en    body: the audio, Content-Type audio/wav (or webm,
//	                               ogg, mpeg, mp4, flac through ffmpeg)
//	                               → {"text":…,"language":…,"duration":s,
//	                                  "segments":[{"start":s,"end":s,"text":…}]}
//
//	POST /v1/jobs?lang=en, GET|DELETE /v1/jobs/{id}: long recordings in the
//	background (jobs.go)
//
// Errors are {"error":"…"} with 400 (unknown language, empty or
// undecodable audio), 405, 413 (over 25 MB or 10 minutes), 415 (type),
// 503 (busy or shutting down; Retry-After: 1), 504 (no result within
// 120 s plus the clip's length)
// or 500. One clip is transcribed at a time and a few more may wait;
// beyond that a request gets 503 at once.
package sttapi

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/toolpath"
	"github.com/sosuke-ai/tomoe-pc/internal/transcribe"
)

// API is the protocol version /v1/health reports.
const API = 1

const (
	sampleRate = 16000

	// Defaults for a zero Server field.
	defaultMaxBytes    = 25 << 20
	defaultMaxDuration = 10 * time.Minute
	defaultTimeout     = 120 * time.Second
	defaultWaiting     = 3
)

// Engines is what the server transcribes with: the daemon's
// *transcribe.EngineSet.
type Engines interface {
	Get(lang string) transcribe.Engine
	Languages() []string
	DefaultLang() string
}

// Server answers the API. Zero limits take the defaults above.
type Server struct {
	Engines Engines
	Version string

	MaxBytes    int64         // request body cap
	MaxDuration time.Duration // audio length cap
	Timeout     time.Duration // per request, waiting included, plus the clip's length
	Waiting     int           // requests that may wait behind the one running

	// Jobs (see jobs.go). VADPath is the speech detector model jobs split
	// audio with.
	VADPath        string
	MaxJobBytes    int64
	MaxJobDuration time.Duration
	JobRetention   time.Duration // finished jobs are removed after this
	MaxJobs        int           // queued or running at once

	// decodeFFmpeg turns any audio ffmpeg reads into 16 kHz mono samples;
	// tests replace it.
	decodeFFmpeg func(ctx context.Context, audio []byte, maxDur time.Duration) ([]float32, error)

	decodeToRaw  func(ctx context.Context, src, dst string, maxDur time.Duration) (float64, error)
	newSegmenter func() (segmenter, error)
	noVAD        bool
	jobs         jobsState
	// dictWaiting counts clips waiting for the engine; jobs let them go
	// first.
	dictWaiting atomic.Int32

	once     sync.Once
	slots    chan struct{} // held from arrival to response: running + waiting
	run      chan struct{} // held while transcribing
	closed   chan struct{}
	mu       sync.Mutex // guards stopping and wg.Add against stop's wg.Wait
	stopping bool
	wg       sync.WaitGroup // transcriptions under way, which may outlive their request
}

func (s *Server) init() {
	s.once.Do(func() {
		if s.MaxBytes <= 0 {
			s.MaxBytes = defaultMaxBytes
		}
		if s.MaxDuration <= 0 {
			s.MaxDuration = defaultMaxDuration
		}
		if s.Timeout <= 0 {
			s.Timeout = defaultTimeout
		}
		if s.Waiting <= 0 {
			s.Waiting = defaultWaiting
		}
		if s.decodeFFmpeg == nil {
			s.decodeFFmpeg = decodeWithFFmpeg
		}
		s.slots = make(chan struct{}, 1+s.Waiting)
		s.run = make(chan struct{}, 1)
		s.closed = make(chan struct{})
		s.noVAD = s.newSegmenter == nil && s.VADPath == ""
		s.initJobs()
	})
}

// SocketPath is $XDG_RUNTIME_DIR/tomoe/stt.sock, or
// $TMPDIR/tomoe-<uid>/stt.sock when XDG_RUNTIME_DIR isn't set (the
// control socket's directory).
func SocketPath() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return filepath.Join(os.TempDir(), fmt.Sprintf("tomoe-%d", os.Getuid()), "stt.sock")
	}
	return filepath.Join(dir, "tomoe", "stt.sock")
}

// Serve listens on path until stop is called, which stops taking
// requests, waits up to a few seconds for the ones under way to be
// answered, and then for any transcription still running, so the engines
// can be closed after. A stale socket file left by a crashed daemon is
// replaced; a live one (another daemon) is an error.
func (s *Server) Serve(path string) (stop func(), err error) {
	s.init()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); err == nil {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			_ = c.Close()
			return nil, fmt.Errorf("%s is in use by another daemon", path)
		}
		_ = os.Remove(path)
	}
	removeStaleJobFiles()
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() { _ = srv.Serve(ln) }()
	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			s.mu.Lock()
			s.stopping = true // no transcription starts after this
			s.mu.Unlock()
			close(s.closed) // waiting requests answer 503 now
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(ctx)
			_ = os.Remove(path)
			s.wg.Wait()
		})
	}, nil
}

// Handler serves the API (Serve uses it; tests call it directly).
func (s *Server) Handler() http.Handler {
	s.init()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/health", s.health)
	mux.HandleFunc("/v1/transcribe", s.transcribe)
	mux.HandleFunc("/v1/jobs", s.jobsHandler)
	mux.HandleFunc("/v1/jobs/", s.jobsHandler)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such endpoint; see /v1/health and /v1/transcribe")
	})
	return mux
}

type health struct {
	OK              bool     `json:"ok"`
	API             int      `json:"api"`
	Version         string   `json:"version"`
	Device          string   `json:"device"`
	Languages       []string `json:"languages"`
	DefaultLanguage string   `json:"default_language"`
	Loaded          bool     `json:"loaded"`
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "use GET")
		return
	}
	def := s.Engines.Get(s.Engines.DefaultLang())
	writeJSON(w, http.StatusOK, health{
		OK:              true,
		API:             API,
		Version:         s.Version,
		Device:          transcribe.Device(def),
		Languages:       s.languages(),
		DefaultLanguage: s.Engines.DefaultLang(),
		Loaded:          transcribe.Loaded(def),
	})
}

func (s *Server) languages() []string {
	l := append([]string(nil), s.Engines.Languages()...)
	sort.Strings(l)
	return l
}

// Response is /v1/transcribe's answer.
type Response struct {
	Text     string    `json:"text"`
	Language string    `json:"language"`
	Duration float64   `json:"duration"`
	Segments []Segment `json:"segments"`
}

// Segment is one stretch of speech, in seconds from the clip's start.
type Segment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

// audioTypes are the Content-Types accepted; true means 16-bit 16 kHz
// mono WAV may be decoded without ffmpeg.
var audioTypes = map[string]bool{
	"audio/wav": true, "audio/x-wav": true, "audio/wave": true, "audio/vnd.wave": true,
	"audio/webm": false, "audio/ogg": false, "audio/opus": false, "audio/mpeg": false,
	"audio/mp3": false, "audio/mp4": false, "audio/x-m4a": false, "audio/aac": false,
	"audio/flac": false, "audio/x-flac": false,
}

func (s *Server) transcribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed, "use POST with the audio as the body")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	wavType, ok := audioTypes[strings.ToLower(mediaType)]
	if err != nil || !ok {
		writeError(w, http.StatusUnsupportedMediaType,
			"Content-Type must be audio/wav, audio/webm, audio/ogg, audio/mpeg, audio/mp4 or audio/flac")
		return
	}
	lang := r.URL.Query().Get("lang")
	if lang == "" {
		lang = s.Engines.DefaultLang()
	}
	if !contains(s.Engines.Languages(), lang) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("no model for language %q; available: %s",
			lang, strings.Join(s.languages(), ", ")))
		return
	}
	if r.ContentLength > s.MaxBytes {
		writeError(w, http.StatusRequestEntityTooLarge, s.tooBig())
		return
	}

	// A place in line, or 503 now.
	select {
	case <-s.closed:
		busy(w, "Tomoe is shutting down")
		return
	default:
	}
	select {
	case s.slots <- struct{}{}:
	default:
		busy(w, "busy transcribing other clips; try again")
		return
	}
	released := false
	release := func() {
		if !released {
			released = true
			<-s.slots
		}
	}
	defer release()

	// The deadline is Timeout from arrival, extended by the clip's own
	// length once that's known: transcription takes time in proportion.
	start := time.Now()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	deadline := time.AfterFunc(s.Timeout, cancel)
	defer deadline.Stop()

	// A client that stops sending mustn't keep its place for ever.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(s.Timeout))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.MaxBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, s.tooBig())
		} else {
			writeError(w, http.StatusBadRequest, "reading the audio: "+err.Error())
		}
		return
	}
	if len(body) == 0 {
		writeError(w, http.StatusBadRequest, "empty body: send the audio as the request body")
		return
	}

	samples, err := s.decode(ctx, body, wavType)
	switch {
	case errors.Is(err, errTooLong):
		writeError(w, http.StatusRequestEntityTooLarge, s.tooBig())
		return
	case ctx.Err() != nil:
		s.timedOut(w, r, s.Timeout)
		return
	case err != nil:
		writeError(w, http.StatusBadRequest, "decoding the audio: "+err.Error())
		return
	}
	if len(samples) == 0 {
		writeError(w, http.StatusBadRequest, "decoding the audio: no audio in it")
		return
	}
	clip := time.Duration(len(samples)) * time.Second / sampleRate
	if clip > s.MaxDuration {
		writeError(w, http.StatusRequestEntityTooLarge, s.tooBig())
		return
	}
	if !deadline.Stop() {
		s.timedOut(w, r, s.Timeout) // the deadline had already passed
		return
	}
	deadline.Reset(time.Until(start.Add(s.Timeout + clip)))

	// Wait for the engine, ahead of any job.
	s.dictWaiting.Add(1)
	select {
	case s.run <- struct{}{}:
		s.dictWaiting.Add(-1)
	case <-s.closed:
		s.dictWaiting.Add(-1)
		busy(w, "Tomoe is shutting down")
		return
	case <-ctx.Done():
		s.dictWaiting.Add(-1)
		s.timedOut(w, r, s.Timeout+clip)
		return
	}
	// stop may have begun while this waited: then the engines are about to
	// be closed, and nothing may start on them.
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		<-s.run
		busy(w, "Tomoe is shutting down")
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()
	// The transcription can't be stopped once started, so it keeps its
	// place (and the engine) until it finishes, even if the request gives up.
	released = true
	type outcome struct {
		res *transcribe.Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		defer s.wg.Done()
		defer func() { <-s.run; <-s.slots }()
		res, err := s.Engines.Get(lang).TranscribeSamples(samples)
		done <- outcome{res, err}
	}()
	select {
	case o := <-done:
		if o.err != nil {
			writeError(w, http.StatusInternalServerError, "transcription failed: "+o.err.Error())
			return
		}
		writeJSON(w, http.StatusOK, response(o.res, lang, len(samples)))
	case <-ctx.Done():
		s.timedOut(w, r, s.Timeout+clip)
	}
}

func response(res *transcribe.Result, lang string, n int) Response {
	out := Response{
		Language: lang,
		Duration: round(float64(n) / sampleRate),
		Segments: []Segment{},
	}
	if res == nil {
		return out
	}
	out.Text = res.Text
	if res.Language != "" {
		out.Language = res.Language
	}
	for _, sg := range res.Segments {
		out.Segments = append(out.Segments, Segment{Start: round(sg.Start), End: round(sg.End), Text: sg.Text})
	}
	if len(out.Segments) == 0 && out.Text != "" {
		out.Segments = append(out.Segments, Segment{Start: 0, End: out.Duration, Text: out.Text})
	}
	return out
}

func round(x float64) float64 { return math.Round(x*1000) / 1000 }

func (s *Server) tooBig() string {
	return fmt.Sprintf("audio too large: at most %d MB and %s", s.MaxBytes>>20, s.MaxDuration)
}

func (s *Server) timedOut(w http.ResponseWriter, r *http.Request, limit time.Duration) {
	if r.Context().Err() != nil {
		return // the client went away; nobody to answer
	}
	writeError(w, http.StatusGatewayTimeout, fmt.Sprintf("no result within %s", limit.Round(time.Second)))
}

func busy(w http.ResponseWriter, why string) {
	w.Header().Set("Retry-After", "1")
	writeError(w, http.StatusServiceUnavailable, why)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

var errTooLong = errors.New("audio too long")

// decode returns the audio as 16 kHz mono samples: 16-bit PCM WAV at
// 16 kHz mono directly, anything else through ffmpeg.
func (s *Server) decode(ctx context.Context, audio []byte, wavType bool) ([]float32, error) {
	if wavType {
		samples, err := decodeWAV(audio)
		if err == nil {
			return samples, nil
		}
		if !errors.Is(err, errNeedsFFmpeg) {
			return nil, err
		}
	}
	return s.decodeFFmpeg(ctx, audio, s.MaxDuration)
}

var errNeedsFFmpeg = errors.New("WAV format needs ffmpeg")

// decodeWAV reads a 16-bit PCM, 16 kHz, mono WAV. Any other WAV is
// errNeedsFFmpeg. A data chunk whose size is 0 or runs past the end (as
// streaming writers leave it) takes the rest of the file.
func decodeWAV(b []byte) ([]float32, error) {
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, errors.New("not a WAV file (no RIFF/WAVE header)")
	}
	var fmtOK, sawFmt bool
	for p := 12; p+8 <= len(b); {
		id := string(b[p : p+4])
		size := int(binary.LittleEndian.Uint32(b[p+4 : p+8]))
		body := p + 8
		switch id {
		case "fmt ":
			if size < 16 || body+16 > len(b) {
				return nil, errors.New("WAV fmt chunk is cut short")
			}
			sawFmt = true
			format := binary.LittleEndian.Uint16(b[body:])
			channels := binary.LittleEndian.Uint16(b[body+2:])
			rate := binary.LittleEndian.Uint32(b[body+4:])
			bits := binary.LittleEndian.Uint16(b[body+14:])
			if format == 0xFFFE && size >= 40 && body+26 <= len(b) {
				format = binary.LittleEndian.Uint16(b[body+24:]) // WAVE_FORMAT_EXTENSIBLE sub-format
			}
			fmtOK = format == 1 && channels == 1 && rate == sampleRate && bits == 16
		case "data":
			if !sawFmt {
				return nil, errors.New("WAV data before its fmt chunk")
			}
			if !fmtOK {
				return nil, errNeedsFFmpeg
			}
			end := body + size
			if size == 0 || end > len(b) {
				end = len(b)
			}
			pcm := b[body:end]
			out := make([]float32, len(pcm)/2)
			for i := range out {
				out[i] = float32(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
			}
			return out, nil
		}
		p = body + size + size&1 // chunks are padded to even sizes
	}
	return nil, errors.New("WAV file has no data chunk")
}

// decodeWithFFmpeg decodes through a temporary file (some containers,
// such as MP4, can't be read from a pipe), stopping at maxDur plus a
// second so an oversized clip isn't decoded in full.
func decodeWithFFmpeg(ctx context.Context, audio []byte, maxDur time.Duration) ([]float32, error) {
	ffmpeg, err := toolpath.FFmpeg()
	if err != nil {
		return nil, fmt.Errorf("this format needs ffmpeg: %w", err)
	}
	f, err := os.CreateTemp("", "tomoe-stt-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, werr := f.Write(audio)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return nil, werr
	}
	cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error",
		"-protocol_whitelist", "file", // the input is untrusted: no playlists fetching URLs
		"-i", f.Name(), "-t", fmt.Sprintf("%.0f", (maxDur+time.Second).Seconds()),
		"-ar", fmt.Sprint(sampleRate), "-ac", "1", "-f", "s16le", "-acodec", "pcm_s16le", "pipe:1")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	pcm, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
			msg = msg[i+1:]
		}
		return nil, fmt.Errorf("ffmpeg couldn't read it: %s", msg)
	}
	out := make([]float32, len(pcm)/2)
	for i := range out {
		out[i] = float32(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
	}
	if time.Duration(len(out))*time.Second/sampleRate > maxDur {
		return nil, errTooLong
	}
	if len(out) == 0 {
		return nil, errors.New("no audio in it")
	}
	return out, nil
}
