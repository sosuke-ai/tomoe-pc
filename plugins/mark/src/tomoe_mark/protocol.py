"""Tomoe's plug-in protocol, version 1: one request in, one response out.

Tomoe writes a :class:`Request` as JSON to standard input and reads a response
(``{"version": 1, "receipt": {...}}`` or ``{"version": 1, "error": "..."}``)
from standard output. Unknown fields are ignored, so a newer Tomoe that adds
fields still works.
"""

from __future__ import annotations

import json
import re
from collections.abc import Mapping
from dataclasses import dataclass, field
from datetime import datetime, timezone
from typing import Any

VERSION = 1

#: Largest request read from standard input. Mark takes at most 8 MiB of
#: transcript, and the request carries more than the WebVTT does.
MAX_REQUEST_BYTES = 32 * 1024 * 1024


class PluginError(Exception):
    """A failure to report to Tomoe as the response's ``error``."""


@dataclass(frozen=True)
class Segment:
    start_ms: int
    end_ms: int
    speaker: str
    text: str
    you: bool = False
    language: str | None = None


@dataclass(frozen=True)
class Transcript:
    session_id: str
    title: str
    started_at: datetime | None
    segments: tuple[Segment, ...]
    language: str | None = None
    platform: str | None = None
    attendees: tuple[str, ...] = ()
    #: The meeting as WebVTT, rendered by Tomoe (``formats.vtt``).
    vtt: str | None = None


@dataclass(frozen=True)
class Receipt:
    id: str
    url: str = ""
    revision: str = ""
    message: str = ""

    def to_dict(self) -> dict[str, str]:
        out = {"id": self.id}
        for key in ("url", "revision", "message"):
            value = getattr(self, key)
            if value:
                out[key] = value
        return out


@dataclass(frozen=True)
class Request:
    action: str
    publisher: str
    settings: Mapping[str, Any] = field(default_factory=dict)
    previous: Receipt | None = None
    transcript: Transcript | None = None


_FRACTION = re.compile(r"\.(\d+)")


def parse_time(value: Any) -> datetime | None:
    """An RFC 3339 time as Go writes it (``Z`` or an offset, a fraction of one
    to nine digits), as an aware datetime; ``None`` when absent or unreadable."""
    if not isinstance(value, str) or not value:
        return None
    # Python 3.10 reads only 3- or 6-digit fractions; Go trims trailing zeros.
    text = _FRACTION.sub(lambda m: "." + (m.group(1) + "000000")[:6], value.strip(), count=1)
    text = text.replace("Z", "+00:00").replace("z", "+00:00")
    try:
        parsed = datetime.fromisoformat(text)
    except ValueError:
        return None
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=timezone.utc)
    if parsed.year <= 1:  # Go's zero time
        return None
    return parsed


def _str(data: Mapping[str, Any], key: str) -> str:
    value = data.get(key)
    return value if isinstance(value, str) else ""


def _int(data: Mapping[str, Any], key: str) -> int:
    value = data.get(key)
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        return 0
    return max(int(value), 0)


def _receipt(data: Any) -> Receipt | None:
    if not isinstance(data, Mapping) or not _str(data, "id"):
        return None
    return Receipt(
        id=_str(data, "id"),
        url=_str(data, "url"),
        revision=_str(data, "revision"),
        message=_str(data, "message"),
    )


def _transcript(data: Any) -> Transcript:
    if not isinstance(data, Mapping):
        raise PluginError("the request has no transcript")
    session_id = _str(data, "session_id")
    if not session_id:
        raise PluginError("the transcript has no session_id")
    segments = []
    raw = data.get("segments")
    for seg in raw if isinstance(raw, list) else ():
        if not isinstance(seg, Mapping):
            continue
        segments.append(
            Segment(
                start_ms=_int(seg, "start_ms"),
                end_ms=_int(seg, "end_ms"),
                speaker=_str(seg, "speaker"),
                text=_str(seg, "text"),
                you=seg.get("you") is True,
                language=_str(seg, "language") or None,
            )
        )
    people = data.get("attendees")
    attendees = tuple(
        _str(p, "name") for p in (people if isinstance(people, list) else ()) if isinstance(p, Mapping)
    )
    formats = data.get("formats")
    vtt = formats.get("vtt") if isinstance(formats, Mapping) else None
    return Transcript(
        session_id=session_id,
        title=_str(data, "title"),
        started_at=parse_time(data.get("started_at")),
        segments=tuple(segments),
        language=_str(data, "language") or None,
        platform=_str(data, "platform") or None,
        attendees=tuple(a for a in attendees if a),
        vtt=vtt if isinstance(vtt, str) and vtt.strip() else None,
    )


def parse_request(raw: bytes | str) -> Request:
    """The request Tomoe sent; :class:`PluginError` when it can't be used."""
    if len(raw) > MAX_REQUEST_BYTES:
        raise PluginError(f"the request is over {MAX_REQUEST_BYTES} bytes")
    try:
        data = json.loads(raw)
    except ValueError as exc:
        raise PluginError(f"the request isn't JSON: {exc}") from exc
    if not isinstance(data, Mapping):
        raise PluginError("the request isn't a JSON object")
    version = data.get("version")
    if version != VERSION:
        raise PluginError(f"Tomoe sent protocol version {version!r}; this tomoe-mark speaks {VERSION}")
    action = _str(data, "action")
    settings = data.get("settings")
    transcript = _transcript(data.get("transcript")) if action == "publish" else None
    return Request(
        action=action,
        publisher=_str(data, "publisher"),
        settings=settings if isinstance(settings, Mapping) else {},
        previous=_receipt(data.get("previous")),
        transcript=transcript,
    )


def response(receipt: Receipt | None = None, error: str | None = None) -> str:
    """The one JSON line printed on standard output."""
    out: dict[str, Any] = {"version": VERSION}
    if receipt is not None:
        out["receipt"] = receipt.to_dict()
    if error:
        out["error"] = error
    return json.dumps(out, ensure_ascii=False)
