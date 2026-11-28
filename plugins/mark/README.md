# tomoe-mark: send Tomoe meetings to Mark

`tomoe-mark` is Tomoe's transcript plug-in for Mark (Optimizely Opal). It
uploads the WebVTT that Tomoe renders for a meeting to Mark through the Opal
agent SDK's `client.transcripts`, keyed on the meeting so that sending it again
updates Mark's copy instead of adding one.

**Using it:** see [docs/transcript-plugins.md](../../docs/transcript-plugins.md).
It covers installing the prebuilt binary (or the one bundled with Tomoe),
signing in, the config lines, sending, and troubleshooting. Users never need
Python: tomoe-mark ships as one self-contained executable.

## Commands

| Command | What it does |
|---|---|
| `tomoe-mark` | What Tomoe runs. It reads one request on standard input and prints one answer. |
| `tomoe-mark --dry-run` | Reads a request and prints what would be uploaded: the title, start, language, idempotency key and WebVTT. It neither signs in nor uses the network. |
| `tomoe-mark login` / `logout` | Signs in with your browser, or signs out and forgets the session. |
| `tomoe-mark config` | Prints the `[[publish]]` entry for Tomoe's config.toml. |
| `tomoe-mark --version` | Prints the version. |

## How sending again works

Each upload's idempotency key is `tomoe-<session id>-<16 hex digits>`. The
digits hash exactly what is uploaded: the WebVTT, title, start and language.
Mark returns the existing transcript for a key it has seen, so sending an
unchanged meeting twice makes one transcript.

After a change, the key is new:
1. The plug-in uploads the new version first.
2. It then deletes the copy named in Tomoe's receipt (unless
   `replace = false`), so a failure never leaves you with none.

If you deleted the transcript in Mark yourself, Mark refuses its old key
(`409 transcript_key_reused`), and the plug-in uploads under a fresh one.

## Development

```bash
make plugin-mark-venv          # plugins/mark/.venv from requirements-build.lock (PyPI only, hashes checked)
make test-plugins              # pytest
make plugin-mark               # pytest, PyInstaller build to plugins/mark/dist/tomoe-mark, smoke test
```

- **Layout:**
  - `src/tomoe_mark/`: `protocol.py` for Tomoe's JSON, `push.py` for
    uploading and replacing, `auth.py` for sign-in, `cli.py` for the commands.
  - `build.sh`: the PyInstaller build.
  - `smoke.sh`: tests the built binary offline.
  - `tests/data/request.json`: a request exactly as
    `tomoe session publish --dry-run` printed it, for a synthetic session.
- **Tests never reach Opal.** They drive the real SDK against a fake Mark
  (`httpx.MockTransport`). Set `OPAL_CONTRACT_FIXTURES` to the SDK's
  `contract-fixtures` folder to also replay its recorded import answer.
- **Pinned dependencies:** `opal-agent-sdk` 0.14.0, PyInstaller 6.22.3 and
  everything under them are pinned with hashes in `requirements-build.lock`.
  Regenerate it with the command at the top of `requirements-build.in`.
- **CI:** `.github/workflows/plugins.yml` builds and tests the Linux x86_64 and
  macOS arm64 binaries and uploads them as artifacts.
