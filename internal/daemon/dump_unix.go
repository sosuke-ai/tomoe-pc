//go:build unix

package daemon

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/pprof"
	"syscall"
	"time"
)

// dumpGoroutinesOnSignal writes every goroutine's stack to a file each
// time the process gets SIGUSR1, until ctx ends. It is for finding a stuck
// or spinning goroutine in a daemon that has been up for days without
// stopping it (SIGQUIT prints the same but kills the process):
//
//	kill -USR1 $(cat ~/.local/share/tomoe/tomoe.pid)   # or the PID from `tomoe status`
//
// The dump holds function names, files and lines only (arguments are raw
// words), never transcript text or audio.
func dumpGoroutinesOnSignal(ctx context.Context) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGUSR1)
	go func() {
		defer signal.Stop(ch)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ch:
				path, err := writeGoroutineDump(goroutineDumpDir(), time.Now())
				if err != nil {
					fmt.Printf("goroutine dump failed: %v\n", err)
					continue
				}
				fmt.Printf("goroutine dump written to %s\n", path)
			}
		}
	}()
}

// goroutineDumpDir is $XDG_STATE_HOME/tomoe/debug (or
// ~/.local/state/tomoe/debug).
func goroutineDumpDir() string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "tomoe", "debug")
}

// writeGoroutineDump writes all goroutine stacks (pprof debug=2, the
// SIGQUIT format) to dir/goroutines-<time>.txt and returns its path.
func writeGoroutineDump(dir string, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("goroutines-%s-%d.txt", now.Format("20060102-150405"), os.Getpid()))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	if err := pprof.Lookup("goroutine").WriteTo(f, 2); err != nil {
		_ = f.Close()
		return "", err
	}
	return path, f.Close()
}
