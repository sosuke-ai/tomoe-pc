# Dictation API

While the Tomoe daemon (`tomoe`) runs, other programs of yours can have it
transcribe audio clips. They use the model the daemon already has loaded,
so they don't need their own copy, and everything stays on your machine.
battosai's web UI uses it for dictation.

It is on by default (`[dictation] api = true`). Only the Linux and macOS
command-line daemon serves it; the app (`tomoe-gui`) doesn't.

## Connecting

The API is HTTP/1.1 over a Unix socket:

- **Socket:** `$XDG_RUNTIME_DIR/tomoe/stt.sock`, or `$TMPDIR/tomoe-<uid>/stt.sock`
  when `XDG_RUNTIME_DIR` isn't set.
- **Access:** the socket is mode 0600, inside a directory that is mode 0700,
  both owned by you. Only your own processes can connect, and there is no
  other authentication.
- **Not running:** if the socket is missing, or connecting is refused (a file
  left behind by a crash), the daemon isn't running.

```sh
curl --unix-socket "$XDG_RUNTIME_DIR/tomoe/stt.sock" http://tomoe/v1/health
curl --unix-socket "$XDG_RUNTIME_DIR/tomoe/stt.sock" \
  -H 'Content-Type: audio/wav' --data-binary @clip.wav \
  'http://tomoe/v1/transcribe?lang=en'
```

## GET /v1/health

```json
{"ok":true,"api":1,"version":"1.2.0","device":"gpu","languages":["bn","en"],"default_language":"en","loaded":true}
```

| Field | Meaning |
|---|---|
| `api` | The protocol version. It is 1, as described on this page. |
| `version` | The Tomoe build. |
| `device` | `gpu` or `cpu`: where the default language's model runs. |
| `languages` | The values `lang` accepts. |
| `default_language` | What is used when `lang` is left out. |
| `loaded` | Whether the model is in memory. After `gpu_unload_minutes` unused, a GPU model is released; the next clip loads it again first, which adds a few seconds. |

## POST /v1/transcribe?lang=en

The request body is the audio, and `Content-Type` says what it is:

- **WAV** (`audio/wav`, `audio/x-wav`, `audio/wave`). 16-bit PCM, mono,
  16 kHz is read directly. Any other WAV goes through ffmpeg.
- **Through ffmpeg:** `audio/webm`, `audio/ogg`, `audio/opus`, `audio/mpeg`,
  `audio/mp4`, `audio/x-m4a`, `audio/aac`, `audio/flac`. Parameters such as
  `audio/webm;codecs=opus` are fine.

`lang` is optional. It must be one of health's `languages`.

The answer:

```json
{"text":"Ask not what your country can do for you.","language":"en","duration":3.845,
 "segments":[{"start":0.07,"end":3.84,"text":"Ask not what your country can do for you."}]}
```

- `duration` is the clip's length in seconds.
- Each segment is one stretch of speech, with `start` and `end` in seconds
  from the start of the clip.
- Speakers aren't identified.
- A clip with no speech answers `"text":""` and `"segments":[]`.

## Errors

Every error is JSON, `{"error":"<why>"}`, with one of these statuses:

| Status | When |
|---|---|
| 400 | `lang` isn't available (the message lists what is), the body is empty, or the audio can't be decoded |
| 404 | Unknown path |
| 405 | Wrong method |
| 413 | The body is over 25 MB, or the audio is longer than 10 minutes |
| 415 | `Content-Type` isn't one of the types above |
| 503 | Busy (another clip is being transcribed and 3 more are already waiting), or the daemon is shutting down. Comes with `Retry-After: 1`. |
| 504 | No result within 120 seconds plus the clip's length (a 10-minute clip gets 12 minutes), waiting time included |
| 500 | Transcription failed |

## Limits

- **Order:** clips are transcribed one at a time, in the order they arrive.
  Dictation and meetings in the daemon share the same model and take turns
  with them.
- **Speed:** a few seconds of speech takes about a second when the model is
  loaded.

## Starting with the session

With systemd (Ubuntu and most Linux desktops), the daemon installs and enables
a user unit, `~/.config/systemd/user/tomoe.service`, each time it starts.
After you run `tomoe` once, it starts at every login and the API is there.

| To | Run |
|---|---|
| Check it | `systemctl --user status tomoe` |
| Start it now | `systemctl --user start tomoe` |
| Read its log | `journalctl --user -u tomoe` |

To turn this off, set `start_at_login = false` under `[dictation]`. The next
time the daemon starts, it disables and removes the unit. A `tomoe.service`
that you wrote yourself, without Tomoe's first-line comment, is never touched.

Run either the daemon or the app, not both: they grab the same hotkeys.
