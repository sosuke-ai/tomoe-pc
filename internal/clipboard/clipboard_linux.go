package clipboard

import (
	"errors"
	"fmt"
	"os/exec"

	atotto "github.com/atotto/clipboard"

	"github.com/sosuke-ai/tomoe-pc/internal/gnome"
)

// shellAPI is the part of the tomoe GNOME Shell extension the writer uses
// (gnome.Shell; a fake in tests).
type shellAPI interface {
	Available() (uint32, bool)
	SetClipboard(text string) error
	Paste(text string) (string, error)
}

// linuxWriter implements Writer for Linux (X11 and Wayland).
type linuxWriter struct {
	displayServer string
	// shell is the GNOME Shell extension, used on Wayland when it runs:
	// there an app can't own the clipboard without focus or send keys to
	// another app, but the shell can.
	shell shellAPI
}

// NewWriter creates a clipboard Writer for the current display server.
func NewWriter() Writer {
	w := &linuxWriter{displayServer: DisplayServer()}
	if w.displayServer == "wayland" {
		w.shell = gnome.NewShell()
	}
	return w
}

func (w *linuxWriter) gnomeShell() shellAPI {
	if w.shell == nil {
		return nil
	}
	if _, ok := w.shell.Available(); !ok {
		return nil
	}
	return w.shell
}

func (w *linuxWriter) Write(text string) error {
	if s := w.gnomeShell(); s != nil {
		return s.SetClipboard(text)
	}
	return atotto.WriteAll(text)
}

func (w *linuxWriter) TypeText(text string) error {
	switch w.displayServer {
	case "x11":
		return typeTextX11(text)
	case "wayland":
		if s := w.gnomeShell(); s != nil {
			keys, err := s.Paste(text)
			if err == nil && keys == "" {
				return errors.New("no window has focus to paste into")
			}
			return err
		}
		if gnome.IsGNOME() {
			return gnome.ErrNoExtension
		}
		return typeTextWayland(text)
	default:
		return fmt.Errorf("type-text not supported on display server: %s", w.displayServer)
	}
}

func typeTextX11(text string) error {
	if _, err := exec.LookPath("xdotool"); err != nil {
		return fmt.Errorf("xdotool not found: install xdotool for auto-type on X11")
	}
	return exec.Command("xdotool", "type", "--clearmodifiers", "--", text).Run()
}

// typeTextWayland types with wtype on compositors that offer the virtual
// keyboard protocol (sway, KDE, Hyprland; not GNOME, which uses the
// extension above).
func typeTextWayland(text string) error {
	if _, err := exec.LookPath("wtype"); err != nil {
		return fmt.Errorf("wtype not found: install wtype for auto-type on Wayland")
	}
	return exec.Command("wtype", "--", text).Run()
}
