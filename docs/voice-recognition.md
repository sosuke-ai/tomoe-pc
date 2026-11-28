# Voice recognition across meetings

Tomoe does two different things with voices:

- **Diarization**, built in and always on: telling a meeting's speakers apart
  ("Person 1", "Person 2") and naming them from what that meeting itself shows,
  meaning the meeting window's lit tiles, the names you give, and the meeting's own
  Teams transcript. None of this keeps anything once the meeting is saved, except
  the meeting's own fingerprints (`diarization.gob`, in the meeting's folder).
- **Voice recognition**, a plug-in that is **off by default**: keeping what people's
  voices sound like, learnt from earlier meetings, and naming a voice in a later
  meeting by who it sounds like. This covers people in a meeting room, on the
  phone, or in a call with no window to read.

## Turning it on

```toml
[meeting]
voice_recognition = 'local'   # '' or 'none' = off (the default)
```

`'local'` is the built-in engine: voice profiles kept on this computer
(`~/.local/share/tomoe/voices/<speaker model>.json`, fingerprints only, no audio).
Its naming bar is `voice_profile_threshold` (0.7), `voice_profile_margin` (0.1),
and `voice_profile_min_meetings` (2). The measurements are in
`speaker-attribution-research.md`, under "Voice profiles".

The older switch `voice_profiles = true` still means `'local'` when
`voice_recognition` isn't set, so existing configs are unchanged. Upgrading from a
build before this change: [voice-recognition-migration.md](voice-recognition-migration.md). The Settings page's
"Voice recognition" toggle writes both keys, so an older build that reads the same
file agrees with the new one.

With recognition off, nothing voice-print related happens anywhere. Meetings
(live, and `session re-transcribe`) name nobody by voice and learn nothing.
`session rediarize` names from the window only. `session teams-align --apply`
relabels from the transcript but learns no voices. `tomoe voices learn` and the
Voices page's "Learn from saved meetings" refuse to run. The Voices page shows that
recognition is off. No `voices/` file is read or written.

## The seam: package `voiceid`

`voiceid/` is a public package, like `calendar/`: the code an external project
implements to plug in its own engine. It imports nothing from `internal/`.

```go
type Engine interface {
    Suggest(ctx context.Context, q Query) (map[int]Suggestion, error) // whose is each voice? (+ Sure)
    Knows(ctx context.Context, model, name string) (bool, error)       // can it recognize this person?
    Learn(ctx context.Context, m Meeting) ([]string, error)            // what a finished meeting taught
}
type Directory interface { People; Rename; Merge; Forget }  // optional: Voices page, `voices list`
type Configurable interface { Configure(Settings) }        // optional: settings changed

func Register(name string, f Factory) // then: voice_recognition = "<name>"
func Assign(s map[int]Suggestion, taken func(string) bool) map[int]Match
```

- **Every call carries the speaker model.** Fingerprints from different speaker
  models can't be compared, so an engine keeps what it learns per model.
- **The pipeline (`internal/diarize`) talks only to `voiceid.Engine`.** It calls the
  engine at three points:
  1. `Suggest` on every recluster while recording.
  2. `Knows`, to decide whether a voice may overrule the window's name. It may only
     when the window's person is known to sound different.
  3. `Learn`, once at the end of the meeting and for saved meetings
     (`LearnSaved`). `Meeting` carries the names the meeting itself established
     (`Heard`, with source tile, named or teams), the voices you said aren't whom
     the engine named (`NotThem`), and the names you gave (`Named`).
- **Tomoe settles names itself.** `Assign` gives one voice per person and never a
  name you already gave someone else, so no callback crosses the seam and an
  engine could live in another process.
- **The built-in engine** is `internal/voices.Engine`, one `Store` per model per
  process. It registers itself as `"local"`. The Voices page uses `Directory` to
  rename, merge and forget people. It uses the local store's own extra tools only
  when the engine is `"local"`: per-meeting samples, move, start over, confirm,
  keep apart, and "sounds like".

## Later: an engine in another process

Not built yet. The plan follows `internal/calendar/sock`: an `internal/voiceid/sock`
engine registered as `"sock"` that sends JSON over HTTP or a Unix socket
(`POST /suggest`, `/knows`, `/learn`, plus `/people` and friends if it serves
`Directory`). Suggest runs on every recluster, so such an engine has to answer in
milliseconds.
