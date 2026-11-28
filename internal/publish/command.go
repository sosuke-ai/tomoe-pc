// Package publish implements Tomoe's side of sending meeting transcripts to
// other services: the built-in "command" publisher, which runs an
// executable and talks to it in JSON (so a publisher can be written in any
// language), the receipts kept of what was sent, and the pushes the CLI and
// the app make.
//
// The public seam is github.com/sosuke-ai/tomoe-pc/publish. Nothing in this
// package is exported to consumers outside the module.
package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sosuke-ai/tomoe-pc/publish"
)

// KindCommand is the built-in kind: run an executable per push.
const KindCommand = "command"

// DefaultTimeout bounds one push when the entry doesn't say.
const DefaultTimeout = 120 * time.Second

// Bounds on what an executable may print. An answer is one small JSON
// object; standard error is for the log.
const (
	maxAnswerBytes = 1 << 20
	maxStderrBytes = 64 << 10
	maxErrorLine   = 300 // runes of standard error quoted in an error
)

// waitDelay is how long Wait waits for the executable's output to close
// once it has exited or been killed (a child it started may hold it open).
const waitDelay = 5 * time.Second

func init() {
	publish.Register(KindCommand, newCommand)
}

// command is a publisher that runs an executable for each push: Tomoe
// writes one publish.Request to its standard input and reads one
// publish.Response from its standard output.
type command struct {
	name     string
	argv     []string
	timeout  time.Duration
	settings map[string]any
	log      io.Writer
}

func newCommand(c publish.Config) (publish.Publisher, error) {
	if len(c.Command) == 0 || strings.TrimSpace(c.Command[0]) == "" {
		return nil, errors.New("command is empty: give the executable to run, e.g. command = [\"/path/to/tomoe-mark\"]")
	}
	argv := append([]string(nil), c.Command...)
	argv[0] = expandHome(argv[0])
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	log := c.Log
	if log == nil {
		log = io.Discard
	}
	return &command{name: c.Name, argv: argv, timeout: timeout, settings: c.Settings, log: log}, nil
}

// expandHome expands a leading "~/" to the user's home folder.
func expandHome(path string) string {
	rest, ok := strings.CutPrefix(path, "~/")
	if !ok {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, rest)
}

// Publish runs the executable with action "publish".
func (c *command) Publish(ctx context.Context, t publish.Transcript, prev *publish.Receipt) (publish.Receipt, error) {
	resp, err := c.run(ctx, publish.Request{
		Version:    publish.Version,
		Action:     publish.ActionPublish,
		Publisher:  c.name,
		Settings:   c.settings,
		Previous:   prev,
		Transcript: &t,
	})
	if err != nil {
		return publish.Receipt{}, err
	}
	if resp.Receipt == nil || strings.TrimSpace(resp.Receipt.ID) == "" {
		return publish.Receipt{}, errors.New("answered without a receipt id")
	}
	return *resp.Receipt, nil
}

// Unpublish runs the executable with action "unpublish".
func (c *command) Unpublish(ctx context.Context, r publish.Receipt) error {
	_, err := c.run(ctx, publish.Request{
		Version:   publish.Version,
		Action:    publish.ActionUnpublish,
		Publisher: c.name,
		Settings:  c.settings,
		Previous:  &r,
	})
	return err
}

// run runs the executable once with req on its standard input and returns
// its answer. Standard error goes to the log, line by line; nothing of the
// request (settings, transcript) is logged. Errors don't repeat the
// publisher's name: whoever shows them already says which it was.
func (c *command) run(ctx context.Context, req publish.Request) (*publish.Response, error) {
	in, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("encoding the request: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, c.argv[0], c.argv[1:]...)
	cmd.Stdin = bytes.NewReader(in)
	out := &cappedBuffer{max: maxAnswerBytes}
	cmd.Stdout = out
	errLog := &lineLog{prefix: "publish " + c.name + ": ", w: c.log, max: maxStderrBytes}
	cmd.Stderr = errLog
	cmd.WaitDelay = waitDelay
	ownProcessGroup(cmd)

	runErr := cmd.Run()
	errLog.flush()

	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("no answer within %s", c.timeout)
		}
		return nil, ctx.Err()
	}
	resp, parseErr := parseAnswer(out)
	if runErr != nil {
		var exit *exec.ExitError
		if !errors.As(runErr, &exit) {
			return nil, fmt.Errorf("couldn't run %s: %w", c.argv[0], runErr) // not found, not executable
		}
		why := errLog.last
		if parseErr == nil && resp.Error != "" {
			why = resp.Error
		}
		if why == "" {
			return nil, errors.New(exitStatus(exit))
		}
		return nil, fmt.Errorf("%s: %s", exitStatus(exit), why)
	}
	if parseErr != nil {
		return nil, parseErr
	}
	if resp.Version != publish.Version {
		return nil, fmt.Errorf("answered in protocol version %d; this Tomoe speaks %d", resp.Version, publish.Version)
	}
	if resp.Error != "" {
		return nil, errors.New(resp.Error)
	}
	return resp, nil
}

// exitStatus says how an executable that failed ended.
func exitStatus(exit *exec.ExitError) string {
	if code := exit.ExitCode(); code >= 0 {
		return fmt.Sprintf("exited with status %d", code)
	}
	return exit.String() // "signal: killed"
}

// parseAnswer reads the one JSON object an executable prints.
func parseAnswer(out *cappedBuffer) (*publish.Response, error) {
	if out.over {
		return nil, fmt.Errorf("the answer is over %d bytes", maxAnswerBytes)
	}
	if len(bytes.TrimSpace(out.buf.Bytes())) == 0 {
		return nil, errors.New("printed no answer on standard output")
	}
	dec := json.NewDecoder(bytes.NewReader(out.buf.Bytes()))
	var resp publish.Response
	if err := dec.Decode(&resp); err != nil {
		return nil, fmt.Errorf("the answer on standard output isn't a JSON object: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("the answer on standard output is more than one JSON object")
	}
	return &resp, nil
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
