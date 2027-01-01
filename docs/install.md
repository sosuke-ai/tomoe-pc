# Installing Tomoe

This page covers installing the prebuilt Tomoe on a Mac or a Linux PC. To
build it from source instead, see the [README](../README.md#quick-start).

Every build has two parts:

- **The app** (`tomoe-gui`, or **Tomoe.app** on a Mac). It is a window plus a
  menu-bar or tray icon. Use it for meetings, dictation, saved sessions,
  settings and permissions.
- **The command-line tool** (`tomoe`). It does dictation from a background
  daemon, file transcription and model management.

Releases also include the **Mark transcript plug-in** (`tomoe-mark`). See
[transcript-plugins.md](transcript-plugins.md) for using it.

## Downloads

**Releases** are on the
[Releases page](https://github.com/sosuke-ai/tomoe-pc/releases). Each release has
these files:

| File | What it is |
|---|---|
| `Tomoe-macos-arm64.zip` | Tomoe.app for Apple silicon Macs, with `tomoe`, ffmpeg and the Mark plug-in inside |
| `tomoe-linux-x86_64.tar.gz` | `tomoe`, `tomoe-gui`, their libraries in `lib/` and the Mark plug-in in `plugins/` |
| `tomoe-mark-macos-arm64`, `tomoe-mark-linux-x86_64` | The Mark plug-in on its own |
| `SHA256SUMS` | Checksums for all of the above |

The latest release's files can always be fetched at
`https://github.com/sosuke-ai/tomoe-pc/releases/latest/download/<file>`.

**The dev build** is a rolling pre-release, rebuilt from every push to `main`
whose tests pass. It's Linux only, and it needs no GitHub sign-in:

```sh
curl -LO https://github.com/sosuke-ai/tomoe-pc/releases/download/dev/tomoe-linux-x86_64.tar.gz
curl -LO https://github.com/sosuke-ai/tomoe-pc/releases/download/dev/SHA256SUMS
sha256sum -c SHA256SUMS --ignore-missing
```

Install it as described under [Linux](#linux). It's replaced on every push,
so if the checksum doesn't match, download both files again.

**Test builds** come from CI. Every CI run builds a `Tomoe-macos-arm64` and a
`tomoe-linux-x86_64` artifact. To get one, open a run on the
[Actions page](https://github.com/sosuke-ai/tomoe-pc/actions/workflows/ci.yml)
and look under **Artifacts**. You must be signed in to GitHub. Or use the CLI:

```sh
gh run download <run-id> -R sosuke-ai/tomoe-pc -n Tomoe-macos-arm64 -D ~/Downloads/tomoe
```

A CI artifact is a zip that holds the file named above. Test builds don't
include the Mark plug-in.

### Check the download

From the folder holding the downloaded files and `SHA256SUMS`, run one of
these. It checks only the files you have.

```sh
shasum -a 256 -c SHA256SUMS --ignore-missing     # macOS
sha256sum -c SHA256SUMS --ignore-missing         # Linux
```

Each file you downloaded should print `OK`.

## macOS

**You need:** an Apple silicon Mac (M1 or newer) with macOS 14.4 or newer, and
about 3 GB of free disk space for the speech models. Intel Macs aren't
supported. 16 GB of memory is comfortable; on 8 GB, see [Memory](#memory).

### Install

1. Unzip `Tomoe-macos-arm64.zip`, either by double-clicking it or with
   `ditto -x -k Tomoe-macos-arm64.zip .`. This gives you `Tomoe.app`.
2. Move `Tomoe.app` to `/Applications`.
3. Builds are signed ad hoc but **not notarized** by Apple. Without the next
   step, macOS refuses to open the app, saying it can't be opened or is
   damaged. Clear the download quarantine once:

   ```sh
   xattr -dr com.apple.quarantine /Applications/Tomoe.app
   ```

   Another way: try to open the app once, then go to System Settings → Privacy
   & Security and click **Open Anyway**.

### First launch

1. Open Tomoe from Applications or Launchpad.
2. A **Setting up Tomoe** screen downloads the speech models. This is about
   **2.3 GB** and happens only once.
3. The main window appears when the download finishes. Tomoe's menu-bar icon,
   a white circle that turns red while recording, has Start Dictation, Start
   Meeting and Quit.

If the download fails, check the connection and reopen Tomoe. Models already
downloaded are kept.

The command-line tool is inside the app. To use it from a terminal, run
`/Applications/Tomoe.app/Contents/MacOS/tomoe`, or add an alias for it:

```sh
echo "alias tomoe=/Applications/Tomoe.app/Contents/MacOS/tomoe" >> ~/.zshrc
```

### Permissions

macOS asks for each permission the first time Tomoe needs it. The **Tools**
page (🧰) lists them, shows which are granted, and has a button for each.

| Permission | Needed for | System Settings → Privacy & Security → |
|---|---|---|
| Microphone | Hearing you, in dictation and meetings | Microphone |
| Screen & System Audio Recording ("Screen Recording" on macOS 14) | The other side of a call or a video; reading speaker names from Teams | Screen & System Audio Recording |
| Accessibility | Typing dictated text into other apps | Accessibility |
| Automation → System Events | Same: typing the text | Automation → Tomoe |

- Restart Tomoe after granting Screen Recording.
- Input Monitoring isn't needed.
- The default hotkeys are **⌘⇧S** for dictation and **⌘⇧X** for a meeting.
  While Tomoe runs it takes these keys over in every app, so change them in
  Settings → Hotkeys if they clash. Write the keys like `Super+Shift+D`, where
  `Super` is ⌘.

Each new ad-hoc-signed build counts as a new app to macOS, so after an upgrade
a permission can show as on but no longer apply. If that happens, remove Tomoe
from the list with **–**, add it again with **+** (or click Grant on the Tools
page), and restart Tomoe.

### Memory

The default English model, Cohere Transcribe, is the most accurate but can use
about 6 GB of memory. On an 8 GB Mac, pick **Parakeet v3** under Settings →
Transcription model. It is about three times faster.

## Linux

**You need:** Ubuntu 24.04 or newer on x86_64, PipeWire or PulseAudio, and
about 3 GB of disk space for the speech models. Other distributions with glibc
2.34 or newer and WebKitGTK 4.1 should also work, with their own package names
in step 1. X11 is fully supported. On GNOME Wayland, run `tomoe setup wayland`
once (see [Wayland](wayland.md)); other Wayland desktops are best-effort. Transcription runs on the CPU, or on an
NVIDIA GPU (up to 3.5 GB of its memory) if its CUDA
libraries are installed; see `make install-gpu` in the [README](../README.md).

### Install

1. Install the runtime packages. Most are already on an Ubuntu desktop.

   ```sh
   sudo apt install libwebkit2gtk-4.1-0 libgtk-3-0t64 libpulse0 libx11-6 \
     ffmpeg pulseaudio-utils xdotool x11-utils xclip wl-clipboard wtype libnotify-bin
   ```

   - `ffmpeg` saves meeting audio and re-transcribes sessions.
   - `xdotool`, `xprop` (in `x11-utils`) and `xclip` handle pasting on X11;
     on GNOME Wayland, `tomoe setup wayland` installs a small GNOME Shell
     extension that does it; `wl-clipboard` and `wtype` cover other Wayland
     desktops.
   - `notify-send` (in `libnotify-bin`) shows the CLI's notifications.

2. Unpack the tarball somewhere permanent and put the binaries on your PATH.
   Keep the folder together: the binaries find `lib/` (and the Mark plug-in in
   `plugins/`) next to their own real location, so symlinks work.

   ```sh
   mkdir -p ~/.local/opt ~/.local/bin
   tar -C ~/.local/opt -xzf tomoe-linux-x86_64.tar.gz
   ln -sf ~/.local/opt/tomoe-linux-x86_64/tomoe ~/.local/bin/tomoe
   ln -sf ~/.local/opt/tomoe-linux-x86_64/tomoe-gui ~/.local/bin/tomoe-gui
   ```

   The tarball contains:

   ```
   tomoe-linux-x86_64/
     tomoe          command-line tool and dictation daemon
     tomoe-gui      the app
     lib/           sherpa-onnx and ONNX Runtime
     plugins/       tomoe-mark (releases only)
     README.md, LICENSE
   ```

### First run

Pick one.

- **The app:** run `tomoe-gui`. On first start it writes a default config and
  downloads the models (about 2.3 GB) with a progress screen.
- **The command line:** run `tomoe init` to detect the system, write the config
  and download the models. Then run `tomoe` (or `tomoe start`) to start the
  dictation daemon with its tray icon. `tomoe stop` stops it. Running `tomoe`
  by itself also does the init on first run.
  With systemd, the daemon also enables a user unit so it starts at every
  login, and serves the [dictation API](dictation-api.md) to your other
  programs. Both are on by default; see that page to turn them off.

To check everything, run `tomoe status` for the daemon, devices, models and
GPU, or `tomoe model status` for the models alone. To re-fetch models, run
`tomoe model download`.

The default hotkeys are **Super+Shift+S** (dictation) and **Super+Shift+X**
(meeting). Both the app and the daemon grab them, so run only one of the two at
a time.

## Where things live

| | macOS | Linux |
|---|---|---|
| Config | `~/.config/tomoe/config.toml` | `~/.config/tomoe/config.toml` |
| Sessions (transcripts and audio) | `~/.local/share/tomoe/sessions/` | `~/.local/share/tomoe/sessions/` |
| Models | `~/.local/share/tomoe/models/` | `~/.local/share/tomoe/models/` |
| App log | `~/Library/Logs/Tomoe/tomoe-gui.log` | the terminal you start `tomoe-gui` from (stderr) |
| Crash reports | `~/Library/Logs/DiagnosticReports/tomoe*` | the same terminal |

- `$XDG_CONFIG_HOME` and `$XDG_DATA_HOME` move the config and data folders on
  both systems.
- On a Mac these folders are hidden in Finder. Press ⌘⇧G and paste the path.

## Upgrading

Settings, models and sessions live outside the app, so an upgrade keeps them.

- **macOS:** quit Tomoe (menu-bar icon → Quit). Replace `/Applications/Tomoe.app`
  with the new one and clear the quarantine again. Re-check permissions as
  described in [Permissions](#permissions).
- **Linux:** stop `tomoe` and `tomoe-gui`, then unpack the new tarball over the
  old folder:

  ```sh
  rm -rf ~/.local/opt/tomoe-linux-x86_64
  tar -C ~/.local/opt -xzf tomoe-linux-x86_64.tar.gz
  ```

  The symlinks keep working.

## Uninstalling

Quit Tomoe first, then remove the app:

```sh
# macOS
rm -rf /Applications/Tomoe.app ~/Library/Logs/Tomoe
# Linux
rm -rf ~/.local/opt/tomoe-linux-x86_64 ~/.local/bin/tomoe ~/.local/bin/tomoe-gui
```

To remove settings, models and **all saved sessions** too, run this on either
system:

```sh
rm -rf ~/.config/tomoe ~/.local/share/tomoe
```

On a Mac, also remove Tomoe from the lists in System Settings → Privacy &
Security.
