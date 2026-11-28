"""The protocol plumbing, the offline commands and sign-in selection."""

from __future__ import annotations

import asyncio
import io
import json
import os
import sys
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from pathlib import Path
from typing import Any

import httpx
import pytest
from conftest import request, request_bytes

from opal_agent_sdk import AuthorizationCodeAuth, PATAuth
from tomoe_mark import auth, cli
from tomoe_mark.protocol import PluginError, parse_request, parse_time


def answer(raw: bytes, connect: Any = None) -> tuple[int, dict[str, Any]]:
    out = io.StringIO()
    kwargs = {"connect": connect} if connect else {}
    code = cli.run_protocol(io.BytesIO(raw), out, **kwargs)
    lines = out.getvalue().splitlines()
    assert len(lines) == 1, lines
    return code, json.loads(lines[0])


def never_connect(settings: Any) -> Any:
    raise AssertionError("must not sign in")


@pytest.mark.parametrize(
    ("raw", "error"),
    [
        (b"not json", "isn't JSON"),
        (b"[1]", "isn't a JSON object"),
        (json.dumps({**request(), "version": 2}).encode(), "protocol version 2"),
        (json.dumps({**request(), "action": "sing"}).encode(), "unknown action 'sing'"),
        (json.dumps({**request(), "transcript": None}).encode(), "no transcript"),
        (json.dumps({"version": 1, "action": "unpublish"}).encode(), "nothing to delete"),
    ],
)
def test_bad_requests_get_an_error_answer(raw: bytes, error: str) -> None:
    code, got = answer(raw, never_connect)
    assert code == 1
    assert got["version"] == 1 and error in got["error"]


def test_empty_session_fails_before_signing_in() -> None:
    req = request()
    req["transcript"]["segments"] = []
    code, got = answer(json.dumps(req).encode(), never_connect)
    assert code == 1 and "nothing was said" in got["error"]


def test_stray_prints_stay_off_stdout(capsys: pytest.CaptureFixture[str]) -> None:
    @asynccontextmanager
    async def chatty(settings: Any) -> AsyncIterator[Any]:
        print("Opening https://example.invalid/authorize ...")  # as a sign-in might
        raise PluginError("stop here")
        yield  # pragma: no cover

    code, got = answer(request_bytes(), chatty)
    assert code == 1 and got["error"] == "stop here"
    assert "Opening" in capsys.readouterr().err


def test_parse_request_reads_go_times_and_ignores_unknown_fields() -> None:
    req = request(previous={"id": "t-1", "revision": "k", "published_at": "2026-11-13T15:00:00Z", "new": 1}, extra=True)
    req["transcript"]["segments"][0]["unknown"] = "x"
    parsed = parse_request(json.dumps(req))
    assert parsed.previous is not None and parsed.previous.id == "t-1" and parsed.previous.revision == "k"
    assert parsed.transcript is not None and parsed.transcript.segments[0].you is True
    assert parsed.transcript.attendees == ("Kai Moreno",)
    assert parse_time("2026-11-13T09:30:00Z").isoformat() == "2026-11-13T09:30:00+00:00"
    assert parse_time("2026-11-13T09:30:00.123456789+05:30").isoformat() == "2026-11-13T09:30:00.123456+05:30"
    assert parse_time("2026-11-13T09:30:00.5Z").microsecond == 500000
    assert parse_time("0001-01-01T00:00:00Z") is None
    assert parse_time("yesterday") is None


def test_preview_sends_nothing() -> None:
    out = io.StringIO()
    assert cli.run_preview(io.BytesIO(request_bytes()), out) == 0
    text = out.getvalue()
    assert "nothing is sent" in text
    fields = json.loads(text.split("# content (WebVTT):")[0].split("\n", 1)[1])
    assert fields["title"] == "Planning sync"
    assert fields["started_at"] == "2026-11-13T14:30:00.482910Z"
    assert fields["idempotency_key"].startswith("tomoe-")
    assert "<v Robin Vale>Shall we start?" in text


def test_config_prints_a_publish_entry(monkeypatch: pytest.MonkeyPatch) -> None:
    tomllib = pytest.importorskip("tomllib")  # Python 3.11+
    monkeypatch.setattr(sys, "argv", ["/opt/venvs/tomoe-mark/bin/tomoe-mark", "config"])
    out = io.StringIO()
    cli.run_config("mark", 'Robin "R" Vale', out)
    entry = tomllib.loads(out.getvalue())["publish"][0]
    assert entry == {
        "name": "mark",
        "command": ["/opt/venvs/tomoe-mark/bin/tomoe-mark"],
        "auto": False,
        "settings": {"you_name": 'Robin "R" Vale', "profile": "tomoe"},
    }


def test_pat_file_must_be_private(tmp_path: Path) -> None:
    pat = tmp_path / "pat"
    pat.write_text("  a.b.c\n")
    pat.chmod(0o644)
    with pytest.raises(PluginError, match="chmod 600"):
        auth.read_pat_file(str(pat))
    pat.chmod(0o600)
    assert auth.read_pat_file(str(pat)) == "a.b.c"
    with pytest.raises(PluginError):
        auth.read_pat_file(str(tmp_path / "missing"))


def fake_jwt() -> str:
    import base64

    def part(d: dict[str, Any]) -> str:
        return base64.urlsafe_b64encode(json.dumps(d).encode()).decode().rstrip("=")

    return ".".join([part({"alg": "none"}), part({"sub": "u", "instance": "i"}), "sig"])


def test_connect_prefers_opal_pat(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    monkeypatch.setenv("OPAL_PAT", fake_jwt())

    async def go() -> Any:
        async with auth.connect({"pat_file": str(tmp_path / "unused")}) as client:
            return client._auth

    used = asyncio.run(go())
    assert isinstance(used, PATAuth)
    assert "redacted" in repr(used)


def test_connect_without_credentials_says_to_log_in(monkeypatch: pytest.MonkeyPatch) -> None:
    # Any request the sign-in made would fail the test: nothing may reach Opal.
    def offline(req: httpx.Request) -> httpx.Response:
        raise AssertionError(f"tried to reach {req.url}")

    real = auth.browser_auth

    def offline_auth(settings: Any) -> AuthorizationCodeAuth:
        a = real(settings)
        assert a._profile == "tomoe"
        return AuthorizationCodeAuth(
            base_url=a.base_url, profile="tomoe", http_client=httpx.AsyncClient(transport=httpx.MockTransport(offline))
        )

    monkeypatch.setattr(auth, "browser_auth", offline_auth)

    async def go() -> None:
        async with auth.connect({}):
            pass

    with pytest.raises(PluginError, match="tomoe-mark login"):
        asyncio.run(go())
    assert not os.path.exists(os.path.join(os.environ["OPAL_CONFIG_DIR"], "credentials.json"))


def test_custom_base_url_without_issuer_says_so() -> None:
    async def go() -> None:
        async with auth.connect({"base_url": "http://127.0.0.1:9"}):
            pass

    with pytest.raises(PluginError, match="set issuer in the settings, or use a PAT"):
        asyncio.run(go())
