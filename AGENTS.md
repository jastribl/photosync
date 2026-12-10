# AGENTS.md — notes for future work on photosync

## What this is
A set of small Go CLIs that talk to the Google Photos Library API and the
Google Photos Picker API over plain HTTP (`photos/` holds the shared client).
There is no server, no database, and no other language — Go is the whole stack.
Local state is just files: `config/config.json` + `config/token.json`, and
`cache/` (saved picker-session IDs). Both are gitignored;
never commit them.

## Build / check
- Requires Go 1.24 (`go.mod`).
- Build everything: `make build_all` — produces the 4 binaries in `bin/`.
- Vet everything: `go vet ./...`
- `make clean` removes the binaries. `make check` just builds everything
  and vets it (it used to run the removed missing-file checks against
  hardcoded macOS photo paths).

## The tools (`cmd/`)
| Tool | What it does |
| --- | --- |
| `labelphotos` | Main tool. Opens a Picker session, matches local top-level folders to an album by filename, and inserts text-enrichment labels. Dry-run unless `--create` is passed. The Picker is required: since the March 2025 Library API change the app can only list media items it created itself, so it cannot see phone-uploaded photos in the album (verified Nov 2026). Placements come from `labelling.BuildLabelPlan`, built up front before any write; a label whose anchor photo is not in the album falls back through the later folders' photos, oldest first, instead of aborting mid-run, and if no anchor works the label is left out and reported rather than placed at the front of the album. On `--create` runs, a failed anchor also proves that photo is not in the album, and a label whose folder's picked photos are all proven missing is skipped and reported instead of added (the first folder is never probed by an earlier label, and dry runs do not scan since they make no API calls). **Album ordering:** the plan assumes the album is sorted newest first (how Justin keeps his albums) — the newest folder's label goes at the front, and folder order is alphabetical by folder name, so it is chronological only for ISO-date folder names (e.g. `2026-11-20`). Anchor-relative labels stay attached to their photo if the album is re-sorted, but the front placement does not. Matching is by filename only, so two picked photos sharing a filename (e.g. from different days) can be attributed to the wrong folder — pick only the period being labelled to keep the window tight. Re-running `--create` after a partial run duplicates the labels that already landed (addEnrichment is not idempotent and the app cannot list existing labels for phone-uploaded photos), so check the album before re-running. **Errors:** every anchor miss is logged with its position in the chain ("Not in album: 'x.jpg' (anchor 12 of 300 for label '...')"), so a run racing through an album that holds none of the photos is obvious and can be killed quickly. 429s are classified from the error details/message: a per-minute rate limit waits 30–35s and retries (max 5), a per-day quota fails immediately with a clear message, and 5xx/transient errors retry fast (1s/2s/4s/8s, max 5); other errors (including the anchor-missing 400) are not retried. Parked Dec 2026: pacing Library calls (a minimum interval between calls, via a RoundTripper) plus a persistent daily tally in `cache/photos-usage.json` like the Places counter — shelved in favor of this temp fix, to revisit with the labelling UI redesign. |
| `createalbum` | Main tool. Creates a Google Photos album with the given title. |
| `sortlocal` | Sorts local photos into folders by date, using GPS timezone lookup. |
| `suggestnames` | Proposes names for sortlocal's date folders from the places near where each day's photos were taken, and renames the folders with the confirmed picks. Per folder it reads each photo's GPS + taken time (via the shared `metadata` package), clusters photos that are near each other in space and time into stops (new cluster when a photo is >45 min after the previous one or >100 m from the cluster center; flags `--time-gap` / `--distance-m`), then makes one Google Places Nearby Search per cluster (raw REST, Pro field mask only — name/address/location/types, no rating/hours; `--radius-m` default 200 m, 5 results, ranked by distance). Places-only by design — no image recognition (rejected Nov 2026: it would slow the workflow and cost more). The flow is a local web page (see the **Web UI** paragraph below): per cluster the page shows the cluster's photos next to a candidate shortlist (name, type, distance), and the proposed name is "YYYY-MM-DD - <picks joined with ', '>" (one pick per cluster, chronological order, duplicates kept once), confirmed from the page. The name is capped at 255 bytes (the macOS APFS limit): trailing places are dropped until it fits, and a single over-long place is truncated at a UTF-8 rune boundary, so the rename can never fail on length. `--stub` answers with canned places and no network. The Places key comes from `"places-api-key"` in `config/config.json` (see `config/example-config.json`); if it is missing, or the file is unreadable or invalid JSON, the tool logs the specific cause and exits. Photos with no GPS inherit the nearest photo in time in the same folder; a folder with no GPS at all is skipped. **HTTP/1.1:** the Places client forces HTTP/1.1 — Go's HTTP/2 hangs on this dev machine's egress proxy (verified Nov 2026; the same call over HTTP/1.1 returns in under a second). **Web UI:** `webui/` serves the flow as a local page — folder list with progress, each cluster's photos as thumbnails next to the candidate shortlist (name, type, distance; the address is hidden and a Maps link beside each candidate opens its Google listing in a new tab, built from the place ID the search already returned, so it costs no extra call; each stop's heading has a Map link too, opening Google Maps at the cluster's center (the median centroid of its photos' GPS points, the same point the Places search ran from) — the search URL takes the coordinates as the query and drops a pin there; type shown so cafes/restaurants/trailheads are distinguishable), click a candidate to pick it (again to undo) or type a name (typing is the pick, clearing removes it), and an editable proposed-name field before confirming the rename (the edited name must keep the folder's date prefix and is re-capped at 255 bytes, with the shortening reported; a / in a name is replaced with " - " — the only character a folder name can't contain, since on macOS it is the path separator, so a rename with one fails — and the replacement is reported). Each stop has a 5 / 10 / 20 control to re-search with more results. The server binds 127.0.0.1:8765 by default (--port to change it; never 8080 — the Photos OAuth callback uses it), opens the page with `open` on macOS, and calls Places lazily per folder when it is opened. **Thumbnails:** Chrome cannot display HEIC, so on macOS `sips` converts HEICs and large JPEGs to 800 px JPEG thumbnails cached in a per-run temp dir (keyed by source path + modtime + size); the cache dir is deleted on every server exit, including Ctrl-C/SIGINT/SIGTERM. Without `sips`, JPEG/PNG are served directly and HEIC gets a placeholder tile, never an error. The lightbox asks for the same conversion at 1600 px. Clicking a thumbnail opens the lightbox (prev/next inside the stop, Esc closes). Confirming a rename scrolls the page back to the top for the next folder. When every folder is done, a popup over a dimmed page shows the totals (renamed/skipped/no-GPS/empty) and is dismissed with its button, the ×, a click outside the card, or Esc; it appears once per folder set, so dismissing it keeps it away until a new folder appears or a folder goes back to pending and is finished again. **Folder identity is the date prefix:** a folder's id is its YYYY-MM-DD date (or date+"~n" when two folders share a date), never its full name, so renames never invalidate it. A folder that already has a description starts as renamed (it already has a name); only a bare date starts pending (shown as "todo"). The list re-scans the root dir on every state read, plus a ↻ Refresh button (POST /api/refresh): a folder renamed by hand shows up under its new name with its state kept, new folders appear, deleted ones drop out (the detail pane clears if the open folder is gone). A folder whose photos changed — a photo moved between folders — reloads from disk on refresh: its cached clusters and picks are dropped, since the picks may point at stops that no longer exist, and the open folder re-opens so the change is visible; a folder whose file listing is unchanged keeps its picks. A folder that was empty or had no GPS and gains photos goes back to pending on reload. Confirm re-reads the disk first so it renames from the name the folder has now. Renamed folders stay clickable: opening one reloads its stops fresh and derives starting picks positionally from its current description (split on ", ", segment i to stop i; a segment matching a candidate is a place pick, anything else a custom pick; segments past the last stop stay out of the picks but the full name stays in the editable name box, so nothing is lost). Confirming the exact current name is a no-op. Skipped folders stay clickable too: opening one puts it back to pending with its picks kept — skipping only keeps it out of the auto-advance to the next pending folder, it never locks the folder. A failed confirm or skip stays on screen until the next render instead of vanishing after 8 seconds, and a rename whose name was adjusted (slash replaced or over-long name shortened) reports the adjustment after the next folder opens, so the message is not wiped by that folder's render. **Typing:** text fields never trim while typing — the live pick uses the raw value, the box trims on blur, and the server trims the stored name on submit; a post that returns while a field still has focus keeps the text being typed instead of overwriting it with the stored value. **Picking:** click a candidate to select it, click again to undo; typing in the custom box is the pick (live, debounced) and clearing it removes the pick — no separate buttons. A selected candidate reveals an edit field prefilled with its name ("edited" pick, original kept for highlighting). Each stop has a 5 / 10 / 20 control that re-searches it with more results (same cost per call). **Videos:** `.mov`/`.mp4` files cluster with the photos using their own ffprobe metadata (creation time, GPS, duration, codec); the grid shows an ffmpeg poster frame with a play badge and the lightbox plays a stream-copy MP4 remux (H.264 everywhere, HEVC in Safari/recent Chrome on Mac; H.264 .mp4 served as-is). Without ffmpeg, videos still cluster but show a placeholder and no player; the placeholder names the fix (brew install ffmpeg), a poster that fails with ffmpeg installed is logged and says so instead, and the server logs one line at startup. Converted videos share the per-run temp dir and its cleanup. Only files under the root dir are served (path traversal is rejected).
| `findmissing` | Web UI (127.0.0.1:8766, `--port` to change it) that finds which of a set of pictures are missing from an album: two Picker sessions in turn — first the album, then the pictures to compare — and the diff in the page (filename, date, thumbnail, copy-filenames button). Two sessions because a Picker session returns a flat list of picked items with no record of where each came from, so one session cannot separate "the album" from "my pictures". The album pick is how the app learns exactly what is in an album at all: the Library API cannot list an album's contents for user photos (verified Nov 2026), and the shared-album API is gone. In the Picker, albums are not shown directly — the user searches for the album title (or opens it under Collections) and selects its photos; the picker link gets `/autoclose` appended so the tab closes after picking. The diff is a multiset diff by lowercase filename plus creation time (`findmissing.Diff`): Picker IDs are session-scoped, so the same photo gets a different ID in each session and cannot be matched on ID. The sessions are deliberately not deleted after the fetch — deleting one revokes access to its picked items' base URLs, which the page shows thumbnails with. Up to 2,000 items per pick (the Picker default). |
**Usage counter:** every real Nearby Search is counted in
`cache/places-usage.json` (gitignored, month + day keys, atomic
writes, a corrupt file restarts at zero); the header shows the month
against the 5,000-call Pro free tier plus today, at the right of the progress line, with a warning at
80% and a "counting since" note from the seed date, updating live as
searches happen. `--seed-usage N` sets this month's count to N and
exits (overwrites, never adds; negative/non-numeric rejected) — the
way to start from the Cloud Console total (154 for December 2026), and
to re-run any time the tally needs correcting (deleted tally file,
calls made outside the tool). Lookups are cached in
`cache/places-lookups.json` (gitignored, atomic writes) for 5 days,
keyed by the search point (cluster center rounded to 6 decimals plus
radius): a folder re-run reuses the cached shortlist instead of
calling the API again, a cached list at least as long as requested
serves its first N results (Nearby Search is ranked by distance), and
a shorter list or an expired entry fetches fresh. The cache wraps the
counting client, so a hit is never counted; the stub is never wrapped.
`--stub` never counts; the header shows the month's total.
A new month starts a fresh key while older months stay
stored. A 429 / RESOURCE_EXHAUSTED reads as the daily quota resetting
at midnight Pacific. There is no local cap — the console quota is the
enforcer. |

## Conventions / cautions
- Matching between local files and Photos is by **lowercase filename** — see
  `photos.MediaItemsToLowercaseFilenameMap` and `files/`.
- `metadata/` holds the shared EXIF GPS + taken-time extraction (moved out
  of `sortlocal` in Nov 2026 so `suggestnames` could reuse it). The primary
  path is the `imagemeta` library, which also reads HEIC; on macOS there is
  an `mdls` fallback for files it cannot read. On Linux there is no `mdls`,
  so a file `imagemeta` cannot parse yields no GPS/time. Videos (.mov/.mp4)
  never go through EXIF: `ffprobe` reads their creation time, GPS location
  (ISO 6709), duration, and codec instead — when ffprobe is absent they
  fall back to the file's modification time, as before. (Side effect:
  `sortlocal` now also sorts .mov files by their real creation date.)
- `labelphotos` and `sortlocal` open a browser (`open <picker-url>`) and wait
  for the user to pick photos; they are interactive and macOS-oriented.
- OAuth is in `photos/client.go`: first run opens the auth URL and serves a
  callback on `localhost:8080`; the token is then cached in
  `config/token.json`. Never print or commit the client secret / token.
- **Album ownership (Nov 2026): the app can only see and interact with
  albums it created itself.** An album created in the Google Photos UI, or by
  another app, is invisible to these tools — including to
  `GetAllMediaItemsForAlbum` (`mediaItems:search`). So always run
  `createalbum` first and work with that app-owned album for labelling and
  anything else that reads album contents. (Verified Nov 25, 2026 on a test
  account: `mediaItems:search` on an app-owned album with only the legacy
  `photoslibrary` scope returns 403 "insufficient authentication scopes";
  with `photoslibrary.readonly.appcreateddata` added to the scopes it returns
  the album's items — that scope is now in `config/example-config.json`, and
  any existing token needs a re-consent to pick it up.)
- Several tools **mutate** Google Photos (albums, enrichments) or the local
  filesystem (sorting). Do not run them against the owner's real account or
  photo library without his explicit go-ahead for that run. Dry-run / read-only
  checks first where one exists (`labelphotos` without `--create`).
- The tools in use (owner, Nov 2026) are `labelphotos`, `createalbum`, and
  `sortlocal`. The old import/sync/audit tools (`drive2photos`,
  `findallmissinglocal`, `findallmissingphotos`, `spacesaver`) and the
  media-item cache (`cacheitems`) were removed in Nov 2026 — see the
  `cleanup/remove-unused-tools` branch history.
