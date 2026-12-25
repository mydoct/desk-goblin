#!/bin/sh
# Builds "dist/Desk Goblin.app" for Apple silicon and Intel, on a Mac or on Linux.
# Needs Go and rcodesign (cargo install apple-codesign).
set -eu
cd "$(dirname "$0")/.."
rm -rf dist && mkdir -p "dist/Desk Goblin.app/Contents/MacOS" "dist/Desk Goblin.app/Contents/Resources"
APP="dist/Desk Goblin.app"
for arch in arm64 amd64; do
  CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=1.5.0" -o "dist/$arch" .
done
rcodesign macho-universal-create -o "$APP/Contents/MacOS/DeskGoblin" dist/arm64 dist/amd64
chmod 755 "$APP/Contents/MacOS/DeskGoblin"
rm dist/arm64 dist/amd64
cp mac/Info.plist "$APP/Contents/Info.plist"
cp mac/icon.icns "$APP/Contents/Resources/icon.icns"
rcodesign sign "$APP" # ad-hoc: valid, but not notarized by Apple
cp "mac/How to open.txt" dist/
(cd dist && zip -qry "Desk Goblin for Mac.zip" "Desk Goblin.app" "How to open.txt")
