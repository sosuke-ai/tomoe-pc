package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type calls struct {
	got     []string
	enabled bool
}

func (c *calls) run(args ...string) error {
	c.got = append(c.got, strings.Join(args, " "))
	switch args[0] {
	case "is-enabled":
		if !c.enabled {
			return os.ErrNotExist
		}
	case "enable":
		c.enabled = true
	case "disable":
		c.enabled = false
	}
	return nil
}

func TestSyncUnit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "systemd", "user", unitName)
	c := &calls{}

	msg, err := syncUnit(path, "/home/u/.local/bin/tomoe", true, c.run)
	if err != nil || !strings.Contains(msg, "on") {
		t.Fatalf("first run: %q %v", msg, err)
	}
	b, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(b), unitMarker) || !strings.Contains(string(b), "ExecStart=/home/u/.local/bin/tomoe start\n") ||
		!strings.Contains(string(b), "WantedBy=graphical-session.target") {
		t.Errorf("unit:\n%s", b)
	}
	if !c.enabled || strings.Join(c.got, ";") != "daemon-reload;is-enabled --quiet tomoe.service;enable tomoe.service" {
		t.Errorf("calls %v", c.got)
	}

	// Again: nothing to do.
	c.got = nil
	if msg, err := syncUnit(path, "/home/u/.local/bin/tomoe", true, c.run); err != nil || msg != "" ||
		strings.Join(c.got, ";") != "is-enabled --quiet tomoe.service" {
		t.Errorf("second run: %q %v %v", msg, err, c.got)
	}

	// Disabled by hand: enabled again.
	c.enabled = false
	if msg, _ := syncUnit(path, "/home/u/.local/bin/tomoe", true, c.run); msg == "" || !c.enabled {
		t.Errorf("re-enable: %q", msg)
	}

	// Off: disabled and removed.
	c.got = nil
	if msg, err := syncUnit(path, "/home/u/.local/bin/tomoe", false, c.run); err != nil || !strings.Contains(msg, "off") {
		t.Errorf("off: %q %v", msg, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) || c.enabled {
		t.Error("unit left after off")
	}

	// The user's own unit is never touched.
	if err := os.WriteFile(path, []byte("[Service]\nExecStart=/opt/mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.got = nil
	for _, on := range []bool{true, false} {
		if msg, err := syncUnit(path, "/x/tomoe", on, c.run); err != nil || msg != "" || len(c.got) != 0 {
			t.Errorf("user's unit, on=%v: %q %v %v", on, msg, err, c.got)
		}
	}
	if b, _ := os.ReadFile(path); string(b) != "[Service]\nExecStart=/opt/mine\n" {
		t.Error("user's unit changed")
	}
}

func TestQuoteExec(t *testing.T) {
	if q := quoteExec("/usr/bin/tomoe"); q != "/usr/bin/tomoe" {
		t.Error(q)
	}
	if q := quoteExec(`/home/a b/100%/tomoe`); q != `"/home/a b/100%%/tomoe"` {
		t.Error(q)
	}
}
