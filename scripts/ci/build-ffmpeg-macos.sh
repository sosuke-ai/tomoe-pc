#!/usr/bin/env bash
# Build the ffmpeg that Tomoe.app ships in Contents/MacOS, so a Mac without
# Homebrew still saves meeting audio, re-transcribes and replays sessions.
#
# From the release tarball (pinned by sha256; it is the one signed by the
# FFmpeg release key FCF986EA15E6E293A5644F10B4322F04D67658D8), LGPL only,
# linking nothing outside macOS itself. Everything Tomoe runs ffmpeg for is
# covered: decoding any audio, amix, AAC into .m4a (ipod), and wav / s16le /
# f32le out. Encoders and muxers are cut to those; decoders, demuxers and
# filters are kept whole so any file a user imports still decodes.
#
# Usage: scripts/ci/build-ffmpeg-macos.sh <out-dir>   (writes <out-dir>/ffmpeg)
set -euo pipefail

version=7.1.1
sha256=733984395e0dbbe5c046abda2dc49a5544e7e0e1e2366bba849222ae9e3a03b1
out=${1:?usage: $0 <out-dir>}
mkdir -p "$out"
out=$(cd "$out" && pwd -P)
work=$(mktemp -d)

curl -fsSL --retry 3 -o "$work/ffmpeg.tar.xz" "https://ffmpeg.org/releases/ffmpeg-$version.tar.xz"
echo "$sha256  $work/ffmpeg.tar.xz" | shasum -a 256 -c -
tar -C "$work" -xJf "$work/ffmpeg.tar.xz"
cd "$work/ffmpeg-$version"

min=${MACOSX_DEPLOYMENT_TARGET:-14.0}
./configure \
	--prefix="$work/install" \
	--cc=clang --arch=arm64 \
	--extra-cflags="-mmacosx-version-min=$min" --extra-ldflags="-mmacosx-version-min=$min" \
	--disable-autodetect --enable-pthreads --enable-zlib \
	--disable-network --disable-doc --disable-debug \
	--disable-ffplay --disable-ffprobe --disable-avdevice \
	--disable-encoders --enable-encoder=aac,pcm_s16le,pcm_f32le \
	--disable-muxers --enable-muxer=ipod,mp4,mov,wav,pcm_s16le,pcm_f32le
make -j"$(sysctl -n hw.ncpu)"
install -m 755 ffmpeg "$out/ffmpeg"
cp COPYING.LGPLv2.1 "$out/ffmpeg-LICENSE.txt"
otool -L "$out/ffmpeg"
"$out/ffmpeg" -hide_banner -version | head -3
