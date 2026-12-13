package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/gnome"
)

var setupRemove bool

var setupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Set up desktop integration",
}

var setupWaylandCmd = &cobra.Command{
	Use:   "wayland",
	Short: "Make tomoe's hotkeys and auto-paste work on GNOME Wayland",
	Long: `Make tomoe's hotkeys and auto-paste work on GNOME Wayland.

On Wayland an app can't grab global keys, paste into other windows or read
window titles. This:
  - adds GNOME custom shortcuts for the configured hotkeys that run
    "tomoe toggle dictation" / "tomoe toggle meeting";
  - installs and enables the Tomoe GNOME Shell extension, which sets the
    clipboard, pastes into the focused window (Ctrl+Shift+V in terminals)
    and names the app a meeting runs in.

Safe to run on X11 too (the daemon then leaves those keys to GNOME). A newly
installed extension starts at your next login. Run it again after changing
the hotkeys in the config. --remove undoes it.`,
	Args: cobra.NoArgs,
	RunE: runSetupWayland,
}

func init() {
	setupWaylandCmd.Flags().BoolVar(&setupRemove, "remove", false, "remove the shortcuts and the extension")
	setupCmd.AddCommand(setupWaylandCmd)
	rootCmd.AddCommand(setupCmd)
}

func runSetupWayland(cmd *cobra.Command, args []string) error {
	if !gnome.IsGNOME() {
		return fmt.Errorf("this sets up GNOME (XDG_CURRENT_DESKTOP is %q); on another desktop, bind your hotkeys to `tomoe toggle dictation` and `tomoe toggle meeting` in its keyboard settings", os.Getenv("XDG_CURRENT_DESKTOP"))
	}
	if setupRemove {
		if err := gnome.RemoveShortcuts(gnome.DictationShortcut, gnome.MeetingShortcut); err != nil {
			return err
		}
		if err := gnome.DisableExtension(); err != nil {
			return err
		}
		if err := os.RemoveAll(gnome.ExtensionDir()); err != nil {
			return err
		}
		fmt.Println("Removed tomoe's GNOME shortcuts and the Tomoe extension. Restart the tomoe daemon so it grabs its hotkeys itself again (X11 only).")
		return nil
	}

	cfg, err := config.Load(config.Path())
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	meetingBinding := cfg.Hotkey.MeetingBinding
	if meetingBinding == "" {
		meetingBinding = "Super+Shift+X"
	}
	shortcuts := []gnome.Shortcut{
		{ID: gnome.DictationShortcut, Name: "Tomoe: dictation", Binding: cfg.Hotkey.Binding, Command: shellQuote(exe) + " toggle dictation"},
		{ID: gnome.MeetingShortcut, Name: "Tomoe: meeting recording", Binding: meetingBinding, Command: shellQuote(exe) + " toggle meeting"},
	}

	fmt.Printf("GNOME Shell %s, %s session\n\n", gnome.ShellVersion(), sessionName())

	dir, err := gnome.InstallExtension()
	if err != nil {
		return fmt.Errorf("installing the extension: %w", err)
	}
	if err := gnome.EnableExtension(); err != nil {
		return fmt.Errorf("enabling the extension: %w", err)
	}
	fmt.Printf("✓ Tomoe extension installed in %s and enabled\n", dir)
	if gnome.UserExtensionsDisabled() {
		fmt.Println("  ! GNOME has user extensions turned off; turn them on in the Extensions app, or:")
		fmt.Println("      gsettings set org.gnome.shell disable-user-extensions false")
	}

	for _, s := range shortcuts {
		for _, c := range gnome.Conflicts(s.Binding) {
			fmt.Printf("  ! %s is also GNOME's %s: change one of them, or GNOME picks one\n", s.Binding, c)
		}
	}
	if err := gnome.InstallShortcuts(shortcuts); err != nil {
		return fmt.Errorf("adding the shortcuts: %w", err)
	}
	for _, s := range shortcuts {
		fmt.Printf("✓ %s → %s\n", s.Binding, s.Command)
	}

	fmt.Println()
	if v, ok := gnome.NewShell().Available(); ok {
		fmt.Printf("The extension is running (interface %d): auto-paste works now.\n", v)
	} else {
		fmt.Println("The extension starts at your next login (GNOME loads new extensions then).")
		fmt.Println("Until then the hotkeys work, and dictated text goes to the clipboard.")
	}
	fmt.Println("Restart the tomoe daemon if it is running, so it leaves these keys to GNOME.")
	return nil
}

func sessionName() string {
	if s := os.Getenv("XDG_SESSION_TYPE"); s != "" {
		return s
	}
	return "unknown"
}

// shellQuote quotes p for the shortcut's command line (GNOME splits it
// like a shell).
func shellQuote(p string) string {
	if !strings.ContainsAny(p, " \t'\"\\$`") {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}
