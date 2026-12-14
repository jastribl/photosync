# Photosync UI plan — one app: sort, name, label

Status: **done** (Dec 10–13, 2026). The app was built as planned —
sort → name → album diff → label in one web app — and the old CLIs
and standalone tools were removed Dec 13, 2026. This doc is kept as
the historical record; README.md and AGENTS.md describe the current
app.

## Where things stand

Four tools, run as separate scripts:

- `sortlocal` — Picker session, sorts local files into `YYYY-MM-DD`
  folders by local EXIF date + the picked photo's CreationTime.
- `suggestnames` — web UI (`127.0.0.1:8765`), proposes place names for
  date folders from nearby Places, renames folders.
- `labelphotos` — CLI, one album per run: builds the label plan up
  front, then inserts text-enrichment labels into the album, falling
  back through later folders' photos for an anchor.
- `createalbum` — CLI, makes an app-created album (the app can only
  see albums it created itself).

The flow today is: sort, then suggest names, then Justin adds photos
to albums by hand in Google Photos, then `labelphotos` once per album.
The labelling step is the rough edge: it is CLI-only, one album per
run, and it probes every anchor to discover whether a photo is in the
album — for folders that are not in the album at all, that burns
hundreds of calls before the skip logic kicks in (Dec 9, 2026: the
album held none of the photos). The Dec 9 temp fix logs every anchor
miss and classifies 429s, so the run is visible and can be killed, but
the workflow is still a script per album.

## The flow, end to end

One web app, one root dir, four steps in order:

1. **Sort** — if the root is not sorted yet, run the sort step
   in-app when the app starts.
2. **Suggest names** — the existing web UI, unchanged in behavior.
3. **Add to albums (manual)** — Justin adds photos to albums in the
   Google Photos UI. The app cannot do this step (see below).
4. **Label** — the new labelling UI: pick albums, pick which folders
   to label into each, apply the labels.

The app is the main entry point: starting it is starting the whole
job, instead of running one script per step.

## UI 1 — labelling

The point of this UI, in Justin's words: select which albums to label
from which photos, and opt in/out of labelling some things for some
albums. Then come to this UI to apply the labels.

- **Album picker** — the app-created albums, from `GetAllAlbums`.
  Pick one or more albums to label in this run.
- **Folder × album matrix** — every date folder in the root against
  every chosen album, with a checkbox per cell. A folder can be
  labelled into one album and skipped in another. De-selecting a
  folder means its photos are never probed for that album: that is
  the quota fix — no more endless searching for folders of images
  that do not exist in the album. Defaults: all checked (membership
  is unknowable without probing, so the tool cannot pre-check a box);
  Justin unchecks what he knows is not there.
- **Plan preview before writing** — the label plan is already built
  up front by `labelling.BuildLabelPlan`; show it per album (label
  text, anchor photo, fallbacks) exactly like the CLI dry run, and
  only write on confirm.
- **Live progress + misses** — the run streams progress per label,
  and the per-miss log lines from the Dec 9 fix ("Not in album:
  'x.jpg' (anchor 12 of 300 for label '...')") are visible in the
  page, so a run racing through a missing album is obvious and can be
  stopped from the UI.
- **Usage shown** — Library API calls made this run / today, against
  the 10,000/day limit, so quota is visible instead of a surprise.
- **Reuse, don't rewrite** — the placement rules stay exactly as
  they are: labels sit after the next folder's photos (newest-first
  album), anchor fallback oldest-first through later folders, a label
  with no working anchor is left out rather than placed at the front,
  and a folder whose picked photos are all proven missing is skipped.
  The Picker session is the same bridge as now: the picked set is
  fetched once and reused across albums in the run.

## UI 2 — the app as the entry point

- **Sort on startup** — when the app starts against a root, it checks
  whether the root looks sorted (top-level `YYYY-MM-DD` folders
  present). If not, it offers the sort step in-app: create the Picker
  session, hand Justin the Picker link to click (a link in the page,
  not a spawned browser), wait for the picks, then sort. If the root
  is already sorted, skip straight to naming.
- **Steps in one place** — sort, then suggest names, then labelling,
  as successive steps in the same app and the same server run, instead
  of three separate commands.
- **The existing suggestnames UI stays as it is** — same lazy
  per-folder lookups, same 5-day lookup cache, same usage counter,
  same rename/confirm/skip behavior. The labelling UI is a new step
  after it, not a rewrite of it.

## What stays manual

**Adding photos to albums.** The app cannot add user (phone-uploaded)
photos to an album via the API: since the March 2025 Library API
change, `albums.batchAddMediaItems` rejects Picker-picked user photos
(verified Nov 25, 2026) — the app can only add media items it created
itself. So Justin adds photos to albums in the Google Photos UI by
hand, then comes back to the labelling UI to apply labels. This is a
hard API limit, not a missing feature; if Google ever re-opens it,
revisit.

## Technical approach

- **Build on the existing web UI server** (`webui/`), not a second
  app: add a sort step and a labelling step to the same server, same
  port, same one-root-dir-per-run model.
- **Server-side, reuse the packages**: `labelling` for the plan and
  the proven-empty skip, `photos` for the Picker session and
  `AddTextEnrichmentToAlbum` (with the Dec 9 classified retries),
  `suggest` for the naming step. No new API surface is needed for the
  core work — the CLIs already prove each piece.
- **State stays local and small**, like the existing caches: the
  Places lookup cache and usage counter already live in `cache/`
  (gitignored). Per-album folder selections, if persisted at all, go
  in a similar local file — not in the album, which the API cannot
  read back.
- **The CLIs keep working** as standalone tools, at least at first;
  the web app is a wrapper around the same code, not a replacement.
  Revisit once the app covers the whole flow.

## Open questions (decide before building)

- How does the labelling UI get the picked set — one Picker session
  per app run, reused across albums (as the CLI does now), or one
  session per album?
- Do the sort step and the labelling step share one Picker session
  (same picked photos), or does each step run its own?
- Are per-album folder selections remembered between runs (a local
  state file), or re-chosen every time?
- What exactly counts as "sorted" for the startup check — any
  top-level date folder, all top-level entries dated, or something
  else?
- Does the combined app stay one server / one root dir per run, like
  suggestnames now, or take the root as a step inside the UI?
- Do the CLIs stay long-term, or does the web app replace them once
  it covers the flow?

## Sequencing

1. The uncovered flow Justin describes next — build that first.
2. The labelling UI (UI 1).
3. The entry-point / sort integration (UI 2) — or together with (2),
   since the labelling UI lives inside the entry-point app.

## Non-goals (for now)

- Adding photos to albums via the API (impossible for user photos —
  see above).
- Editing or removing labels after they land (that needs the label
  store: enrichment IDs, history, manual-removal drift — researched
  Nov 25, 2026, not built).
- Multiple root dirs in one server run.
- Anything that changes the placement rules — those stay as they are.
