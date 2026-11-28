#!/usr/bin/env bash
# Unzip the tester zip somewhere fresh and run what's inside, to prove the
# bundled sherpa-onnx / ONNX Runtime dylibs load from the bundle itself and
# not from the build machine. Runs only commands that download nothing:
# `tomoe status` lists audio devices but never opens one.
#
# The e2e mode goes further: fetches the transcription models (into
# $MODEL_CACHE when set, so CI can cache them), has `say` speak a sentence,
# and transcribes it with the bundled CLI and ffmpeg under the minimal PATH
# a Dock-launched app gets.
#
# Usage: scripts/ci/smoke-macos-bundle.sh dist/Tomoe-macos-arm64.zip [cli|gui|e2e]
set -euo pipefail

zip=${1:?usage: $0 path/to/Tomoe-macos-arm64.zip [cli|gui|e2e]}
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

if [ "$mode" = e2e ]; then
models="$XDG_DATA_HOME/tomoe/models"
cache=${MODEL_CACHE:-$work/model-cache}
mkdir -p "$models" "$cache"
fetch() {
	local f="$cache/${1##*/}"
	[ -s "$f" ] || { curl -fsSL --retry 3 -o "$f.part" "$1" && mv "$f.part" "$f"; }
	echo "$f"
}
base=https://github.com/k2-fsa/sherpa-onnx/releases/download
tar -C "$models" -xjf "$(fetch $base/asr-models/sherpa-onnx-nemo-parakeet-tdt-0.6b-v3-int8.tar.bz2)"
tar -C "$models" -xjf "$(fetch $base/speaker-segmentation-models/sherpa-onnx-pyannote-segmentation-3-0.tar.bz2)"
cp "$(fetch $base/asr-models/silero_vad.onnx)" "$models/"
cp "$(fetch $base/speaker-recongition-models/3dspeaker_speech_eres2net_base_sv_zh-cn_3dspeaker_16k.onnx)" "$models/"
"$cli" model status

ff="$app/Contents/MacOS/ffmpeg"
if [ ! -x "$ff" ]; then echo "PROBLEM: no bundled ffmpeg"; exit 1; fi
echo
echo "== bundled ffmpeg"
"$ff" -hide_banner -version | head -1
say -o "$work/speech.aiff" "Hello from Tomoe. This is a quick test of speech recognition on a Mac."
"$ff" -v error -y -i "$work/speech.aiff" -ar 16000 -ac 1 "$work/speech.wav"
# The same two-track M4A session.SaveAudioM4A writes, then read back the way
# re-transcription does.
"$ff" -v error -y -i "$work/speech.wav" -i "$work/speech.wav" \
	-filter_complex "[0:a][1:a]amix=inputs=2:duration=longest[mixed]" \
	-map "[mixed]" -map 0:a -map 1:a -c:a aac -b:a 128k "$work/audio.m4a"
bytes=$("$ff" -v error -i "$work/audio.m4a" -map 0:a:2 -ar 16000 -ac 1 -f s16le -acodec pcm_s16le - | wc -c | tr -d " ")
echo "decoded monitor track: $bytes bytes"
[ "$bytes" -gt 0 ]

# A Dock-launched app's PATH: ffmpeg must come from the bundle.
for f in speech.wav audio.m4a; do
	echo
	echo "== tomoe transcribe $f"
	PATH=/usr/bin:/bin:/usr/sbin:/sbin "$cli" transcribe "$work/$f" | tee "$work/out.txt"
	grep -qi "speech recognition" "$work/out.txt" || { echo "PROBLEM: transcript of $f is wrong"; exit 1; }
done
echo
echo "End-to-end transcription test passed"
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
echo "-- ~/Library/Logs/Tomoe/tomoe-gui.log, without dyld's lines"
grep -v 'dyld\[' "$HOME/Library/Logs/Tomoe/tomoe-gui.log" 2>/dev/null | tail -n 40 || echo "(no log file)"
[ "$gui_ok" -eq 1 ]
echo
echo "GUI smoke test passed"
