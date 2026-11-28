"""Shared test helpers. Every transcript here is synthetic: made-up people and lines."""

from __future__ import annotations

import copy
import json
from pathlib import Path
from typing import Any

import pytest

SESSION_ID = "0b9f6c1e-0000-4000-8000-000000000001"


#: A request exactly as `tomoe session publish <id> --dry-run` printed it, for a
#: synthetic session (tests/data/request.json).
FIXTURE = Path(__file__).parent / "data" / "request.json"


def request(**overrides: Any) -> dict[str, Any]:
    """A publish request as Tomoe sends it (protocol v1), WebVTT included."""
    req: dict[str, Any] = json.loads(FIXTURE.read_text())
    req.update(copy.deepcopy(overrides))
    return req


def request_bytes(**overrides: Any) -> bytes:
    return json.dumps(request(**overrides)).encode()


@pytest.fixture(autouse=True)
def _no_real_credentials(monkeypatch: pytest.MonkeyPatch, tmp_path: Any) -> None:
    """Never read the user's PAT or Opal sign-in: an empty config dir, no OPAL_* env."""
    for name in ("OPAL_PAT", "OPAL_BASE_URL", "OPAL_OAUTH_PROFILE", "OPAL_AUTH_ISSUER"):
        monkeypatch.delenv(name, raising=False)
    monkeypatch.setenv("OPAL_CONFIG_DIR", str(tmp_path / "opal-config"))
