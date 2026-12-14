# Mac launchers

Two launch-on-demand ways to start Photosync without a terminal,
built Dec 13, 2026 so Justin can compare and pick one. Both are
**off by default** — nothing runs at login or in the background
until launched from Spotlight/Dock — and both close cleanly:
the web UI's **Quit Photosync** button (rail, every page) stops
the server gracefully however it was started, and each launcher
has its own quit path below.

Both pin the working directory to this repo (the path is stamped
into the bundle at build time), so `config/` and `cache/` resolve
wherever the app is installed. Both detect an already-running
Photosync via `GET /api/health` and just open the browser instead
of starting a second copy. Logs go to `~/Library/Logs/Photosync.log`.
Rebuild the server itself with `make build_all` as usual; the
launchers run `bin/photosync` (building it first if missing).

## Option 3 — simple `.app` wrapper (lightweight)

A script app bundle (`macos/simple/Photosync.app`): the launcher
script execs `bin/photosync`, so the app process *is* the server.

```
make app-simple
cp -R macos/dist/Photosync.app /Applications/
```

- Launch "Photosync" from Spotlight → server starts, browser opens.
- Running indicator: the Dock icon.
- Close: Dock Quit, or the web Quit button — either stops the
  server and the app disappears.
- No compiler needed; the bundle is a shell script + icon.
  Rebuilding is copying files (icon conversion + ad-hoc signing
  use macOS tools when present).
- Limits: no status/logs UI, no crash restart, no menu. If the
  server dies, the app is simply gone (check the log file).

## Option 1 — menu bar app (native feel)

A Swift/AppKit status-item app (`macos/menubar/main.swift`) that
supervises the server as a child process.

```
make app-menubar        # needs Xcode command-line tools (swiftc)
cp -R macos/dist/PhotosyncMenuBar.app /Applications/
```

- Launch "Photosync Menu Bar" from Spotlight → server starts,
  browser opens, camera icon appears in the menu bar
  (filled = running, outline = stopped).
- Menu: status line, Open Photosync, Start/Stop, View Logs,
  Launch at Login toggle (**default off**), Quit.
- Close: Stop (server only, icon stays), Quit (server + menu bar
  app), or the web Quit button (icon flips to stopped).
- Detects a server started elsewhere (terminal/simple app) and
  reflects it; Stop then goes through the shutdown endpoint.
- Limits: needs Swift to build, a second small codebase to
  maintain, ad-hoc signing (first launch may need right-click →
  Open if Gatekeeper objects).

## Which one?

Pick the **simple app** for the lightest footprint: Spotlight
launch, Dock dot, one-click close, nothing to maintain. Pick the
**menu bar app** if you want at-a-glance status, logs, and
start/stop without opening the page. They coexist fine during
the trial — whichever starts the server, the other sees it via
the health check — but install only the winner long-term to keep
Spotlight results unambiguous.

Notes: `PHOTOSYNC_HOME` overrides the repo path and
`PHOTOSYNC_PORT` the port (default 8768) for both. If the repo
moves, rebuild the launcher so the stamped path updates.
