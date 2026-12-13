//go:build unix

package daemon

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestWriteGoroutineDump(t *testing.T) {
	dir := t.TempDir() + "/debug"
	path, err := writeGoroutineDump(dir, time.Date(2026, 12, 12, 19, 30, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(path, "goroutines-20261212-193000-") {
		t.Errorf("path = %s", path)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "TestWriteGoroutineDump") {
		t.Errorf("dump lacks this test's own frame:\n%.500s", b)
	}
}
