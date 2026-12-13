package daemon

func desktopOwnsShortcut(string, string) bool { return false }

func cannotGrabKeys() bool { return false }

const (
	dictationShortcutID = "tomoe-dictation"
	meetingShortcutID   = "tomoe-meeting"
)
