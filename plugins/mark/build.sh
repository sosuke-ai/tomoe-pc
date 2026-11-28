#!/usr/bin/env bash
# Build tomoe-mark as one self-contained executable, dist/tomoe-mark, with
# PyInstaller. Run it with a Python that has requirements-build.lock
# installed (PYTHON, default python3); `make plugin-mark` does.
#
#   ./build.sh [version]   version: what `tomoe-mark --version` says
#                          (default: pyproject.toml's)
set -euo pipefail
cd "$(dirname "$0")"
PY=${PYTHON:-python3}

version=${1:-}
if [ -z "$version" ]; then
	version=$(sed -n 's/^version = "\(.*\)"$/\1/p' pyproject.toml | head -1)
fi
case $version in
'' | *[!A-Za-z0-9._+-]*)
	echo "build.sh: bad version '$version'" >&2
	exit 2
	;;
esac

# Baked into the binary, then removed: the source tree keeps pyproject's.
printf 'VERSION = "%s"\n' "$version" >src/tomoe_mark/_build.py
trap 'rm -f src/tomoe_mark/_build.py' EXIT

# Strip symbols on Linux (setup-python's libpython carries them: 35 MB
# against 22); on macOS stripping would get in the way of signing.
# (A string, not an array: macOS's bash 3.2 calls an empty array unbound.)
strip=
if [ "$(uname -s)" = Linux ]; then strip=--strip; fi

rm -rf build/pyinstaller dist
"$PY" -m PyInstaller --onefile --name tomoe-mark --noconfirm --clean --log-level WARN ${strip:+"$strip"} \
	--paths src --distpath dist --workpath build/pyinstaller --specpath build/pyinstaller \
	--hidden-import tomoe_mark._build \
	--exclude-module tkinter --exclude-module pytest --exclude-module PyInstaller \
	src/tomoe_mark/__main__.py
echo "built dist/tomoe-mark $version ($(du -h dist/tomoe-mark | cut -f1))"
