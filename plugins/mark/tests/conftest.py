"""Shared test helpers. Every transcript here is synthetic: made-up people and lines."""

from __future__ import annotations

import json
from typing import Any

import pytest

SESSION_ID = "0b9f6c1e-0000-4000-8000-000000000001"


def request(**overrides: Any) -> dict[str, Any]:
    """A publish request as Tomoe sends it (protocol v1)."""
    req: dict[str, Any] = {
        "version": 1,
        "action": "publish",
        "publisher": "mark",
        "settings": {"you_name": "Robin Vale"},
        "transcript": {
            "session_id": SESSION_ID,
            "title": "Planning sync",
            "started_at": "2026-11-13T09:30:00.48291-05:00",
            "ended_at": "2026-11-13T10:00:00-05:00",
            "duration_seconds": 1800,
            "platform": "Teams",
            "language": "en",
            "attendees": [{"name": "Kai Moreno"}],
            "segments": [
                {"start_ms": 500, "end_ms": 1750, "speaker": "You", "you": True, "text": "Shall we start?"},
                {"start_ms": 2000, "end_ms": 4200, "speaker": "Kai Moreno", "text": "Yes. The release --> Friday."},
                {"start_ms": 5000, "end_ms": 6000, "speaker": "Person 2", "text": "Sounds good & <fine>."},
            ],
        },
    }
    req.update(overrides)
    return req


def request_bytes(**overrides: Any) -> bytes:
    return json.dumps(request(**overrides)).encode()


@pytest.fixture(autouse=True)
def _no_real_credentials(monkeypatch: pytest.MonkeyPatch, tmp_path: Any) -> None:
    """Never read the user's PAT or Opal sign-in: an empty config dir, no OPAL_* env."""
    for name in ("OPAL_PAT", "OPAL_BASE_URL", "OPAL_OAUTH_PROFILE", "OPAL_AUTH_ISSUER"):
        monkeypatch.delenv(name, raising=False)
    monkeypatch.setenv("OPAL_CONFIG_DIR", str(tmp_path / "opal-config"))
