package sttapi

// Jobs: transcribing long recordings (up to MaxJobDuration) in the
// background, a speech segment at a time, with dictation clips going
// first between segments.
//
//	POST   /v1/jobs?lang=en   body: the audio → 202 {"id":…,"state":"queued"}
//	GET    /v1/jobs/{id}      → the job (see jobView)
//	DELETE /v1/jobs/{id}      → cancels a queued or running job; removes a finished one
//
// Jobs live in memory: a daemon restart loses them, and finished ones are
// removed after JobRetention.

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/sosuke-ai/tomoe-pc/internal/toolpath"
	"github.com/sosuke-ai/tomoe-pc/internal/transcribe"
)

const (
	defaultMaxJobBytes    = 1 << 30
	defaultMaxJobDuration = 3 * time.Hour
	defaultJobRetention   = 24 * time.Hour
	defaultMaxJobs        = 8 // queued or running
	jobUploadTimeout      = 30 * time.Minute
	// jobMaxSpeech splits a job's speech into segments of at most this
	// many seconds. A dictation clip waits for the segment being
	// transcribed, so it bounds that wait (about a quarter of it on a GPU)
	// while keeping enough context for the model.
	jobMaxSpeech = 15
)

// Job states.
const (
	jobQueued    = "queued"
	jobRunning   = "running"
	jobDone      = "done"
	jobFailed    = "failed"
	jobCancelled = "cancelled"
)

type job struct {
	id      string
	lang    string
	upload  string // the uploaded file, removed once decoded
	created time.Time

	mu       sync.Mutex
	state    string
	duration float64
	done     float64
	segments []Segment
	err      string
	finished time.Time
	cancel   bool
	stop     func() // cancels the running job's decoding; nil when not running
}

// jobView is GET /v1/jobs/{id}'s answer.
type jobView struct {
	ID          string    `json:"id"`
	State       string    `json:"state"`
	Language    string    `json:"language"`
	Duration    float64   `json:"duration"`
	DoneSeconds float64   `json:"done_seconds"`
	Segments    []Segment `json:"segments"`
	Text        *string   `json:"text,omitempty"`
	Error       string    `json:"error,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

func (j *job) view() jobView {
	j.mu.Lock()
	defer j.mu.Unlock()
	v := jobView{
		ID: j.id, State: j.state, Language: j.lang, Duration: round(j.duration),
		DoneSeconds: round(j.done), Segments: append([]Segment{}, j.segments...),
		Error: j.err, CreatedAt: j.created,
	}
	if j.state == jobDone {
		texts := make([]string, len(j.segments))
		for i, sg := range j.segments {
			texts[i] = sg.Text
		}
		t := strings.Join(texts, " ")
		v.Text = &t
	}
	return v
}

func (j *job) finish(state, why string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.state, j.err, j.finished = state, why, time.Now()
	if state == jobDone {
		j.done = j.duration
	}
}

func (j *job) cancelled() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.cancel
}

// segmenter is what jobs split audio with (*transcribe.Segmenter).
type segmenter interface {
	Accept([]float32) []transcribe.SpeechSegment
	Flush() []transcribe.SpeechSegment
	Close()
}

// jobsState is the Server's job bookkeeping.
type jobsState struct {
	mu     sync.Mutex
	byID   map[string]*job
	live   int // queued or running
	q      chan *job
	closed bool // the worker has stopped: no more jobs
}

func (s *Server) initJobs() {
	if s.MaxJobBytes <= 0 {
		s.MaxJobBytes = defaultMaxJobBytes
	}
	if s.MaxJobDuration <= 0 {
		s.MaxJobDuration = defaultMaxJobDuration
	}
	if s.JobRetention <= 0 {
		s.JobRetention = defaultJobRetention
	}
	if s.MaxJobs <= 0 {
		s.MaxJobs = defaultMaxJobs
	}
	if s.decodeToRaw == nil {
		s.decodeToRaw = decodeFileToRaw
	}
	if s.newSegmenter == nil {
		vad := s.VADPath
		s.newSegmenter = func() (segmenter, error) { return transcribe.NewSegmenter(vad, jobMaxSpeech) }
	}
	s.jobs.byID = map[string]*job{}
	s.jobs.q = make(chan *job, s.MaxJobs)
	s.wg.Add(1)
	go s.jobWorker()
}

// removeStaleJobFiles removes job files a killed daemon left in the temp
// directory (only one daemon serves the socket, so older ones are stale).
func removeStaleJobFiles() {
	ents, _ := os.ReadDir(os.TempDir())
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "tomoe-job-") {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > 10*time.Minute {
			_ = os.Remove(filepath.Join(os.TempDir(), e.Name()))
		}
	}
}

// closedReader stops an upload once the server stops.
type closedReader struct {
	r      io.Reader
	closed <-chan struct{}
}

func (c closedReader) Read(p []byte) (int, error) {
	select {
	case <-c.closed:
		return 0, errStopped
	default:
	}
	return c.r.Read(p)
}

func (s *Server) jobsHandler(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/v1/jobs")
	id = strings.TrimPrefix(id, "/")
	switch {
	case id == "" && r.Method == http.MethodPost:
		s.createJob(w, r)
	case id == "":
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed, "POST the audio to /v1/jobs; GET or DELETE /v1/jobs/{id}")
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		if j := s.lookup(id); j != nil {
			writeJSON(w, http.StatusOK, j.view())
		} else {
			writeError(w, http.StatusNotFound, "no such job (finished jobs are kept for "+s.JobRetention.String()+")")
		}
	case r.Method == http.MethodDelete:
		s.deleteJob(w, id)
	default:
		w.Header().Set("Allow", "GET, DELETE")
		writeError(w, http.StatusMethodNotAllowed, "use GET or DELETE")
	}
}

func (s *Server) lookup(id string) *job {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	return s.jobs.byID[id]
}

func (s *Server) createJob(w http.ResponseWriter, r *http.Request) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if _, ok := audioTypes[strings.ToLower(mediaType)]; err != nil || !ok {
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
	if s.noVAD {
		writeError(w, http.StatusServiceUnavailable, "the speech detector model isn't downloaded (run `tomoe model download`)")
		return
	}
	if r.ContentLength > s.MaxJobBytes {
		writeError(w, http.StatusRequestEntityTooLarge, s.jobTooBig())
		return
	}
	select {
	case <-s.closed:
		busy(w, "Tomoe is shutting down")
		return
	default:
	}
	s.jobs.mu.Lock()
	if s.jobs.live >= s.MaxJobs {
		s.jobs.mu.Unlock()
		busy(w, fmt.Sprintf("%d jobs are already queued or running; try again later", s.MaxJobs))
		return
	}
	s.jobs.live++ // holds a place while the upload is read
	s.jobs.mu.Unlock()
	placed := false
	defer func() {
		if !placed {
			s.jobs.mu.Lock()
			s.jobs.live--
			s.jobs.mu.Unlock()
		}
	}()

	f, err := os.CreateTemp("", "tomoe-job-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	upload := f.Name()
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(jobUploadTimeout))
	n, err := io.Copy(f, closedReader{http.MaxBytesReader(w, r.Body, s.MaxJobBytes), s.closed})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil || n == 0 {
		_ = os.Remove(upload)
		var tooBig *http.MaxBytesError
		switch {
		case errors.Is(err, errStopped):
			busy(w, "Tomoe is shutting down")
		case errors.As(err, &tooBig):
			writeError(w, http.StatusRequestEntityTooLarge, s.jobTooBig())
		case err != nil:
			writeError(w, http.StatusBadRequest, "reading the audio: "+err.Error())
		default:
			writeError(w, http.StatusBadRequest, "empty body: send the audio as the request body")
		}
		return
	}

	j := &job{id: uuid.NewString(), lang: lang, upload: upload, created: time.Now().UTC(), state: jobQueued}
	s.jobs.mu.Lock()
	if s.jobs.closed { // stopped while this uploaded
		s.jobs.mu.Unlock()
		_ = os.Remove(upload)
		busy(w, "Tomoe is shutting down")
		return
	}
	s.jobs.byID[j.id] = j
	placed = true
	s.jobs.q <- j // never blocks: live counts every job that can be in q
	s.jobs.mu.Unlock()
	writeJSON(w, http.StatusAccepted, map[string]string{"id": j.id, "state": jobQueued})
}

func (s *Server) deleteJob(w http.ResponseWriter, id string) {
	j := s.lookup(id)
	if j == nil {
		writeError(w, http.StatusNotFound, "no such job")
		return
	}
	j.mu.Lock()
	switch j.state {
	case jobQueued, jobRunning:
		j.cancel = true // the worker finishes it as cancelled
		if j.stop != nil {
			j.stop() // stops decoding; segments check cancel
		}
		j.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]string{"id": id, "state": jobCancelled})
	default:
		state := j.state
		j.mu.Unlock()
		s.jobs.mu.Lock()
		delete(s.jobs.byID, id)
		s.jobs.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]string{"id": id, "state": state, "removed": "true"})
	}
}

func (s *Server) jobTooBig() string {
	return fmt.Sprintf("audio too large for a job: at most %d MB and %s", s.MaxJobBytes>>20, s.MaxJobDuration)
}

// jobWorker runs jobs one at a time until the server stops, and removes
// finished jobs past retention.
func (s *Server) jobWorker() {
	defer s.wg.Done()
	sweep := time.NewTicker(10 * time.Minute)
	defer sweep.Stop()
	for {
		select {
		case <-s.closed:
			s.drainJobs()
			return
		case <-sweep.C:
			s.removeOld()
		case j := <-s.jobs.q:
			s.runJob(j)
			s.jobs.mu.Lock()
			s.jobs.live--
			s.jobs.mu.Unlock()
		}
	}
}

func (s *Server) drainJobs() {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	s.jobs.closed = true
	for {
		select {
		case j := <-s.jobs.q:
			_ = os.Remove(j.upload)
			j.finish(jobCancelled, "Tomoe shut down")
		default:
			return
		}
	}
}

func (s *Server) removeOld() {
	cutoff := time.Now().Add(-s.JobRetention)
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	for id, j := range s.jobs.byID {
		j.mu.Lock()
		old := !j.finished.IsZero() && j.finished.Before(cutoff)
		j.mu.Unlock()
		if old {
			delete(s.jobs.byID, id)
		}
	}
}

var errStopped = errors.New("Tomoe shut down") //nolint:staticcheck // ST1005: shown to the user; "Tomoe" is a proper noun

func (s *Server) runJob(j *job) {
	defer func() { _ = os.Remove(j.upload) }()
	if j.cancelled() {
		j.finish(jobCancelled, "")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	j.mu.Lock()
	j.state = jobRunning
	j.stop = cancel
	j.mu.Unlock()
	defer func() {
		j.mu.Lock()
		j.stop = nil
		j.mu.Unlock()
	}()

	// Decode the whole file to raw 16 kHz samples on disk first: that
	// gives the duration for progress, and never holds it all in memory.
	raw, err := os.CreateTemp("", "tomoe-job-*.s16")
	if err != nil {
		j.finish(jobFailed, err.Error())
		return
	}
	rawPath := raw.Name()
	_ = raw.Close()
	defer func() { _ = os.Remove(rawPath) }()
	go func() {
		select {
		case <-s.closed:
			cancel()
		case <-ctx.Done():
		}
	}()
	dur, err := s.decodeToRaw(ctx, j.upload, rawPath, s.MaxJobDuration)
	_ = os.Remove(j.upload)
	switch {
	case errors.Is(err, errTooLong):
		j.finish(jobFailed, s.jobTooBig())
		return
	case ctx.Err() != nil && j.cancelled():
		j.finish(jobCancelled, "")
		return
	case ctx.Err() != nil:
		j.finish(jobCancelled, "Tomoe shut down")
		return
	case err != nil:
		j.finish(jobFailed, "decoding the audio: "+err.Error())
		return
	}
	j.mu.Lock()
	j.duration = dur
	j.mu.Unlock()

	seg, err := s.newSegmenter()
	if err != nil {
		j.finish(jobFailed, err.Error())
		return
	}
	defer seg.Close()
	switch err := s.transcribeRaw(j, rawPath, seg); {
	case errors.Is(err, errStopped):
		j.finish(jobCancelled, "Tomoe shut down")
	case errors.Is(err, context.Canceled):
		j.finish(jobCancelled, "")
	case err != nil:
		j.finish(jobFailed, "transcription failed: "+err.Error())
	default:
		j.finish(jobDone, "")
	}
}

// transcribeRaw feeds the raw file to seg a few seconds at a time and
// transcribes each speech segment as it ends.
func (s *Server) transcribeRaw(j *job, rawPath string, seg segmenter) error {
	f, err := os.Open(rawPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	rd := bufio.NewReaderSize(f, 1<<16)
	buf := make([]byte, 10*sampleRate*2) // 10 s
	samples := make([]float32, 0, 10*sampleRate)
	eng := s.Engines.Get(j.lang)
	var failed int
	var lastErr error
	for {
		n, rerr := io.ReadFull(rd, buf)
		n -= n % 2
		samples = samples[:0]
		for i := 0; i < n; i += 2 {
			samples = append(samples, float32(int16(binary.LittleEndian.Uint16(buf[i:])))/32768)
		}
		var found []transcribe.SpeechSegment
		if n > 0 {
			found = seg.Accept(samples)
		}
		last := rerr != nil
		if last {
			found = append(found, seg.Flush()...)
		}
		for _, sp := range found {
			err := s.jobSegment(j, eng, sp)
			var segErr segmentError
			switch {
			case errors.As(err, &segErr):
				// One segment that won't transcribe doesn't lose the rest,
				// as in TranscribeSamples.
				failed++
				lastErr = segErr.err
			case err != nil:
				return err
			}
		}
		if last {
			if !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
				return rerr
			}
			j.mu.Lock()
			none := len(j.segments) == 0
			j.mu.Unlock()
			if failed > 0 && none {
				return lastErr
			}
			return nil
		}
	}
}

// jobSegment transcribes one segment once no dictation clip is waiting
// for the engine.
func (s *Server) jobSegment(j *job, eng transcribe.Engine, sp transcribe.SpeechSegment) error {
	for {
		if j.cancelled() {
			return context.Canceled
		}
		if s.dictWaiting.Load() > 0 {
			select {
			case <-s.closed:
				return errStopped
			case <-time.After(20 * time.Millisecond):
			}
			continue
		}
		select {
		case <-s.closed:
			return errStopped
		case s.run <- struct{}{}:
		}
		if s.dictWaiting.Load() > 0 { // one arrived meanwhile: it goes first
			<-s.run
			continue
		}
		break
	}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		<-s.run
		return errStopped
	}
	s.wg.Add(1)
	s.mu.Unlock()
	res, err := eng.TranscribeDirect(sp.Samples)
	<-s.run
	s.wg.Done()
	if err != nil {
		j.mu.Lock()
		j.done = sp.End()
		j.mu.Unlock()
		return segmentError{err}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if res != nil && res.Text != "" {
		j.segments = append(j.segments, Segment{Start: round(sp.Start), End: round(sp.End()), Text: res.Text})
	}
	j.done = sp.End()
	return nil
}

// decodeFileToRaw decodes src to 16 kHz mono 16-bit samples in dst and
// returns the duration in seconds, or errTooLong past maxDur.
func decodeFileToRaw(ctx context.Context, src, dst string, maxDur time.Duration) (float64, error) {
	ffmpeg, err := toolpath.FFmpeg()
	if err != nil {
		return 0, fmt.Errorf("jobs need ffmpeg: %w", err)
	}
	cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error",
		"-protocol_whitelist", "file", "-i", src,
		"-t", fmt.Sprintf("%.0f", (maxDur+time.Second).Seconds()),
		"-ar", fmt.Sprint(sampleRate), "-ac", "1", "-f", "s16le", "-acodec", "pcm_s16le", "-y", dst)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
			msg = msg[i+1:]
		}
		return 0, fmt.Errorf("ffmpeg couldn't read it: %s", msg)
	}
	fi, err := os.Stat(dst)
	if err != nil {
		return 0, err
	}
	dur := float64(fi.Size()/2) / sampleRate
	if dur > maxDur.Seconds() {
		return 0, errTooLong
	}
	if fi.Size() < 2 {
		return 0, errors.New("no audio in it")
	}
	return dur, nil
}

// segmentError is one segment failing to transcribe.
type segmentError struct{ err error }

func (e segmentError) Error() string { return e.err.Error() }
