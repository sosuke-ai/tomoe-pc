// Package control is the daemon's local command socket: `tomoe toggle
// dictation` and `tomoe toggle meeting` send a line to it. It is how a
// desktop shortcut reaches the daemon where it can't grab keys itself
// (GNOME on Wayland: the shortcut is a GNOME custom keybinding that runs
// the tomoe CLI).
//
// The socket is $XDG_RUNTIME_DIR/tomoe/daemon.sock, in a 0700 directory,
// so only the user's own processes reach it. One request per connection:
// a single line "<verb> <arg>...", answered with "ok" or "error: <why>".
package control

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Command is one request to the daemon.
type Command struct {
	// Verb is "toggle".
	Verb string
	// Target is "dictation" or "meeting".
	Target string
	// Lang is the language to start in; "" means the daemon's default.
	Lang string
}

func (c Command) line() string {
	parts := []string{c.Verb, c.Target}
	if c.Lang != "" {
		parts = append(parts, c.Lang)
	}
	return strings.Join(parts, " ")
}

// Parse reads a request line.
func Parse(line string) (Command, error) {
	f := strings.Fields(line)
	if len(f) < 2 || len(f) > 3 {
		return Command{}, fmt.Errorf("bad request %q", line)
	}
	c := Command{Verb: f[0], Target: f[1]}
	if len(f) == 3 {
		c.Lang = f[2]
	}
	if c.Verb != "toggle" {
		return Command{}, fmt.Errorf("unknown verb %q", c.Verb)
	}
	if c.Target != "dictation" && c.Target != "meeting" {
		return Command{}, fmt.Errorf("unknown target %q (want dictation or meeting)", c.Target)
	}
	return c, nil
}

// SocketPath is $XDG_RUNTIME_DIR/tomoe/daemon.sock, or
// $TMPDIR/tomoe-<uid>/daemon.sock when XDG_RUNTIME_DIR isn't set.
func SocketPath() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return filepath.Join(os.TempDir(), fmt.Sprintf("tomoe-%d", os.Getuid()), "daemon.sock")
	}
	return filepath.Join(dir, "tomoe", "daemon.sock")
}

// Serve listens on path until ctx ends, calling handle for each request
// (one at a time is fine: a handler only queues work). A stale socket file
// left by a crashed daemon is replaced; a live one (another daemon) is an
// error.
func Serve(ctx context.Context, path string, handle func(Command) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			_ = c.Close()
			return fmt.Errorf("%s is in use by another daemon", path)
		}
		_ = os.Remove(path)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return err
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
		_ = os.Remove(path)
	}()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
					return
				}
				time.Sleep(100 * time.Millisecond) // never spin on a broken listener
				continue
			}
			serveConn(conn, handle)
		}
	}()
	return nil
}

func serveConn(conn net.Conn, handle func(Command) error) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(capped(conn)).ReadString('\n')
	if err != nil && line == "" {
		return
	}
	reply := "ok"
	cmd, err := Parse(strings.TrimSpace(line))
	if err == nil {
		err = handle(cmd)
	}
	if err != nil {
		reply = "error: " + err.Error()
	}
	_, _ = fmt.Fprintln(conn, reply)
}

// capped caps a request at 1 KiB.
func capped(c net.Conn) *limited { return &limited{c: c, n: 1024} }

type limited struct {
	c net.Conn
	n int
}

func (l *limited) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, fmt.Errorf("request too long")
	}
	if len(p) > l.n {
		p = p[:l.n]
	}
	n, err := l.c.Read(p)
	l.n -= n
	return n, err
}

// ErrNotRunning means no daemon is listening.
var ErrNotRunning = errors.New("the tomoe daemon isn't running (start it with `tomoe`)")

// Send delivers cmd to the daemon at path and returns its answer's error.
func Send(path string, cmd Command) error {
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return ErrNotRunning
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := fmt.Fprintln(conn, cmd.line()); err != nil {
		return err
	}
	reply, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return fmt.Errorf("no answer from the daemon: %w", err)
	}
	reply = strings.TrimSpace(reply)
	if reply == "ok" {
		return nil
	}
	return errors.New(strings.TrimPrefix(reply, "error: "))
}
