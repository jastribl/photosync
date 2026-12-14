# Mac launcher

`Photosync.app` is a Swift/AppKit menu bar app
(`macos/main.swift`) that stays resident in the menu bar with
the **server off by default** — launching it does not start the
server or open the browser. The server runs only between Start
and Stop in its menu. Nothing runs at login unless the Launch
at Login toggle is enabled (default off).

Justin compared this against a simple script `.app` wrapper on
Dec 13, 2026 and chose the menu bar model; the simple wrapper
was removed.

## Build and install

```
make deploy             # build server + launcher, install to /Applications
```

`make deploy` depends on `make build_all` (the server) and
`make app` (the launcher bundle, needs Xcode command-line
tools for swiftc), then replaces `/Applications/Photosync.app`
with the fresh build. It refuses to run while the menu bar
app or the server is up — quit Photosync from its menu first,
then re-run; deploying is idempotent, so re-running after any
change is the normal update path. `make app` alone still
builds the bundle into `macos/dist/` without installing.

The launcher runs `bin/photosync` (building it first if missing).
The repo path is stamped into the bundle at build time, so
`config/` and `cache/` resolve wherever the app is installed —
if the repo moves, rebuild the launcher. `PHOTOSYNC_HOME`
overrides the repo path and `PHOTOSYNC_PORT` the port (default
8768). Logs go to `~/Library/Logs/Photosync.log`. Ad-hoc
signed; first launch may need right-click → Open if Gatekeeper
objects.

## Use

- Launch "Photosync" from Spotlight → camera icon appears in
  the menu bar, outline = stopped. The server does **not**
  start and no browser opens; the menu bar app alone is
  resident (enable Launch at Login to have it always present).
- Menu while stopped: status line, **Start Photosync** (starts
  the server, opens the web page once it is running; icon
  fills), View Logs, Launch at Login toggle (**default off**),
  Quit Photosync. There is no separate Open item until the
  server is running — Start is the single entry point.
- Menu while running: status line, **Open Photosync**
  (re-opens the web page), **Stop Photosync**, View Logs,
  Launch at Login, Quit Photosync.
- Close paths: Stop (server only, icon stays resident), Quit
  Photosync (stops an owned server, then the menu bar app
  exits), or the web UI's **Quit Photosync** button (rail,
  every page — stops the server gracefully however it was
  started; the icon flips to outline and stays resident).
- A server started elsewhere (e.g. terminal) is detected via
  `GET /api/health` — at launch and on menu open — and
  reflected in the icon/menu; Stop then goes through the same
  shutdown endpoint the web Quit uses.
- The launcher spawns the server with `--no-open` and is the
  only opener of the web page (after the health check passes);
  the server's own startup browser-open is for terminal
  launches. Both opening it made Start produce two tabs
  (fixed Dec 14, 2026).
- Idle cost ~zero: there is **no periodic health polling**,
  stopped or running. State updates are event-driven — the
  child process termination handler (covers Stop and the web
  Quit for a server this app started), Start/Stop actions, one
  health check at launch, and one each time the menu is about
  to open. A server started or stopped elsewhere is therefore
  reflected on the next menu open, not instantly; Start also
  re-checks before spawning, so it never duplicates an
  externally-started server. Between clicks the resident app
  does nothing.
