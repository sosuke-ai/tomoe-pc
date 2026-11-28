# tomoe-mark: send Tomoe meetings to Mark

`tomoe-mark` is a [Tomoe transcript plug-in](../../docs/transcript-plugins.md).
It uploads a meeting's transcript to Mark (Optimizely Opal) through the Opal
agent SDK's `client.transcripts`, using the Python SDK `opal-agent-sdk` 0.14.

- **What it uploads:** WebVTT with a `<v Speaker>` tag on every line, plus the
  meeting's title, start time and language.
- **Who can see it:** Mark keeps the upload as a standalone transcript that only
  you can read until you share it there. Mark then writes notes and action
  items for it, and sends the action items to you.
- **Sending it again:** an unchanged meeting gives back the same transcript. A
  changed one (renamed, re-transcribed, speakers named) is uploaded fresh, and
  then the earlier copy is deleted, so Mark holds one copy per meeting.

Nothing is sent until you set it up below and send a meeting.

## Setup

1. Make a virtual environment of your own (Python 3.10+) and install the plug-in:

   ```bash
   python3 -m venv ~/.venvs/tomoe-mark
   ~/.venvs/tomoe-mark/bin/pip install ./plugins/mark   # from a Tomoe checkout
   ```

2. Sign in to Mark once with your browser:

   ```bash
   ~/.venvs/tomoe-mark/bin/tomoe-mark login
   ```

   The Opal SDK keeps the session in its private credentials file
   (`~/.config/opal-agent-sdk/credentials.json`, profile `tomoe`). It refreshes
   the session without a browser as long as you send something at least once
   every 30 days, for up to 90 days. A push never opens a browser; if the
   session has ended, the push fails and says to run `tomoe-mark login` again.

   To use a Personal Access Token instead (Opal: Settings > Developer >
   Personal Access Tokens), either:
   - put it in `OPAL_PAT` in Tomoe's environment, or
   - save it in a file readable only by you (`chmod 600`) and set `pat_file` in
     the settings below.

3. Add the entry to Tomoe's config. This command prints it with the right path:

   ```bash
   ~/.venvs/tomoe-mark/bin/tomoe-mark config --you-name "Your Name" >> ~/.config/tomoe/config.toml
   ```

   ```toml
   [[publish]]
   name = "mark"
   command = ["/home/you/.venvs/tomoe-mark/bin/tomoe-mark"]
   auto = false
   settings = { you_name = "Your Name", profile = "tomoe" }
   ```

4. Send a meeting:

   ```bash
   tomoe session publish <session-id> --dry-run | ~/.venvs/tomoe-mark/bin/tomoe-mark preview   # look first; sends nothing
   tomoe session publish <session-id>
   ```

   In the app, the meeting's **Export** dialog has a **Send to mark** button.

## Settings

| Setting | Default | Meaning |
|---|---|---|
| `you_name` | none | Your name, shown in Mark on your own lines instead of "You". |
| `profile` | `tomoe` | The browser sign-in to use (`tomoe-mark login --profile ...`). |
| `pat_file` | none | A file holding a PAT. It must not be readable by other users. `OPAL_PAT` wins over it. |
| `base_url` | `OPAL_BASE_URL`, else production | The Opal API gateway, for a non-production install. |
| `issuer` | derived from `base_url` | The Opti ID issuer for browser sign-in, when it can't be derived. |
| `replace` | `true` | `false` keeps the earlier copy when a changed meeting is sent again. Use it if you share transcripts in Mark: a replaced copy loses its shares. |

## Commands

| Command | What it does |
|---|---|
| `tomoe-mark` | What Tomoe runs. It reads one request on standard input and prints one answer. |
| `tomoe-mark login` / `logout` | Signs in with your browser, or signs out and forgets the session. |
| `tomoe-mark preview` | Shows what a request would upload: the title, start, language, key and WebVTT. It sends nothing. |
| `tomoe-mark config` | Prints the `[[publish]]` entry for this installation. |

## How re-sending works

Each upload's idempotency key is `tomoe-<session id>-<16 hex digits>`, where the
digits are a hash of exactly what is uploaded. Mark returns the existing
transcript for a key it has seen, so sending an unchanged meeting twice makes
one transcript.

After a change, the key is new. The plug-in uploads first and then deletes the
copy named in Tomoe's receipt, so a failure never leaves you with none. If you
deleted the transcript in Mark yourself, Mark refuses its old key
(`409 transcript_key_reused`); the plug-in then uploads under a fresh key.

## Development

```bash
python3 -m venv /tmp/tomoe-mark-dev && /tmp/tomoe-mark-dev/bin/pip install -e './plugins/mark[test]'
/tmp/tomoe-mark-dev/bin/python -m pytest plugins/mark
```

The tests never reach Opal. They drive the real SDK against a fake Mark (an
`httpx.MockTransport`). If `OPAL_CONTRACT_FIXTURES` names the SDK's
`contract-fixtures` folder, they also replay its recorded import answer.

A Go version on the Opal Go SDK can replace this one later behind the same
protocol and receipts. The Go SDK has no browser sign-in, so that version would
use a PAT.
