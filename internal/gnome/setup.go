//go:build linux

package gnome

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sosuke-ai/tomoe-pc/internal/hotkey"
)

// ExtensionUUID is the tomoe GNOME Shell extension's id.
const ExtensionUUID = "tomoe@sosuke.ai"

//go:embed extension/tomoe@sosuke.ai/*
var extensionFiles embed.FS

const (
	mediaKeys      = "org.gnome.settings-daemon.plugins.media-keys"
	customSchema   = "org.gnome.settings-daemon.plugins.media-keys.custom-keybinding"
	customBasePath = "/org/gnome/settings-daemon/plugins/media-keys/custom-keybindings/"
)

// Shortcut is a GNOME custom keyboard shortcut tomoe owns.
type Shortcut struct {
	ID      string // path element, e.g. "tomoe-dictation"
	Name    string // shown in Settings › Keyboard › Custom Shortcuts
	Binding string // tomoe form, e.g. "Super+Shift+S"
	Command string
}

func (s Shortcut) path() string { return customBasePath + s.ID + "/" }

// Shortcut ids tomoe uses.
const (
	DictationShortcut = "tomoe-dictation"
	MeetingShortcut   = "tomoe-meeting"
)

// Accel turns a tomoe binding ("Super+Shift+S") into a GNOME accelerator
// ("<Super><Shift>s").
func Accel(binding string) (string, error) {
	b, err := hotkey.ParseBinding(binding)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	for _, m := range b.Modifiers {
		switch m {
		case "Ctrl":
			sb.WriteString("<Control>")
		default:
			sb.WriteString("<" + m + ">")
		}
	}
	sb.WriteString(accelKey(b.Key))
	return sb.String(), nil
}

func accelKey(k string) string {
	switch k {
	case "SPACE":
		return "space"
	case "RETURN", "ENTER":
		return "Return"
	case "ESC", "ESCAPE":
		return "Escape"
	case "TAB":
		return "Tab"
	case "DELETE":
		return "Delete"
	case "LEFT", "RIGHT", "UP", "DOWN":
		return k[:1] + strings.ToLower(k[1:])
	}
	if len(k) == 1 {
		return strings.ToLower(k)
	}
	return k // F1…F20
}

// sameAccel compares accelerators regardless of modifier order and case.
func sameAccel(a, b string) bool { return normAccel(a) == normAccel(b) && normAccel(a) != "" }

func normAccel(a string) string {
	a = strings.TrimSpace(a)
	var mods []string
	for strings.HasPrefix(a, "<") {
		end := strings.Index(a, ">")
		if end < 0 {
			break
		}
		m := strings.ToLower(a[1:end])
		switch m {
		case "primary", "ctrl", "control":
			m = "control"
		case "mod4":
			m = "super"
		}
		mods = append(mods, m)
		a = a[end+1:]
	}
	if a == "" {
		return ""
	}
	sort.Strings(mods)
	return strings.Join(mods, "+") + "+" + strings.ToLower(a)
}

// gsettings runs the gsettings tool (it writes through dconf like the
// Settings app does).
func gsettings(args ...string) (string, error) {
	out, err := exec.Command("gsettings", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("gsettings %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// parseStrv reads a GVariant string array as gsettings prints it:
// "@as []" or "['a', 'b']".
func parseStrv(s string) []string {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "@as"))
	var out []string
	for i := 0; i < len(s); i++ {
		if s[i] != '\'' && s[i] != '"' {
			continue
		}
		q := s[i]
		var b strings.Builder
		for i++; i < len(s) && s[i] != q; i++ {
			if s[i] == '\\' && i+1 < len(s) {
				i++
			}
			b.WriteByte(s[i])
		}
		out = append(out, b.String())
	}
	return out
}

// quoteString writes a GVariant string for gsettings set.
func quoteString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// formatStrv writes a string array for gsettings set.
func formatStrv(v []string) string {
	if len(v) == 0 {
		return "@as []"
	}
	q := make([]string, len(v))
	for i, s := range v {
		q[i] = quoteString(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// parseString reads a GVariant string as gsettings prints it.
func parseString(s string) string {
	if v := parseStrv(s); len(v) > 0 {
		return v[0]
	}
	return ""
}

func customPaths() ([]string, error) {
	out, err := gsettings("get", mediaKeys, "custom-keybindings")
	if err != nil {
		return nil, err
	}
	return parseStrv(out), nil
}

// InstalledShortcut returns tomoe shortcut id's accelerator and command
// if it is set up in GNOME.
func InstalledShortcut(id string) (accel, command string, ok bool) {
	paths, err := customPaths()
	if err != nil {
		return "", "", false
	}
	p := Shortcut{ID: id}.path()
	found := false
	for _, x := range paths {
		if x == p {
			found = true
		}
	}
	if !found {
		return "", "", false
	}
	a, err1 := gsettings("get", customSchema+":"+p, "binding")
	c, err2 := gsettings("get", customSchema+":"+p, "command")
	if err1 != nil || err2 != nil {
		return "", "", false
	}
	return parseString(a), parseString(c), true
}

// OwnsBinding reports whether GNOME runs tomoe shortcut id on binding (so
// the daemon must not grab that key itself).
func OwnsBinding(id, binding string) bool {
	want, err := Accel(binding)
	if err != nil {
		return false
	}
	accel, _, ok := InstalledShortcut(id)
	return ok && sameAccel(accel, want)
}

// InstallShortcuts adds (or updates) tomoe's custom shortcuts, keeping
// any others the user has.
func InstallShortcuts(items []Shortcut) error {
	paths, err := customPaths()
	if err != nil {
		return err
	}
	for _, it := range items {
		accel, err := Accel(it.Binding)
		if err != nil {
			return fmt.Errorf("%s: %w", it.ID, err)
		}
		p := it.path()
		// Clear the key first so GNOME grabs it afresh even when the value
		// is unchanged (on X11 a grab that failed while the daemon held the
		// key is only retried on a change).
		if _, err := gsettings("set", customSchema+":"+p, "binding", "''"); err != nil {
			return err
		}
		for _, kv := range [][2]string{{"name", it.Name}, {"command", it.Command}, {"binding", accel}} {
			if _, err := gsettings("set", customSchema+":"+p, kv[0], quoteString(kv[1])); err != nil {
				return err
			}
		}
		if !contains(paths, p) {
			paths = append(paths, p)
		}
	}
	_, err = gsettings("set", mediaKeys, "custom-keybindings", formatStrv(paths))
	return err
}

// RemoveShortcuts removes tomoe's custom shortcuts.
func RemoveShortcuts(ids ...string) error {
	paths, err := customPaths()
	if err != nil {
		return err
	}
	var keep []string
	for _, p := range paths {
		drop := false
		for _, id := range ids {
			if p == (Shortcut{ID: id}).path() {
				drop = true
				for _, k := range []string{"name", "command", "binding"} {
					_, _ = gsettings("reset", customSchema+":"+p, k)
				}
			}
		}
		if !drop {
			keep = append(keep, p)
		}
	}
	_, err = gsettings("set", mediaKeys, "custom-keybindings", formatStrv(keep))
	return err
}

// keybindingSchemas are where GNOME keeps its own shortcuts.
var keybindingSchemas = []string{
	"org.gnome.desktop.wm.keybindings",
	"org.gnome.shell.keybindings",
	"org.gnome.mutter.keybindings",
	"org.gnome.mutter.wayland.keybindings",
	mediaKeys,
}

// Conflicts lists the GNOME shortcuts (schema key, or a custom shortcut's
// name) already on binding, other than tomoe's own.
func Conflicts(binding string) []string {
	want, err := Accel(binding)
	if err != nil {
		return nil
	}
	var out []string
	for _, schema := range keybindingSchemas {
		list, err := gsettings("list-recursively", schema)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(list, "\n") {
			f := strings.SplitN(line, " ", 3)
			if len(f) < 3 {
				continue
			}
			for _, v := range parseStrv(f[2]) {
				if sameAccel(v, want) {
					out = append(out, f[0]+" "+f[1])
				}
			}
		}
	}
	paths, _ := customPaths()
	for _, p := range paths {
		if strings.HasPrefix(p, customBasePath+"tomoe-") {
			continue
		}
		a, err := gsettings("get", customSchema+":"+p, "binding")
		if err != nil || !sameAccel(parseString(a), want) {
			continue
		}
		name, _ := gsettings("get", customSchema+":"+p, "name")
		out = append(out, fmt.Sprintf("custom shortcut %q", parseString(name)))
	}
	return out
}

func contains(v []string, s string) bool {
	for _, x := range v {
		if x == s {
			return true
		}
	}
	return false
}

// ExtensionDir is where the extension is installed for this user.
func ExtensionDir() string {
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(dir, "gnome-shell", "extensions", ExtensionUUID)
}

// InstallExtension writes the extension's files (replacing an older copy).
func InstallExtension() (string, error) {
	dir := ExtensionDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	root := "extension/" + ExtensionUUID
	err := fs.WalkDir(extensionFiles, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := extensionFiles.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, strings.TrimPrefix(p, root+"/")), b, 0o644)
	})
	return dir, err
}

// EnableExtension adds the extension to GNOME's enabled list (it starts at
// the next login on Wayland, at once on X11 if the shell already knows
// it). It also takes it off the disabled list.
func EnableExtension() error {
	for _, kv := range []struct {
		key string
		add bool
	}{{"enabled-extensions", true}, {"disabled-extensions", false}} {
		out, err := gsettings("get", "org.gnome.shell", kv.key)
		if err != nil {
			return err
		}
		v := parseStrv(out)
		var next []string
		for _, x := range v {
			if x != ExtensionUUID {
				next = append(next, x)
			}
		}
		if kv.add {
			next = append(next, ExtensionUUID)
		}
		if formatStrv(next) == formatStrv(v) {
			continue
		}
		if _, err := gsettings("set", "org.gnome.shell", kv.key, formatStrv(next)); err != nil {
			return err
		}
	}
	return nil
}

// DisableExtension takes the extension off GNOME's enabled list.
func DisableExtension() error {
	out, err := gsettings("get", "org.gnome.shell", "enabled-extensions")
	if err != nil {
		return err
	}
	var next []string
	for _, x := range parseStrv(out) {
		if x != ExtensionUUID {
			next = append(next, x)
		}
	}
	_, err = gsettings("set", "org.gnome.shell", "enabled-extensions", formatStrv(next))
	return err
}

// UserExtensionsDisabled reports GNOME's "disable all user extensions".
func UserExtensionsDisabled() bool {
	out, err := gsettings("get", "org.gnome.shell", "disable-user-extensions")
	return err == nil && out == "true"
}

// ShellVersion is the installed GNOME Shell version, e.g. "46.0", or "".
func ShellVersion() string {
	out, err := exec.Command("gnome-shell", "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(out)), "GNOME Shell"))
}
