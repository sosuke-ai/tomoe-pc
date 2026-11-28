//go:build unix

package plugin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// script writes a /bin/sh plug-in into dir; $DIR in body is dir.
func script(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, "plugin")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nDIR="+dir+"\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func shortGrace(t *testing.T, d time.Duration) {
	t.Helper()
	old := KillGrace
	KillGrace = d
	t.Cleanup(func() { KillGrace = old })
}

type envelopeOnly struct{}

func TestTimeoutSendsSIGTERMFirst(t *testing.T) {
	shortGrace(t, 2*time.Second)
	dir := t.TempDir()
	// Traps SIGTERM the way a plug-in cancelling remote work would.
	exe := script(t, dir, `trap 'echo cancelled-remote-run > "$DIR/marker"; exit 0' TERM
cat >/dev/null
sleep 30 & wait`)
	began := time.Now()
	err := Exec{Argv: []string{exe}, Timeout: 300 * time.Millisecond, MaxAnswer: 1 << 10, MaxStderr: 1 << 10, Version: 1}.Run(context.Background(), map[string]int{"version": 1}, &envelopeOnly{})
	if err == nil || !strings.Contains(err.Error(), "no answer within 300ms") {
		t.Fatalf("err = %v, want a timeout", err)
	}
	if took := time.Since(began); took > 1500*time.Millisecond {
		t.Errorf("took %s: a plug-in that stops on SIGTERM shouldn't wait out the grace", took)
	}
	data, err := os.ReadFile(filepath.Join(dir, "marker"))
	if err != nil || strings.TrimSpace(string(data)) != "cancelled-remote-run" {
		t.Errorf("the plug-in never got SIGTERM: %q, %v", data, err)
	}
}

func TestTimeoutSIGKILLsAfterTheGrace(t *testing.T) {
	shortGrace(t, time.Second)
	dir := t.TempDir()
	// Ignores SIGTERM, and so does the child it starts.
	exe := script(t, dir, `trap '' TERM
cat >/dev/null
sleep 30 &
echo $! > "$DIR/child"
wait`)
	began := time.Now()
	err := Exec{Argv: []string{exe}, Timeout: 300 * time.Millisecond, MaxAnswer: 1 << 10, MaxStderr: 1 << 10, Version: 1}.Run(context.Background(), map[string]int{"version": 1}, &envelopeOnly{})
	took := time.Since(began)
	if err == nil || !strings.Contains(err.Error(), "no answer within") {
		t.Fatalf("err = %v, want a timeout", err)
	}
	if took < 1200*time.Millisecond || took > 5*time.Second {
		t.Errorf("took %s, want the 300ms timeout plus the 1s grace", took)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "child"))
	child, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("no child pid: %q", data)
	}
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(child, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("the child %d that ignored SIGTERM is still running", child)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestCancelIsGracefulToo(t *testing.T) {
	shortGrace(t, 2*time.Second)
	dir := t.TempDir()
	exe := script(t, dir, `trap 'echo term > "$DIR/marker"; exit 0' TERM
cat >/dev/null
sleep 30 & wait`)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	err := Exec{Argv: []string{exe}, Timeout: time.Minute, MaxAnswer: 1 << 10, MaxStderr: 1 << 10, Version: 1}.Run(ctx, map[string]int{}, &envelopeOnly{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want canceled", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "marker")); err != nil {
		t.Errorf("a cancel didn't SIGTERM the plug-in: %v", err)
	}
}
