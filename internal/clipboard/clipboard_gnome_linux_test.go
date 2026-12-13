package clipboard

import (
	"os"
	"testing"
)

// TestGNOMEWaylandPaste pastes through the real Tomoe GNOME Shell
// extension. It types into whatever window has focus, so it only runs
// when asked: TOMOE_GNOME_IT=1, inside a (test) GNOME Wayland session with
// the extension enabled and a text field focused.
func TestGNOMEWaylandPaste(t *testing.T) {
	if os.Getenv("TOMOE_GNOME_IT") != "1" {
		t.Skip("set TOMOE_GNOME_IT=1 in a GNOME Wayland test session")
	}
	w, ok := NewWriter().(*linuxWriter)
	if !ok || w.displayServer != "wayland" || w.gnomeShell() == nil {
		t.Fatalf("not a GNOME Wayland session with the extension running")
	}
	text := os.Getenv("TOMOE_GNOME_IT_TEXT")
	if err := w.Write(text); err != nil {
		t.Fatal(err)
	}
	if err := w.TypeText(text); err != nil {
		t.Fatal(err)
	}
}
