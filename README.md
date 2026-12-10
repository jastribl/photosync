# photosync
Util to do things with Google Photos

A set of small Go CLIs (see `AGENTS.md` for a tool-by-tool overview). The
most-used ones are `labelphotos` (adds folder-name labels inside an album),
`createalbum`, and `sortlocal` (sorts local photos into date folders).
`suggestnames` proposes names for those date folders from the places near
where each day's photos were taken.
There is no database — local state is just
`config/config.json` + `config/token.json` and the `cache/` folder.

## Setup
Requires Go 1.24. To get setup, just get the repo and run `cp config/example-config.json config/config.json` and fill in the new config as required for your accounts.

On first run, the tool opens a Google OAuth page in your browser and serves
the callback on `localhost:8080`; the token is then cached in
`config/token.json` (gitignored — never commit it or the client secret).
The config needs the `photoslibrary.readonly.appcreateddata` scope (for
listing the app's albums); if your token predates that scope, delete
`config/token.json` and re-authenticate to pick it up.

## Build
```
make build_all   # builds all 4 tools into bin/
go vet ./...     # vet everything
```

## Common commands
```
// General check of sanity
make check

// Label recent pictures:
go run cmd/labelphotos/main.go /Users/justinstribling/Desktop/To\ sort/ Seattle\ 2021 [--create]

// Sort local pictures into date folders:
go run cmd/sortlocal/main.go /Users/justinstribling/Desktop/To\ sort/

// Create an album:
go run cmd/createalbum/main.go "Album name"
```

`labelphotos` is a dry run unless `--create` is passed. It opens a Picker
session for you to pick the period's photos — the Picker is required,
because since the March 2025 Library API change the app can only list media
items it created itself and cannot see phone-uploaded photos in the album.
It builds the full label plan before writing anything; if a label's anchor
photo turns out not to be in the album, it tries the later folders' photos
oldest-first instead of aborting mid-run, so the
label lands after the closest surviving photo to its correct spot, and if
no anchor works the label is left out and reported rather than being put
at the front of the album. On `--create` runs, failed anchors are tracked:
a label whose folder's picked photos are all proven missing from the album
is skipped instead of added. Dry runs show every label, since they make no
API calls and nothing is probed.

## Suggest folder names
After `sortlocal` sorts photos into `YYYY-MM-DD` folders, `suggestnames`
proposes a name for each folder from the places near where that day's
photos were taken:

```
go run cmd/suggestnames/main.go [--stub] [--dry-run] [--yes] /path/to/date/folders
```

Per folder it groups photos into clusters — photos near each other in
space and time are one stop (new cluster when a photo is >45 min after
the previous one, `--time-gap`, or >100 m from the cluster center,
`--distance-m`) — then makes one Google Places Nearby Search per
cluster (`--radius-m` default 200 m, 5 results, nearest first). You pick
from a numbered shortlist per cluster (or type a name, or 0 to skip),
and the proposed name is `YYYY-MM-DD - <picked names joined with ", ">`
— one pick per cluster, in chronological order; it prompts once to
confirm the rename. The name is capped at 255 bytes (the macOS APFS
limit for a folder name): trailing places are dropped until it fits,
and a single over-long place is truncated at a UTF-8 rune boundary,
so the rename can never fail on length. Photos with no GPS inherit the
nearest photo in time in the same folder; a folder with no GPS at all
is skipped.

The Places key resolves `--api-key` → `GOOGLE_PLACES_API_KEY` →
`"places-api-key"` in `config/config.json` (see
`config/example-config.json`). `--stub` answers with canned places and
no network, for offline testing. `--dry-run` prints proposals without
renaming. `--yes` picks the nearest candidate per cluster and renames
without prompting.

Cost: a 2-month batch is roughly 30 days × ~5 clusters ≈ 150 calls,
about 3% of the 5,000/month free Pro tier — effectively $0. Every real
Nearby Search is counted in `cache/places-usage.json` (gitignored),
keyed by month and day: the web page header shows the month's total
against the 5,000-call tier (with a warning past 80%), plus calls
today and a "counting since" note, and the CLI prints the month-to-date
total when it finishes. `--stub` never counts. To start from the real
total instead of zero, run once: `suggestnames --seed-usage N` with N
from the Cloud Console (154 for December 2026); seeding overwrites the
month, never adds, and a new month starts a fresh key while older
months stay stored. The console daily quota is the hard stop — there
is no local cap — and a quota failure reads as "daily quota reached,
resets at midnight Pacific" instead of the raw error. Live-tested Nov
2026 against the real API without billing enabled (Istanbul and SF
coordinates returned real restaurants). The Places client forces
HTTP/1.1 — Go's HTTP/2 hangs on this dev machine's egress proxy.

HEIC note: GPS is read by the `imagemeta` library, which supports HEIC,
with an `mdls` fallback on macOS for files it cannot parse. Verified
Nov 26, 2026 on real iPhone HEICs downloaded from a shared album: all
71 HEICs yielded GPS + EXIF dates on this Linux box, so no `mdls`
fallback is needed for them.

## Suggest folder names — web mode
The terminal prompts are hard to use blind: you can't see the photos
while picking places. `--web` runs the same flow in a browser page
instead:

```
go run cmd/suggestnames/main.go --web [--stub] /path/to/date/folders
```

It starts a local server on 127.0.0.1:8765 by default (--port to
change it; never 8080 — the Photos OAuth callback uses that), prints
the URL, and opens it in the browser on macOS. The page lists the folders with progress;
per folder it shows each cluster's photos as thumbnails next to the
candidate shortlist (name, type, distance — the type is shown
so a cafe, a restaurant, and a trailhead are easy to tell apart;
the address is hidden, and a Maps link beside each candidate opens
its Google listing in a new tab, built from the place ID the search
already returned, so it costs no extra call). Each stop's heading
has a Map link too, opening Google Maps at the stop's center — the
average of its photos' GPS points — in a new tab, so the spot
itself can be checked by hand.
Click a thumbnail to see it larger in a lightbox (prev/next inside the
same stop, Esc or a click outside closes it). Picking is simple: click
a candidate to select it, click it again to undo; or just type a name
in the box — typing is the pick, clearing it removes it. Clicking a
selected candidate reveals an edit field prefilled with its name, so
trimming "Dumpling Kitchen - Millbrae" down to "Dumpling Kitchen" is a
small edit, not a retype. If the place is not in the first 5 options,
each stop has a 5 / 10 / 20 control that re-searches it with more
results (a search costs the same per call regardless of count).
After all clusters it shows the proposed folder name in an editable
field — fix a typo, add a place the search missed, drop one you don't
want — and the confirm button renames with the edited text. The edited
name must keep the folder's date prefix, and the 255-byte cap is
re-applied (an over-long edit is shortened, and the page says so). A
/ in a name is replaced with " - " — the only character a folder
name can't contain, since on macOS it is the path separator — and
the page says so too.
Confirming a rename moves to the next folder, scrolled back to the
top. When every folder is done, a popup shows the totals — dismissed
with its button, the ×, a click outside it, or Esc — so finishing is
unmistakable. Places is only called for folders you actually open, one call per
cluster (two stops at the same spot share one cached lookup), and
`--dry-run` / `--yes` do not apply with `--web`. The
header shows Places API usage for the month against the 5,000-call
free tier in one compact row at the right of the progress line, with
today's count and a "since" note, updating live as stops are searched
and re-searched. Lookups are cached in `cache/places-lookups.json`
for 5 days, keyed by the stop's location, so reopening a folder — or
re-running the tool on the same photos — reuses the shortlist
instead of calling the API again.

A folder's identity is its `YYYY-MM-DD` date prefix, not its full
name: renames only ever change the description after the date. The
page re-scans the folders from disk whenever the list loads (and
there is a ↻ Refresh button for a manual re-scan), so a folder
renamed by hand outside the browser shows up under its new name, new
folders appear, and deleted ones drop out. Photos moved between
folders show up in their new place too: a folder whose photos
changed reloads fresh on refresh, while a folder whose photos did
not change keeps its picks. A renamed folder stays in
the list and stays clickable: opening it reloads its stops fresh and
derives the starting picks from the name it has now (the description
split on `", "`, mapped to the stops in order), so you can keep
editing it — and confirming renames it again from the name it has
now. Text fields never trim while you type: a trailing space stays
until the field loses focus, when it is trimmed, and the server
trims the stored name on submit. A skipped folder stays in the list
and stays clickable too: opening it puts it back to pending with
its picks kept — skipping only keeps it out of the automatic move
to the next folder, it never locks the folder.

Thumbnails: Chrome cannot display HEIC, so on macOS the server
converts HEICs (and large JPEGs) to 800 px JPEG thumbnails with the
built-in `sips` tool, cached in a per-run temp dir keyed by source
path + modtime + size. The cache dir is deleted when the server exits,
including on Ctrl-C, so nothing lingers. Without `sips` (Linux),
JPEG/PNG files are served directly and a HEIC gets a clear placeholder
tile instead of an error. Only files under the root dir are ever
served.

Videos: iPhone `.mov` clips appear in their clusters alongside the
photos, using their own creation time and GPS (read with `ffprobe`),
so a clip taken at lunch sits with the lunch photos. The grid shows a
poster frame with a play badge, and the lightbox plays the clip from a
stream-copy MP4 remux — fast, no re-encode. That needs `ffmpeg`
(`brew install ffmpeg` on a Mac); without it, videos still cluster
correctly but show a placeholder tile and no player — the tile
names the fix, and the server says so once at startup. H.264 plays everywhere; HEVC remuxes to MP4
and plays in Safari and recent Chrome on Mac. An H.264 `.mp4` is
served as-is. Converted files live in the same per-run temp dir as
thumbnails and are cleaned up on exit.