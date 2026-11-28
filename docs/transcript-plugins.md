# Transcript plug-ins: send a meeting to another service

Tomoe keeps your meetings on your computer. A transcript plug-in sends a
meeting's transcript to another service when you ask it to. Tomoe ships one,
**tomoe-mark**, which sends meetings to Mark (Optimizely Opal); anyone can write
more (see [For developers](#for-developers)).

## 1. What it does, and what leaves your computer

- **Nothing is sent until you set a plug-in up** in `config.toml`. There are
  none by default.
- **A plug-in you set up sends a meeting only when you ask.** Use `tomoe session
  publish`, or the Export dialog's **Send to** button. It sends every meeting by
  itself only if you turn on `auto = true`.
- **What is sent:**
  - the meeting's title, start time, length, meeting app and language;
  - the calendar invitees' names, if Tomoe ([calendar](calendar.md)) or a
    companion app matched the meeting to a calendar event;
  - every transcribed line, with its speaker and times, as data and as WebVTT.
- **What is not sent:** the audio, the voice profiles, or any other meeting.
- **What tomoe-mark sends to Mark:** the title, start time, language and the
  WebVTT. Mark keeps it as a transcript that only you can read until you share it
  there. Mark then writes notes and action items for it, and sends the action
  items to you.

## 2. Installing tomoe-mark

**It may already be there.** Tomoe.app ships it as
`Tomoe.app/Contents/MacOS/plugins/tomoe-mark`, and the Linux tarball ships it as
`tomoe-linux-x86_64/plugins/tomoe-mark`. Tomoe finds it there by itself.

**Otherwise, download it from the GitHub Release:**
1. Get `tomoe-mark-linux-x86_64` or `tomoe-mark-macos-arm64`, and check it
   against `SHA256SUMS`.
2. Put it in a `plugins` folder beside the `tomoe` executable, named
   `tomoe-mark`, or anywhere on your `PATH` as `tomoe-mark`.
3. Make it executable:

```bash
sha256sum -c --ignore-missing SHA256SUMS            # macOS: shasum -a 256 -c --ignore-missing SHA256SUMS
install -m 755 tomoe-mark-linux-x86_64 ~/.local/bin/tomoe-mark
tomoe-mark --version
```

On macOS the binary is signed ad hoc, not notarized. If a download is blocked,
clear its quarantine flag: `xattr -d com.apple.quarantine ~/.local/bin/tomoe-mark`.

It is one self-contained executable: there is no Python to install. Linux needs
glibc 2.35 or newer (Ubuntu 22.04+); macOS needs Apple silicon.

## 3. Signing in to Mark

Sign in once with your browser:

```bash
tomoe-mark login
```

- **Where the session is kept:** the Opal SDK keeps it in its private
  credentials file, `~/.config/opal-agent-sdk/credentials.json`, under the
  profile `tomoe`.
- **How long it lasts:** it is refreshed without a browser as long as you send
  something at least once every 30 days, for up to 90 days.
- **A push never opens a browser.** If the session has ended, the push fails
  and says to run `tomoe-mark login` again. `tomoe-mark logout` signs out.

To use a Personal Access Token instead (Opal: Settings > Developer > Personal
Access Tokens), either:
- set `OPAL_PAT` in the environment Tomoe runs in, or
- save the token in a file only you can read (`chmod 600`) and point
  `pat_file` at it (below).

## 4. Setting it up in Tomoe

Add these lines to `~/.config/tomoe/config.toml`:

```toml
[output]
your_name = "Robin Vale"        # your own lines show this instead of "You"

[[publish]]
name = "mark"                   # runs tomoe-mark; Tomoe finds it by itself
auto = false                    # true: send every meeting once it is saved
```

There is no `your_name` field in the app's Settings yet (a follow-up). Set it
in `config.toml`.

`[[publish]]` takes these keys:

| Key | Meaning |
|---|---|
| `name` | The plug-in's name. Tomoe runs `tomoe-<name>` from the `plugins` folder beside itself, from beside itself, or from `PATH`. |
| `command` | Only when the plug-in is somewhere else: `command = ["/path/to/tomoe-mark"]`. |
| `auto` | `false` (the default) sends only when you ask. |
| `timeout_seconds` | The longest one push may take (default 120). |
| `settings` | The plug-in's own settings (below). `${VAR}` and `$(command)` in them are expanded when they are handed to the plug-in, nested tables included, so a secret can stay out of the file; the expanded values are never kept in Tomoe's loaded settings or written back. If one fails, that publisher is left out (the log and `tomoe status` name the setting) and the others still work. `--dry-run` shows them as written, never what they expand to (it says so; the request the plug-in really gets carries the expanded values). |

tomoe-mark's `settings`:

| Setting | Default | Meaning |
|---|---|---|
| `profile` | `tomoe` | The browser sign-in to use (`tomoe-mark login --profile ...`). |
| `pat_file` | none | A file holding a PAT, readable by you only. `OPAL_PAT` wins over it. |
| `base_url` | production | The Opal API gateway, for another install. |
| `issuer` | derived | The sign-in issuer, when it can't be derived from `base_url`. |
| `replace` | `true` | What happens to the earlier copy in Mark when you send a changed meeting again (see 6). |

For example: `settings = { pat_file = "~/.config/tomoe/mark-pat", replace = false }`.

## 5. Sending a meeting

Look first, then send:

```bash
tomoe session list
tomoe session publish <session-id> --dry-run | tomoe-mark --dry-run   # what would be uploaded; nothing is sent
tomoe session publish <session-id>
```

- `--dry-run` on `tomoe session publish` prints the exact request the plug-in
  would get.
- `tomoe-mark --dry-run` prints what it would upload: title, start, key and
  WebVTT. Neither signs in or uses the network.
- **Other ways to pick sessions:**
  - `tomoe session publish --since 2026-11-01` sends every meeting since that
    day.
  - `--to mark` picks the plug-in when you have set up several.
- **Auto mode:** with `auto = true`, the app and the daemon send each meeting
  once, after its final save, when speakers are identified. This happens in the
  background and never delays saving. A failure is logged, and the meeting stays
  saved either way. Auto mode never sends a meeting again: not after you rename
  it, name its speakers or re-transcribe it. Sending it again is up to you (6).
- **In the app:** a session's **Export** dialog has a **Send to mark** button.
  Once the meeting has been sent, it reads **Resend** (hover to see when, and
  whether the meeting changed since).
  - Unchanged, it just says the copy is up to date.
  - Changed, it first says what replacing does, and sends only when you press
    **Replace**.

  The result shows under the button.

## 6. Sending again

A meeting goes to each plug-in once. Sending it again without `--replace`
depends on whether it changed:
- **Unchanged:** Tomoe answers that it's up to date, and sends nothing.
- **Changed since** (after a rename, naming speakers or a re-transcribe): Tomoe
  refuses. It says when the meeting was sent and what replacing would do: Mark
  drops the copy sent before, with any shares on it, and redoes its notes and
  action items.

To send the changed meeting anyway, ask for it:

```bash
tomoe session publish <session-id> --replace
```

Tomoe remembers each push: the copy's id is kept in
`~/.local/state/tomoe/published/<session-id>/mark.json`. Sending again hands it
back to tomoe-mark, which then does one of these:

- **Unchanged meeting:** Mark returns the copy it already has ("already up to
  date").
- **Changed meeting** (renamed, re-transcribed, speakers named): the new version
  is uploaded first, then the earlier copy is deleted, so Mark holds one copy per
  meeting. Shares you made in Mark on the earlier copy don't carry over, and Mark
  writes its notes again and sends you their action items again. Set
  `replace = false` to keep the earlier copy instead.
- **Deleted in Mark:** it is uploaded again.
- **Taking it back:** `tomoe session publish <session-id> --remove` deletes the
  copy from Mark and forgets the receipt. Add `--from mark` to pick one plug-in.

The receipts are kept apart from your sessions: they are local bookkeeping, not
part of the meeting. If one is lost, a changed meeting sent again becomes a
second copy in Mark.

## 7. Exporting WebVTT

Tomoe exports any session as WebVTT, with or without a plug-in:

```bash
tomoe session export <session-id> --format vtt -o meeting.vtt   # or markdown, text, srt
```

In the app, use **Export > WebVTT (.vtt)**. The file looks like this:

```
WEBVTT

NOTE
Title: Planning sync
Start: 2026-11-13T09:30:00-05:00

00:00:00.500 --> 00:00:01.750
<v Robin Vale>Shall we start?</v>
```

- Each line of the transcript is one cue, with its speaker in a `<v>` voice tag,
  as Teams writes its transcripts. `[output] your_name` names your own lines.
- `&`, `<` and `>` in names and text are written as `&amp;`, `&lt;` and `&gt;`.
- A line's own line breaks are kept.

This is also exactly what plug-ins receive.

## 8. Troubleshooting

When something goes wrong:
- `tomoe session publish` prints one line per plug-in (`mark: not sent: …`).
- The app shows the same line in the Export dialog.
- Everything the plug-in writes to its error output goes to Tomoe's log,
  prefixed `publish mark:`. That log is the output of `tomoe` or `tomoe-gui`, so
  start it from a terminal to watch it.

| Message | What to do |
|---|---|
| `tomoe-mark isn't installed: looked in …` | Install it (2) or set `command`. |
| `not signed in to Mark: run tomoe-mark login` | Run `tomoe-mark login`, or set `OPAL_PAT` / `pat_file`. |
| `Mark refused the sign-in` | Sign in again; check the PAT hasn't expired. |
| `pat_file … can be read by other users` | `chmod 600` the file. |
| `nothing was said in this session` | The meeting has no transcribed lines; nothing to send. |
| `already sent on … (id …), and it has changed since` | Add `--replace` to send it again (6). |
| `no answer within 2m0s` | Mark or the network is slow: raise `timeout_seconds` and send it again. A failed push keeps no receipt, so no `--replace` is needed, and the upload key stops a duplicate. |
| `Tomoe sent no WebVTT … update Tomoe` | Your tomoe-mark is newer than your Tomoe. |
| `Mark couldn't read the transcript (line N)` | Run `tomoe session export <id> --format vtt` and look at that line; please report it. |

To see exactly what would be sent, run `tomoe session publish <id> --dry-run`.
To check what was sent, read the receipt in `~/.local/state/tomoe/published/`.

---

## For developers

### The protocol (version 1)

For each push, Tomoe runs the plug-in with no arguments and exchanges one JSON
object each way:

- **Tomoe to the plug-in:** the request, on standard input. It is followed by
  end of file.
- **The plug-in to Tomoe:** the response, on standard output. The plug-in then
  exits.
- **Standard error:** goes to Tomoe's log (the first 64 KiB).

Standard output is the response alone. Never print a token or a transcript to
standard error. The child inherits Tomoe's environment; a GUI started from the
desktop may not have your shell's variables.

```json
{
  "version": 1,
  "action": "publish",
  "publisher": "mark",
  "settings": { "profile": "tomoe" },
  "previous": { "id": "tr-41", "revision": "…", "publisher": "mark",
                "session_id": "…", "published_at": "2026-11-13T15:02:11Z" },
  "transcript": {
    "session_id": "0b9f6c1e-…",
    "title": "Planning sync",
    "started_at": "2026-11-13T09:30:00.48291-05:00",
    "ended_at": "2026-11-13T10:00:02-05:00",
    "duration_seconds": 1802.4,
    "platform": "Teams",
    "language": "en",
    "calendar_title": "Planning sync",
    "teams_title": "Planning sync",
    "attendees": [ { "name": "Kai Moreno" } ],
    "segments": [
      { "start_ms": 500, "end_ms": 1750, "speaker": "Robin Vale", "you": true, "text": "Shall we start?" },
      { "start_ms": 2000, "end_ms": 4200, "speaker": "Kai Moreno", "text": "Yes.", "language": "bn" }
    ],
    "formats": { "vtt": "WEBVTT\n\nNOTE\nTitle: Planning sync\n…" }
  }
}
```

**Top-level fields**
- `action` is `publish` or `unpublish`. An unpublish has no `transcript`, and
  its `previous` is always set.
- `previous` is the receipt from the last push of this session to this
  plug-in. It is absent on a first publish.
- Times are RFC 3339, with fractions of up to nine digits.
- Fields left out are unset; they are never `null`. Ignore fields you don't
  know: later versions add fields without changing `version`.

**`transcript`**
- `title` is the name Tomoe shows: your own title, else the calendar event's
  (Tomoe's own match first, then a companion app's), else the window's or a
  default. See [calendar](calendar.md#6-how-a-meeting-is-matched).
- `calendar_title` and `attendees` come from the event Tomoe matched the
  meeting to, when it did; otherwise from a companion app's match.
- `segments`:
  - come in time order, with lines with no text left out;
  - `start_ms` and `end_ms` count from `started_at`;
  - `speaker` is the name shown (`your_name`, or `You`, for your own lines;
    `Person N` until named);
  - `you` marks your own lines;
  - a segment's `language` appears only when it differs from the meeting's.
- `formats.vtt` is the WebVTT export of section 7.

**The response**

```json
{"version": 1, "receipt": {"id": "tr-42", "url": "https://…", "revision": "…", "message": "replaced the earlier copy"}}
{"version": 1, "error": "not signed in: run tomoe-mark login"}
```

- For a publish, `receipt.id` is required. `url` is how to open the copy.
  `revision` is your own note, which comes back in `previous`. `message` is one
  line for the user.
- An unpublish answers `{"version": 1}`.
- To fail, print an `error` and exit non-zero.

Tomoe treats any of these as a failure:
- a non-zero exit (the error shown is `error`, else the last line of standard
  error);
- an `error` field;
- an answer that isn't exactly one JSON object;
- another `version`;
- a publish answer without `receipt.id`;
- an answer over 1 MiB;
- no answer within `timeout_seconds` (or the push was cancelled). Tomoe
  then sends SIGTERM to the plug-in and everything it started, and SIGKILL
  5 seconds later. A plug-in may trap SIGTERM to cancel remote work it
  started: an agent run on a service such as Opal keeps going, and
  spending tokens, after its client disconnects.

### A plug-in in any language

Name the executable `tomoe-<name>` and put it on `PATH` (or set `command`). This
one keeps a copy of each meeting's WebVTT in a folder:

```python
#!/usr/bin/env python3
import json, os, sys

req = json.load(sys.stdin)
folder = os.path.expanduser((req.get("settings") or {}).get("folder", "~/meeting-copies"))
os.makedirs(folder, exist_ok=True)
if req["action"] == "unpublish":
    os.remove(req["previous"]["id"])
    print(json.dumps({"version": 1}))
    sys.exit(0)
t = req["transcript"]
path = os.path.join(folder, t["session_id"] + ".vtt")
with open(path, "w") as f:
    f.write(t["formats"]["vtt"])
print(json.dumps({"version": 1, "receipt": {"id": path, "message": "saved " + path}}))
```

To test with a real request, pipe one in:
`tomoe session publish <id> --dry-run | ./tomoe-copies`.

### Publishers in Go

A program that embeds Tomoe can:
- implement `publish.Publisher` (and, to support `unpublish`,
  `publish.Unpublisher`) from `github.com/sosuke-ai/tomoe-pc/publish`;
- register it from an `init` function with `publish.Register("wiki", ...)`.

The user then picks it with `kind = "wiki"`. A standalone Go plug-in can decode
`publish.Request` and encode `publish.Response` with the same package.

### Building tomoe-mark from source

The plug-in is Python (`plugins/mark`) on the Opal agent SDK, `opal-agent-sdk`
0.14.0 from PyPI. It is shipped as one PyInstaller executable, so users never
need Python. The venv below is for development and building only:

```bash
make plugin-mark-venv     # plugins/mark/.venv from requirements-build.lock: PyPI only, hashes checked
make test-plugins         # the plug-in's tests
make plugin-mark          # the tests, then plugins/mark/dist/tomoe-mark, then a smoke test
make plugin-mark PLUGIN_VERSION=1.2.0   # the version `tomoe-mark --version` reports
```

- **Pinned inputs:** `plugins/mark/requirements-build.lock` pins every package,
  for Linux and macOS, with hashes. Regenerate it with the command at the top of
  `requirements-build.in`.
- **Tests:** they never reach Opal. They drive the real SDK against a fake Mark
  (`httpx.MockTransport`). If `OPAL_CONTRACT_FIXTURES` names the SDK's
  `contract-fixtures` folder, they also replay its recorded import answer.
- **CI:** `.github/workflows/plugins.yml` builds the binaries on ubuntu-22.04
  and macos-15. It runs the tests and the smoke test, and uploads the artifacts
  `tomoe-mark-linux-x86_64` and `tomoe-mark-macos-arm64`. The release workflow
  calls it and attaches them to the release.

### Later: the Go SDK

The Opal Go SDK (pending in opal-app) also has `client.transcripts`. A Go
tomoe-mark can replace the Python one in either of these ways, both behind the
same protocol, receipts and `[[publish]] name = "mark"`:
- as an executable of the same name;
- registered in-process with `publish.Register`.

The Go SDK has no browser sign-in, so until it does, a Go version would sign in
with a PAT only.
