//go:build linux

// Package gnome is tomoe's GNOME desktop integration for sessions where an
// app can't grab keys, paste into other windows or read window titles
// itself (GNOME on Wayland):
//
//   - Shell: a client for the small GNOME Shell extension tomoe installs
//     (extension/tomoe@sosuke.ai), which sets the clipboard, pastes into the
//     focused window and names windows by PID.
//   - Shortcuts: GNOME custom keyboard shortcuts that run `tomoe toggle …`,
//     which reaches the daemon over its control socket.
//
// GNOME 48+ also has the GlobalShortcuts portal; custom shortcuts work on
// every version from 46 to 50, so they're the one path for now. A portal
// path can be added beside them (see daemon's desktop hotkeys) without
// changing the socket or the extension.
package gnome

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	busName    = "ai.sosuke.Tomoe.Shell"
	objectPath = "/ai/sosuke/Tomoe/Shell"
	iface      = "ai.sosuke.Tomoe.Shell1"
	callWait   = 2 * time.Second
)

// IsWayland reports whether this is a Wayland session.
func IsWayland() bool {
	return os.Getenv("XDG_SESSION_TYPE") == "wayland" || (os.Getenv("WAYLAND_DISPLAY") != "" && os.Getenv("XDG_SESSION_TYPE") == "")
}

// IsGNOME reports whether the desktop is GNOME (Ubuntu's included).
func IsGNOME() bool {
	for _, d := range strings.Split(os.Getenv("XDG_CURRENT_DESKTOP"), ":") {
		if strings.EqualFold(d, "GNOME") {
			return true
		}
	}
	return false
}

// Shell talks to the tomoe GNOME Shell extension over the session bus.
type Shell struct {
	mu   sync.Mutex
	conn *dbus.Conn
}

// NewShell returns a client; it connects on first use.
func NewShell() *Shell { return &Shell{} }

func (s *Shell) obj() (dbus.BusObject, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil || !s.conn.Connected() {
		c, err := dbus.ConnectSessionBus()
		if err != nil {
			return nil, fmt.Errorf("session bus: %w", err)
		}
		s.conn = c
	}
	return s.conn.Object(busName, objectPath), nil
}

func (s *Shell) call(method string, args ...any) *dbus.Call {
	o, err := s.obj()
	if err != nil {
		return &dbus.Call{Err: err}
	}
	ctx, cancel := context.WithTimeout(context.Background(), callWait)
	defer cancel()
	return o.CallWithContext(ctx, iface+"."+method, 0, args...)
}

// Available reports whether the extension is running (enabled in this
// session), with its interface version.
func (s *Shell) Available() (version uint32, ok bool) {
	o, err := s.obj()
	if err != nil {
		return 0, false
	}
	v, err := o.GetProperty(iface + ".Version")
	if err != nil {
		return 0, false
	}
	version, ok = v.Value().(uint32)
	return version, ok
}

// SetClipboard puts text on the clipboard.
func (s *Shell) SetClipboard(text string) error {
	return wrap(s.call("SetClipboard", text).Err)
}

// Paste puts text on the clipboard and presses the focused window's paste
// keys; keys is what was pressed ("ctrl+v", "ctrl+shift+v"), or "" when no
// window has focus.
func (s *Shell) Paste(text string) (keys string, err error) {
	err = s.call("Paste", text).Store(&keys)
	return keys, wrap(err)
}

// FocusedWindow is the focused window's class, title and process.
func (s *Shell) FocusedWindow() (wmClass, title string, pid uint32, err error) {
	err = s.call("FocusedWindow").Store(&wmClass, &title, &pid)
	return wmClass, title, pid, wrap(err)
}

// WindowTitleForPid is the title of a window of process pid, or "".
func (s *Shell) WindowTitleForPid(pid int) (string, error) {
	if pid <= 0 {
		return "", nil
	}
	var title string
	err := s.call("WindowTitleForPid", uint32(pid)).Store(&title)
	return title, wrap(err)
}

// ErrNoExtension means the tomoe GNOME Shell extension isn't running.
var ErrNoExtension = fmt.Errorf("the Tomoe GNOME Shell extension isn't running: run `tomoe setup wayland`, then log out and back in")

func wrap(err error) error {
	if err == nil {
		return nil
	}
	if e, ok := err.(dbus.Error); ok && (e.Name == "org.freedesktop.DBus.Error.ServiceUnknown" || e.Name == "org.freedesktop.DBus.Error.NameHasNoOwner") {
		return ErrNoExtension
	}
	return err
}
