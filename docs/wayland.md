# Tomoe on GNOME Wayland

On Wayland an app can't grab global keys, paste into another app's window or
read other windows' titles. On GNOME, Tomoe gets these from GNOME itself:

| Needs | X11 | GNOME Wayland |
|---|---|---|
| Hotkeys (Super+Shift+S, Super+Shift+X) | the daemon grabs them (XGrabKey) | GNOME custom shortcuts that run `tomoe toggle dictation` / `tomoe toggle meeting`, which reach the daemon over its socket |
| Clipboard | xclip/xsel | the Tomoe GNOME Shell extension (`St.Clipboard`) |
| Auto-paste | `xdotool type` | the extension sets the clipboard and presses Ctrl+V, or Ctrl+Shift+V in a terminal |
| Meeting app's window title | `xdotool search --pid` | the extension, for the audio process or its parents |

Recording, transcription, meeting detection (PulseAudio API on PipeWire), the
tray (AppIndicator) and the GUI work the same on both.

## Set up

```sh
tomoe setup wayland
```

This:
- installs the extension to `~/.local/share/gnome-shell/extensions/tomoe@sosuke.ai` and enables it;
- adds the two custom shortcuts for the hotkeys in your config. You can see them in Settings › Keyboard › Custom Shortcuts;
- warns if GNOME already uses either key.

You can run it from X11 before switching. GNOME loads a newly installed
extension at your next login. Until then the hotkeys still work, and dictated
text goes to the clipboard only.

Run it again after changing the hotkeys in `config.toml`. `tomoe setup wayland
--remove` undoes it.

The daemon leaves a key to GNOME whenever a Tomoe shortcut holds it, on X11
too. On Wayland it never grabs keys. Restart the daemon after running setup.

## The extension

`internal/gnome/extension/tomoe@sosuke.ai` offers `ai.sosuke.Tomoe.Shell1` at
`/ai/sosuke/Tomoe/Shell` on the session bus. Its methods are `SetClipboard`,
`Paste`, `FocusedWindow`, `WindowTitleForPid` and a `Version` property. It
does nothing until Tomoe calls it.

It uses the GNOME 45+ module API, which hasn't changed through GNOME 50, and
`metadata.json` lists 46–50. On GNOME 48+ the GlobalShortcuts portal could
replace the custom shortcuts. It would be added next to them, and the socket
and the extension stay the same.

Other Wayland desktops (KDE, sway, Hyprland): bind your keys to
`tomoe toggle dictation` and `tomoe toggle meeting` in the desktop's settings.
Auto-paste there uses `wtype`.

## Testing without a Wayland login

You can test in a headless GNOME Shell. It uses its own D-Bus and settings,
so your desktop is untouched:

```sh
XDG_CONFIG_HOME=… XDG_DATA_HOME=… XDG_RUNTIME_DIR=… XDG_SESSION_TYPE=wayland \
  dbus-run-session -- gnome-shell --headless --wayland --no-x11 --virtual-monitor 1280x800
```

Start `/usr/libexec/gsd-media-keys` inside it, since custom shortcuts are
handled there. Press keys through Mutter's RemoteDesktop D-Bus API, from one
connection.

`TOMOE_GNOME_IT=1 go test -run GNOMEWaylandPaste ./internal/clipboard/` pastes
through the real extension into the focused window.
