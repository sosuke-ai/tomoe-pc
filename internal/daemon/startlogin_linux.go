package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// unitName is the systemd user unit that starts the daemon at login.
const unitName = "tomoe.service"

// unitMarker starts every unit file the daemon writes; a tomoe.service
// without it is the user's own, and is left alone.
const unitMarker = "# Written by tomoe ([dictation] start_at_login); changes here are overwritten.\n"

// ensureStartAtLogin makes the daemon start with the desktop session, or
// stop doing so: with systemd, it writes and enables the user unit
// tomoe.service (or disables and removes it when on is false). It runs in
// the background and only logs problems: the daemon works either way.
// TOMOE_NO_START_AT_LOGIN=1 skips it (development builds).
func ensureStartAtLogin(on bool) {
	if os.Getenv("TOMOE_NO_START_AT_LOGIN") == "1" || !haveSystemdUser() {
		return
	}
	exe, err := installedExecutable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Start at login: %v\n", err)
		return
	}
	go func() {
		if msg, err := syncUnit(unitPath(), exe, on, systemctl); err != nil {
			fmt.Fprintf(os.Stderr, "Start at login: %v\n", err)
		} else if msg != "" {
			fmt.Println(msg)
		}
	}()
}

func haveSystemdUser() bool {
	rt := os.Getenv("XDG_RUNTIME_DIR")
	if rt == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(rt, "systemd", "private")); err != nil {
		return false
	}
	_, err := exec.LookPath("systemctl")
	return err == nil
}

func unitPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "systemd", "user", unitName)
}

// installedExecutable is the tomoe to start at login: the one on PATH if
// there is one (as found, so a symlink keeps pointing at upgrades), else
// the running one.
func installedExecutable() (string, error) {
	if p, err := exec.LookPath("tomoe"); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs, nil
		}
	}
	return os.Executable()
}

// unitFile is the unit that runs exe. It starts with the graphical
// session (which carries DISPLAY and WAYLAND_DISPLAY), and is restarted
// if it fails; `tomoe stop` ends it cleanly, so it stays stopped.
func unitFile(exe string) string {
	return unitMarker + `[Unit]
Description=Tomoe dictation daemon
PartOf=graphical-session.target
After=graphical-session.target
StartLimitIntervalSec=300
StartLimitBurst=3

[Service]
ExecStart=` + quoteExec(exe) + ` start
Restart=on-failure
RestartSec=5

[Install]
WantedBy=graphical-session.target
`
}

// quoteExec quotes a path for ExecStart.
func quoteExec(p string) string {
	if !strings.ContainsAny(p, " \t\"'\\%$") {
		return p
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`)
	return `"` + r.Replace(p) + `"`
}

// syncUnit brings path and its enablement in line with on, calling run
// for systemctl --user. It returns a message when it changed something.
func syncUnit(path, exe string, on bool, run func(args ...string) error) (string, error) {
	old, err := os.ReadFile(path)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	ours := exists && strings.HasPrefix(string(old), unitMarker)
	if exists && !ours {
		return "", nil // the user's own unit
	}
	if !on {
		if !exists {
			return "", nil
		}
		_ = run("disable", unitName)
		if err := os.Remove(path); err != nil {
			return "", err
		}
		_ = run("daemon-reload")
		return "Start at login: off (removed " + path + ")", nil
	}
	want := unitFile(exe)
	changed := string(old) != want
	if changed {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			return "", err
		}
		if err := run("daemon-reload"); err != nil {
			return "", err
		}
	}
	if run("is-enabled", "--quiet", unitName) == nil && !changed {
		return "", nil
	}
	if err := run("enable", unitName); err != nil {
		return "", err
	}
	return "Start at login: on (systemd user unit " + unitName + "; set [dictation] start_at_login = false to turn it off)", nil
}

func systemctl(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	if err != nil && len(args) > 0 && args[0] != "is-enabled" {
		return fmt.Errorf("systemctl --user %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return err
}
