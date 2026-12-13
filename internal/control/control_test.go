package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Command
		err  bool
	}{
		{"toggle dictation", Command{"toggle", "dictation", ""}, false},
		{"toggle meeting bn", Command{"toggle", "meeting", "bn"}, false},
		{"toggle", Command{}, true},
		{"stop dictation", Command{}, true},
		{"toggle lunch", Command{}, true},
		{"toggle meeting bn extra", Command{}, true},
	} {
		got, err := Parse(tc.in)
		if (err != nil) != tc.err || got != tc.want {
			t.Errorf("Parse(%q) = %+v, %v", tc.in, got, err)
		}
	}
}

func shortDir(t *testing.T) string {
	// unix socket paths are limited to ~108 bytes; t.TempDir can be long.
	d, err := os.MkdirTemp("", "tc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

func TestServeAndSend(t *testing.T) {
	path := filepath.Join(shortDir(t), "tomoe", "daemon.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan Command, 4)
	if err := Serve(ctx, path, func(c Command) error {
		if c.Lang == "xx" {
			return errors.New("no engine for xx")
		}
		got <- c
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode: %v %v", fi.Mode(), err)
	}
	di, _ := os.Stat(filepath.Dir(path))
	if di.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v", di.Mode().Perm())
	}

	if err := Send(path, Command{Verb: "toggle", Target: "meeting", Lang: "bn"}); err != nil {
		t.Fatal(err)
	}
	if c := <-got; c.Target != "meeting" || c.Lang != "bn" {
		t.Errorf("got %+v", c)
	}
	err = Send(path, Command{Verb: "toggle", Target: "dictation", Lang: "xx"})
	if err == nil || !strings.Contains(err.Error(), "no engine for xx") {
		t.Errorf("handler error not passed back: %v", err)
	}

	// A second daemon must not steal a live socket.
	if err := Serve(ctx, path, func(Command) error { return nil }); err == nil {
		t.Error("second Serve on a live socket succeeded")
	}

	cancel()
}

func TestSendNotRunning(t *testing.T) {
	path := filepath.Join(shortDir(t), "none.sock")
	if err := Send(path, Command{Verb: "toggle", Target: "dictation"}); !errors.Is(err, ErrNotRunning) {
		t.Errorf("err = %v", err)
	}
}

func TestServeReplacesStaleSocket(t *testing.T) {
	path := filepath.Join(shortDir(t), "daemon.sock")
	if err := os.WriteFile(path, nil, 0o600); err != nil { // stale leftover
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := Serve(ctx, path, func(Command) error { return nil }); err != nil {
		t.Fatalf("stale socket not replaced: %v", err)
	}
	if err := Send(path, Command{Verb: "toggle", Target: "dictation"}); err != nil {
		t.Fatal(err)
	}
}
