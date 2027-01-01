package daemon

// ensureStartAtLogin does nothing on macOS: there, Tomoe.app is started
// at login through the system's Login Items.
func ensureStartAtLogin(bool) {}
