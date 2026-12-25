#!/bin/bash
# Builds the app on a Mac and runs page.js in its real window. For automatic checks.
set -u
cd "$(dirname "$0")/../.."
OUT=${1:-/tmp/check}; mkdir -p "$OUT"
APP="$OUT/Desk Goblin.app"; mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
CGO_ENABLED=0 go build -tags windowtest -ldflags "-X main.version=check" -o "$APP/Contents/MacOS/DeskGoblin" . || exit 1
cp mac/Info.plist "$APP/Contents/"; cp mac/icon.icns "$APP/Contents/Resources/"
codesign -s - --force "$APP" || exit 1
echo "a small test file" > "$OUT/note.txt"
export LOCALAI_HOME="$OUT/home" LOCALAI_DOCS="$OUT/docs" CHECK_SCRIPT="$PWD/mac/check/page.js" CHECK_FILE="$OUT/note.txt"
[ -z "${CHECK_MODEL:-}" ] || export LOCALAI_MODEL="$CHECK_MODEL"
"$APP/Contents/MacOS/DeskGoblin" > "$OUT/log.txt" 2>&1 &
PID=$!
for i in $(seq 1 1500); do
  for s in first home chat; do
    if grep -q "shot: $s" "$OUT/log.txt" && [ ! -f "$OUT/$s.png" ]; then screencapture -x "$OUT/$s.png" || touch "$OUT/$s.png"; fi
  done
  kill -0 $PID 2>/dev/null || break
  grep -q "RESULT: failed" "$OUT/log.txt" && { screencapture -x "$OUT/failed.png"; break; }
  sleep 1
done
echo "PAGE clipboard: $(pbpaste | head -c 80)" >> "$OUT/log.txt"
pgrep -x Safari >/dev/null && echo "PAGE link: opened in the browser" >> "$OUT/log.txt"
sleep 12 # the AI engine takes a few seconds to close
kill -0 $PID 2>/dev/null && echo "PAGE window: still open" >> "$OUT/log.txt" && kill $PID
pgrep -f "DeskGoblin --serve" >/dev/null && echo "PAGE background: still running" >> "$OUT/log.txt"
cat "$OUT/log.txt"; tail -30 "$OUT/home/log.txt"; tail -5 "$OUT/home/engine-log.txt"
for s in "$OUT"/*.png; do # small copies of the pictures, readable from the log
  sips -Z 900 -s format jpeg -s formatOptions 45 "$s" --out "${s%.png}.jpg" >/dev/null 2>&1 && echo "PICTURE $(basename "$s") $(base64 -i "${s%.png}.jpg" | tr -d '\n')"
done
grep '^PAGE' "$OUT/log.txt" | grep -v "shot\|click" | tail -9 | cut -c1-400 | sed 's/^PAGE /::notice::/'
grep -q "RESULT: passed" "$OUT/log.txt" && ! grep -q "still open\|still running" "$OUT/log.txt"
