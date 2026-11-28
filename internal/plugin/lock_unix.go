//go:build unix

package plugin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// lockPoll is how often LockDir retries while someone else holds the lock
// and ctx can be cancelled.
const lockPoll = 100 * time.Millisecond

// LockDir takes an exclusive flock on dir, waiting for whoever holds it:
// another Tomoe process (the app and the daemon), or another goroutine of
// this one, since each call opens dir afresh. With a ctx that can be
// cancelled it gives up when ctx is done.
func LockDir(ctx context.Context, dir string) (unlock func(), err error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("locking %s: %w", dir, err)
	}
	fd := int(f.Fd())
	if ctx.Done() == nil {
		err = syscall.Flock(fd, syscall.LOCK_EX)
	} else {
		for {
			err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
			if !errors.Is(err, syscall.EWOULDBLOCK) {
				break
			}
			select {
			case <-ctx.Done():
				_ = f.Close()
				return nil, fmt.Errorf("locking %s: %w", dir, ctx.Err())
			case <-time.After(lockPoll):
			}
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("locking %s: %w", dir, err)
	}
	return func() {
		_ = syscall.Flock(fd, syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
