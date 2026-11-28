package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/publish"
)

// fakeExec writes a shell script that stands in for a plug-in and returns
// its path. $DIR in body is the script's own folder.
func fakeExec(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "fake-plugin")
	script := "#!/bin/sh\nDIR=" + dir + "\n" + body + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// syncBuffer is a log the publisher can write while the test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newFake(t *testing.T, body string, timeout time.Duration, log *syncBuffer) publish.Publisher {
	t.Helper()
	p, err := publish.New(KindCommand, publish.Config{
		Name:     "fake",
		Command:  []string{fakeExec(t, body)},
		Timeout:  timeout,
		Settings: map[string]any{"profile": "work", "you_name": "Robin Vale"},
		Log:      log,
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

var sampleTranscript = publish.Transcript{
	SessionID: "0b9f6c1e-0000-4000-8000-000000000001",
	Title:     "Planning sync",
	StartedAt: time.Date(2026, 11, 13, 9, 30, 0, 0, time.UTC),
	Segments:  []publish.Segment{{StartMS: 0, EndMS: 1200, Speaker: "You", You: true, Text: "Shall we start?"}},
}

const okAnswer = `cat > "$DIR/request.json"; printf '%s ' "$@" > "$DIR/args"; echo '{"version":1,"receipt":{"id":"t-1","url":"https://example.com/t-1","revision":"r-1","message":"uploaded"}}'`

func TestCommandPublishSendsRequestOnStdin(t *testing.T) {
	log := &syncBuffer{}
	p := newFake(t, okAnswer, 10*time.Second, log)
	prev := &publish.Receipt{ID: "t-0", Revision: "r-0"}
	rec, err := p.Publish(context.Background(), sampleTranscript, prev)
	if err != nil {
		t.Fatal(err)
	}
	if rec != (publish.Receipt{ID: "t-1", URL: "https://example.com/t-1", Revision: "r-1", Message: "uploaded"}) {
		t.Errorf("receipt = %+v", rec)
	}

	dir := filepath.Dir(p.(*command).argv[0])
	data, err := os.ReadFile(filepath.Join(dir, "request.json"))
	if err != nil {
		t.Fatal(err)
	}
	var req publish.Request
	if err := json.Unmarshal(data, &req); err != nil {
		t.Fatalf("the plug-in got bad JSON: %v\n%s", err, data)
	}
	if req.Version != 1 || req.Action != "publish" || req.Publisher != "fake" {
		t.Errorf("request header = %d %q %q", req.Version, req.Action, req.Publisher)
	}
	if req.Settings["you_name"] != "Robin Vale" || req.Settings["profile"] != "work" {
		t.Errorf("settings = %v", req.Settings)
	}
	if req.Previous == nil || req.Previous.ID != "t-0" || req.Previous.Revision != "r-0" {
		t.Errorf("previous = %+v", req.Previous)
	}
	if req.Transcript == nil || req.Transcript.Title != "Planning sync" || len(req.Transcript.Segments) != 1 {
		t.Errorf("transcript = %+v", req.Transcript)
	}
	// Settings travel on stdin, never as arguments.
	if args, _ := os.ReadFile(filepath.Join(dir, "args")); strings.TrimSpace(string(args)) != "" {
		t.Errorf("the plug-in got arguments %q, want none", args)
	}
	if log.String() != "" {
		t.Errorf("nothing should be logged for a quiet plug-in, got %q", log.String())
	}
}

func TestCommandUnpublish(t *testing.T) {
	p := newFake(t, `cat > "$DIR/request.json"; echo '{"version":1}'`, 10*time.Second, &syncBuffer{})
	un, ok := p.(publish.Unpublisher)
	if !ok {
		t.Fatal("a command publisher should be an Unpublisher")
	}
	if err := un.Unpublish(context.Background(), publish.Receipt{ID: "t-9"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(filepath.Dir(p.(*command).argv[0]), "request.json"))
	var req publish.Request
	if err := json.Unmarshal(data, &req); err != nil {
		t.Fatal(err)
	}
	if req.Action != "unpublish" || req.Previous == nil || req.Previous.ID != "t-9" || req.Transcript != nil {
		t.Errorf("unpublish request = %s", data)
	}
}

func TestCommandFailures(t *testing.T) {
	big := strings.Repeat("x", maxAnswerBytes+10)
	tests := []struct {
		name    string
		body    string
		wantErr []string
		wantLog []string
	}{
		{
			name:    "non-zero exit quotes the last line of standard error",
			body:    `cat >/dev/null; echo "starting" >&2; echo "not signed in: run tomoe-mark login" >&2; exit 3`,
			wantErr: []string{"exited with status 3: not signed in: run tomoe-mark login"},
			wantLog: []string{"publish fake: starting\n", "publish fake: not signed in: run tomoe-mark login\n"},
		},
		{
			name:    "non-zero exit prefers the answer's error",
			body:    `cat >/dev/null; echo "Traceback..." >&2; echo '{"version":1,"error":"Mark refused the upload"}'; exit 1`,
			wantErr: []string{"exited with status 1: Mark refused the upload"},
		},
		{
			name:    "an error answer with exit 0 is still an error",
			body:    `cat >/dev/null; echo '{"version":1,"error":"quota exceeded"}'`,
			wantErr: []string{"quota exceeded"},
		},
		{
			name:    "not JSON",
			body:    `cat >/dev/null; echo "uploaded!"`,
			wantErr: []string{"isn't a JSON object"},
		},
		{
			name:    "no answer",
			body:    `cat >/dev/null`,
			wantErr: []string{"printed no answer"},
		},
		{
			name:    "two answers",
			body:    `cat >/dev/null; echo '{"version":1,"receipt":{"id":"a"}}'; echo '{"version":1}'`,
			wantErr: []string{"more than one JSON object"},
		},
		{
			name:    "another protocol version",
			body:    `cat >/dev/null; echo '{"version":2,"receipt":{"id":"a"}}'`,
			wantErr: []string{"protocol version 2"},
		},
		{
			name:    "no receipt id",
			body:    `cat >/dev/null; echo '{"version":1,"receipt":{"url":"https://x"}}'`,
			wantErr: []string{"without a receipt id"},
		},
		{
			name:    "answer too big",
			body:    `cat >/dev/null; printf '{"version":1,"receipt":{"id":"` + big + `"}}'`,
			wantErr: []string{"over 1048576 bytes"},
		},
		{
			name:    "does not read its input",
			body:    `echo '{"version":1,"receipt":{"id":"t-1"}}'`,
			wantErr: nil, // the unread request is no failure
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := &syncBuffer{}
			_, err := newFake(t, tt.body, 10*time.Second, log).Publish(context.Background(), sampleTranscript, nil)
			if len(tt.wantErr) == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, w := range tt.wantErr {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q doesn't say %q", err, w)
				}
			}
			for _, w := range tt.wantLog {
				if !strings.Contains(log.String(), w) {
					t.Errorf("log %q doesn't have %q", log.String(), w)
				}
			}
		})
	}
}

func TestCommandTimeoutKillsTheProcessGroup(t *testing.T) {
	// The script's child holds standard output open: without the group
	// kill (and WaitDelay) Wait would sit out the full sleep.
	p := newFake(t, `cat >/dev/null; sleep 30 & wait`, 300*time.Millisecond, &syncBuffer{})
	began := time.Now()
	_, err := p.Publish(context.Background(), sampleTranscript, nil)
	if err == nil || !strings.Contains(err.Error(), "no answer within 300ms") {
		t.Fatalf("err = %v, want a timeout", err)
	}
	if took := time.Since(began); took > 4*time.Second {
		t.Errorf("a timed-out push took %s to return", took)
	}
}

func TestCommandCancel(t *testing.T) {
	p := newFake(t, `cat >/dev/null; sleep 30`, time.Minute, &syncBuffer{})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	_, err := p.Publish(ctx, sampleTranscript, nil)
	if err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("err = %v, want canceled", err)
	}
}

func TestCommandStderrIsCapped(t *testing.T) {
	log := &syncBuffer{}
	// 2000 lines of 100 bytes: well past the 64 KiB kept.
	body := `cat >/dev/null; i=0; while [ $i -lt 2000 ]; do printf '%099d\n' $i >&2; i=$((i+1)); done; echo '{"version":1,"receipt":{"id":"t"}}'`
	if _, err := newFake(t, body, 20*time.Second, log).Publish(context.Background(), sampleTranscript, nil); err != nil {
		t.Fatal(err)
	}
	got := log.String()
	if len(got) > maxStderrBytes+maxStderrBytes/2 {
		t.Errorf("logged %d bytes of standard error, want about %d", len(got), maxStderrBytes)
	}
	if !strings.Contains(got, "not logged") {
		t.Error("the log should say standard error was cut")
	}
}

func TestCommandNotFound(t *testing.T) {
	p, err := publish.New(KindCommand, publish.Config{Name: "gone", Command: []string{filepath.Join(t.TempDir(), "missing")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Publish(context.Background(), sampleTranscript, nil); err == nil || !strings.Contains(err.Error(), "couldn't run") {
		t.Errorf("err = %v", err)
	}
}

func TestNewCommand(t *testing.T) {
	if _, err := publish.New(KindCommand, publish.Config{Name: "x"}); err == nil {
		t.Error("an empty command should be refused")
	}
	if _, err := publish.New(KindCommand, publish.Config{Name: "x", Command: []string{"  "}}); err == nil {
		t.Error("a blank executable should be refused")
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	p, err := publish.New(KindCommand, publish.Config{Name: "x", Command: []string{"~/venv/bin/tomoe-mark", "~/not-expanded"}})
	if err != nil {
		t.Fatal(err)
	}
	c := p.(*command)
	if c.argv[0] != filepath.Join(home, "venv/bin/tomoe-mark") || c.argv[1] != "~/not-expanded" {
		t.Errorf("argv = %q", c.argv)
	}
	if c.timeout != DefaultTimeout {
		t.Errorf("timeout = %s, want the default", c.timeout)
	}
}
