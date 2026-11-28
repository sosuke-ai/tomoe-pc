"""Publishing to and unpublishing from Mark through ``client.transcripts``.

Mark's uploads take an idempotency key: a repeat with the same key returns
the transcript the first upload made, and once that transcript is deleted the
key answers ``409 transcript_key_reused``. The key here is the Tomoe session
id plus a hash of exactly what is uploaded, so:

- sending an unchanged meeting again returns the copy already there;
- sending it after a change (a rename, a re-transcribe, speakers named)
  uploads a new copy and then deletes the earlier one (``replace``, on by
  default), so Mark holds one copy per meeting;
- a copy the user deleted in Mark is uploaded again under a fresh key.
"""

from __future__ import annotations

import hashlib
import json
import secrets
from collections.abc import Mapping
from dataclasses import dataclass
from datetime import datetime, timezone
from typing import Any, Protocol

from opal_agent_sdk import OpalConflictError, OpalError, OpalNotFoundError

from tomoe_mark.protocol import PluginError, Receipt, Request, Transcript
from tomoe_mark.vtt import build_vtt, cues, one_line

#: Mark keeps titles of at most 200 characters.
MAX_TITLE = 200

#: Mark refuses idempotency keys over 200 characters.
MAX_KEY = 200


class TranscriptsClient(Protocol):
    """The part of ``client.transcripts`` this plug-in uses."""

    async def upload(
        self,
        source: str,
        *,
        format: str = "vtt",
        title: str,
        started_at: datetime | None = None,
        language: str | None = None,
        idempotency_key: str,
    ) -> Any: ...

    async def delete(self, transcript_id: str) -> None: ...


@dataclass(frozen=True)
class Settings:
    """The plug-in's settings (``settings = { ... }`` in Tomoe's config.toml)."""

    you_name: str | None = None
    replace: bool = True

    @classmethod
    def from_mapping(cls, data: Mapping[str, Any]) -> Settings:
        you = data.get("you_name")
        replace = data.get("replace", True)
        return cls(
            you_name=you.strip() if isinstance(you, str) and you.strip() else None,
            replace=replace is not False,
        )


@dataclass(frozen=True)
class Upload:
    """Exactly what is sent to Mark for one meeting."""

    content: str
    title: str
    started_at: datetime | None
    language: str | None
    base_key: str

    def describe(self) -> dict[str, Any]:
        """The upload's fields, for ``tomoe-mark preview``."""
        return {
            "format": "vtt",
            "title": self.title,
            "started_at": self.started_at.astimezone(timezone.utc).isoformat().replace("+00:00", "Z")
            if self.started_at
            else None,
            "language": self.language,
            "idempotency_key": self.base_key,
            "content_bytes": len(self.content.encode("utf-8")),
        }


def title_of(t: Transcript) -> str:
    title = one_line(t.title)[:MAX_TITLE].strip()
    return title or "Tomoe meeting"


def upload_key(session_id: str, content: str, title: str, started_at: datetime | None, language: str | None) -> str:
    """``tomoe-<session id>-<16 hex digits>``: one key per meeting and content."""
    fields = [
        "vtt",
        title,
        started_at.astimezone(timezone.utc).isoformat() if started_at else "",
        language or "",
        content,
    ]
    digest = hashlib.sha256(json.dumps(fields, ensure_ascii=False).encode("utf-8")).hexdigest()[:16]
    # Room for the digest and a fresh-key suffix within MAX_KEY.
    return f"tomoe-{session_id[: MAX_KEY - 40]}-{digest}"


def prepare(t: Transcript, settings: Settings) -> Upload:
    """What publishing t would send. :class:`PluginError` when there is nothing to send."""
    if not cues(t):
        raise PluginError("nothing was said in this session; not sent to Mark")
    content = build_vtt(t, settings.you_name)
    title = title_of(t)
    return Upload(
        content=content,
        title=title,
        started_at=t.started_at,
        language=t.language,
        base_key=upload_key(t.session_id, content, title, t.started_at, t.language),
    )


async def _upload(ts: TranscriptsClient, up: Upload, key: str) -> Any:
    return await ts.upload(
        up.content,
        format="vtt",
        title=up.title,
        started_at=up.started_at,
        language=up.language,
        idempotency_key=key,
    )


async def publish(ts: TranscriptsClient, req: Request) -> Receipt:
    """Upload req's transcript, replacing the copy req.previous names."""
    if req.transcript is None:
        raise PluginError("the request has no transcript")
    settings = Settings.from_mapping(req.settings)
    up = prepare(req.transcript, settings)
    prev = req.previous

    # The same content as last time: the key last used (it may carry a
    # fresh-key suffix) returns the copy already there.
    key = prev.revision if prev and prev.revision.startswith(up.base_key) else up.base_key
    try:
        made = await _upload(ts, up, key)
    except OpalConflictError as exc:
        if exc.code != "transcript_key_reused":
            raise
        # Its copy was deleted in Mark: this key can't make another.
        key = f"{up.base_key}-{secrets.token_hex(4)}"
        made = await _upload(ts, up, key)

    if prev is None:
        message = "uploaded to Mark"
    elif prev.id == made.id:
        message = "already up to date in Mark"
    elif not settings.replace:
        message = f"uploaded a new copy to Mark; the earlier one ({prev.id}) was kept"
    else:
        try:
            await ts.delete(prev.id)
            message = "uploaded to Mark, replacing the earlier copy"
        except OpalNotFoundError:
            message = "uploaded to Mark (the earlier copy was already gone)"
        except OpalError as exc:
            message = f"uploaded to Mark, but the earlier copy ({prev.id}) couldn't be deleted: {exc}"
    return Receipt(id=made.id, revision=key, message=message)


async def unpublish(ts: TranscriptsClient, req: Request) -> None:
    """Delete the copy req.previous names; one already gone is no error."""
    if req.previous is None:
        raise PluginError("nothing to delete: this session has no receipt from Mark")
    try:
        await ts.delete(req.previous.id)
    except OpalNotFoundError:
        pass
