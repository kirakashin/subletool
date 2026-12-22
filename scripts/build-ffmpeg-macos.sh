#!/usr/bin/env bash
# Builds ffmpeg/ffprobe for SubLETool.app from the pinned source release into
# third_party/ffmpeg/darwin/ (git-ignored): universal binaries, macOS 12+. Runs on a Mac with Xcode tools.
#
# LGPL: neither --enable-gpl nor --enable-nonfree, no external libraries. FFmpeg is a separate
# program that SubLETool runs, never linked into it. Only subtitle encoders are built in.
# To update: change VERSION and SHA256 (check the .asc signature of the tarball first).
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION=9.1
SHA256=1a4d394ae63d190a526cd052eb4415c156b5c5e2df37efab41a7de0b8fde2433
MIN_MACOS=12.0

dest="$PWD/third_party/ffmpeg/darwin"
stamp=$(shasum -a 256 scripts/build-ffmpeg-macos.sh | cut -d' ' -f1)
if [ "$(cat "$dest/.version" 2>/dev/null)" = "$stamp" ]; then echo "ffmpeg darwin: up to date"; exit 0; fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -fsSL --retry 3 -o "$tmp/src.tar.xz" "https://ffmpeg.org/releases/ffmpeg-$VERSION.tar.xz"
echo "$SHA256  $tmp/src.tar.xz" | shasum -a 256 -c - >/dev/null
tar -xf "$tmp/src.tar.xz" -C "$tmp"
src="$tmp/ffmpeg-$VERSION"

options=(
  --disable-autodetect --enable-zlib
  --disable-doc --disable-debug --disable-ffplay --disable-network --disable-x86asm
  --disable-encoders --enable-encoder=ass,ssa,srt,subrip,webvtt,text,mov_text
  --disable-muxers --enable-muxer=ass,srt,webvtt,matroska,mp4,null
)
for arch in arm64 x86_64; do
  mkdir "$tmp/$arch"
  (
    cd "$tmp/$arch"
    flags="-arch $arch -mmacosx-version-min=$MIN_MACOS"
    "$src/configure" --cc=clang --arch="$arch" --target-os=darwin --enable-cross-compile \
      --extra-cflags="$flags" --extra-ldflags="$flags" "${options[@]}" > configure.log || { tail -20 configure.log ffbuild/config.log; exit 1; }
    grep -i '^License' configure.log
    make -j"$(sysctl -n hw.ncpu)" ffmpeg ffprobe > make.log 2>&1 || { tail -40 make.log; exit 1; }
  )
done

rm -rf "$dest"; mkdir -p "$dest"
for tool in ffmpeg ffprobe; do
  lipo -create "$tmp/arm64/$tool" "$tmp/x86_64/$tool" -output "$dest/$tool"
  strip -x "$dest/$tool"
done
cp "$src/COPYING.LGPLv2.1" "$dest/LICENSE.txt"
cat > "$dest/README.txt" <<TXT
FFmpeg $VERSION, built from the unmodified source, licensed under the LGPL 2.1 or later (see LICENSE.txt).
FFmpeg is a separate program; SubLETool runs it to read subtitle tracks.
You may replace these files with your own build.

Source:         https://ffmpeg.org/releases/ffmpeg-$VERSION.tar.xz
SHA-256:        $SHA256
Configured as:  ${options[*]}
Build script:   https://github.com/kirakashin/subletool/blob/main/scripts/build-ffmpeg-macos.sh
TXT
echo "$stamp" > "$dest/.version"
lipo -info "$dest/ffmpeg"; ls -lh "$dest"
