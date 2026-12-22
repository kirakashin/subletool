#!/usr/bin/env bash
# Downloads the pinned ffmpeg builds that go into the Windows "_full" archives (see .goreleaser.yaml)
# into third_party/ffmpeg/windows_<arch>/ (git-ignored).
#   scripts/fetch-ffmpeg.sh              all architectures
#   scripts/fetch-ffmpeg.sh amd64        one of them
#
# LGPL shared builds: FFmpeg is a separate program that SubLETool runs, never linked into it.
# To update: take a month-end release of BtbN/FFmpeg-Builds (daily ones are deleted after two weeks),
# then change TAG, VERSION and both checksums.
set -euo pipefail
cd "$(dirname "$0")/.."

TAG=autobuild-2026-11-30-12-45
VERSION=n9.1-7-gb19b76de55
COMMIT=b19b76de55
BRANCH=9.1

fetch() { # <go arch> <BtbN arch> <sha256>
  local dest="third_party/ffmpeg/windows_$1" name="ffmpeg-$VERSION-$2-lgpl-shared-$BRANCH"
  if [ "$(cat "$dest/.version" 2>/dev/null)" = "$3" ]; then echo "ffmpeg windows_$1: up to date"; return; fi
  local tmp; tmp=$(mktemp -d)
  curl -fsSL --retry 3 -o "$tmp/f.zip" "https://github.com/BtbN/FFmpeg-Builds/releases/download/$TAG/$name.zip"
  echo "$3  $tmp/f.zip" | sha256sum -c - >/dev/null
  unzip -q "$tmp/f.zip" -d "$tmp"
  rm -rf "$dest"; mkdir -p "$dest"
  cp "$tmp/$name"/bin/*.dll "$tmp/$name/bin/ffmpeg.exe" "$tmp/$name/bin/ffprobe.exe" "$dest/"
  cp "$tmp/$name/LICENSE.txt" "$dest/LICENSE.txt"
  cat > "$dest/README.txt" <<TXT
FFmpeg $VERSION, unmodified build by BtbN, licensed under the LGPL (see LICENSE.txt).
FFmpeg is a separate program; SubLETool runs it to read subtitle tracks.
You may replace these files with your own build, or delete this folder to use the ffmpeg from PATH.

FFmpeg source:  https://github.com/FFmpeg/FFmpeg/tree/$COMMIT
Build scripts:  https://github.com/BtbN/FFmpeg-Builds/tree/$TAG
Binary build:   https://github.com/BtbN/FFmpeg-Builds/releases/tag/$TAG
TXT
  echo "$3" > "$dest/.version"
  rm -rf "$tmp"
  echo "ffmpeg windows_$1: $VERSION"
}

want=${1:-all}
if [ "$want" = all ] || [ "$want" = amd64 ]; then fetch amd64 win64 6a8af335105d39a89a4314b03d913e5e2d37a54301ba3c88e9d4a02b04fdced7; fi
if [ "$want" = all ] || [ "$want" = arm64 ]; then fetch arm64 winarm64 91171f33f07b04caa67289f8b84f95f67f33ced6a508def30188d635eb081a8e; fi
