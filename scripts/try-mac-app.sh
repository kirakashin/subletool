#!/usr/bin/env bash
# Smoke test: starts dist/SubLETool.app the way Finder does, checks that the page opened in its window,
# saves a screenshot to dist/try/ and quits it. Used in CI.
set -euo pipefail
cd "$(dirname "$0")/.."
out=dist/try; mkdir -p "$out"
log="$HOME/Library/Application Support/SubLETool/subletool.log"
rm -f "$log"

open dist/SubLETool.app
for _ in $(seq 30); do grep -q "session opened" "$log" 2>/dev/null && break; sleep 1; done
sleep 3
screencapture -x "$out/window.png" || echo "no screenshot"
cat "$log"
grep -q "session opened" "$log"
pgrep -x subletool >/dev/null

osascript -e 'tell application id "io.github.kirakashin.subletool" to quit'
for _ in $(seq 10); do pgrep -x subletool >/dev/null || { echo "quit: ok"; exit 0; }; sleep 1; done
echo "still running after quit"; exit 1
