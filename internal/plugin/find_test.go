package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFind(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", t.TempDir()) // nothing on PATH
	exe := filepath.Join(bin, "tomoe")
	executable = func() (string, error) { return exe, nil }
	defer func() { executable = os.Executable }()

	if _, err := Find("tomoe-mark"); err == nil || !strings.Contains(err.Error(), filepath.Join(bin, "plugins", "tomoe-mark")) {
		t.Errorf("nothing installed: %v", err)
	}

	// Beside the executable, then in its plugins folder, which wins.
	write := func(path string, mode os.FileMode) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "tomoe-mark"), 0o755)
	if got, err := Find("tomoe-mark"); err != nil || got != filepath.Join(bin, "tomoe-mark") {
		t.Errorf("beside the executable: %q, %v", got, err)
	}
	write(filepath.Join(bin, "plugins", "tomoe-mark"), 0o755)
	if got, _ := Find("tomoe-mark"); got != filepath.Join(bin, "plugins", "tomoe-mark") {
		t.Errorf("plugins folder: %q", got)
	}
	write(filepath.Join(bin, "plugins", "tomoe-calendar-work"), 0o644) // not executable: skipped

	// Then PATH.
	onPath := t.TempDir()
	write(filepath.Join(onPath, "tomoe-calendar-work"), 0o755)
	t.Setenv("PATH", onPath)
	if got, err := Find("tomoe-calendar-work"); err != nil || got != filepath.Join(onPath, "tomoe-calendar-work") {
		t.Errorf("on PATH: %q, %v", got, err)
	}
}

func TestExpandHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if got := ExpandHome("~/bin/x"); got != filepath.Join(home, "bin", "x") {
		t.Errorf("ExpandHome = %q", got)
	}
	if got := ExpandHome("/usr/bin/x"); got != "/usr/bin/x" {
		t.Errorf("ExpandHome = %q", got)
	}
}
