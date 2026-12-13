package meeting

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/sosuke-ai/tomoe-pc/internal/gnome"
)

var gnomeShell = gnome.NewShell()

// getWindowTitleByPID finds a window title for a given PID: through the
// tomoe GNOME Shell extension on Wayland (xdotool only sees XWayland
// windows there), with xdotool otherwise. Returns "" if none found.
func getWindowTitleByPID(pid int) string {
	if gnome.IsWayland() {
		return waylandWindowTitle(pid)
	}
	return x11WindowTitle(pid)
}

// waylandWindowTitle asks the shell for a window of pid or, since the
// process playing a meeting's audio is often a helper of the app that owns
// the window (a browser's audio service), of up to four of its parents.
func waylandWindowTitle(pid int) string {
	for i := 0; i < 5 && pid > 1; i++ {
		title, err := gnomeShell.WindowTitleForPid(pid)
		if err != nil {
			return x11WindowTitle(pid) // no extension: XWayland windows only
		}
		if title != "" {
			return title
		}
		pid = parentPID(pid)
	}
	return ""
}

// parentPID is pid's parent from /proc, or 0.
func parentPID(pid int) int {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	// The command name (field 2) may hold spaces; fields after its ")".
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 2 {
		return 0
	}
	ppid, _ := strconv.Atoi(f[1])
	return ppid
}

// x11WindowTitle uses xdotool to find window titles for a given PID.
// Returns the first matching window title, or "" if none found or if
// xdotool is not available.
func x11WindowTitle(pid int) string {
	xdotool, err := exec.LookPath("xdotool")
	if err != nil {
		return "" // xdotool not available (Wayland or not installed)
	}

	// Search for windows belonging to this PID
	out, err := exec.Command(xdotool, "search", "--pid", fmt.Sprintf("%d", pid), "--name", ".").Output()
	if err != nil {
		return ""
	}

	// xdotool search returns window IDs, one per line
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for _, wid := range lines {
		wid = strings.TrimSpace(wid)
		if wid == "" {
			continue
		}
		// Get the window name for this ID
		nameOut, err := exec.Command(xdotool, "getwindowname", wid).Output()
		if err != nil {
			continue
		}
		name := strings.TrimSpace(string(nameOut))
		if name != "" {
			return name
		}
	}

	return ""
}

// processExists checks if a process with the given PID is still running.
func processExists(pid int) bool {
	_, err := os.Stat(fmt.Sprintf("/proc/%d", pid))
	return err == nil
}
