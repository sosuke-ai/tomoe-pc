# Calendar: name your meetings after their calendar events

Tomoe can match each meeting it records to the event on your calendar it
belongs to. The meeting then goes by the event's title in the session list,
the transcript view, exports and anything you send with a transcript
plug-in, and the session list shows a 📅 chip with the organizer and the
people invited. `tomoe calendar` shows a day's events and which recording
went with each.

There are two ways to give Tomoe your calendar:

- **An ICS feed**: the "secret address in iCal format" Google Calendar,
  Outlook.com, Fastmail and most others offer. Tomoe reads it directly.
- **A calendar plug-in**: a small program you run that Tomoe asks for one
  day's events at a time. This is for work calendars whose IT department
  won't approve an OAuth app or publish an ICS feed. You can use whatever
  access you already have, such as a script, a CLI your company provides, or
  an agent. Tomoe doesn't need to sign in anywhere, and nobody has to approve
  anything.

Both can be used at once; their events are pooled.

## 1. What stays on your computer

- **Nothing is fetched until you turn it on.** Calendar matching is off by
  default.
- **Events are kept locally and privately.** A plug-in's answer for each day
  is cached in `~/.local/state/tomoe/calendar/days/<plug-in>/<date>.json`, and
  each meeting's match in `~/.local/state/tomoe/calendar/<session-id>.json`.
  These files are readable by you only (0600, in folders that are 0700). They
  hold event titles, times, join links and attendees' names and addresses.
  They are never written into the sessions folder or into `session.json`.
- **Tomoe sends this nowhere.** The one exception is when you send a meeting
  with a [transcript plug-in](transcript-plugins.md). The transcript then
  carries the matched event's title and the invited people's names.
- **Only a week of calendar is kept.** Plug-ins' days older than
  `keep_days` (default 7) are removed every day: when the app or `tomoe
  start` starts, at each midnight while they run, and after `tomoe
  calendar`. Today minus 7 days is kept and anything older goes, including
  days of plug-ins you have since removed from the config. An older day
  that a re-transcription or `tomoe calendar --date` asks for is used for
  that run and never written down.
- **A meeting's match lasts as long as the meeting.** It holds only the one
  event the meeting was matched to, so the recording keeps its name after
  that day leaves the cache. Deleting the meeting deletes its match.
- **Deleting the cache is always safe.** You can delete the whole
  `~/.local/state/tomoe/calendar` folder at any time. Days are asked for
  again when needed, and meetings are matched again when re-transcribed or
  shown by `tomoe calendar`.
- **A plug-in runs as you.** It has your privileges, the same as any program
  you start. Only set up plug-ins you trust, as you would a shell script.

## 2. Turning it on

In `~/.config/tomoe/config.toml`:

```toml
[calendar]
enabled = true
keep_days = 7        # past days of plug-ins' answers to keep (1-365); see section 1
```

Then add at least one source (sections 3 and 4). Restart Tomoe (the app or
`tomoe start`) after changing the calendar settings.

## 3. An ICS feed

```toml
[[calendar.ical]]
name = "Personal"
url = "https://calendar.google.com/calendar/ical/.../basic.ics"
```

The URL is effectively a password for your calendar, so keep it out of the
file if you like:

```toml
url = "$(pass show calendar/personal-ics)"   # the output of a command
url = "${PERSONAL_ICS_URL}"                  # an environment variable
```

Add one `[[calendar.ical]]` block per feed. Tomoe reads the feed when a
meeting is saved.

## 4. A calendar plug-in

```toml
[[calendar.plugin]]
name = "work"
```

That's all a plug-in needs. Tomoe looks for an executable called
`tomoe-calendar-work`, first in a `plugins` folder beside the `tomoe`
executable, then beside it, then on your `PATH`. To run something else, name
it:

```toml
[[calendar.plugin]]
name = "work"                                  # letters, digits, - and _ (see below)
command = "~/bin/my-calendar-script"           # a name on PATH, or a path
timeout_seconds = 180                          # default 120; agent-backed plug-ins can be slow
settings = { account = "me@example.com", token = "$(pass show work/calendar)" }
refetch_on_miss = true                         # the default; see below
```

- **`name`** is 1 to 64 letters, digits, `-` and `_`, starting with a letter
  or digit, and different for each plug-in. It names the plug-in's cache
  folder and its log lines. An entry with any other name is left out, and
  the log says why.
- **`settings`** are passed to the plug-in, nested tables and arrays
  included. `${VAR}` and `$(command)` in them are expanded at the moment
  they are handed to the plug-in, so secrets can stay out of the file. The
  expanded values are never kept in Tomoe's loaded settings or written back
  to `config.toml`.
- **A fetched value is never shown.** The app's settings page, `tomoe
  config`, `tomoe status`, `--dry-run` and the log show `${VAR}` and
  `$(command)` as written. An error about an ICS feed or the resolver
  leaves its URL out.
- **If a `$(command)` fails** (or takes over 10 seconds), Tomoe still
  starts. That plug-in is left out until the next start, and the log and
  `tomoe status` name the setting that failed. The same goes for an ICS
  feed's `url`.

**When Tomoe asks a plug-in:**

- **Once a day.** When the app or `tomoe start` starts, and at each new
  local day while it runs, Tomoe asks for today unless today is already
  cached. If the app and the daemon both run, only one of them asks.
- **When a meeting is saved and its day isn't cached.** This covers a
  recording from a day the machine was off, or one re-matched later.
- **Once more when a meeting matches nothing.** If the day was fetched
  before the meeting started, the event may have been added since, so Tomoe
  asks for the day again. It does this at most once an hour per plug-in.
  `refetch_on_miss = false` turns it off.
- **When you ask:** `tomoe calendar --refresh`.

A plug-in that fails, hangs past its timeout or answers wrongly never stops
a meeting from being saved. The meeting is simply left without an event.
What it said on standard error goes to Tomoe's log, and the day is asked
for again on the next occasion listed above. Tomoe never retries in a loop.
At the timeout, Tomoe sends SIGTERM to the plug-in and everything it
started, and SIGKILL 5 seconds later.

`tomoe status` shows each source, with what each plug-in said about today.

## 5. Seeing a day: `tomoe calendar`

```
$ tomoe calendar
Saturday 28 November 2026 (America/Toronto)

work (plug-in, asked 2026-11-28 08:59)
  all day       Out of office
  10:00-10:30   Analytical engines review · Teams · 2 invited
                recorded: 10:01, 25 min  "Analytical engines review"  (3f2a9c1e)
  12:00-13:00   Lunch talk · cancelled

Personal (ICS feed)
  no events

Recordings not matched to an event
  15:00, 4 min  "Session 2026-11-28 15:00"  (b07c1d22)
```

- `--date 2026-11-27` shows another day.
- `--refresh` asks the plug-ins for the day again and re-matches that day's
  recordings. Without it, a recording's existing match is kept, and
  recordings that have none are tried again.

## 6. How a meeting is matched

Matching runs when a recording is saved, so Tomoe knows when it started
and ended. It looks for the **candidates**: the events from all your
sources that could be the meeting you recorded. An event is a candidate
when all of these hold:

- **It looks like a meeting.** It has a join link, a meeting app, or at
  least two people. Entries nobody joins don't count: a subscribed
  calendar's pool schedule, a focus block, a reminder. They stay in
  `tomoe calendar`'s list, but they never match and never get in a
  meeting's way.
- **It isn't cancelled or all-day, and you didn't decline it.**
- **The recording overlaps enough of it.** The overlap must cover at least
  half the event, or at least half the recording. So a recording that ran
  a few minutes into the next meeting isn't that meeting. A recording you
  start by hand mid-meeting still is.

The same event seen in two sources (same id, or same title and start)
counts once.

- **One candidate:** it is the meeting. This is the common case and needs
  no settings.
- **No candidate:** the meeting is left without an event.
- **Several:** each is scored out of 100, and the top one wins only if it
  scores at least `match_score_threshold` (default 40) *and* leads the next
  by at least 10 points. Otherwise, if `[calendar.jev]` is on, Jev compares
  the transcript's topic with the events and the rule is applied again.
  Without Jev there is no match: Tomoe never guesses between overlapping
  events.

**The meeting window can name the meeting.** When Tomoe started a
recording itself, it notes the meeting window's title. An example is
"RAG Sync | Microsoft Teams", which Tomoe reads as "RAG Sync". If that
title is much like an event's, or holds the event's join link, the event
is a candidate even when the recording overlaps it only a little. Such
events then come first: when the window names one event, that event is
the match. This is how two Teams meetings that both start at 09:00 are
told apart. A title that names no meeting in particular ("Meeting |
Microsoft Teams") counts for nothing.

| Signal | Points |
|---|---|
| Start time: within 2 minutes of the event's start, falling off to 0 at `match_start_window_minutes` (default 15) | up to 30 |
| The meeting window's title is much like the event's (shared words, ignoring case, punctuation, emoji and words like "meeting" or "Teams") | up to 30 |
| How much of the event the recording covers | up to 20 |
| The meeting's join link appears in the meeting window's title | 20 |
| The meeting app Tomoe detected (Teams, Meet, Zoom, ...) is the event's platform or appears in its join link | 10 |
| Topic adjudication by Jev, if `[calendar.jev]` is on | up to 40 |

**Declined events** never match on time alone. They can still match when
the meeting window's title holds their join link. Plug-ins say how you
answered each invite (`my_response`). For ICS feeds, list your own
addresses so Tomoe can find you among the attendees:

```toml
[calendar]
enabled = true
my_emails = ["me@example.com", "me@work.example.com"]
```

The app's and the daemon's logs say why a recording matched
(`calendar: session … is "…" (work; only event at that time, score 30)`),
and the cached match keeps the reason as `match_reason`.

**Names read from the meeting window** (macOS) are snapped to the spelling
of the people invited to the matched event, as they are for a companion
app's `calendar.json` (`[meeting] snap_reads_to_invitees`).

**Which title a meeting goes by:** the first one known from this list.

1. A title you gave it.
2. The event Tomoe matched it to.
3. The event a companion app (Musubi) matched it to (its `calendar.json`).
4. The name the companion app gave it (its `title.json`).
5. The meeting window's title, or the default ("Teams Meeting 2026-11-28 10:01").

Renaming a meeting in the app always wins, and its event chip stays.

## 7. Troubleshooting

- **No 📅 chip.** Run `tomoe calendar --date <that day>`. It shows whether
  the event was there and whether the recording matched. If the event is
  there but unmatched, either another meeting overlapped it, or the
  recording covered too little of it (section 6). Rename the meeting, or
  turn on `[calendar.jev]` to decide by topic. A plug-in should send
  `platform`, `meeting_url` or the attendees, or its events won't look
  like meetings.
- **"tomoe-calendar-work isn't installed".** Put the executable where Tomoe
  looks (section 4), make it executable (`chmod +x`), or set `command`.
- **A plug-in's errors.** They are in the app's or the daemon's output, on
  lines starting with `calendar <name>:`. A plug-in left out because a
  `$(command)` in its settings failed is named in `tomoe status`.
- **Changed calendar settings did nothing.** Restart the app or the daemon.
  To make a plug-in answer again for a day it has already answered, run
  `tomoe calendar --refresh --date <day>`.

## For developers

### The protocol (version 1)

A calendar plug-in is an executable. For each request Tomoe:

1. runs it with no arguments, in its own process group;
2. writes one JSON request to its standard input and closes it;
3. reads one JSON answer from its standard output;
4. logs what it writes to standard error (up to 64 KiB), prefixed
   `calendar <name>:`;
5. treats a non-zero exit as a failure. The answer's `error`, or else the
   last line of standard error, says why.

If the plug-in hasn't answered within `timeout_seconds` (default 120), Tomoe
sends SIGTERM to its process group, waits 5 seconds, then sends SIGKILL.
A plug-in may trap SIGTERM to cancel remote work it started. This matters
for agent-backed plug-ins: an agent run on a service such as Opal keeps
going, and spending tokens, after its client disconnects. Better still, it
should finish or cancel that work a few seconds before the deadline, which
the request states, and answer with an `error`.

**Request:**

```json
{
  "version": 1,
  "action": "events",
  "source": "work",
  "settings": { "account": "me@example.com" },
  "date": "2026-11-28",
  "time_zone": "America/Toronto",
  "from": "2026-11-28T00:00:00-05:00",
  "to": "2026-11-29T00:00:00-05:00",
  "timeout_seconds": 120
}
```

- `source` is the entry's `name`; `settings` are its settings, expanded,
  nested tables and arrays included.
- `date` is the local calendar day asked for. `from` and `to` are its bounds
  in the machine's zone (`to` exclusive). `time_zone` is the IANA zone, or
  `""` when unknown.
- `timeout_seconds` is the deadline Tomoe enforces for this run (the
  entry's `timeout_seconds`).
- Ignore fields you don't know: later versions may add some.

**Answer:**

```json
{
  "version": 1,
  "events": [
    {
      "event_id": "AAMkAG...",
      "title": "Weekly sync",
      "start_time": "2026-11-28T10:00:00-05:00",
      "end_time": "2026-11-28T10:30:00-05:00",
      "all_day": false,
      "status": "confirmed",
      "my_response": "accepted",
      "meeting_url": "https://teams.microsoft.com/l/meetup-join/...",
      "platform": "Teams",
      "organizer": { "name": "Ada Lovelace", "email": "ada@example.com" },
      "participants": [
        { "name": "Ada Lovelace", "email": "ada@example.com", "response_status": "accepted", "is_organizer": true },
        { "name": "Alan Turing", "email": "alan@example.com", "response_status": "tentative" }
      ],
      "participant_count": 2
    }
  ]
}
```

or, on failure (exit non-zero):

```json
{ "version": 1, "error": "not signed in: run my-calendar login" }
```

Field rules:

- **Required per event:** `title`, `start_time` and `end_time`, as RFC 3339
  times with an offset or `Z`. Everything else is optional.
- `event_id` is the source's own stable id for the event.
- `status` is `confirmed`, `tentative`, `cancelled` or `""`. Cancelled
  events are kept but never matched.
- `all_day` events are kept but never matched.
- `my_response` is the calendar owner's own answer to the invite:
  `accepted`, `declined`, `tentative`, `needsAction` or `""` (unknown, or
  they organised it). A declined event never matches on time alone; it can
  still match on stronger evidence (its join URL).
- `response_status` per participant is `accepted`, `declined`, `tentative`,
  `needsAction` or `""`.
- `participant_count` is authoritative when the list is cut short. When it
  is missing, the list's length is used.
- `platform` is `Teams`, `Meet`, `Zoom`, `Webex`, `Slack` or `""`.
- An event is only ever matched if it looks like a meeting: it has a
  `meeting_url`, a `platform`, or a `participant_count` (or participants
  list) of at least 2. Send other entries too (they are shown), but they
  never match.
- The field names are exactly the JSON tags of the public Go types
  `calendar.Event` and `calendar.Participant`
  (`github.com/sosuke-ai/tomoe-pc/calendar`).
- An empty `events` array is a valid answer ("nothing that day") and is
  cached like any other. An answer without `events` is an error.
- **A plug-in that couldn't read the calendar must say so.** This covers
  no access, being signed out, or the service being down. It must answer
  with `error` and exit non-zero, never with an empty `events` array. An
  error is asked again on the next occasion; an empty day is cached and
  isn't.

Limits Tomoe enforces (stay well inside them):

| Limit | |
|---|---|
| Standard output | 4 MiB; a bigger answer is refused whole |
| Events | 500 per day; extra ones are dropped |
| Participants | 500 per event; extra ones are dropped and `participant_count` keeps the true number |
| Event times | An event starting more than a day outside [`from`, `to`) is dropped; so is one without a title or times, or ending before it starts |
| Standard error | 64 KiB logged |

An event that doesn't decode (a time without an offset, say) is dropped on
its own, and the rest of the day is kept.

**What Tomoe does with the answer:** it caches it as that day's events for
the source, matches recordings against it together with the ICS feeds'
events, and asks again only as section 4 describes. A failed request caches
nothing.

### A plug-in in a few lines

[`plugins/calendar-example/tomoe-calendar-example`](../plugins/calendar-example/)
is a complete one in standard-library Python. It serves the events in a JSON
file named by `settings.file`. Its core is:

```python
def parse(t):  # RFC 3339; Python before 3.11 doesn't read "Z"
    return datetime.fromisoformat(t.replace("Z", "+00:00"))

request = json.load(sys.stdin)
start, end = parse(request["from"]), parse(request["to"])
day = [e for e in my_events()                      # however you get them
       if start <= parse(e["start_time"]) < end]
json.dump({"version": 1, "events": day}, sys.stdout)
```

Try a plug-in by hand before setting it up:

```sh
echo '{"version":1,"action":"events","source":"work","settings":{},"date":"2026-11-28",
       "time_zone":"America/Toronto","from":"2026-11-28T00:00:00-05:00","to":"2026-11-29T00:00:00-05:00"}' |
  ~/bin/tomoe-calendar-work
```

### In-process sources in Go

A project that embeds Tomoe can register a source kind instead of shipping
an executable. Its days are cached and matched exactly like a plug-in's:

```go
func init() {
    calendar.Register("directory", func(c calendar.SourceConfig) (calendar.Source, error) {
        return &directorySource{team: c.Settings["team"].(string)}, nil
    })
}

func (d *directorySource) Events(ctx context.Context, req calendar.Request) ([]calendar.Event, error) {
    // every event starting in [req.From, req.To)
}
```

```toml
[[calendar.plugin]]
name = "team"
kind = "directory"
settings = { team = "platform" }
```

To replace the matcher altogether, implement `calendar.Enricher` and install
it with `(*backend.App).SetCalendar`. To adjust a match's attendees (from a
directory, say), implement `calendar.ParticipantResolver`, or point
`[calendar.participant_resolver]` at a local HTTP or Unix-socket service
(`internal/calendar/sock`).
