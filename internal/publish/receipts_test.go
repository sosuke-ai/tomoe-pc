package publish

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/publish"
)

func TestReceiptsRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "published")
	r := NewReceipts(dir)
	const sid = "0b9f6c1e-0000-4000-8000-000000000001"

	if got, err := r.Load(sid, "mark"); got != nil || err != nil {
		t.Fatalf("Load before any Save = %v, %v; want nil, nil", got, err)
	}
	at := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	for _, name := range []string{"mark", "wiki"} {
		if err := r.Save(publish.Receipt{ID: "t-" + name, Revision: "r1", Publisher: name, SessionID: sid, PublishedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Save(publish.Receipt{ID: "t-mark2", Publisher: "mark", SessionID: sid}); err != nil {
		t.Fatal(err)
	}
	got, err := r.Load(sid, "mark")
	if err != nil || got == nil || got.ID != "t-mark2" {
		t.Fatalf("Load after a second Save = %+v, %v; want the replacement", got, err)
	}

	info, err := os.Stat(filepath.Join(dir, sid, "mark.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("receipt mode = %v, want 0600", info.Mode().Perm())
	}
	if info, _ := os.Stat(filepath.Join(dir, sid)); info.Mode().Perm() != 0o700 {
		t.Errorf("receipt folder mode = %v, want 0700", info.Mode().Perm())
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, sid, ".*.tmp")); len(leftovers) != 0 {
		t.Errorf("temporary files left behind: %v", leftovers)
	}

	all, err := r.List(sid)
	if err != nil || len(all) != 2 || all[0].Publisher != "mark" || all[1].Publisher != "wiki" {
		t.Errorf("List = %+v, %v", all, err)
	}

	for _, name := range []string{"mark", "wiki", "never-sent"} {
		if err := r.Delete(sid, name); err != nil {
			t.Fatal(err)
		}
	}
	if all, err := r.List(sid); err != nil || len(all) != 0 {
		t.Errorf("List after deleting all = %+v, %v", all, err)
	}
}

func TestReceiptsRefuseBadNames(t *testing.T) {
	r := NewReceipts(t.TempDir())
	for _, c := range []struct{ sid, name string }{
		{"../escape", "mark"}, {"a/b", "mark"}, {"..", "mark"}, {"", "mark"},
		{"s1", "../mark"}, {"s1", ""}, {"s1", "-mark"}, {"s1", "mark.json"}, {"s1", "a b"},
	} {
		if err := r.Save(publish.Receipt{ID: "x", SessionID: c.sid, Publisher: c.name}); err == nil {
			t.Errorf("Save(%q, %q) should be refused", c.sid, c.name)
		}
		if _, err := r.Load(c.sid, c.name); err == nil {
			t.Errorf("Load(%q, %q) should be refused", c.sid, c.name)
		}
	}
}

func TestDefaultReceiptDir(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/state")
	if got := DefaultReceiptDir(); got != "/state/tomoe/published" {
		t.Errorf("DefaultReceiptDir() = %q", got)
	}
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", "/home/someone")
	if got := DefaultReceiptDir(); got != "/home/someone/.local/state/tomoe/published" {
		t.Errorf("DefaultReceiptDir() = %q", got)
	}
}

func TestLockSessionExcludesOtherHolders(t *testing.T) {
	r := NewReceipts(t.TempDir())
	const sid = "0b9f6c1e-0000-4000-8000-000000000001"
	unlock, err := r.lockSession(sid)
	if err != nil {
		t.Fatal(err)
	}
	// A second lock opens the folder afresh, as another process would.
	got := make(chan time.Time)
	go func() {
		second, err := r.lockSession(sid)
		if err != nil {
			t.Error(err)
			close(got)
			return
		}
		got <- time.Now()
		second()
	}()
	time.Sleep(200 * time.Millisecond)
	released := time.Now()
	unlock()
	if at, ok := <-got; !ok || at.Before(released) {
		t.Errorf("the second holder got the lock at %v, before the first let go at %v", at, released)
	}
	if _, err := r.lockSession("../x"); err == nil {
		t.Error("a bad session id should be refused")
	}
}
