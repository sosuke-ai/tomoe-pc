package daemon

import "github.com/sosuke-ai/tomoe-pc/internal/gnome"

// desktopOwnsShortcut reports whether the desktop (a GNOME custom
// shortcut that runs `tomoe toggle …`) handles binding for shortcut id.
func desktopOwnsShortcut(id, binding string) bool { return gnome.OwnsBinding(id, binding) }

// cannotGrabKeys reports a session where the daemon can't grab global keys
// itself (Wayland: an X grab through XWayland only sees keys while an X
// window has focus).
func cannotGrabKeys() bool { return gnome.IsWayland() }

const (
	dictationShortcutID = gnome.DictationShortcut
	meetingShortcutID   = gnome.MeetingShortcut
)
