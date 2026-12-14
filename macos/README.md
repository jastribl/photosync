# Mac launchers

Two launch-on-demand ways to start Photosync without a terminal,
built Dec 13, 2026 so Justin can compare and pick one. The
**server is off by default** in both: the simple app starts it
when launched from Spotlight/Dock; the menu bar app can stay
resident with the server off until Start is chosen from its
menu. Nothing runs at login unless the menu bar app's Launch
at Login toggle is enabled (default off). Both close cleanly:
the web UI's **Quit Photosync** button (rail, every page) stops
the server gracefully however it was started, and each launcher
has its own quit path below.

Both pin the working directory to this repo (the path is stamped
into the bundle at build time), so `config/` and `cache/` resolve
wherever the app is installed. Both detect an already-running
Photosync via `GET /api/health` instead of starting a second copy
(the simple app then just opens the browser; the menu bar app
reflects it in its icon/menu). Logs go to
`~/Library/Logs/Photosync.log`.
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
stays resident in the menu bar and supervises the server as a
child process only while it is started.

```
make app-menubar        # needs Xcode command-line tools (swiftc)
cp -R macos/dist/PhotosyncMenuBar.app /Applications/
```

- Launch "Photosync Menu Bar" from Spotlight → camera icon
  appears in the menu bar, outline = stopped. The server does
  **not** start and no browser opens; the menu bar app alone is
  resident (enable Launch at Login to have it always present).
- Menu while stopped: status line, **Start Photosync** (starts
  the server and opens the browser; icon fills), View Logs,
  Launch at Login toggle (**default off**), Quit. There is no
  separate Open item until the server is running — Start is the
  single entry point.
- Menu while running: status line, Open Photosync, Stop
  Photosync, View Logs, Launch at Login, Quit.
- Close: Stop (server only, icon stays resident), Quit (stops
  an owned server, then the menu bar app exits), or the web
  Quit button (server stops, icon flips to outline, menu bar
  app stays).
- Detects a server started elsewhere (terminal/simple app) and
  reflects it; Stop then goes through the shutdown endpoint.
- Limits: needs Swift to build, a second small codebase to
  maintain, ad-hoc signing (first launch may need right-click →
  Open if Gatekeeper objects).

## Which one?

Pick the **simple app** for the lightest footprint: Spotlight
launch, Dock dot, one-click close, nothing to maintain. Pick the
**menu bar app** if you want an always-present icon (Launch at
Login) with the server off until you Start it, plus at-a-glance
status and logs without opening the page. They coexist fine during
the trial — whichever starts the server, the other sees it via
the health check — but install only the winner long-term to keep
Spotlight results unambiguous.

Notes: `PHOTOSYNC_HOME` overrides the repo path and
`PHOTOSYNC_PORT` the port (default 8768) for both. If the repo
moves, rebuild the launcher so the stamped path updates.
