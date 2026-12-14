#!/bin/bash
# Build the Photosync menu bar app (option 1) into macos/dist/.
# Run on the Mac: `make app-menubar` (needs Xcode command-line
# tools for swiftc), then copy the result to /Applications (see
# macos/README.md). Ad-hoc signed; launch-at-login defaults off
# and is toggled from the menu.
set -eu

REPO="$(cd "$(dirname "$0")/.." && pwd)"
DIST="$REPO/macos/dist"
APP="$DIST/PhotosyncMenuBar.app"

if ! command -v swiftc >/dev/null 2>&1; then
  echo "swiftc not found — install Xcode command-line tools: xcode-select --install" >&2
  exit 1
fi

rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
cp "$REPO/macos/menubar/Info.plist" "$APP/Contents/Info.plist"
cp "$REPO/macos/simple/Photosync.app/Contents/Resources/AppIcon.png" \
   "$APP/Contents/Resources/AppIcon.png"
printf '%s\n' "$REPO" > "$APP/Contents/Resources/repo-path.txt"

swiftc -O -o "$APP/Contents/MacOS/PhotosyncMenuBar" "$REPO/macos/menubar/main.swift"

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

if command -v codesign >/dev/null 2>&1; then
  codesign --force --sign - "$APP" >/dev/null 2>&1 || true
fi

echo "Built $APP"
echo "Install:  cp -R \"$APP\" /Applications/"
echo "Then launch 'Photosync Menu Bar' from Spotlight; the icon stays resident with the server off — choose Start Photosync in its menu to start the server and open the browser."
