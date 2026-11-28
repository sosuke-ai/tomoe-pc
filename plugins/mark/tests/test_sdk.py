"""The plug-in end to end through the real Opal SDK, against a fake Mark
served by ``httpx.MockTransport``: nothing leaves the process.

The fake answers the wire contract of spec transcripts.md (POST
.../transcripts/import, DELETE .../transcripts/{id}). When
``OPAL_CONTRACT_FIXTURES`` points at the SDK's contract-fixtures folder, the
recorded import answer is replayed as well.
"""

from __future__ import annotations

import io
import json
import os
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from pathlib import Path
from typing import Any

import httpx
import pytest
from conftest import SESSION_ID, request_bytes

from opal_agent_sdk import OpalClient, OpalConfig, PATAuth
from tomoe_mark.cli import run_protocol

BASE_URL = "https://opal-test.invalid"
IMPORT = "/messaging-service/api/v1/transcripts/import"


def transcript_body(tid: str, title: str) -> dict[str, Any]:
    """A Transcript as messaging-service answers an upload (§7.1)."""
    return {
        "id": tid,
        "meeting_id": "",
        "recording_id": "",
        "conversation_id": "",
        "source": "upload",
        "provenance": "platform",
        "title": title,
        "language": "en",
        "started_at": "2026-11-13T14:30:00Z",
        "segment_count": 3,
        "text_length": 70,
        "content_sha256": "0" * 64,
        "owner_id": "user-1",
        "can_manage": True,
        "content_available": True,
        "notes": None,
        "notes_sha256": "",
        "created_at": "2026-11-13T15:02:11.48291Z",
    }


class FakeMark:
    def __init__(self) -> None:
        self.requests: list[httpx.Request] = []
        self.by_key: dict[str, str] = {}
        self.deleted: set[str] = set()
        self.import_answer: dict[str, Any] | None = None

    def __call__(self, req: httpx.Request) -> httpx.Response:
        self.requests.append(req)
        assert req.headers["Authorization"] == "Bearer test-pat"
        if req.method == "POST" and req.url.path == IMPORT:
            body = json.loads(req.content)
            if self.import_answer is not None:
                return httpx.Response(201, json=self.import_answer)
            key = body["idempotency_key"]
            if key in self.by_key:
                if self.by_key[key] in self.deleted:
                    return httpx.Response(409, json={"error": "use a new key", "code": "transcript_key_reused"})
                return httpx.Response(200, json=transcript_body(self.by_key[key], body["title"]))
            tid = f"tr-{len(self.by_key) + 1}"
            self.by_key[key] = tid
            return httpx.Response(201, json=transcript_body(tid, body["title"]))
        if req.method == "DELETE" and req.url.path.startswith("/messaging-service/api/v1/transcripts/"):
            tid = req.url.path.rsplit("/", 1)[1]
            if tid in self.deleted or tid not in self.by_key.values():
                return httpx.Response(404, json={"error": "not found", "code": "transcript_not_found"})
            self.deleted.add(tid)
            return httpx.Response(204)
        return httpx.Response(500, json={"error": f"unexpected {req.method} {req.url.path}"})


def connector(mark: FakeMark):  # type: ignore[no-untyped-def]
    @asynccontextmanager
    async def connect(settings: Any) -> AsyncIterator[OpalClient]:
        http = httpx.AsyncClient(base_url=BASE_URL, transport=httpx.MockTransport(mark))
        config = OpalConfig(base_url=BASE_URL, retry_max_attempts=1)
        async with OpalClient(auth=PATAuth("test-pat"), config=config, http_client=http) as client:
            yield client
        await http.aclose()

    return connect


def run(mark: FakeMark, raw: bytes) -> tuple[int, dict[str, Any]]:
    out = io.StringIO()
    code = run_protocol(io.BytesIO(raw), out, connect=connector(mark))
    lines = out.getvalue().splitlines()
    assert len(lines) == 1, f"stdout must be one JSON answer, got {lines!r}"
    return code, json.loads(lines[0])


def test_publish_through_the_sdk() -> None:
    mark = FakeMark()
    code, answer = run(mark, request_bytes())
    assert code == 0, answer
    assert answer["version"] == 1 and answer["receipt"]["id"] == "tr-1"

    sent = mark.requests[0]
    assert sent.method == "POST" and sent.url.path == IMPORT
    body = json.loads(sent.content)
    assert set(body) == {"content", "format", "title", "started_at", "language", "idempotency_key"}
    assert body["format"] == "vtt"
    assert body["title"] == "Planning sync"
    assert body["started_at"] == "2026-11-13T14:30:00.482910Z"
    assert body["language"] == "en"
    assert body["idempotency_key"] == answer["receipt"]["revision"]
    assert body["idempotency_key"].startswith(f"tomoe-{SESSION_ID}-")
    assert body["content"] == json.loads(request_bytes())["transcript"]["formats"]["vtt"]


def test_repush_after_a_change_and_after_a_delete_in_mark() -> None:
    mark = FakeMark()
    _, first = run(mark, request_bytes())
    receipt = first["receipt"]

    # Renamed in Tomoe: a new copy, the earlier one deleted.
    renamed = json.loads(request_bytes())
    renamed["transcript"]["title"] = "Planning sync, renamed"
    renamed["previous"] = receipt
    _, second = run(mark, json.dumps(renamed).encode())
    assert second["receipt"]["id"] == "tr-2"
    assert mark.deleted == {"tr-1"}

    # The user deletes it in Mark, then Tomoe sends it unchanged: 409, fresh key.
    mark.deleted.add("tr-2")
    renamed["previous"] = second["receipt"]
    code, third = run(mark, json.dumps(renamed).encode())
    assert code == 0, third
    assert third["receipt"]["id"] == "tr-3"
    assert third["receipt"]["revision"].startswith(second["receipt"]["revision"] + "-")


def test_unpublish_through_the_sdk() -> None:
    mark = FakeMark()
    _, first = run(mark, request_bytes())
    code, answer = run(mark, json.dumps({"version": 1, "action": "unpublish", "publisher": "mark", "previous": first["receipt"]}).encode())
    assert code == 0 and answer == {"version": 1}
    assert mark.requests[-1].method == "DELETE"
    assert mark.requests[-1].url.path == "/messaging-service/api/v1/transcripts/tr-1"


def test_mark_refusing_the_format_is_reported() -> None:
    class Refusing(FakeMark):
        def __call__(self, req: httpx.Request) -> httpx.Response:
            return httpx.Response(422, json={"error": "the cue timing can't be read", "code": "transcript_format", "line": 4})

    code, answer = run(Refusing(), request_bytes())
    assert code == 1
    assert answer["error"].startswith("Mark couldn't read the transcript")
    assert "receipt" not in answer


FIXTURES = os.environ.get("OPAL_CONTRACT_FIXTURES", "")


@pytest.mark.skipif(not FIXTURES, reason="set OPAL_CONTRACT_FIXTURES to the SDK's contract-fixtures folder")
def test_the_recorded_import_answer_makes_a_receipt() -> None:
    doc = json.loads((Path(FIXTURES) / "transcripts" / "import_created_v1.json").read_text())
    mark = FakeMark()
    mark.import_answer = doc["response"]["body"]
    code, answer = run(mark, request_bytes())
    assert code == 0, answer
    assert answer["receipt"]["id"] == doc["response"]["body"]["id"]
