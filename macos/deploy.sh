#!/bin/bash
# Install the built Photosync.app into /Applications, replacing
# any previous copy. Run via `make deploy`, which builds the
# server (bin/photosync) and the app bundle (macos/dist/) first.
#
# Refuses to run while the menu bar app or the server is up:
# replacing a running app bundle out from under LaunchServices
# (and a launch-at-login registration pointing at it) is messy,
# and a redeploy is exactly when you want the new binary picked
# up cleanly. Quit first, then re-run — deploy is idempotent.
#
# PHOTOSYNC_INSTALL_DIR overrides the destination (default
# /Applications), mainly so the install step can be exercised
# off a Mac.
set -eu

REPO="$(cd "$(dirname "$0")/.." && pwd)"
SRC="$REPO/macos/dist/Photosync.app"
INSTALL_DIR="${PHOTOSYNC_INSTALL_DIR:-/Applications}"
DEST="$INSTALL_DIR/Photosync.app"

if [ ! -d "$SRC" ]; then
  echo "error: $SRC not found — build it first with: make app" >&2
  exit 1
fi

# Process names are the executable basenames: the menu bar app
# runs as "Photosync", the server as "photosync".
running=""
if pgrep -x Photosync >/dev/null 2>&1; then
  running="the Photosync menu bar app"
fi
if pgrep -x photosync >/dev/null 2>&1; then
  running="${running:+$running and }the photosync server"
fi
if [ -n "$running" ]; then
  echo "error: $running is running — not deploying over it." >&2
  echo "Quit Photosync from its menu bar icon (that stops the" >&2
  echo "server too), then re-run: make deploy" >&2
  exit 1
fi

# Stage beside the destination, then swap, so a failed copy
# never leaves a half-installed app in place of a working one.
STAGE="$INSTALL_DIR/.Photosync.app.deploying.$$"
trap 'rm -rf "$STAGE"' EXIT
rm -rf "$STAGE"
cp -R "$SRC" "$STAGE"
rm -rf "$DEST"
mv "$STAGE" "$DEST"
trap - EXIT

echo "Deployed $DEST"
echo "Launch 'Photosync' from Spotlight; the icon stays resident with the server off — choose Start Photosync in its menu to start the server and open the browser."
