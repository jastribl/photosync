# photosync
Util to do things with Google Photos

`photosync` is one local web app that walks a folder of pictures
through sort → name → album diff → label, with Manage Albums
(keeps a stock of empty albums ready to rename) and an API quotas
page alongside. It is the single entry point — the older
single-step CLIs and standalone tools were removed Dec 13, 2026
once the app covered everything (see `AGENTS.md`).
There is no database — local state is just
`config/config.json` + `config/token.json` and the `cache/` folder.

## Setup
Requires Go 1.24. To get setup, just get the repo and run `cp config/example-config.json config/config.json` and fill in the new config as required for your accounts.

On first run, the tool opens a Google OAuth page in your browser and serves
the callback on `localhost:8080`; the token is then cached in
`config/token.json` (gitignored — never commit it or the client secret).
The config needs the `photoslibrary.readonly.appcreateddata` scope (for
listing the app's albums); if your token predates that scope, delete
`config/token.json` and re-authenticate to pick it up. If the saved
refresh token later goes stale (revoked, long unused, password change,
testing-mode expiry), the app still starts and shows a "Google sign-in
expired" banner with a Re-authenticate button — it re-runs the browser
sign-in and recovers without a restart.

## Build
```
make             # builds the app into bin/, then starts it (./bin/photosync)
make build_all   # builds bin/photosync without starting anything
go vet ./...     # vet everything
```

## Run
```
make check       # build + vet
./bin/photosync [/path/to/photos]   # folder arg optional
```

On a Mac, a menu bar launcher avoids the terminal entirely:
`make deploy` builds the server and `Photosync.app` (Swift
menu bar app) and installs the app into `/Applications`
(re-running it is the update path; quit Photosync first, it
refuses to deploy over a running copy). Launch "Photosync"
from Spotlight. The icon stays resident with the server off —
Start in its menu starts the server and opens the page, Stop
shuts the server down, and the page's **Quit Photosync** rail
button works too. See `macos/README.md`.

## Photosync (the end-to-end app)
`photosync` is the main entry point: sort → name → album diff →
label for one folder,
in one local web app.

```
./bin/photosync [/path/to/photos]
```

(or `go run cmd/photosync/main.go [/path/to/photos]`). Served at
http://127.0.0.1:8768 by default (`--port` to change it), and the
page opens in the browser on startup (`--no-open` suppresses
that; the menu bar launcher passes it and opens the page itself).
It needs a Photos client and a Places API key at startup.

The folder argument is optional. With one, the app goes straight into
the flow. Without one, it starts on a folder-choice screen: "Choose
folder…" opens the native macOS folder dialog (the server opens it
itself via `osascript`, because the browser cannot hand over a folder
path — Chrome obfuscates it), pasting a path works too, and the
last-used folder is remembered (the `lastFolder` key in
`cache/preferences.json`) and
offered for one-click reopening. Every page has a left rail: the
current folder and a Change folder link at the top (switching
re-initializes every step for the new folder), then the steps as a
vertical tab list, with the main content to the right. Below the
steps, **Manage Albums** opens the album-stock tool at
`/managealbums/` (see "Manage Albums" below), same-tab; it is not
a step and works before a folder is chosen. The sidebar is the
same on every page — only the current item differs. Every page
also carries the same quota header at the top — Library API
calls today against the 10,000/day limit, Places calls this
month against the 5,000/month free tier, and Geocoding calls
this month against the 10,000/month tier, with mini usage bars
(warning styling past 80%) and a link to the quota page — one
shared component (`webassets/quotas-header.js`; loaded once
per page from `/api/quotas/state` and refreshed immediately
after any action that consumes quota — no polling), also on
Manage Albums, Album diff, and the
quota page itself. Everything is dark by default; the
theme toggle at the bottom left of the sidebar switches to light.
The choice is a single server-side value in the general website
preferences file (`cache/preferences.json`, a JSON object —
`theme` and `lastFolder` today, extensible with future keys preserved),
shared by every page, so it is the same everywhere. Labelling,
sort, and album diff share one in-process saved-selections store,
so saves show everywhere immediately.

Steps gate on the folder's state: **Name** stays disabled until a
folder is chosen and no loose pictures remain in the root, and
**Label** also requires every date folder to have a name — no bare
`YYYY-MM-DD` folders, empty or no-GPS ones included. **Album
diff** is never gated: it is a helper step for adding pictures to
albums before labelling, usable before a folder is chosen and
before naming is complete. Disabled tabs say why on hover, direct
navigation to a gated step redirects to the earliest incomplete
step. Landing is simpler: picking a folder (and the landing page)
goes to Sort while loose pictures remain, otherwise to Name —
even when every folder is already named, it never auto-jumps to
Album diff or Label. Continue links chain the steps in order:
Sort → Name → Album diff → Label. Non-date directories in the
root never block labelling.

The steps:

1. **Sort** (`/sort`) — the folder can be changed right here
   (Choose folder… / paste a path at the top of the tab; the rail
   keeps its Change folder link too). Pictures sitting loose at the top level
   of the folder (not yet split into `YYYY-MM-DD` date folders).
   Three buttons, all
   available: **Sort with Picker** picks the new photos in Google
   Photos and moves each matching file into its date folder (the
   original sortlocal logic), **Sort by dates** uses each file's own
   date with no picking, and **Sort with both dates** (Dec 13, 2026)
   compares the two: it plans first and moves nothing until you
   **Apply** — files whose file and Google dates agree sort as-is,
   disagreements and one-source files (not in the pick, no file
   date) wait in a conflict list with thumbnails for a per-file
   File/Google/Skip choice (Google pre-selected on conflicts, bulk
   apply-to-all buttons), and files with neither date stay listed
   with the reason. It works from a fresh pick, a retained pick
   (**Sort loose with both dates**), or a saved pick (the Load
   saved dialog's both-dates checkbox). Whatever is left over stays listed with the
   reason (no match in the pick, ambiguous duplicate matches —
   duplicate names are disambiguated by capture time, like
   labelling, and only a genuine tie stays behind — no readable date,
   name already in the target folder): sort those by hand and hit
   **Refresh** — naming unlocks once nothing loose remains. Moves
   never overwrite an existing file. A matching Apple `.AAE`
   sidecar moves with its photo (in all sort methods); if the
   target folder already has that sidecar
   name, it stays in the root and the sort results say so. Orphan
   `.AAE` files are ignored and never count as loose pictures. If a named folder
   for the date already exists (`2026-11-01 - Souvla, Dim Sum
   King`), sorted files go into it instead of a bare date folder
   beside it, so an already-named day is never split in two; with
   several named folders for one date the file is left over rather
   than guessed into one of them. A Picker pick is retained after
   sorting: **Save** it under a name in the shared saved-selections
   list (ad-hoc/random kind, like a albumdiff pictures pick), or
   **Load saved** to sort with an earlier pick instead of picking
   again — album picks are not offered here. Loading sorts the
   loose files right away, like a fresh pick completing; an expired
   saved session loads from the stored items and says so. The
   Sort, Album diff, Label, and Create-album pages share one
   stylesheet and saved-selection components (`webassets/`:
   palette, buttons, save rows — labelled, with the default name
   as the input placeholder — saved rows with badge/count/date/
   expired label, dialogs, spinner), and every Picker wait shows
   the same spinner + "Next check in Ns…" countdown + Open the
   Picker ↗ fallback. Only picture/video
   files count as unsorted (`.jpg`, `.heic`, `.png`, `.mov`, …);
   `.DS_Store` and other files are ignored.
2. **Name** (`/name`) — the naming flow below.
   Between naming and labelling, add the photos to their albums by
   hand in Google Photos (the API cannot do that step); the Album
   diff step helps find which ones are missing.
3. **Album diff** (`/albumdiff/`) — pick an album and a set of
   pictures, see
   which pictures are missing from the album, and open them in
   Google Photos to add them by hand before labelling. It shares
   the saved-selections list with labelling — each side has a
   **Load saved** button opening the same dialog sort and
   labelling use, filtered to that side's pick type — and
   switching steps and back loses nothing (picks live
   server-side; the date-range exclusion lives in the page URL,
   `?from=…&to=…`).
4. **Label** (`/label`) — the labelling flow below.

## Name folders
The Name step proposes a name for each `YYYY-MM-DD` folder from
the places near where that day's photos were taken; pick places
next to the photos.

Startup flags (on `photosync` itself):

- `--time-gap 45m` / `--distance-m 100` — clustering knobs: a new stop starts when a photo is more than 45 minutes after the previous one or more than 100 m from the cluster center.
- `--radius-m 200` — Places search radius in meters around each stop.
- Places API key — set `"places-api-key"` in `config/config.json` (see `config/example-config.json`); the app errors out at startup if it is missing.

The same key also powers the naming step's multi-pin cluster maps
(Maps JavaScript API — every candidate pinned beside the average
photo location; hovering a candidate highlights its pin,
hovering a pin shows its name, and clicking a pin selects
that candidate like its list row; map
loads tallied in `cache/maps-js-usage.json` against the
10,000/month Essentials free tier, card on the API quotas page
and bar in the header). One-time Google Cloud setup: enable **Maps JavaScript
API** and **Geocoding API** on the key's project and add both to
the key's API restrictions. (Maps Embed API is no longer used —
disable it / drop it from the key restrictions if you enabled it
for the earlier preview.) Geocoding
powers the reverse-geocoded area label under each stop ("near
Neighborhood, City") and, when Nearby Search finds nothing nearby
(trailheads, viewpoints, rural stops), a pickable locality
candidate. Reverse lookups are cached 30 days in
`cache/places-lookups.json` and tallied in
`cache/geocoding-usage.json` against the 10,000/month Essentials
free tier (card on the API quotas page and bar in the header). If
the Geocoding API is not enabled, naming simply has no area
label or fallback — nothing breaks. The key is visible in the page source
(the JavaScript API loads with it in the script URL), so restrict
the key: HTTP-referrer restriction to `127.0.0.1/*` and
`localhost/*`, plus an API restriction list naming only the APIs
Photosync uses (Places API (New), Maps JavaScript API, Geocoding
API). Without the JavaScript API enabled the maps simply don't
appear; naming itself is unaffected.

Per folder it groups photos into clusters — photos near each other in
space and time are one stop — then makes one Google Places Nearby Search per
cluster (5 results, nearest first). The proposed name is
`YYYY-MM-DD - <picked names joined with ", ">` — one pick per cluster,
in chronological order. The name is capped at 255 bytes (the macOS APFS
limit for a folder name): trailing places are dropped until it fits,
and a single over-long place is truncated at a UTF-8 rune boundary,
so the rename can never fail on length. Photos with no GPS inherit the
nearest photo in time in the same folder; a folder with no GPS at all
is skipped.

Cost: a 2-month batch is roughly 30 days × ~5 clusters ≈ 150 calls,
about 3% of the 5,000/month free Pro tier — effectively $0. Every real
Nearby Search is counted in `cache/places-usage.json` (gitignored),
keyed by month and day: the quota header shows the month's total
against the 5,000-call tier (with a warning past 80%). To start
from the real total instead of zero, seed it on the app's **API
quotas** page with the number from the Cloud Console; seeding
overwrites the
month, never adds, and a new month starts a fresh key while older
months stay stored. Run it again any time the tally needs correcting —
for example if the tally file is ever deleted, or if calls were made
outside this tool. The console daily quota is the hard stop — there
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

The page lists the folders with progress;
per folder it shows each cluster's photos as thumbnails next to the
candidate shortlist beside a small map of the stop (every
candidate pinned beside the average photo location; hovering
a candidate highlights its pin, hovering a pin shows its
name, clicking a pin selects it — name, type, distance — the type is shown
so a cafe, a restaurant, and a trailhead are easy to tell apart;
the address is hidden, and a Maps link beside each candidate opens
its Google listing in a new tab, built from the place ID the search
already returned, so it costs no extra call). Each stop's heading
has a Map link too, opening Google Maps at the stop's center — the
median centroid of its photos' GPS points, the same point the Places
search ran from — in a new tab, so the spot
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
cluster (two stops at the same spot share one cached lookup). Places usage shows in the shared quota header at the top of the
page (see the app description above), updating live as stops are
searched and re-searched. Lookups are cached in `cache/places-lookups.json`
for 5 days, keyed by the stop's location, so reopening a folder — or
re-running the tool on the same photos — reuses the shortlist
instead of calling the API again.

A folder's identity is its `YYYY-MM-DD` date prefix, not its full
name: renames only ever change the description after the date. The
page re-scans the folders from disk whenever the list loads (and
there is a ↻ Refresh button for a manual re-scan), so a folder
renamed by hand outside the browser shows up under its new name, new
folders appear, and deleted ones drop out. Todo-ness follows the
name: a folder that already has places after its date
(`YYYY-MM-DD - place1, place2`) loads as done, only a bare date is
todo — including after a hand rename in either direction. Photos moved between
folders show up in their new place too: a folder whose photos
changed reloads fresh on refresh, while a folder whose photos did
not change keeps its picks. For a todo (bare-date) folder, picks
live in the browser's localStorage (keyed by root + folder +
content signature, per stop by a stable cluster key), so they
survive a server restart mid-naming; they are sent to the server
only when you confirm the rename, then cleared. On an
already-named folder, edits are session-only — refreshing or
navigating away re-derives the picks from the folder name and
discards unconfirmed changes. A stop whose photos changed, or a
folder renamed by hand, drops its stored picks instead of applying
them to the wrong stop. A renamed folder stays in
the list and stays clickable: opening it reloads its stops fresh and
derives the starting picks from the name it has now (the description
split on `", "`, mapped to the stops in order), so you can keep
editing it — and confirming renames it again from the name it has
now. Text fields never trim while you type: a trailing space stays
until the field loses focus, when it is trimmed, and the server
trims the stored name on submit. A skipped folder stays in the list
and stays clickable too: opening it puts a bare folder back to
pending with its picks kept — skipping only keeps it out of the automatic move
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
## Label albums
The Label step (`/label`) adds each date folder's name as a text
label inside an album, placed after that day's photos. The setup
album list (hidden albums included) has a **Filter albums** box:
case-insensitive title substring, instant, with an "N of M
albums" count and a clear button; a picked album filtered out
of view stays in the labelling set.

The flow, per album:

1. Pick an album's photos in the Picker — picking (or loading a
   saved pick) is what puts an album in the labelling set; there
   are no tick boxes, and **Clear** on a picked album's card
   removes the pick and its plan. Only albums created by this app
   appear here — the Library API cannot list any others — so use
   the Manage Albums stock first for an album made in the Photos
   UI. That
   pick is the album's known contents: the plan is built from what
   is actually in the album, not from anchor probing. Once an
   album has picked photos, "Add more" accumulates another pick
   (an album over the 2,000-item per-session cap is built in
   batches). A pick can be saved under a name (the suggested name
   is "<album title> - yyyy/mm/dd" with the current date) and
   loaded again later from the **Load saved** dialog on each
   album, which lists the same saved selections Album diff uses
   (`cache/saved-picker-sessions.json`) — so a batch labelled into
   several albums is not re-picked every time. Saved selections
   record whether they are an entire album or a random selection:
   this dialog lists album picks only, Album diff's per-side Load saved dialogs filter the same
   way, and every row carries a
   type badge. Saving over an existing name + type asks first —
   overwrite, add new, or cancel — everywhere, and a successful
   save shows a transient green "✓ Saved!" beside the Save button
   (never on failure). Choosing one
   closes the dialog right away and loads in the background (a
   spinner on that album's card), so another album can be loaded
   in parallel meanwhile; a failed load's message lands on the
   card. Stale saves are removed with the trash control in that
   dialog (delete asks for
   confirmation first) — the same controls the sort step's dialog
   and Album diff's dialog have; there is no saved section on
   the page itself. **Refresh albums** sits right-aligned on the
   Albums heading line, and each album card (hidden albums too)
   has an **Open in Google Photos ↗** link right-aligned on its
   heading line, opening the album in a new tab.
2. Picked albums show a compact summary ("N labels ready · M
   folders with no photos in album"). When the picks are ready,
   **Start labelling (N albums)** walks through them one at a
   time, in album-list order. Each album's screen is its full
   plan: every folder is a row
   with a checkbox. A folder with photos in the album starts
   checked; unticking it greys the row ("not enabled for this
   run") and leaves its label out, without shifting any other
   label's anchor. A folder with no photos in the album is greyed
   with its checkbox unchecked and locked ("no photos from this
   folder are in the album"). Each row shows the photo its label
   goes after (hover the filename to preview that photo; the count
   of fallbacks follows if it is missing), or "at the front" for
   the last folder's label. Label text is editable per album —
   one album's label for a folder can differ from another album's
   and from the local folder name; edited labels are marked, Reset
   restores the folder name (empty text does too). Checkbox
   choices and label edits alike are temporary browser state for
   the page session only, never cached: they travel with the run
   request, and reloading the page (or switching folders) forgets
   them, back to the membership defaults. The preview always shows exactly the
   text the run will write.
3. Run it: one label at a time, in plan order. The progress line
   counts added / skipped / failed / pending, and each plan row
   carries its own result (added ✓, skipped, or the error) —
   there is no separate log. Stop finishes the current label,
   then stops — the labels already added stay. When a run
   finishes (done, stopped, or failed) a browser notification
   names the album and the counts; clicking it focuses the tab.
   Permission is asked when a run starts, never on page load,
   and a denied permission just means no notification. **Next album**
   moves on (also after a stopped run); **Skip album** leaves an
   album for a later walkthrough; **Back to setup** returns to
   the album list with picks and choices intact. After the last
   album, a summary lists each album's outcome. An album whose
   run completed is marked done in setup and left out of later
   walkthroughs (re-running would duplicate its labels); **Clear**
   on its card resets that. Walkthrough position and done marks
   are page-session state like the checkbox choices — reloading
   forgets them.

The album list is cached in `cache/albums.json` (the full list,
hidden and shown, in the API's order — which is preserved exactly,
never re-sorted; each entry also carries the album's Google
Photos `productUrl` for the open link, filled in on refresh): the page serves the cache immediately and
refreshes it from the API in the background, so new albums appear
(shown by default), albums that are gone drop out (with a note if
one was in use), and titles/counts update. The first run fetches
synchronously and builds the cache; a corrupt cache is rebuilt from the
API with the corrupt file kept aside as `albums.json.corrupt`.

Albums you don't label into can be hidden: **Hide** on an album keeps
it out of the list and the plan, and the collapsed **Hidden albums
(N)** section at the bottom of the list unhides it. The hidden flag
lives in the album cache, globally, and a pick already made is
kept —
unhiding restores the album with its plan. Hidden is keyed by the
album ID + title pair: pre-created temp albums can be hidden under
their temp titles, and renaming one (in Google Photos) unhides it
on the next refresh; renaming it back does not re-hide it.

Matching is by filename, with duplicate names disambiguated by
capture time: a name unique on both sides matches with no time
check (edited times and missing EXIF keep working), while a name
shared by several folders and/or several picked copies pairs each
local file with the copy whose capture time clearly matches —
EXIF offset first, then the GPS timezone, then the folder date.
Anything genuinely ambiguous counts for no folder and is noted on
its plan row ("N photos couldn't be matched unambiguously")
instead of being guessed. Anchor lines show the anchor's date
("after 'IMG_0267.HEIC' (2026-07-13)") so same-name anchors are
distinguishable.

The placement rules: a label goes after the
next folder's photos (oldest first), the last folder's label goes at
the front, a label with no working anchor is left out rather than
put at the front, and a folder whose picked photos are all proven
missing is skipped. Re-running after a partial run duplicates the
labels that already landed (addEnrichment is not idempotent and the
app cannot list existing labels for phone-uploaded photos), so check
the album before re-running.

Cost: the shared quota header shows Library API calls made today
against the 10,000/day limit, counted in
`cache/photos-usage.json` (gitignored, a daily count — the
Library quota resets daily). Only requests to
`photoslibrary.googleapis.com` count; Picker calls and token
refreshes go elsewhere and do not count. A corrupt tally file
restarts at zero. There is no local cap — the
console quota is the hard stop — and a quota failure reads as
"daily quota reached" instead of the raw error. Pacing (a minimum
interval between Library calls) is still parked.

## API quotas

The **API quotas** link in the quota header opens `/quotas` (same-tab): all
tracked tallies in one place — Photos Library API calls today
against 10,000/day (`cache/photos-usage.json`), Places Nearby
Search calls this month against the 5,000/month free tier
(`cache/places-usage.json`), Geocoding reverse lookups this
month against the 10,000/month Essentials tier
(`cache/geocoding-usage.json`), and Maps JavaScript map loads
this month against 10,000/month (`cache/maps-js-usage.json`) —
all four also show in the header — with what
counts against each,
counting-since, a link to each
API's Google Cloud Console quotas page (select the right
project there; no project is hardcoded), and a seed/edit control
per quota that sets the current period's count to an exact value
after confirming old → new. Seeding exists for moving the app to
a new machine without the cache files, or correcting a tally
against the console numbers — the tallies are local counts, the
console is authoritative. It changes only the local tally, never
Google's count. The Picker API quota (100,000 requests/minute)
is not tracked; it is effectively unlimited at this volume. The
page lives in the app at `/quotas`.

## Manage Albums
Only albums created by this app can be labelled, so empty albums
are pre-created as stock and renamed when needed. Manage Albums
(**Manage Albums** in the rail, `/managealbums/`) maintains a
stock of six — `NewScriptAlbum1` through `NewScriptAlbum6`. The
page shows all six slots — present
(with each album's photo count, so a stock album that was used
without being renamed stands out, duplicates shown rather than
hidden, and an **Open in Google Photos ↗** link per album) or
missing — with an "N of 6 ready" summary. It
loads instantly from the shared album cache
(`cache/albums.json`, the same one labelling uses) and refreshes
from the API in the background on page load; **Refresh** forces
a refresh. At the top, **Create album** makes one album with a
specific name — ready to use immediately, so it is not hidden
(a stock name is hidden like stock; an exact duplicate title
asks for confirmation first). At the bottom, **All albums (N)**
lists every cached album in cache order with its photo count,
hidden badge, Open in Google Photos link, and a Hide/Unhide
toggle (stock rows have it too) writing the same hidden state
labelling reads, so the Label step reflects it immediately. The
same **Filter albums** box as the Label step narrows this list
(the stock section stays visible).
When slots are missing, **Create missing albums (N)** creates
exactly those, refreshes the cache and page from the API right
away, and auto-hides the new albums so they stay out of labelling
until one is renamed for use (renaming unhides it). A partial
failure reports which albums were created and which failed, and
the button remains for whatever is still missing; with full
stock it reads "All 6 ready". Take a stock album at random,
rename it in Google Photos, and top the stock back up here
whenever. One-off albums with any title are created with the
**Create album** box at the top of the same page.

The rail warns when stock runs low: at 4 or fewer of 6
ready, a **⚠ N/6** badge appears beside Manage Albums on every
page (Manage Albums itself included, where the "N of 6 ready"
heading also turns warning-colored), linking to the tool. The
count is recomputed from the album cache and refreshed with
the quota header (page load + after quota actions; no poll),
so on a cold start it appears at the next action or
navigation once the cache has loaded (a failed refresh keeps
the last known count; no warning while the count is
unknown). The
check is automated, creation is not — nothing is ever created
without pressing the button.
