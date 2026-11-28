"""The ``tomoe-mark`` command.

    tomoe-mark              what Tomoe runs: one request on stdin, one answer on stdout
    tomoe-mark --dry-run    show what a request on stdin would upload; no sign-in, no network
    tomoe-mark login        sign in to Mark with your browser (once)
    tomoe-mark logout       sign out and forget the session
    tomoe-mark config       print the [[publish]] entry for Tomoe's config.toml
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


def run_dry_run(stdin: IO[bytes], stdout: IO[str]) -> int:
    """Print what a request would do in Mark. Signs in to nothing, sends nothing."""
    try:
        req = parse_request(stdin.read(MAX_REQUEST_BYTES + 1))
        if req.action == "unpublish":
            if req.previous is None:
                raise PluginError("nothing to delete: the request has no previous receipt")
            print(f"# tomoe-mark --dry-run: nothing is sent. Would delete transcript {req.previous.id} from Mark.", file=stdout)
            return 0
        if req.action != "publish" or req.transcript is None:
            raise PluginError(f"unknown action {req.action!r}")
        up = prepare(req.transcript, Settings.from_mapping(req.settings))
    except PluginError as exc:
        print(f"tomoe-mark: {exc}", file=sys.stderr)
        return 1
    print("# tomoe-mark --dry-run: nothing is sent. A push would upload to Mark:", file=stdout)
    print(json.dumps(up.describe(), indent=2, ensure_ascii=False), file=stdout)
    if req.previous:
        print(f"# then delete the earlier copy {req.previous.id} if Mark makes a new one", file=stdout)
    print("# content (WebVTT, from Tomoe):", file=stdout)
    print(up.content, file=stdout, end="" if up.content.endswith("\n") else "\n")
    return 0


def run_config(name: str, stdout: IO[str]) -> int:
    """Print the [[publish]] entry for this tomoe-mark."""
    argv0 = sys.argv[0] if sys.argv and sys.argv[0] else "tomoe-mark"
    exe = os.path.abspath(shutil.which(argv0) or argv0)
    found = shutil.which("tomoe-mark")
    print("# Add to ~/.config/tomoe/config.toml. Nothing is sent until you run", file=stdout)
    print("# `tomoe session publish <id>` (or set auto = true).", file=stdout)
    print("[[publish]]", file=stdout)
    print(f"name = {json.dumps(name)}", file=stdout)
    if name != "mark" or not found or os.path.abspath(found) != exe:
        # Tomoe finds tomoe-<name> beside itself or on PATH; else say where.
        print(f"command = [{json.dumps(exe)}]", file=stdout)
    print("auto = false", file=stdout)
    print(f"settings = {{ profile = {json.dumps(auth.DEFAULT_PROFILE)} }}", file=stdout)
    print("# Your own lines are named by [output] your_name in the same file.", file=stdout)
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
    parser.add_argument(
        "--dry-run",
        action="store_true",
        help="read a request on stdin and print what would be uploaded; no sign-in, no network",
    )
    sub = parser.add_subparsers(dest="command")
    sub.add_parser("push", help="what Tomoe runs: one request on stdin, one answer on stdout")
    for verb, help_text in (("login", "sign in to Mark with your browser"), ("logout", "sign out")):
        p = sub.add_parser(verb, help=help_text)
        p.add_argument("--profile", default=auth.DEFAULT_PROFILE, help="sign-in profile (default: %(default)s)")
        p.add_argument("--base-url", help="Opal API gateway (default: OPAL_BASE_URL, else production)")
        if verb == "login":
            p.add_argument("--force", action="store_true", help="sign in again even with a session")
    cfg = sub.add_parser("config", help="print the [[publish]] entry for Tomoe's config.toml")
    cfg.add_argument("--name", default="mark", help="the entry's name (default: %(default)s)")
    args = parser.parse_args(argv)

    if args.dry_run:
        if args.command not in (None, "push"):
            parser.error("--dry-run goes with a request on stdin, not with " + args.command)
        return run_dry_run(sys.stdin.buffer, sys.stdout)
    if args.command in (None, "push"):
        return run_protocol(sys.stdin.buffer, sys.stdout)
    if args.command == "config":
        return run_config(args.name, sys.stdout)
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
