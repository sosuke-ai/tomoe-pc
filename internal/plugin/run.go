// Package plugin runs Tomoe's plug-in executables, the transcript
// publishers (internal/publish) and the calendar sources
// (internal/calendar): it finds them, runs one with a JSON request on its
// standard input and reads one JSON answer from its standard output,
// logging what it writes to standard error, within a time limit that stops
// its whole process group (SIGTERM, then SIGKILL after KillGrace). It also
// holds the flock both kinds take so the app and the daemon never run the
// same work at once.
package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// KillGrace is how long a plug-in that ran out of time (or was cancelled)
// has between SIGTERM and SIGKILL. A variable so tests can shorten it.
var KillGrace = 5 * time.Second

// maxErrorLine bounds the runes of standard error quoted in an error.
const maxErrorLine = 300

// Exec is how to run one plug-in executable.
type Exec struct {
	// Argv is the executable and its arguments.
	Argv []string
	// Timeout bounds one run; at it the process group gets SIGTERM, then
	// SIGKILL KillGrace later.
	Timeout time.Duration
	// MaxAnswer bounds the bytes read from standard output, MaxStderr the
	// bytes of standard error logged.
	MaxAnswer int
	MaxStderr int
	// Version is the protocol version an answer must carry.
	Version int
	// Log gets standard error line by line, each line after LogPrefix
	// ("publish mark: "). Nil discards it.
	Log       io.Writer
	LogPrefix string
}

// envelope is what every answer carries besides its own fields.
type envelope struct {
	Version int    `json:"version"`
	Error   string `json:"error"`
}

// Run runs the executable once with req, as JSON, on its standard input
// and decodes its answer, one JSON object on standard output, into answer.
// It fails when the executable can't be run, runs out of time, exits
// non-zero, prints anything but one JSON object, answers in another
// protocol version, or answers with an "error"; the error says why, using
// the answer's "error" or else standard error's last line. Nothing of the
// request is logged. Errors don't name the plug-in: whoever shows them
// already says which it was.
func (e Exec) Run(ctx context.Context, req, answer any) error {
	if len(e.Argv) == 0 || strings.TrimSpace(e.Argv[0]) == "" {
		return errors.New("no executable to run")
	}
	in, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("encoding the request: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, e.Timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, e.Argv[0], e.Argv[1:]...)
	cmd.Stdin = bytes.NewReader(in)
	out := &cappedBuffer{max: e.MaxAnswer}
	cmd.Stdout = out
	log := e.Log
	if log == nil {
		log = io.Discard
	}
	errLog := &lineLog{prefix: e.LogPrefix, w: log, max: e.MaxStderr}
	cmd.Stderr = errLog
	OwnProcessGroup(cmd)

	runErr := cmd.Run()
	errLog.flush()

	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("no answer within %s", e.Timeout)
		}
		return ctx.Err()
	}
	env, parseErr := parseAnswer(out, answer)
	if runErr != nil {
		var exit *exec.ExitError
		if !errors.As(runErr, &exit) {
			return fmt.Errorf("couldn't run %s: %w", e.Argv[0], runErr) // not found, not executable
		}
		why := errLog.last
		if env.Error != "" { // decoded even when the rest of the answer wasn't
			why = env.Error
		}
		if why == "" {
			return errors.New(exitStatus(exit))
		}
		return fmt.Errorf("%s: %s", exitStatus(exit), why)
	}
	if parseErr != nil {
		return parseErr
	}
	if env.Version != e.Version {
		return fmt.Errorf("answered in protocol version %d; this Tomoe speaks %d", env.Version, e.Version)
	}
	if env.Error != "" {
		return errors.New(env.Error)
	}
	return nil
}

// exitStatus says how an executable that failed ended.
func exitStatus(exit *exec.ExitError) string {
	if code := exit.ExitCode(); code >= 0 {
		return fmt.Sprintf("exited with status %d", code)
	}
	return exit.String() // "signal: killed"
}

// parseAnswer reads the one JSON object an executable prints into answer.
func parseAnswer(out *cappedBuffer, answer any) (envelope, error) {
	var env envelope
	if out.over {
		return env, fmt.Errorf("the answer is over %d bytes", out.max)
	}
	data := out.buf.Bytes()
	if len(bytes.TrimSpace(data)) == 0 {
		return env, errors.New("printed no answer on standard output")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return env, fmt.Errorf("the answer on standard output isn't a JSON object: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return env, errors.New("the answer on standard output is more than one JSON object")
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return env, fmt.Errorf("the answer on standard output isn't a JSON object: %w", err)
	}
	if err := json.Unmarshal(raw, answer); err != nil {
		return env, fmt.Errorf("the answer on standard output doesn't fit the protocol: %w", err)
	}
	return env, nil
}

// cappedBuffer keeps up to max bytes and notes whether more came.
type cappedBuffer struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); len(p) > room {
		b.over = true
		b.buf.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return b.buf.Write(p)
}

// lineLog writes what it is given to w one line at a time, each with
// prefix, up to max bytes, and remembers the last non-empty line.
type lineLog struct {
	prefix  string
	w       io.Writer
	max     int
	mu      sync.Mutex
	seen    int
	partial []byte
	last    string
	dropped bool
}

func (l *lineLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(p)
	if room := l.max - l.seen; len(p) > room {
		p = p[:max(room, 0)]
		l.dropped = true
	}
	l.seen += len(p)
	l.partial = append(l.partial, p...)
	for {
		i := bytes.IndexByte(l.partial, '\n')
		if i < 0 {
			break
		}
		l.line(string(l.partial[:i]))
		l.partial = l.partial[i+1:]
	}
	return n, nil
}

// flush logs a last line with no newline and says if any was dropped.
func (l *lineLog) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.partial) > 0 {
		l.line(string(l.partial))
		l.partial = nil
	}
	if l.dropped {
		_, _ = fmt.Fprintf(l.w, "%s(standard error past %d bytes not logged)\n", l.prefix, l.max)
		l.dropped = false
	}
}

func (l *lineLog) line(s string) {
	s = strings.TrimRight(s, "\r")
	if strings.TrimSpace(s) == "" {
		return
	}
	_, _ = fmt.Fprintf(l.w, "%s%s\n", l.prefix, s)
	if r := []rune(strings.TrimSpace(s)); len(r) > maxErrorLine {
		s = string(r[:maxErrorLine]) + "…"
	}
	l.last = strings.TrimSpace(s)
}
