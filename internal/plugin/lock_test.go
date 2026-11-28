//go:build unix

package plugin

import (
	"context"
	"testing"
	"time"
)

func TestLockDir(t *testing.T) {
	dir := t.TempDir()
	unlock, err := LockDir(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Held: a second taker (its own open, as another process's would be)
	// waits, and gives up when its context does.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := LockDir(ctx, dir); err == nil {
		t.Fatal("took a held lock")
	}

	got := make(chan error, 1)
	go func() {
		u, err := LockDir(context.WithoutCancel(context.Background()), dir)
		if err == nil {
			u()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("took a held lock (err %v)", err)
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("never got the lock once it was free")
	}
}
