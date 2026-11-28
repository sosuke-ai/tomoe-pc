#!/usr/bin/env bash
# Unzip the tester zip somewhere fresh and run what's inside, to prove the
# bundled sherpa-onnx / ONNX Runtime dylibs load from the bundle itself and
# not from the build machine. Runs only commands that download nothing:
# `tomoe status` lists audio devices but never opens one.
#
# Usage: scripts/ci/smoke-macos-bundle.sh dist/Tomoe-macos-arm64.zip [cli|gui]
set -euo pipefail

zip=${1:?usage: $0 path/to/Tomoe-macos-arm64.zip [cli|gui]}
mode=${2:-cli}
# Physical path: dyld reports where it loaded each library from with
# symlinks (/var -> /private/var) resolved.
work=$(cd "$(mktemp -d)" && pwd -P)
ditto -x -k "$zip" "$work"
app="$work/Tomoe.app"
cli="$app/Contents/MacOS/tomoe"
gui="$app/Contents/MacOS/tomoe-gui"

# Keep the smoke run's config/models/sessions out of the runner's home.
export XDG_CONFIG_HOME="$work/config" XDG_DATA_HOME="$work/data"

if [ "$mode" = cli ]; then
echo "== dylibs the CLI loads"
DYLD_PRINT_LIBRARIES=1 "$cli" version 2>"$work/dyld.txt"
grep -Ei 'sherpa|onnx' "$work/dyld.txt" || { echo "PROBLEM: dyld loaded no sherpa-onnx/ONNX Runtime dylib"; exit 1; }
if grep -Ei 'sherpa|onnx' "$work/dyld.txt" | grep -v "/Tomoe.app/Contents/Frameworks/"; then
	echo "PROBLEM: a sherpa-onnx/ONNX Runtime dylib loaded from outside the bundle"
	exit 1
fi

echo
echo "== tomoe --help"
"$cli" --help
echo
echo "== tomoe model status"
"$cli" model status || echo "(exit $?: expected, no models on a fresh machine)"
echo
echo "== tomoe status"
"$cli" status || echo "(exit $?)"

echo
echo "CLI smoke test passed"
exit 0
fi

echo "== tomoe-gui: launch for 20s"
# The GUI starts its first-run model download straight away; 20 seconds is
# enough to show it starts, loads its dylibs and stays up, then it is killed.
DYLD_PRINT_LIBRARIES=1 "$gui" 2>"$work/gui-dyld.txt" &
pid=$!
sleep 20
if kill -0 "$pid" 2>/dev/null; then
	echo "tomoe-gui still running after 20s (pid $pid)"
	kill "$pid" || true
	wait "$pid" 2>/dev/null || true
	gui_ok=1
else
	wait "$pid" && status=0 || status=$?
	echo "PROBLEM: tomoe-gui exited early with status $status"
	gui_ok=0
fi
grep -Ei 'sherpa|onnx|WebKit.framework' "$work/gui-dyld.txt" | sort -u || true
echo "-- ~/Library/Logs/Tomoe/tomoe-gui.log (tail)"
tail -n 40 "$HOME/Library/Logs/Tomoe/tomoe-gui.log" 2>/dev/null || echo "(no log file)"
[ "$gui_ok" -eq 1 ]
echo
echo "GUI smoke test passed"
