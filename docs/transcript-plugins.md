# Transcript plug-ins

Tomoe keeps everything on your computer. A transcript plug-in (a *publisher*)
sends a meeting's transcript to another service: a meeting-notes app, a wiki, a
CRM. Two rules hold:

- Nothing is sent unless you add a publisher to `config.toml`. There are none
  by default.
- A publisher you add sends a meeting only when you ask (`tomoe session
  publish`, or the Export dialog's **Send to** button). It sends every meeting
  by itself only if you set `auto = true` on it.

Tomoe ships one sample, [`plugins/mark`](../plugins/mark/README.md), which sends
meetings to Mark (Optimizely Opal).

## Setting one up

Add a `[[publish]]` entry to `~/.config/tomoe/config.toml` for each publisher:

```toml
[[publish]]
name = "mark"                                    # how you name it: --to mark
command = ["/home/me/.venvs/tomoe-mark/bin/tomoe-mark"]
auto = false                                     # true: send each meeting once it is saved
timeout_seconds = 120                            # the longest one push may take
settings = { you_name = "Robin Vale" }           # the publisher's own settings
```

| Key | Meaning |
|---|---|
| `name` | Letters, digits, `-` and `_`. |
| `command` | The executable, then its arguments. A leading `~/` is your home folder. |
| `auto` | `false` (the default) sends only when you ask. |
| `timeout_seconds` | Default 120. Past it, Tomoe kills the publisher and everything it started. |
| `settings` | Passed to the publisher as written. Keep secrets out of them: point to a file or an environment variable instead. |
| `kind` | Leave it out for a `command`. It names a publisher a program embedding Tomoe registered in Go (see below). |

## Sending

```
tomoe session publish <id>...             # to the one publisher set up
tomoe session publish <id> --to mark      # to the one named, when several are set up
tomoe session publish --since 2026-11-01  # every meeting since that day
tomoe session publish <id> --dry-run      # print exactly what the publisher would get; send nothing
tomoe session unpublish <id> [--from mark]  # delete what was sent
```

In the app, the session's **Export** dialog has a **Send to <name>** button for
each publisher.

With `auto = true`, the app and the daemon send each meeting after its final
save, once speakers are identified. This runs in the background, so a slow or
failing service never holds up the next meeting, and the meeting stays saved
however the push goes. Failures go to Tomoe's log.

An auto-push happens before you name speakers or rename the meeting. Send it
again afterwards to update the copy.

### Receipts: sending again updates

After each successful push, Tomoe keeps the publisher's *receipt* at
`~/.local/state/tomoe/published/<session-id>/<name>.json` (`$XDG_STATE_HOME`).
The receipt is readable by you only. It names what the service now holds.

The next push of that session gives the receipt back to the publisher, so it
updates or replaces its copy instead of adding a second one. Unpublishing
deletes the copy, then the receipt.

Receipts are kept outside the session folder on purpose: they are local
bookkeeping, not part of the meeting. If a receipt is lost, the next push can't
find the earlier copy. A publisher may then make a second copy (Mark's doesn't
if the meeting is unchanged).

## The protocol (version 1)

For each push, Tomoe runs `command` with no extra arguments. It then exchanges
one JSON object each way:

- **Tomoe to the publisher:** the request, on standard input. It is followed by
  end of file.
- **The publisher to Tomoe:** the response, on standard output. The publisher
  then exits.
- **Standard error:** goes to Tomoe's log, one line at a time, prefixed
  `publish <name>:`.

Standard output is the response alone. Print logs to standard error, and never
print a token or a transcript there.

The child inherits Tomoe's environment. A GUI started from the desktop may not
have your shell's variables.

### Request

```json
{
  "version": 1,
  "action": "publish",
  "publisher": "mark",
  "settings": { "you_name": "Robin Vale" },
  "previous": { "id": "tr-41", "url": "", "revision": "…", "publisher": "mark",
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
      { "start_ms": 500, "end_ms": 1750, "speaker": "You", "you": true, "text": "Shall we start?" },
      { "start_ms": 2000, "end_ms": 4200, "speaker": "Kai Moreno", "text": "Yes.", "language": "bn" }
    ]
  }
}
```

**Top-level fields**
- `action` is `publish` or `unpublish`. An unpublish has no `transcript`, and
  its `previous` is always set.
- `previous` is the receipt from the last push of this session to this
  publisher. It is absent on a first publish.
- Times are RFC 3339. Fractions run to at most nine digits, with trailing
  zeros trimmed.
- Fields left out are unset; they are never `null`. Ignore fields you don't
  know: later versions add fields without changing `version`.

**`transcript`**
- `session_id` is Tomoe's id for the meeting. It never changes, which makes it
  a good idempotency key.
- `title` is the meeting's name as Tomoe shows it: your own title, else the
  calendar event's subject, else the meeting window's or a default.
- `calendar_title` and `teams_title` are what a companion app matched the
  meeting to, when there is anything.
- `attendees` are the calendar event's invitees, when known. They are not
  necessarily the people who spoke.

**`segments`**
- Segments come in time order. Lines with no text are left out.
- `start_ms` and `end_ms` count from `started_at`.
- `speaker` is the name shown. Until you name them, people show as `You` and
  `Person N`.
- `you` marks your own microphone's lines.
- A segment's `language` appears only when it differs from the meeting's.

### Response

```json
{"version": 1, "receipt": {"id": "tr-42", "url": "https://…", "revision": "…", "message": "replaced the earlier copy"}}
{"version": 1, "error": "not signed in: run tomoe-mark login"}
```

- For a publish, `receipt.id` is required. `url` is how to open the copy.
  `revision` is your own note (a content hash, an idempotency key), and you get
  it back in `previous`. `message` is one line shown to the user.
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
- no answer within `timeout_seconds`.

Only the first 64 KiB of standard error is logged.

### A plug-in in a few lines

This one keeps a WebVTT copy of each meeting in a local folder. For brevity it
doesn't escape `& < >` or join multi-line text; `plugins/mark` does both.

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
ts = lambda ms: "%02d:%02d:%02d.%03d" % (ms // 3600000, ms // 60000 % 60, ms // 1000 % 60, ms % 1000)
with open(path, "w") as f:
    f.write("WEBVTT\n\n")
    for s in t["segments"]:
        f.write(f"{ts(s['start_ms'])} --> {ts(s['end_ms'])}\n<v {s['speaker']}>{s['text']}\n\n")
print(json.dumps({"version": 1, "receipt": {"id": path, "message": "saved " + path}}))
```

Use `tomoe session publish <id> --dry-run` to get a real request to test with.
Then run `tomoe session publish <id> --dry-run | ./my-plugin`.

## Publishers in Go

A program that embeds Tomoe can implement `publish.Publisher` (and, to support
`unpublish`, `publish.Unpublisher`). It registers a factory under a kind with
`publish.Register("wiki", ...)` from an `init` function, and the user picks it
with `kind = "wiki"`. The package `github.com/sosuke-ai/tomoe-pc/publish` holds
the interface and the value types. A standalone Go executable can decode
`publish.Request` and encode `publish.Response` with the same package.
