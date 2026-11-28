#!/usr/bin/env bash
# Print the path of the one regular file under a directory (a downloaded
# single-binary artifact, whatever its file is called), or fail.
#
# Usage: scripts/ci/single-file.sh <dir>
set -euo pipefail

dir=${1:?usage: $0 <dir>}
files=()
while IFS= read -r f; do files+=("$f"); done < <(find "$dir" -type f | sort)
if [ "${#files[@]}" -ne 1 ]; then
	echo "expected exactly one file in $dir, found ${#files[@]}:" >&2
	printf '  %s\n' "${files[@]}" >&2
	exit 1
fi
echo "${files[0]}"
