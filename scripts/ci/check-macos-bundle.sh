#!/usr/bin/env bash
# Check that a built Tomoe.app can run on a Mac that has never seen the
# build machine: every Mach-O inside is arm64 and signed, every library it
# links is either part of macOS or shipped in Contents/Frameworks, and no
# load path points back at the build machine (the Go module cache, Homebrew).
#
# Usage: [EXPECT_VERSION=1.2.0] scripts/ci/check-macos-bundle.sh build/darwin/Tomoe.app
set -euo pipefail

app=${1:?usage: $0 path/to/Tomoe.app}
contents="$app/Contents"
frameworks="$contents/Frameworks"
fail=0
problem() { echo "PROBLEM: $*"; fail=1; }

echo "== Bundle layout"
find "$app" -print | sed "s|^$app|Tomoe.app|" | sort
du -sh "$app"

echo
echo "== Info.plist"
plutil -lint "$contents/Info.plist"
plutil -p "$contents/Info.plist"
for key in CFBundleExecutable CFBundleIdentifier LSMinimumSystemVersion \
	NSMicrophoneUsageDescription NSScreenCaptureUsageDescription NSAppleEventsUsageDescription; do
	/usr/libexec/PlistBuddy -c "Print :$key" "$contents/Info.plist" >/dev/null 2>&1 ||
		problem "Info.plist has no $key"
done
if [ -n "${EXPECT_VERSION:-}" ]; then
	got=$(/usr/libexec/PlistBuddy -c "Print :CFBundleShortVersionString" "$contents/Info.plist")
	[ "$got" = "$EXPECT_VERSION" ] || problem "Info.plist version is $got, want $EXPECT_VERSION"
	"$contents/MacOS/tomoe" version | grep -qF "$EXPECT_VERSION" || problem "tomoe version doesn't say $EXPECT_VERSION"
fi
exe=$(/usr/libexec/PlistBuddy -c "Print :CFBundleExecutable" "$contents/Info.plist")
[ -x "$contents/MacOS/$exe" ] || problem "CFBundleExecutable $exe is not in Contents/MacOS"

machos=()
while IFS= read -r f; do
	if file "$f" | grep -q 'Mach-O'; then machos+=("$f"); fi
done < <(find "$contents/MacOS" "$frameworks" -type f | sort)

for f in "${machos[@]}"; do
	name=${f#"$app/"}
	echo
	echo "== $name"
	file "$f"
	archs=$(lipo -archs "$f")
	echo "archs: $archs"
	case " $archs " in *" arm64 "*) ;; *) problem "$name has no arm64 slice" ;; esac

	echo "-- otool -L"
	otool -L "$f"
	echo "-- LC_RPATH"
	otool -l "$f" | awk '/cmd LC_RPATH/ {getline; getline; print "   " $2}'
	echo "-- LC_BUILD_VERSION"
	otool -l "$f" | awk '/cmd LC_BUILD_VERSION/ {for (i = 0; i < 4; i++) {getline; print "  " $0}}'

	while IFS= read -r rp; do
		case "$rp" in
		@executable_path/* | @loader_path* ) ;;
		*) problem "$name has rpath $rp outside the bundle" ;;
		esac
	done < <(otool -l "$f" | awk '/cmd LC_RPATH/ {getline; getline; print $2}')

	# Skip the first line (the file name) and, for a dylib, its own install name.
	while IFS= read -r dep; do
		case "$dep" in
		/System/Library/* | /usr/lib/*) ;;
		@rpath/* | @executable_path/../Frameworks/* | @loader_path/*)
			lib=${dep##*/}
			[ -f "$frameworks/$lib" ] || problem "$name needs $dep, which is not in Contents/Frameworks"
			;;
		*) problem "$name links $dep, which a clean Mac won't have" ;;
		esac
	done < <(otool -L "$f" | tail -n +2 | awk '{print $1}' | grep -v "^@rpath/${f##*/}\$" || true)

	echo "-- codesign -dv"
	codesign -dv --verbose=4 "$f" 2>&1 || problem "$name is not signed"
done

echo
echo "== codesign (bundle)"
codesign -dv --verbose=4 "$app" 2>&1
codesign --verify --deep --strict --verbose=2 "$app" 2>&1 || problem "bundle signature does not verify"
echo "-- spctl (expected to reject: ad-hoc signed, not notarized)"
spctl --assess --type execute --verbose=4 "$app" 2>&1 || true

echo
if [ "$fail" -ne 0 ]; then
	echo "Bundle check FAILED"
	exit 1
fi
echo "Bundle check passed: ${#machos[@]} Mach-O files, all arm64, signed, self-contained"
