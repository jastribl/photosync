#!/bin/bash
# Build the simple Photosync.app (option 3) into macos/dist/.
# Run on the Mac: `make app-simple`, then copy the result to
# /Applications (see macos/README.md). No compiler needed beyond
# the shell; icon conversion and ad-hoc signing use macOS tools
# when present and are skipped elsewhere.
set -eu

REPO="$(cd "$(dirname "$0")/.." && pwd)"
SRC="$REPO/macos/simple/Photosync.app"
DIST="$REPO/macos/dist"
APP="$DIST/Photosync.app"

rm -rf "$APP"
mkdir -p "$DIST"
cp -R "$SRC" "$APP"
chmod +x "$APP/Contents/MacOS/Photosync"

# Stamp the repo path into the bundle so the launcher finds
# config/ and cache/ wherever the app is installed.
printf '%s\n' "$REPO" > "$APP/Contents/Resources/repo-path.txt"

# AppIcon.icns from the bundled PNG (macOS only).
if command -v sips >/dev/null 2>&1 && command -v iconutil >/dev/null 2>&1; then
  ICONSET="$(mktemp -d)/AppIcon.iconset"
  mkdir -p "$ICONSET"
  for size in 16 32 64 128 256 512; do
    sips -z "$size" "$size" "$APP/Contents/Resources/AppIcon.png" \
      --out "$ICONSET/icon_${size}x${size}.png" >/dev/null
    double=$((size * 2))
    sips -z "$double" "$double" "$APP/Contents/Resources/AppIcon.png" \
      --out "$ICONSET/icon_${size}x${size}@2x.png" >/dev/null
  done
  iconutil -c icns "$ICONSET" -o "$APP/Contents/Resources/AppIcon.icns"
fi

# Ad-hoc sign so Gatekeeper lets a locally built app launch
# without the right-click-Open dance on every rebuild.
if command -v codesign >/dev/null 2>&1; then
  codesign --force --sign - "$APP" >/dev/null 2>&1 || true
fi

echo "Built $APP"
echo "Install:  cp -R \"$APP\" /Applications/"
echo "Then launch Photosync from Spotlight; quit from the Dock or the web UI Quit button."
