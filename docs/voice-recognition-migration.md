# Moving to pluggable voice recognition

This is for anyone running a build of Tomoe from before voice recognition
became a plug-in, such as the macOS fork. It shows how to keep today's
behaviour after upgrading. [voice-recognition.md](voice-recognition.md)
describes the design.

**In short:** if your config has `voice_profiles = true`, nothing changes and
nothing needs doing. If it doesn't, voice recognition was already off for
you, and it stays off.

## What changed

- **Separate switch.** Recognizing people by voice across meetings is now an
  engine picked by `[meeting] voice_recognition`, and it is off by default.
- **Built-in engine is the old profiles.** `"local"` is the same voice profile
  code as before, with the same files and the same naming rules.
- **Diarization is unchanged.** Telling speakers apart within a meeting stays
  built in and on. So does naming them from what the meeting itself shows: lit
  tiles, the names you give, and the meeting's own Teams transcript.

## Config keys

| Before | Now | Notes |
|---|---|---|
| `voice_profiles = true` | `voice_recognition = 'local'` | The old key still works: with `voice_recognition` unset, `voice_profiles = true` means `'local'`. |
| `voice_profiles = false` (the default) | `voice_recognition = ''` (the default) | `'none'` also means off. |
| `voice_profile_threshold` | unchanged | Used by `'local'`. |
| `voice_profile_margin` | unchanged | Used by `'local'`. |
| `voice_profile_min_meetings` | unchanged | Used by `'local'`. |

`voice_recognition` wins when both are set, so `voice_recognition = 'none'`
with `voice_profiles = true` is off.

The Settings page's toggle writes both keys: `'local'` with `true`, or `''`
with `false`. An older build reading the same file therefore agrees with a
newer one.

## Keeping today's behaviour

In `~/.config/tomoe/config.toml`, keep this as it is:

```toml
[meeting]
voice_profiles = true
```

or write it the new way:

```toml
[meeting]
voice_recognition = 'local'
```

Either one gives identical results. Re-transcribing saved meetings with the
old build and with the new one (`'local'`, and the old key) gave byte-identical
`voices/` files, and named the same speakers with the same similarity.

## Files on disk

Nothing to migrate.
- **Profiles:** they stay at `~/.local/share/tomoe/voices/<speaker model>.json`,
  in the same format.
- **Fingerprints:** each meeting's `diarization.gob` and `diarization.json`
  stay in its session folder.
- **Turning it off later:** with recognition off, Tomoe neither reads nor
  writes `voices/`. Your profiles stay on disk until you delete them, and come
  back if you turn recognition on again.

## What behaves differently when recognition is off

With `'local'`, nothing behaves differently. With recognition off, which is
the default, nothing voice-print related runs:

- **Meetings** name nobody by voice and learn nothing: live, at the end of the
  meeting, or under `session re-transcribe`.
- **`session rediarize`** names from the meeting window only.
- **`session teams-align --apply`** relabels from the transcript but learns
  no voices.
- **`tomoe voices learn`** and the Voices page's **Learn from saved meetings**
  now refuse to run and say how to turn recognition on. Before this change
  they learned whatever the setting said. This is the one change a user of
  `voice_profiles = false` can notice.
- **The Voices page** shows that recognition is off.

## The user's own voice on the microphone (mic voices)

A separate, not yet merged feature keeps the user's own voice print across
meetings (`voices/<model>-you.json`, `mic_voices`, on by default where it was
written). It tells the user apart from other people in the room on the user's
own microphone.

That is voice recognition too. When it comes to this build, it will run
through the picked engine (an optional capability of `voiceid.Engine`) and be
off unless an engine is picked. To keep it working once ported, set:

```toml
[meeting]
voice_recognition = 'local'
mic_voices = true
```

## Checking after the upgrade

1. **Engine in use:** `tomoe config` prints `voice_recognition`, or
   `voice_profiles`, under `[meeting]`.
2. **Profiles:** `tomoe voices list` lists your existing profiles. With
   recognition off, it says so instead.
3. **Voices page:** it shows recognition on and lists the same people as before.
4. **A meeting:** after your next meeting with someone who has a profile, the
   transcript names them by voice. In the log, "voice recognition off for this
   meeting" means the engine could not start, and the reason follows.
