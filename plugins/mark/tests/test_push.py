"""Publishing logic against a fake ``client.transcripts`` that keeps Mark's
idempotency rules (spec transcripts.md): a repeated key returns the transcript
it made; a key whose transcript was deleted answers 409 transcript_key_reused."""

from __future__ import annotations

import asyncio
import copy
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
from typing import Any

import pytest
from conftest import SESSION_ID, request

from opal_agent_sdk import OpalConflictError, OpalNotFoundError, OpalServerError
from tomoe_mark.protocol import PluginError, Receipt, Request, parse_request
import json

from tomoe_mark.push import Settings, prepare, publish, unpublish, upload_key


@dataclass
class Made:
    id: str


class FakeTranscripts:
    """Mark's transcript store, as far as uploads and deletes go."""

    def __init__(self) -> None:
        self.by_key: dict[str, str] = {}
        self.live: dict[str, dict[str, Any]] = {}
        self.deleted: set[str] = set()
        self.uploads: list[dict[str, Any]] = []
        self.deletes: list[str] = []
        self.delete_error: Exception | None = None

    async def upload(self, source: str, **kw: Any) -> Made:
        self.uploads.append({"content": source, **kw})
        key = kw["idempotency_key"]
        if key in self.by_key:
            tid = self.by_key[key]
            if tid in self.deleted:
                raise OpalConflictError(
                    "This idempotency key belonged to a transcript that was deleted; use a new key.",
                    status=409,
                    code="transcript_key_reused",
                )
            return Made(tid)
        tid = f"t-{len(self.by_key) + 1}"
        self.by_key[key] = tid
        self.live[tid] = {"content": source, **kw}
        return Made(tid)

    async def delete(self, transcript_id: str) -> None:
        self.deletes.append(transcript_id)
        if self.delete_error:
            raise self.delete_error
        if transcript_id not in self.live:
            raise OpalNotFoundError("Transcript not found", status=404, code="transcript_not_found")
        del self.live[transcript_id]
        self.deleted.add(transcript_id)


def req(previous: Receipt | None = None, **overrides: Any) -> Request:
    r = parse_request(json.dumps(request(**overrides)))
    return Request(r.action, r.publisher, r.settings, previous, r.transcript)


def renamed(title: str) -> dict[str, Any]:
    t = copy.deepcopy(request()["transcript"])
    t["title"] = title
    t["formats"]["vtt"] = t["formats"]["vtt"].replace("Title: Planning sync", "Title: " + title)
    return t


def push(ts: FakeTranscripts, previous: Receipt | None = None, **overrides: Any) -> Receipt:
    return asyncio.run(publish(ts, req(previous, **overrides)))


def test_first_upload_sends_title_start_language_and_key() -> None:
    ts = FakeTranscripts()
    receipt = push(ts)
    assert receipt.id == "t-1"
    assert receipt.message == "uploaded to Mark"
    assert receipt.revision.startswith(f"tomoe-{SESSION_ID}-")
    sent = ts.uploads[0]
    assert sent["format"] == "vtt"
    assert sent["title"] == "Planning sync"
    assert sent["started_at"] == datetime(2026, 11, 13, 9, 30, 0, 482910, tzinfo=timezone(timedelta(hours=-5)))
    assert sent["language"] == "en"
    assert sent["idempotency_key"] == receipt.revision
    assert sent["content"] == request()["transcript"]["formats"]["vtt"]  # Tomoe's WebVTT, as it is


def test_unchanged_repush_returns_the_same_copy() -> None:
    ts = FakeTranscripts()
    first = push(ts)
    again = push(ts, previous=first)
    assert again.id == first.id
    assert again.message == "already up to date in Mark"
    assert len(ts.live) == 1 and ts.deletes == []


def test_changed_repush_replaces_the_earlier_copy() -> None:
    ts = FakeTranscripts()
    first = push(ts)
    second = push(ts, previous=first, transcript=renamed("Planning sync (renamed)"))
    assert second.id != first.id
    assert second.revision != first.revision
    assert second.message == "uploaded to Mark, replacing the earlier copy"
    assert ts.deletes == [first.id]
    assert list(ts.live) == [second.id]  # one copy per meeting


def test_replace_false_keeps_the_earlier_copy() -> None:
    ts = FakeTranscripts()
    first = push(ts)
    settings = {"replace": False}
    second = push(ts, previous=first, settings=settings, transcript=renamed("New title"))
    assert ts.deletes == []
    assert set(ts.live) == {first.id, second.id}
    assert "was kept" in second.message


def test_a_copy_deleted_in_mark_is_uploaded_under_a_fresh_key() -> None:
    ts = FakeTranscripts()
    first = push(ts)
    asyncio.run(ts.delete(first.id))  # the user deleted it in Mark
    ts.deletes.clear()

    second = push(ts, previous=first)
    assert second.id != first.id
    assert second.revision.startswith(first.revision + "-")
    assert second.message == "uploaded to Mark (the earlier copy was already gone)"

    # The next unchanged push reuses that fresh key: no third copy.
    third = push(ts, previous=second)
    assert third.id == second.id and third.revision == second.revision
    assert list(ts.live) == [second.id]


def test_a_failed_delete_still_reports_the_new_copy() -> None:
    ts = FakeTranscripts()
    first = push(ts)
    ts.delete_error = OpalServerError("unavailable", status=503)
    second = push(ts, previous=first, transcript=renamed("Other"))
    assert second.id != first.id
    assert f"the earlier copy ({first.id}) couldn't be deleted" in second.message


def test_other_conflicts_are_not_retried() -> None:
    class Pending(FakeTranscripts):
        async def upload(self, source: str, **kw: Any) -> Made:
            raise OpalConflictError("busy", status=409, code="something_else")

    with pytest.raises(OpalConflictError):
        push(Pending())


def test_empty_session_is_not_uploaded() -> None:
    ts = FakeTranscripts()
    empty = copy.deepcopy(request()["transcript"])
    empty["segments"] = [{"start_ms": 0, "end_ms": 1, "speaker": "You", "text": "   "}]
    with pytest.raises(PluginError, match="nothing was said"):
        push(ts, transcript=empty)
    assert ts.uploads == []


def test_unpublish() -> None:
    ts = FakeTranscripts()
    first = push(ts)
    asyncio.run(unpublish(ts, req(previous=first, action="unpublish")))
    assert ts.live == {}
    # Already gone is fine.
    asyncio.run(unpublish(ts, req(previous=first, action="unpublish")))
    with pytest.raises(PluginError):
        asyncio.run(unpublish(ts, req(previous=None, action="unpublish")))


def test_no_webvtt_from_tomoe_is_an_error() -> None:
    ts = FakeTranscripts()
    old = copy.deepcopy(request()["transcript"])
    del old["formats"]
    with pytest.raises(PluginError, match="update Tomoe"):
        push(ts, transcript=old)
    assert ts.uploads == []


def test_upload_key_is_bounded_and_content_addressed() -> None:
    at = datetime(2026, 11, 13, 14, 30, tzinfo=timezone.utc)
    a = upload_key("s" * 500, "WEBVTT\n", "t", at, "en")
    assert len(a) <= 200 - 9  # room for a fresh-key suffix
    assert a == upload_key("s" * 500, "WEBVTT\n", "t", at, "en")
    assert a != upload_key("s" * 500, "WEBVTT\n", "t2", at, "en")
    assert a != upload_key("s" * 500, "WEBVTT\n", "t", at, None)


def test_title_fallback_and_cut() -> None:
    t = req(transcript={**request()["transcript"], "title": "  \n "}).transcript
    assert t is not None
    assert prepare(t, Settings()).title == "Tomoe meeting"
    t = req(transcript={**request()["transcript"], "title": "x" * 300}).transcript
    assert t is not None
    assert len(prepare(t, Settings()).title) == 200
