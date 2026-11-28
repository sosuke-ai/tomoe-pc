"""The ``tomoe-mark`` command.

    tomoe-mark            what Tomoe runs: one request on stdin, one answer on stdout
    tomoe-mark login      sign in to Mark with your browser (once)
    tomoe-mark logout     sign out and forget the session
    tomoe-mark preview    show what a request would upload; sends nothing
    tomoe-mark config     print the [[publish]] entry for Tomoe's config.toml
"""

from __future__ import annotations

import argparse
import asyncio
import contextlib
import json
import os
import shutil
import sys
import traceback
from collections.abc import Callable
from typing import IO, Any

from opal_agent_sdk import (
    OpalAuthError,
    OpalError,
    OpalNotPermittedError,
    OpalUnsupportedError,
)

from tomoe_mark import __version__, auth
from tomoe_mark.protocol import MAX_REQUEST_BYTES, PluginError, Receipt, Request, parse_request, response
from tomoe_mark.push import Settings, prepare, publish, unpublish

Connect = Callable[..., Any]


def describe_error(exc: OpalError) -> str:
    """An SDK error as one line for the user."""
    detail = str(exc)
    if isinstance(exc, OpalNotPermittedError):
        return f"Mark: not permitted: {detail}"
    if isinstance(exc, OpalAuthError):
        return f"Mark refused the sign-in: {detail} (run `tomoe-mark login` again, or check the PAT)"
    if isinstance(exc, OpalUnsupportedError) and exc.code == "transcript_format":
        line = (exc.payload or {}).get("line")
        where = f" (line {line})" if line else ""
        return f"Mark couldn't read the transcript{where}: {detail}"
    if exc.code:
        return f"Mark: {detail} ({exc.code})"
    return f"Mark: {detail}"


async def handle(req: Request, connect: Connect = auth.connect) -> Receipt | None:
    """Do what req asks; the receipt for a publish, ``None`` for an unpublish."""
    if req.action == "publish":
        if req.transcript is None:
            raise PluginError("the request has no transcript")
        prepare(req.transcript, Settings.from_mapping(req.settings))  # fail before signing in
        async with connect(req.settings) as client:
            return await publish(client.transcripts, req)
    if req.action == "unpublish":
        if req.previous is None:
            raise PluginError("nothing to delete: this session has no receipt from Mark")
        async with connect(req.settings) as client:
            await unpublish(client.transcripts, req)
            return None
    raise PluginError(f"unknown action {req.action!r}")


def run_protocol(stdin: IO[bytes], stdout: IO[str], connect: Connect = auth.connect) -> int:
    """Answer one request. Only the answer goes to stdout; anything else
    printed meanwhile (by the SDK too) goes to stderr, Tomoe's log."""
    receipt: Receipt | None = None
    error: str | None = None
    with contextlib.redirect_stdout(sys.stderr):
        try:
            req = parse_request(stdin.read(MAX_REQUEST_BYTES + 1))
            receipt = asyncio.run(handle(req, connect))
        except PluginError as exc:
            error = str(exc)
        except OpalError as exc:
            error = describe_error(exc)
        except Exception as exc:  # noqa: BLE001 - every failure must reach Tomoe as an answer
            traceback.print_exc(file=sys.stderr)
            error = f"unexpected error: {exc.__class__.__name__}: {exc}"
    print(response(receipt=receipt, error=error), file=stdout, flush=True)
    return 1 if error else 0


def run_preview(stdin: IO[bytes], stdout: IO[str]) -> int:
    """Print what publishing a request would upload. Nothing is sent."""
    try:
        req = parse_request(stdin.read(MAX_REQUEST_BYTES + 1))
        if req.action != "publish" or req.transcript is None:
            raise PluginError("preview needs a publish request (tomoe session publish <id> --dry-run)")
        up = prepare(req.transcript, Settings.from_mapping(req.settings))
    except PluginError as exc:
        print(f"tomoe-mark: {exc}", file=sys.stderr)
        return 1
    print("# tomoe-mark preview: nothing is sent. A push would upload to Mark:", file=stdout)
    print(json.dumps(up.describe(), indent=2, ensure_ascii=False), file=stdout)
    if req.previous:
        print(f"# then delete the earlier copy {req.previous.id} if Mark makes a new one", file=stdout)
    print("# content (WebVTT):", file=stdout)
    print(up.content, file=stdout)
    return 0


def run_config(name: str, you_name: str | None, stdout: IO[str]) -> int:
    """Print the [[publish]] entry that runs this tomoe-mark."""
    argv0 = sys.argv[0] if sys.argv and sys.argv[0] else "tomoe-mark"
    exe = os.path.abspath(shutil.which(argv0) or argv0)
    settings = [f"profile = {json.dumps(auth.DEFAULT_PROFILE)}"]
    if you_name:
        settings.insert(0, f"you_name = {json.dumps(you_name, ensure_ascii=False)}")
    print("# Add to ~/.config/tomoe/config.toml. Nothing is sent until you run", file=stdout)
    print(f"# `tomoe session publish <id> --to {name}` (or set auto = true).", file=stdout)
    print("[[publish]]", file=stdout)
    print(f"name = {json.dumps(name)}", file=stdout)
    print(f"command = [{json.dumps(exe)}]", file=stdout)
    print("auto = false", file=stdout)
    print(f"settings = {{ {', '.join(settings)} }}", file=stdout)
    return 0


async def _login(args: argparse.Namespace) -> int:
    settings = {"profile": args.profile, "base_url": args.base_url or ""}
    async with auth.browser_auth(settings) as a:
        if args.logout:
            revoked = await a.logout()
            print("Signed out " + ("on the server and locally." if revoked else "locally only."))
            return 0
        me = await a.login(force=args.force)
        print(f"Signed in to {a.base_url} (profile {args.profile}).")
        print(f"  user      {me.subject}")
        print(f"  instance  {me.instance_id or '(none)'}")
    return 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        prog="tomoe-mark", description="Send Tomoe meeting transcripts to Mark."
    )
    parser.add_argument("--version", action="version", version=f"tomoe-mark {__version__}")
    sub = parser.add_subparsers(dest="command")
    sub.add_parser("push", help="what Tomoe runs: one request on stdin, one answer on stdout")
    for verb, help_text in (("login", "sign in to Mark with your browser"), ("logout", "sign out")):
        p = sub.add_parser(verb, help=help_text)
        p.add_argument("--profile", default=auth.DEFAULT_PROFILE, help="sign-in profile (default: %(default)s)")
        p.add_argument("--base-url", help="Opal API gateway (default: OPAL_BASE_URL, else production)")
        if verb == "login":
            p.add_argument("--force", action="store_true", help="sign in again even with a session")
    sub.add_parser("preview", help="show what a request on stdin would upload; sends nothing")
    cfg = sub.add_parser("config", help="print the [[publish]] entry for Tomoe's config.toml")
    cfg.add_argument("--name", default="mark", help="the entry's name (default: %(default)s)")
    cfg.add_argument("--you-name", help="your name, for your own lines (instead of 'You')")
    args = parser.parse_args(argv)

    if args.command in (None, "push"):
        return run_protocol(sys.stdin.buffer, sys.stdout)
    if args.command == "preview":
        return run_preview(sys.stdin.buffer, sys.stdout)
    if args.command == "config":
        return run_config(args.name, args.you_name, sys.stdout)
    args.logout = args.command == "logout"
    args.force = getattr(args, "force", False)
    try:
        return asyncio.run(_login(args))
    except PluginError as exc:
        print(f"tomoe-mark: {exc}", file=sys.stderr)
        return 1
    except OpalError as exc:
        print(f"tomoe-mark: {describe_error(exc)}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
