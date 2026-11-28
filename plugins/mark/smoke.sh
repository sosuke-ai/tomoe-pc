#!/usr/bin/env bash
# Smoke-test a built tomoe-mark without signing in or reaching the network:
# no credentials, an empty SDK config folder, and every proxy pointed at a
# dead port, so any request would fail the test.
#
#   ./smoke.sh <tomoe-mark> [expected-version]
set -euo pipefail
cd "$(dirname "$0")"
bin=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
want=${2:-}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
run() {
	env -u OPAL_PAT -u OPAL_BASE_URL OPAL_CONFIG_DIR="$tmp/opal" \
		HTTPS_PROXY=http://127.0.0.1:9 HTTP_PROXY=http://127.0.0.1:9 ALL_PROXY=http://127.0.0.1:9 \
		"$bin" "$@"
}
fail() {
	echo "smoke: $*" >&2
	exit 1
}

got=$(run --version)
echo "$got"
[ -z "$want" ] || [ "$got" = "tomoe-mark $want" ] || fail "--version: want 'tomoe-mark $want'"

# --dry-run: what Tomoe's request would upload.
run --dry-run <tests/data/request.json >"$tmp/dry.txt" || fail "--dry-run failed"
grep -q '^# tomoe-mark --dry-run: nothing is sent' "$tmp/dry.txt" || fail "--dry-run: no header"
grep -q '"idempotency_key": "tomoe-0b9f6c1e-0000-4000-8000-000000000001-[0-9a-f]\{16\}"' "$tmp/dry.txt" || fail "--dry-run: no key"
grep -q '<v Robin Vale>Shall we start?</v>' "$tmp/dry.txt" || fail "--dry-run: no WebVTT"

# The protocol with no credentials: one JSON answer saying to sign in. This
# loads the SDK's sign-in code inside the binary, offline.
if run <tests/data/request.json >"$tmp/answer.json"; then fail "a push with no credentials succeeded"; fi
grep -q '"error": "not signed in to Mark: run `tomoe-mark login`' "$tmp/answer.json" || fail "unexpected answer: $(cat "$tmp/answer.json")"

echo "smoke: ok"
