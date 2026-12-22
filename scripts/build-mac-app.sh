#!/usr/bin/env bash
# Assembles dist/SubLETool.app (universal: Apple silicon + Intel, ffmpeg inside) and zips it to
# dist/subletool_<version>_macos.zip. Runs on a Mac with Go and Xcode command line tools.
#   scripts/build-mac-app.sh [version]     default: dev
#
# The signature is ad hoc: without any the app would be reported as damaged. For a build that opens without
# a warning set CODESIGN_IDENTITY="Developer ID Application: …" (and notarize the zip afterwards).
set -euo pipefail
cd "$(dirname "$0")/.."

version=${1:-dev}
number=${version%%-*}; [[ $number =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || number=0.0.0
identity=${CODESIGN_IDENTITY:--}
export MACOSX_DEPLOYMENT_TARGET=12.0

bash scripts/build-ffmpeg-macos.sh

app=dist/SubLETool.app
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
rm -rf "$app"; mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources/ffmpeg"

for arch in arm64 amd64; do
  CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$tmp/$arch" ./cmd/subletool
done
lipo -create "$tmp/arm64" "$tmp/amd64" -output "$app/Contents/MacOS/subletool"

mkdir "$tmp/icon.iconset"
for size in 16 32 128 256 512; do
  sips -z $size $size assets/icon-macos.png --out "$tmp/icon.iconset/icon_${size}x${size}.png" >/dev/null
  sips -z $((size*2)) $((size*2)) assets/icon-macos.png --out "$tmp/icon.iconset/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$tmp/icon.iconset" -o "$app/Contents/Resources/icon.icns"

cp third_party/ffmpeg/darwin/{ffmpeg,ffprobe,LICENSE.txt,README.txt} "$app/Contents/Resources/ffmpeg/"
cp LICENSE THIRD_PARTY_LICENSES.txt "$app/Contents/Resources/"

cat > "$app/Contents/Info.plist" <<XML
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleIdentifier</key><string>io.github.kirakashin.subletool</string>
  <key>CFBundleName</key><string>SubLETool</string>
  <key>CFBundleDisplayName</key><string>SubLETool</string>
  <key>CFBundleExecutable</key><string>subletool</string>
  <key>CFBundleIconFile</key><string>icon</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>$number</string>
  <key>CFBundleVersion</key><string>$number</string>
  <key>CFBundleDevelopmentRegion</key><string>ru</string>
  <key>LSMinimumSystemVersion</key><string>$MACOSX_DEPLOYMENT_TARGET</string>
  <key>LSApplicationCategoryType</key><string>public.app-category.video</string>
  <key>NSHighResolutionCapable</key><true/>
  <key>NSHumanReadableCopyright</key><string>MIT License</string>
  <key>NSAppTransportSecurity</key><dict><key>NSAllowsLocalNetworking</key><true/></dict>
</dict></plist>
XML
plutil -lint "$app/Contents/Info.plist"

sign=(codesign --force --sign "$identity")
if [ "$identity" != - ]; then sign+=(--options runtime --timestamp); fi
"${sign[@]}" "$app/Contents/Resources/ffmpeg/ffmpeg" "$app/Contents/Resources/ffmpeg/ffprobe"
"${sign[@]}" "$app"
codesign --verify --deep --strict --verbose=2 "$app"

zip="dist/subletool_${version}_macos.zip"
rm -f "$zip"
ditto -c -k --keepParent "$app" "$zip"
ls -lh "$zip"
