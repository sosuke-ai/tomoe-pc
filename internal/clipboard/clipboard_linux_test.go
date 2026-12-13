package clipboard

import (
	"os"
	"strings"
	"testing"
)

func TestLinuxWriterDisplayServer(t *testing.T) {
	orig := os.Getenv("XDG_SESSION_TYPE")
	defer func() { _ = os.Setenv("XDG_SESSION_TYPE", orig) }()

	_ = os.Setenv("XDG_SESSION_TYPE", "x11")
	w := NewWriter()
	lw, ok := w.(*linuxWriter)
	if !ok {
		t.Fatal("NewWriter() did not return *linuxWriter")
	}
	if lw.displayServer != "x11" {
		t.Errorf("displayServer = %q, want %q", lw.displayServer, "x11")
	}
}

func TestTypeTextUnsupportedDisplayServer(t *testing.T) {
	w := &linuxWriter{displayServer: "unknown"}
	err := w.TypeText("hello")
	if err == nil {
		t.Fatal("TypeText() on unknown display server should return error")
	}
	if !strings.Contains(err.Error(), "not supported") {
		t.Errorf("error = %q, want it to contain 'not supported'", err.Error())
	}
}

// The TypeText tests check routing only. PATH points at an empty directory,
// so the typing tool is never found and nothing is typed into whatever
// window has focus on the developer's display.
func TestTypeTextX11DisplayServer(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	w := &linuxWriter{displayServer: "x11"}
	err := w.TypeText("test")
	if err == nil || !strings.Contains(err.Error(), "xdotool") {
		t.Errorf("TypeText on x11 = %v, want the xdotool-not-found error", err)
	}
}

func TestTypeTextWaylandDisplayServer(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_CURRENT_DESKTOP", "sway") // not GNOME: wtype is the path
	w := &linuxWriter{displayServer: "wayland"}
	err := w.TypeText("test")
	if err == nil || !strings.Contains(err.Error(), "wtype") {
		t.Errorf("TypeText on wayland = %v, want the wtype-not-found error", err)
	}
}

func TestTypeTextEmptyString(t *testing.T) {
	w := &linuxWriter{displayServer: "unknown"}
	err := w.TypeText("")
	if err == nil {
		t.Fatal("TypeText('') on unknown display server should still return error")
	}
}

type fakeShell struct {
	running   bool
	clipboard string
	pasted    string
	keys      string
}

func (f *fakeShell) Available() (uint32, bool)      { return 1, f.running }
func (f *fakeShell) SetClipboard(text string) error { f.clipboard = text; return nil }
func (f *fakeShell) Paste(text string) (string, error) {
	f.pasted = text
	return f.keys, nil
}

func TestWaylandUsesGNOMEExtension(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	f := &fakeShell{running: true, keys: "ctrl+shift+v"}
	w := &linuxWriter{displayServer: "wayland", shell: f}
	if err := w.Write("héllo"); err != nil || f.clipboard != "héllo" {
		t.Errorf("Write: %v, clipboard %q", err, f.clipboard)
	}
	if err := w.TypeText("বাংলা"); err != nil || f.pasted != "বাংলা" {
		t.Errorf("TypeText: %v, pasted %q", err, f.pasted)
	}
	f.keys = "" // nothing focused
	if err := w.TypeText("x"); err == nil || !strings.Contains(err.Error(), "focus") {
		t.Errorf("TypeText with no focus = %v", err)
	}
}

func TestWaylandGNOMEWithoutExtension(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_CURRENT_DESKTOP", "ubuntu:GNOME")
	w := &linuxWriter{displayServer: "wayland", shell: &fakeShell{running: false}}
	err := w.TypeText("x")
	if err == nil || !strings.Contains(err.Error(), "tomoe setup wayland") {
		t.Errorf("TypeText without the extension = %v, want the setup hint", err)
	}
}
