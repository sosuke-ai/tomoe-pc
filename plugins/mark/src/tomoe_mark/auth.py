"""Signing in to Mark. Tokens are never printed or logged.

A push uses the first of these that is set up:

1. ``OPAL_PAT``: a Personal Access Token in the environment.
2. ``pat_file``: a file holding a PAT, readable by its owner only.
3. A browser sign-in made earlier with ``tomoe-mark login``, kept by the Opal
   SDK in its private credentials file under the profile ``profile``
   (default ``tomoe``) and refreshed without a browser.

A push never opens a browser: Tomoe may run it after a meeting, with nobody
there. Without any of the three it fails, saying to run ``tomoe-mark login``.
"""

from __future__ import annotations

import os
import stat
from collections.abc import AsyncIterator, Mapping
from contextlib import asynccontextmanager
from pathlib import Path
from typing import Any

from opal_agent_sdk import (
    AuthorizationCodeAuth,
    OpalClient,
    OpalConfig,
    OpalLoginRequiredError,
    PATAuth,
)

from tomoe_mark.protocol import PluginError

#: The sign-in profile used unless the settings name another: tomoe-mark's own,
#: apart from other Opal tools' default one.
DEFAULT_PROFILE = "tomoe"

#: The largest PAT file read.
MAX_PAT_FILE = 64 * 1024


def _setting(settings: Mapping[str, Any], key: str) -> str | None:
    value = settings.get(key)
    return value.strip() if isinstance(value, str) and value.strip() else None


def read_pat_file(path: str) -> str:
    """The PAT in path. Refused when other users could read the file."""
    p = Path(os.path.expanduser(path))
    try:
        info = p.stat()
    except OSError as exc:
        raise PluginError(f"pat_file {path}: {exc.strerror or exc}") from exc
    if not stat.S_ISREG(info.st_mode):
        raise PluginError(f"pat_file {path} is not a file")
    if info.st_mode & 0o077:
        raise PluginError(f"pat_file {path} can be read by other users: run chmod 600 {path}")
    if info.st_size > MAX_PAT_FILE:
        raise PluginError(f"pat_file {path} is too big to hold a token")
    token = p.read_text(encoding="utf-8").strip()
    if not token:
        raise PluginError(f"pat_file {path} is empty")
    return token


def browser_auth(settings: Mapping[str, Any]) -> AuthorizationCodeAuth:
    """The browser sign-in for these settings (``profile``, ``base_url``,
    ``issuer``)."""
    overrides: dict[str, Any] = {"profile": _setting(settings, "profile") or DEFAULT_PROFILE}
    for key in ("base_url", "issuer"):
        value = _setting(settings, key)
        if value:
            overrides[key] = value
    try:
        return AuthorizationCodeAuth.from_env(**overrides)
    except ValueError as exc:  # e.g. no sign-in issuer known for a custom base_url
        raise PluginError(f"browser sign-in isn't set up: {exc} (set issuer in the settings, or use a PAT)") from exc


@asynccontextmanager
async def connect(settings: Mapping[str, Any]) -> AsyncIterator[OpalClient]:
    """An ``OpalClient`` for a push; see the module docstring for the order."""
    base_url = _setting(settings, "base_url")
    pat = os.environ.get("OPAL_PAT", "").strip()
    pat_file = _setting(settings, "pat_file")
    if not pat and pat_file:
        pat = read_pat_file(pat_file)
    if pat:
        try:
            config = OpalConfig.from_pat(pat, base_url=base_url) if base_url else None
        except ValueError as exc:
            raise PluginError("the PAT doesn't look like an Opal token") from exc
        async with OpalClient(auth=PATAuth(pat), config=config) as client:
            yield client
        return

    async with browser_auth(settings) as auth:
        try:
            await auth.resume()  # never opens a browser
        except OpalLoginRequiredError as exc:
            raise PluginError(
                "not signed in to Mark: run `tomoe-mark login` once (or set OPAL_PAT, or pat_file)"
            ) from exc
        async with OpalClient(auth=auth) as client:
            yield client
