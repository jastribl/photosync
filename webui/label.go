// The labelling UI: pick albums, pick each album's photos through a
// Picker session, choose which folders to label into each album, see
// the plan, and apply the labels. It lives in the same server as the
// naming UI (webui), on the /label page, so one app covers naming
// then labelling for a root dir.
//
// How it works, and why it does not probe: for each album, the user
// picks the album's photos in the Picker — the picked set IS the
// album's known contents, because the Library API cannot list an
// album's user photos. The label plan is built from that known
// membership (labelling.GetTopLevelFolderInfo +
// labelling.BuildLabelPlan over the album's picked set), so every
// anchor is already known to be in the album and the run makes one
// addEnrichment call per label instead of probing each anchor. The
// fallback chain in labelling.AddLabelWithFallback stays as a safety
// net for an incomplete pick. The placement rules are exactly the
// CLI's: a label goes after the next folder's photos (oldest first),
// the last folder's label goes at the front, a label with no working
// anchor is left out, and a folder with no photos in the album gets
// no label.
//
// Which folders get labels is chosen in the plan itself (Justin's
// simplification, Dec 11, 2026 — there is no separate folder ×
// album matrix): every folder is a plan row with a checkbox.
// A folder with photos in the album starts checked; unchecking it
// greys the row ("not enabled for this run") and leaves its label
// out of the run, without shifting any other label's anchor —
// anchors come from membership, not checkbox state. A folder with
// no photos in the album is greyed with its checkbox unchecked and
// locked ("no photos from this folder are in the album"). Label
// texts are editable per album in the plan preview (one album's
// label for a folder can differ from another album's, and from the
// local folder name). Checkbox choices and label edits alike are
// temporary browser state only (Justin's call — caching them was
// "not helpful and a bit weird"): the page holds them for the
// session, sends them with the run request, and a reload, restart,
// or folder switch forgets them, back to the membership defaults.
// The preview overlays the session state, so it shows exactly what
// the run will write. The per-album picks are saved in the shared saved
// selections file (cache/saved-picker-sessions.json), the same list
// findmissing uses, so a pick can be reloaded instead of re-picked.
// Loading one closes the Load saved dialog immediately and runs in
// the background — the album card shows a spinner, other albums
// stay usable, and loads into different albums run in parallel (a
// second load into the same album is refused until the first
// lands).
// The album list itself is cached in cache/albums.json (see
// albumcache.go): listing albums through the API is slow, so the
// page serves the cache immediately and refreshes it in the
// background, reconciling new/gone/renamed albums when the refresh
// lands. The cache also holds each album's hidden flag, and album
// order is the API's order, preserved exactly (it already reads as
// most-recent-first, so nothing re-sorts it). A hidden album leaves
// the list and the plan; unhiding restores it with its pick intact
// (and so its plan, since a pick is what puts an album in the
// labelling set — Clear on the card removes the pick and the
// plan). Hidden is keyed by the (ID, title) pair:
// renaming a hidden album unhides it on the next refresh (see
// albumcache.go).
package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jastribl/photosync/labelling"
	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/savedselections"
)

// PhotosClient is the Photos calls the labelling UI needs. The real
// *photos.Client satisfies it; tests pass a stub.
type PhotosClient interface {
	labelling.EnrichmentAdder
	GetAllAlbums() ([]*photos.Album, error)
	NewPickerSession() (*photos.PickerSession, error)
	GetSessionInfo(sessionID string) (*photos.PickerSession, error)
	GetAllMediaItemsForSessionID(sessionID string) ([]*photos.MediaItem, error)
	// DoWithAuth fetches a picked item's base URL with the user's
	// token, for the thumbnail proxy (hover previews and the
	// visualization grid) — a plain <img> cannot send the
	// Authorization header a base URL needs.
	DoWithAuth(req *http.Request) (*http.Response, error)
}

// labelAlbumState is one album in the labelling run and its picked
// photos (its known contents). There is no separate "selected"
// flag (Justin's simplification, Dec 11, 2026): an album with a
// pick is in the labelling set — its plan shows and can run — and
// Clear removes the pick, which is how an album leaves the set.
type labelAlbumState struct {
	id    string
	title string
	// The pick: the album's photos, from a Picker session (or a saved
	// selection). sessionID is the latest session the pick came from;
	// items is the accumulated set across batches.
	sessionID      string
	pickerURI      string
	sessionExpires time.Time
	items          []*photos.MediaItem
	fetching       bool
	done           bool
	appendMode     bool
	stale          string // "", "expired", or "unreachable"
	// loading is a saved-pick load in flight into this album. Loads
	// into different albums run in parallel (the dialog closes at
	// once and the card shows a spinner); a second load into the
	// same album, or a pick start, is refused until it lands.
	loading bool
	// pickVersion bumps whenever the picked set changes, so the
	// page refetches the plan exactly then (a reload with the same
	// photo count still counts).
	pickVersion int
}

// labelRunResult is one label in a run, in plan order.
type labelRunResult struct {
	Text   string `json:"text"`
	Status string `json:"status"` // pending, added, skipped, failed
	Note   string `json:"note,omitempty"`
}

// labelRunState is a label run in progress (or finished). The run
// happens in a goroutine: the page polls for progress, and Stop sets
// stop, which the loop checks between labels.
type labelRunState struct {
	albumID    string
	albumTitle string
	running    bool
	stop       bool
	done       bool
	startedAt  time.Time
	finishedAt time.Time
	results    []labelRunResult
	log        []string
	added      int
	skipped    int
	failed     int
	err        string
}

// labelState is the labelling UI's state, guarded by its own mutex so
// a long label run does not block the naming UI (which uses s.mu).
type labelState struct {
	mu           sync.Mutex
	albums       []*labelAlbumState
	byID         map[string]*labelAlbumState
	saved        []savedselections.Selection
	savedLoaded  bool
	savedCorrupt bool
	savedPath    string
	// The album cache: entries in API order (display order is
	// derived), loaded once, refreshed in the background.
	cache          albumCacheFile
	cacheLoaded    bool
	cacheCorrupt   bool
	albumsLoaded   bool
	refreshing     bool
	lastRefreshTry time.Time // last background refresh attempt, for staleness
	migrateHidden  bool      // absorb cache/hidden-albums.json on first build
	migratedHidden bool      // rename it aside after the cache saves
	cacheWarning   string
	refreshWarning string
	albumsNotice   string
	albumsPath     string
	hiddenPath     string
	run            *labelRunState
	usagePath      string
	now            func() time.Time
}

// labelPlanItem is one row of the plan preview: one folder, its
// label (the folder name; the page overlays session edits), and
// where the label will go. Every folder is a row, in folder order.
// Labelable means the folder has photos in the album: its checkbox
// starts checked and he can uncheck it for the run. A folder that
// is not labelable has no photos in the album — the page greys the
// row, locks its checkbox unchecked, and shows SkipReason.
type labelPlanItem struct {
	Text      string `json:"text"`
	FolderID  string `json:"folderId"`
	Labelable bool   `json:"labelable"`
	Anchor    string `json:"anchor,omitempty"`
	// AnchorID is the anchor photo's media item ID, so the page can
	// fetch its thumbnail for the hover preview.
	AnchorID   string `json:"anchorId,omitempty"`
	Fallbacks  int    `json:"fallbacks"`
	Front      bool   `json:"front"`
	SkipReason string `json:"skipReason,omitempty"`
}

// newLabelState builds the labelling state for a server that has a
// Photos client attached. The album list loads lazily, on the first
// state read, so a server started without an album list (or with the
// Photos API briefly down) still serves the page.
func newLabelState(savedPath, albumsPath, hiddenPath, usagePath string) *labelState {
	return &labelState{
		byID:       map[string]*labelAlbumState{},
		savedPath:  savedPath,
		albumsPath: albumsPath,
		hiddenPath: hiddenPath,
		usagePath:  usagePath,
		now:        time.Now,
	}
}

// labelEnabled is false when no Photos client is attached (the naming
// server on its own): the labelling handlers refuse with a clear
// message instead of a nil-pointer panic.
func (s *Server) labelEnabled() bool { return s.photos != nil && s.label != nil }

// requireLabel writes a 503 when labelling is not available and
// returns false; handlers call it first.
func (s *Server) requireLabel(w http.ResponseWriter) bool {
	if !s.labelEnabled() {
		http.Error(w, "labelling is not available: start the server with a Photos client (labelui)", http.StatusServiceUnavailable)
		return false
	}
	return true
}

// ensureLabelSavedLocked loads the shared saved selections list once
// (from the same file findmissing uses), under the labelling mutex.
func (s *Server) ensureLabelSavedLocked() {
	if s.label.savedLoaded {
		return
	}
	s.label.savedLoaded = true
	list, err := savedselections.Read(s.label.savedPath)
	if err == nil {
		s.label.saved = list
		return
	}
	if !os.IsNotExist(err) {
		s.label.savedCorrupt = true
		log.Printf("saved Picker selections file %s is unreadable (%v); refusing to overwrite it", s.label.savedPath, err)
	}
	s.label.saved = []savedselections.Selection{}
}

// labelAlbumHiddenLocked is whether an album is hidden from the
// labelling page, per the album cache.
func (s *Server) labelAlbumHiddenLocked(id string) bool {
	for _, entry := range s.label.cache.Albums {
		if entry.ID == id {
			return entry.Hidden
		}
	}
	return false
}

// labelSetAlbumHiddenLocked hides or unhides one album in the cache
// and saves it, so the choice survives the server stopping and
// applies in the other app (photosync / labelui) too. The flag
// belongs to the album's current title (the ID+title pair): a later
// rename unhides it in the refresh reconcile. On a save failure the
// in-memory flag is restored, so the page never claims a change
// that did not land. Unhiding an album that is not in the cache
// (already gone) is a no-op; hiding one is refused by the caller,
// which checks the list first.
func (s *Server) labelSetAlbumHiddenLocked(id string, hidden bool) error {
	for i := range s.label.cache.Albums {
		entry := &s.label.cache.Albums[i]
		if entry.ID != id {
			continue
		}
		if entry.Hidden == hidden {
			return nil
		}
		entry.Hidden = hidden
		if err := s.saveAlbumCacheLocked(); err != nil {
			entry.Hidden = !hidden
			return fmt.Errorf("could not save the album cache: %w", err)
		}
		return nil
	}
	if !hidden {
		return nil
	}
	return errors.New("that album is not in the list")
}

// saveAlbumCacheLocked writes the cache atomically. Two kinds of
// leftovers are handled here so no caller can forget them: a corrupt
// cache file is renamed aside (cache/albums.json.corrupt, with a
// timestamp if that name is taken) before the rebuilt cache is
// written, so recoverable data is never silently destroyed — if the
// rename fails, nothing is written; and after the old
// hidden-albums.json has been migrated in, it is renamed to
// hidden-albums.json.migrated, preserved but never read again.
func (s *Server) saveAlbumCacheLocked() error {
	if s.label.cacheCorrupt {
		aside := s.label.albumsPath + ".corrupt"
		if _, err := os.Stat(aside); err == nil {
			aside = fmt.Sprintf("%s.corrupt-%s", s.label.albumsPath, s.label.now().Format("20060102-150405"))
		}
		if err := os.Rename(s.label.albumsPath, aside); err != nil {
			s.label.cacheWarning = fmt.Sprintf("The album cache file is corrupt and could not be moved aside (%v), so it was left untouched and the cache was not written.", err)
			log.Printf("album cache: cannot move corrupt file %s aside: %v", s.label.albumsPath, err)
			return err
		}
		s.label.cacheCorrupt = false
		s.label.cacheWarning = fmt.Sprintf("The album cache file was corrupt and has been rebuilt from Google Photos. The corrupt file is kept as %s.", aside)
	}
	if err := s.label.cache.save(s.label.albumsPath); err != nil {
		s.label.cacheWarning = fmt.Sprintf("Could not save the album cache (%v) — the album list, hidden choices, and ordering may not persist.", err)
		log.Printf("album cache: cannot save %s: %v", s.label.albumsPath, err)
		return err
	}
	if s.label.migratedHidden {
		s.label.migratedHidden = false
		if err := os.Rename(s.label.hiddenPath, s.label.hiddenPath+".migrated"); err != nil {
			log.Printf("album cache: cannot rename migrated %s aside: %v", s.label.hiddenPath, err)
		}
	}
	return nil
}

// labelVisibleAlbumLocked returns one album by ID, refusing a hidden
// one: a hidden album cannot be picked, planned, or run
// until it is unhidden.
func (s *Server) labelVisibleAlbumLocked(id string) (*labelAlbumState, error) {
	album, err := s.labelAlbumLocked(id)
	if err != nil {
		return nil, err
	}
	if s.labelAlbumHiddenLocked(id) {
		return nil, errors.New("that album is hidden — unhide it first")
	}
	return album, nil
}

// ensureLabelAlbumsLocked makes sure the album list is available,
// under the labelling mutex. With a cache on disk it serves the
// cache immediately and refreshes from the API in the background —
// the page polls state, so the refreshed list appears on its own.
// Without a usable cache (first run, or a corrupt cache file) it
// fetches synchronously, as the page always did, and builds the
// cache. A failed synchronous fetch is an error; a failed
// background refresh keeps serving the cache with a warning.
func (s *Server) ensureLabelAlbumsLocked() error {
	if s.label.albumsLoaded {
		// A page load long after the list was fetched refreshes it
		// again in the background; the 3 s state poll does not,
		// because attempts are at most one per staleness window
		// (including failed ones, so an API outage is not hammered).
		if s.label.now().Sub(s.label.lastRefreshTry) > albumRefreshStaleAfter {
			s.startAlbumRefreshLocked()
		}
		return nil
	}
	if !s.label.cacheLoaded {
		s.label.cacheLoaded = true
		cache, exists, err := loadAlbumCache(s.label.albumsPath)
		switch {
		case err == nil && exists:
			s.label.cache = cache
			s.label.lastRefreshTry = cache.UpdatedAt
			s.rebuildLabelAlbumsLocked()
			s.label.albumsLoaded = true
			s.startAlbumRefreshLocked()
			return nil
		case err != nil:
			// Corrupt: warn and rebuild from the API below. The
			// corrupt file is moved aside before anything is
			// written (saveAlbumCacheLocked), never overwritten.
			s.label.cacheCorrupt = true
			s.label.cacheWarning = "The album cache file (cache/albums.json) is corrupt — rebuilding it from Google Photos."
			log.Printf("album cache file %s is unreadable (%v); rebuilding it from the API", s.label.albumsPath, err)
		}
		// No usable cache: the first successful build absorbs the
		// old hidden-albums.json, if there is one.
		s.label.migrateHidden = true
	}
	albums, err := s.photos.GetAllAlbums()
	if err != nil {
		return err
	}
	s.label.lastRefreshTry = s.label.now()
	s.applyAlbumListLocked(albums)
	return nil
}

// albumRefreshStaleAfter is how old the album list may get before a
// state read kicks off another background refresh.
const albumRefreshStaleAfter = 5 * time.Minute

// startAlbumRefreshLocked refreshes the album list from the Library
// API in the background (app-created albums only — the API cannot
// list any others). One refresh at a time; the state carries
// albumsRefreshing while it runs, and the page's state poll picks
// the reconciled list up when it lands. A failed refresh leaves the
// cached list serving, with a warning on the page.
func (s *Server) startAlbumRefreshLocked() {
	if s.label.refreshing || s.photos == nil {
		return
	}
	s.label.refreshing = true
	s.label.lastRefreshTry = s.label.now()
	client := s.photos
	go func() {
		albums, err := client.GetAllAlbums()
		s.label.mu.Lock()
		defer s.label.mu.Unlock()
		s.label.refreshing = false
		if err != nil {
			s.label.refreshWarning = fmt.Sprintf("Could not refresh the album list (%v) — showing the cached list.", err)
			log.Printf("album cache: background refresh failed: %v", err)
			return
		}
		s.label.refreshWarning = ""
		s.applyAlbumListLocked(albums)
	}()
}

// applyAlbumListLocked folds a fresh API album list into the cache
// and the in-memory list: new albums arrive shown, gone albums are
// removed from cache and page, titles/counts update, and hidden
// flags survive (unless the album was renamed — see
// reconcileAlbumCache). Each album's pick survives too, hidden or
// not. If a removed album was in use — picked,
// or mid-pick — a note on the page says so instead of it silently
// vanishing. On the first build, the old hidden-albums.json is
// absorbed (its flags migrate in; the file is renamed aside once
// the cache saves).
func (s *Server) applyAlbumListLocked(apiAlbums []*photos.Album) {
	entries, removed := reconcileAlbumCache(s.label.cache.Albums, apiAlbums)
	if s.label.migrateHidden {
		s.label.migrateHidden = false
		if _, err := os.Stat(s.label.hiddenPath); err == nil {
			hidden, err := loadHiddenAlbums(s.label.hiddenPath)
			if err != nil {
				s.label.cacheWarning = "The old hidden albums file (cache/hidden-albums.json) is corrupt, so its hidden choices could not be carried into the album cache. The file was left untouched."
				log.Printf("hidden albums file %s is unreadable (%v); leaving it untouched", s.label.hiddenPath, err)
			} else {
				// Hidden is the (ID, title) pair: a flag migrates
				// only if the album still carries the title it was
				// hidden under. A renamed temp album stays shown.
				// An old entry with no stored title cannot be
				// checked, so its flag migrates as before.
				hiddenTitles := map[string]string{}
				for _, entry := range hidden.Albums {
					hiddenTitles[entry.ID] = entry.Title
				}
				for i := range entries {
					if title, ok := hiddenTitles[entries[i].ID]; ok && (title == "" || title == entries[i].Title) {
						entries[i].Hidden = true
					}
				}
				s.label.migratedHidden = true
			}
		}
	}
	for _, entry := range removed {
		prev, ok := s.label.byID[entry.ID]
		if ok && (len(prev.items) > 0 || (prev.sessionID != "" && !prev.done)) {
			note := fmt.Sprintf("%q is no longer in your album list, so it was removed from this page.", entry.Title)
			if !strings.Contains(s.label.albumsNotice, note) {
				if s.label.albumsNotice != "" {
					s.label.albumsNotice += " "
				}
				s.label.albumsNotice += note
			}
		}
	}
	s.label.cache.Albums = entries
	s.label.cache.UpdatedAt = s.label.now()
	_ = s.saveAlbumCacheLocked() // failures warn on the page; the list still serves
	s.rebuildLabelAlbumsLocked()
	s.label.albumsLoaded = true
}

// rebuildLabelAlbumsLocked rebuilds the in-memory album list from
// the cache entries in cache order (the API's order, preserved
// exactly), keeping each surviving album's pick.
func (s *Server) rebuildLabelAlbumsLocked() {
	kept := map[string]*labelAlbumState{}
	albums := make([]*labelAlbumState, 0, len(s.label.cache.Albums))
	for _, entry := range s.label.cache.Albums {
		album, ok := s.label.byID[entry.ID]
		if !ok {
			album = &labelAlbumState{id: entry.ID}
		}
		album.title = entry.Title
		kept[entry.ID] = album
		albums = append(albums, album)
	}
	s.label.byID = kept
	s.label.albums = albums
}

// resetLabelForRootLocked clears the per-root labelling state when
// the app switches folders: picks, saved list, and any
// run. (Plan checkbox choices and label edits are browser session
// state; the page drops them when the root in the state changes.)
// The album cache is account-level, so it (and the hidden flags in
// it) carries over; the album states are rebuilt fresh from it. A
// background refresh or saved-pick load already in flight
// reconciles against the fresh states, so nothing from the
// previous root leaks back in.
func (s *Server) resetLabelForRootLocked() {
	s.label.saved = nil
	s.label.savedLoaded = false
	s.label.savedCorrupt = false
	s.label.run = nil
	s.label.albumsNotice = ""
	s.label.byID = map[string]*labelAlbumState{}
	if s.label.albumsLoaded {
		s.rebuildLabelAlbumsLocked()
	} else {
		s.label.albums = nil
	}
}

// labelAlbumLocked returns one album by ID, loading the list first
// if it has not been loaded yet.
func (s *Server) labelAlbumLocked(id string) (*labelAlbumState, error) {
	if err := s.ensureLabelAlbumsLocked(); err != nil {
		return nil, fmt.Errorf("could not list albums: %w", err)
	}
	album, ok := s.label.byID[id]
	if !ok {
		return nil, errors.New("that album is not in the list")
	}
	return album, nil
}

// labelRootSlash is the root dir with a trailing separator, the form
// BuildLabelPlan expects.
func (s *Server) labelRootSlash() string {
	return s.rootDir + string(filepath.Separator)
}

// labelFoldersSnapshot returns the date folders and their full
// paths, in the order the plan uses (chronological for ISO-date
// names).
func (s *Server) labelFoldersSnapshot() ([]*folderState, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	folders := make([]*folderState, len(s.folders))
	copy(folders, s.folders)
	dirs := make([]string, 0, len(folders))
	for _, f := range folders {
		dirs = append(dirs, filepath.Join(s.rootDir, f.name)+string(filepath.Separator))
	}
	return folders, dirs
}

// labelPlanLocked builds the plan preview for one album from its
// picked photos: one row per folder, in folder order. It also
// returns the placements the run will apply, in plan order, and
// each placement's folder items (parallel to placements, for the
// proven-empty skip — parallel rather than keyed by text, because an
// edited label text need not be unique).
//
// edits and unchecked hold the page session's state for this album
// (edited label texts by folder id, and the folder ids he unchecked
// in the plan), sent with the run request; they are applied here so
// the run writes exactly what the preview showed. The preview
// endpoint passes neither — the page overlays its session state on
// the membership defaults itself (labelable rows checked, text =
// folder name). An edit that is empty, whitespace-only, or equal
// to the folder name is ignored, as is one for a folder not in the
// plan.
//
// The full plan is built first, then filtered to the enabled
// folders: an anchor chain stays complete because anchors come
// from later folders' album membership regardless of whether those
// folders' own labels are enabled, so unchecking a folder removes
// its label without shifting any other label's anchor.
func (s *Server) labelPlanLocked(album *labelAlbumState, edits map[string]string, unchecked map[string]bool) (preview []labelPlanItem, placements []labelling.LabelPlacement, placementItems [][]*photos.MediaItem) {
	preview, placements, placementItems, _, _ = s.labelPlanDataLocked(album, edits, unchecked)
	return preview, placements, placementItems
}

// labelPlanDataLocked is labelPlanLocked plus the folder snapshot
// and per-folder membership the visualization needs to place each
// picked photo in its folder (for the labelled-range filter).
func (s *Server) labelPlanDataLocked(album *labelAlbumState, edits map[string]string, unchecked map[string]bool) (preview []labelPlanItem, placements []labelling.LabelPlacement, placementItems [][]*photos.MediaItem, folders []*folderState, infos []*labelling.FolderInfo) {
	var dirs []string
	folders, dirs = s.labelFoldersSnapshot()
	infos = labelling.FolderInfosForDirs(dirs, album.items)
	plan := labelling.BuildLabelPlan(infos, s.labelRootSlash())
	byText := map[string]labelling.LabelPlacement{}
	for _, p := range plan {
		byText[p.Text] = p
	}
	itemsByFolder := map[string][]*photos.MediaItem{}
	for _, info := range infos {
		label := strings.TrimSuffix(strings.TrimPrefix(info.Path, s.labelRootSlash()), string(filepath.Separator))
		itemsByFolder[label] = info.MediaItems
	}
	for _, f := range folders {
		p, labelable := byText[f.name]
		if !labelable {
			// No placement: the folder has no photos in this album,
			// so BuildLabelPlan skipped its label. The row stays in
			// the preview, greyed with its checkbox locked off,
			// instead of silently dropping the folder.
			preview = append(preview, labelPlanItem{
				Text:       f.name,
				FolderID:   f.id,
				SkipReason: "no photos from this folder are in the album",
			})
			continue
		}
		item := labelPlanItem{Text: f.name, FolderID: f.id, Labelable: true}
		if len(p.Anchors) > 0 {
			item.Anchor = p.Anchors[0].Filename
			item.AnchorID = p.Anchors[0].ID
			item.Fallbacks = len(p.Anchors) - 1
		} else {
			item.Front = true
		}
		preview = append(preview, item)
		if unchecked[f.id] {
			continue
		}
		text := f.name
		if edited := strings.TrimSpace(edits[f.id]); edited != "" && edited != f.name {
			text = edited
		}
		p.Text = text
		placements = append(placements, p)
		placementItems = append(placementItems, itemsByFolder[f.name])
	}
	return preview, placements, placementItems, folders, infos
}

// mergeLabelItems merges a fresh pick batch into an accumulated pick
// (the same key as findmissing's MergeItems): an item already picked
// is counted once, and a fresh copy of it wins — its base URL is the
// live one.
func mergeLabelItems(existing, fresh []*photos.MediaItem) []*photos.MediaItem {
	type key struct {
		filename string
		taken    string
	}
	seen := map[key]bool{}
	out := make([]*photos.MediaItem, 0, len(existing)+len(fresh))
	for _, item := range fresh {
		k := key{strings.ToLower(item.Filename), item.MediaMetadata.CreationTime}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, item)
	}
	for _, item := range existing {
		k := key{strings.ToLower(item.Filename), item.MediaMetadata.CreationTime}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, item)
	}
	return out
}

// labelPickStartLocked opens a Picker session for one album. With
// appendMode, the new pick adds to the album's existing items (an
// album over the 2,000-item per-session cap is built in batches);
// otherwise it replaces them. The picker link gets /autoclose so the
// tab closes after picking.
func (s *Server) labelPickStartLocked(album *labelAlbumState, appendMode bool) (string, error) {
	if album.loading {
		return "", errors.New("a saved pick is loading into this album — wait for it to finish")
	}
	session, err := s.photos.NewPickerSession()
	if err != nil {
		return "", err
	}
	album.sessionID = session.ID
	album.pickerURI = session.PickerURI
	album.sessionExpires = session.ExpireTime
	album.fetching = false
	album.done = false
	album.appendMode = appendMode
	album.stale = ""
	if !appendMode {
		album.items = nil
	}
	return session.PickerURI + "/autoclose", nil
}

// labelPollStep mirrors findmissing's pollStep for one album's pick:
// it reports the phase the page shows, and fetches the picked items
// once the session is set. A session change mid-fetch is dropped —
// the fresh session's poll picks it up.
func (s *Server) labelPollStep(album *labelAlbumState) (done bool, count int, phase string, err error) {
	s.label.mu.Lock()
	if album.done {
		defer s.label.mu.Unlock()
		return true, len(album.items), "done", nil
	}
	if album.fetching {
		defer s.label.mu.Unlock()
		return false, 0, "fetching", nil
	}
	if album.sessionID == "" {
		defer s.label.mu.Unlock()
		return false, 0, "waiting", nil
	}
	sessionID := album.sessionID
	appendMode := album.appendMode
	s.label.mu.Unlock()

	info, err := s.photos.GetSessionInfo(sessionID)
	if err != nil {
		return false, 0, "", err
	}
	if !info.MediaItemsSet {
		return false, 0, "waiting", nil
	}
	s.label.mu.Lock()
	if album.done {
		defer s.label.mu.Unlock()
		return true, len(album.items), "done", nil
	}
	album.fetching = true
	s.label.mu.Unlock()

	items, err := s.photos.GetAllMediaItemsForSessionID(sessionID)
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	if album.sessionID != sessionID {
		return false, 0, "waiting", nil
	}
	album.fetching = false
	if err != nil {
		return false, 0, "", err
	}
	if appendMode {
		album.items = mergeLabelItems(album.items, items)
	} else {
		album.items = items
	}
	album.done = true
	album.pickVersion++
	return true, len(album.items), "done", nil
}

// labelPickSaveLocked saves one album's pick under a name in the
// shared saved selections file (the same list findmissing uses), so
// it can be reloaded instead of re-picked. A blank name defaults to
// "<album title> - yyyy/mm/dd" with today's date, the same default
// the page pre-fills.
func (s *Server) labelPickSaveLocked(album *labelAlbumState, name, decision string) (*savedselections.Selection, *savedselections.Selection, error) {
	if album.loading {
		return nil, nil, errors.New("a saved pick is loading into this album — wait for it to finish")
	}
	if len(album.items) == 0 {
		return nil, nil, errors.New("nothing picked to save yet")
	}
	s.ensureLabelSavedLocked()
	if s.label.savedCorrupt {
		return nil, nil, errors.New("the saved selections file is corrupt — fix or delete it before saving, so nothing is overwritten")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = fmt.Sprintf("%s - %s", album.title, s.label.now().Format("2006/01/02"))
	}
	saved := savedselections.Selection{
		ID:             savedselections.NewID(),
		Name:           name,
		Kind:           savedselections.KindAlbum,
		SavedAt:        time.Now(),
		SessionID:      album.sessionID,
		SessionExpires: album.sessionExpires,
		Items:          album.items,
	}
	// Same name + kind already saved: ask first (the page prompts
	// overwrite / add new / cancel) — never auto-overwrite.
	next, saved, duplicate := savedselections.PrepareSave(s.label.saved, saved, decision)
	if duplicate != nil {
		return nil, duplicate, nil
	}
	previous := s.label.saved
	s.label.saved = next
	if err := savedselections.Write(s.label.savedPath, s.label.saved); err != nil {
		s.label.saved = previous
		return nil, nil, err
	}
	return &saved, nil, nil
}

// labelPickLoad loads a saved selection as one album's pick. A live
// session re-lists fresh (merged into the stored items, so earlier
// batches are kept) and an expired one loads from the stored items,
// marked stale — the same rule findmissing uses.
//
// Loads into different albums run in parallel: the dialog closes the
// moment a selection is chosen and the album card shows a spinner,
// so the re-list (a network call) happens WITHOUT the labelling
// mutex — holding it would serialize the loads and block every
// state poll behind them. The mutex is taken only to claim the
// album (a second load into the same album is refused), snapshot
// the saved selection, and apply the result. Applying checks the
// album is still the same state object: a folder switch mid-load
// rebuilds the album states, and the orphaned result is dropped
// rather than leaking the previous root's pick into the new one.
func (s *Server) labelPickLoad(albumID, savedID string) (stale string, count int, err error) {
	s.label.mu.Lock()
	album, err := s.labelVisibleAlbumLocked(albumID)
	if err != nil {
		s.label.mu.Unlock()
		return "", 0, err
	}
	if album.loading {
		s.label.mu.Unlock()
		return "", 0, errors.New("a saved pick is already loading into this album")
	}
	s.ensureLabelSavedLocked()
	var saved savedselections.Selection
	found := false
	for i := range s.label.saved {
		if s.label.saved[i].ID == savedID {
			saved = s.label.saved[i]
			found = true
			break
		}
	}
	if !found {
		s.label.mu.Unlock()
		return "", 0, errors.New("that saved selection is gone")
	}
	if !savedselections.MatchesKind(saved.Kind, savedselections.KindAlbum) {
		s.label.mu.Unlock()
		return "", 0, errors.New("that saved selection is a random selection, not an album pick")
	}
	album.loading = true
	s.label.mu.Unlock()

	items := saved.Items
	refreshed := false
	if !saved.SessionExpires.IsZero() && time.Now().After(saved.SessionExpires) {
		stale = "expired"
	} else if saved.SessionID != "" {
		fresh, fetchErr := s.photos.GetAllMediaItemsForSessionID(saved.SessionID)
		if fetchErr != nil {
			stale = "unreachable"
		} else {
			items = savedselections.RefreshItems(saved.Items, fresh)
			refreshed = true
		}
	}

	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	album.loading = false
	if len(items) == 0 {
		return "", 0, errors.New("this saved selection can no longer be used — pick the photos again")
	}
	if refreshed {
		// Refresh the stored copy with the fresh items, so the next
		// load starts from the live list — unless the selection was
		// deleted while the load was in flight, in which case the
		// deletion stands and nothing is written back.
		for i := range s.label.saved {
			if s.label.saved[i].ID == savedID {
				s.label.saved[i].Items = items
				if writeErr := savedselections.Write(s.label.savedPath, s.label.saved); writeErr != nil {
					log.Printf("saved selections: cannot refresh %s: %v", s.label.savedPath, writeErr)
				}
				break
			}
		}
	}
	if s.label.byID[albumID] == album {
		album.items = items
		album.sessionID = saved.SessionID
		album.sessionExpires = saved.SessionExpires
		album.done = true
		album.fetching = false
		album.appendMode = true
		album.stale = stale
		album.pickVersion++
	}
	return stale, len(items), nil
}

// labelLogfLocked appends one line to a run's log, keeping the last
// 1,000 lines so a long run cannot grow the log without bound.
func (s *Server) labelLogfLocked(run *labelRunState, format string, args ...any) {
	run.log = append(run.log, fmt.Sprintf(format, args...))
	if len(run.log) > 1000 {
		run.log = run.log[len(run.log)-1000:]
	}
}

// labelSetResultLocked records one label's outcome in the run.
func (s *Server) labelSetResultLocked(run *labelRunState, i int, status, note string) {
	run.results[i].Status = status
	run.results[i].Note = note
	switch status {
	case "added":
		run.added++
	case "skipped":
		run.skipped++
	case "failed":
		run.failed++
	}
}

// startLabelRun snapshots the plan for one album and starts the run
// in a goroutine. edits and unchecked carry the page session's
// state for the album (edited label texts by folder id, and the
// folder ids unchecked in the plan); they apply to this run only
// and are never stored. Only one run at a time: a second start
// while one is running is refused.
func (s *Server) startLabelRun(albumID string, edits map[string]string, unchecked map[string]bool) error {
	s.label.mu.Lock()
	if s.label.run != nil && s.label.run.running {
		s.label.mu.Unlock()
		return errors.New("a run is already in progress")
	}
	album, err := s.labelVisibleAlbumLocked(albumID)
	if err != nil {
		s.label.mu.Unlock()
		return err
	}
	if !album.done || len(album.items) == 0 {
		s.label.mu.Unlock()
		return errors.New("pick the album's photos first")
	}
	_, placements, placementItems := s.labelPlanLocked(album, edits, unchecked)
	if len(placements) == 0 {
		s.label.mu.Unlock()
		return errors.New("nothing to label: no enabled folder has photos in this album")
	}
	run := &labelRunState{
		albumID:    album.id,
		albumTitle: album.title,
		running:    true,
		startedAt:  time.Now(),
	}
	for _, p := range placements {
		run.results = append(run.results, labelRunResult{Text: p.Text, Status: "pending"})
	}
	s.label.run = run
	photosClient := s.photos
	s.label.mu.Unlock()

	go s.runLabels(run, albumID, placements, placementItems, photosClient)
	return nil
}

// runLabels applies one label per placement, in plan order, in a
// background goroutine. The mutex is held only to read the stop flag
// and record results, never during an API call, so the naming UI
// stays responsive. A stop finishes the current label, then stops:
// the remaining labels stay pending.
func (s *Server) runLabels(run *labelRunState, albumID string, placements []labelling.LabelPlacement, placementItems [][]*photos.MediaItem, photosClient PhotosClient) {
	knownMissing := map[string]bool{}
	for i, placement := range placements {
		s.label.mu.Lock()
		stop := run.stop
		s.label.mu.Unlock()
		if stop {
			s.label.mu.Lock()
			s.labelLogfLocked(run, "Stopped — %d label(s) left unwritten", len(placements)-i)
			s.label.mu.Unlock()
			break
		}
		// A folder whose picked photos are all proven missing (every
		// one failed as an anchor) is skipped, like the CLI: there is
		// nothing in this album to anchor its label to.
		if labelling.FolderProvenEmpty(placementItems[i], knownMissing) {
			s.label.mu.Lock()
			s.labelSetResultLocked(run, i, "skipped", "no photos from this folder are in the album")
			s.labelLogfLocked(run, "Skipping label '%s': no photos from this folder are in the album", placement.Text)
			s.label.mu.Unlock()
			continue
		}
		err := labelling.AddLabelWithFallback(photosClient, albumID, placement, knownMissing, func(format string, args ...any) {
			s.label.mu.Lock()
			s.labelLogfLocked(run, format, args...)
			s.label.mu.Unlock()
		})
		s.label.mu.Lock()
		if err != nil {
			s.labelSetResultLocked(run, i, "failed", err.Error())
			s.labelLogfLocked(run, "unable to add label '%s': %v", placement.Text, err)
		} else {
			s.labelSetResultLocked(run, i, "added", "")
		}
		s.label.mu.Unlock()
	}
	s.label.mu.Lock()
	run.running = false
	run.done = true
	run.finishedAt = time.Now()
	s.label.mu.Unlock()
}

// labelRunView is a run as the page sees it.
type labelRunView struct {
	AlbumID    string           `json:"albumId"`
	AlbumTitle string           `json:"albumTitle"`
	Running    bool             `json:"running"`
	Done       bool             `json:"done"`
	Results    []labelRunResult `json:"results"`
	Log        []string         `json:"log"`
	Added      int              `json:"added"`
	Skipped    int              `json:"skipped"`
	Failed     int              `json:"failed"`
	Err        string           `json:"err,omitempty"`
}

func (s *Server) labelRunViewLocked() *labelRunView {
	if s.label.run == nil {
		return nil
	}
	r := s.label.run
	view := &labelRunView{
		AlbumID:    r.albumID,
		AlbumTitle: r.albumTitle,
		Running:    r.running,
		Done:       r.done,
		Added:      r.added,
		Skipped:    r.skipped,
		Failed:     r.failed,
		Err:        r.err,
	}
	view.Results = make([]labelRunResult, len(r.results))
	copy(view.Results, r.results)
	view.Log = make([]string, len(r.log))
	copy(view.Log, r.log)
	return view
}

// labelAlbumView is one album as the page sees it.
type labelAlbumView struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	PickedCount    int    `json:"pickedCount"`
	PickPhase      string `json:"pickPhase"` // "", "waiting", "fetching", "done"
	PickStale      string `json:"pickStale,omitempty"`
	SessionExpired bool   `json:"sessionExpired,omitempty"`
	PickerURI      string `json:"pickerUri,omitempty"`
	// Loading is a saved-pick load in flight into this album: the
	// card shows a spinner and its pick/load controls are disabled
	// until it lands. Other albums stay usable.
	Loading bool `json:"loading,omitempty"`
	// PickVersion changes whenever the picked set changes, so the
	// page knows when to refetch the plan.
	PickVersion int `json:"pickVersion"`
}

// labelHiddenAlbumView is one hidden album as the page sees it, in
// the collapsed hidden section at the bottom of the album list.
type labelHiddenAlbumView struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// labelStateView is the labelling page's whole state, read on every
// poll. Albums holds only the visible albums; hidden ones travel
// separately in HiddenAlbums, so the plans (built from Albums)
// never include them. Plan checkbox choices are browser session
// state and deliberately not here: the plan endpoint carries the
// membership defaults and the page overlays its session state.
type labelStateView struct {
	// Root is the current root dir. The page drops its session-only
	// plan state (checkbox choices, label text edits) when this
	// changes, so state made for one root never applies to another
	// root's same-date folders.
	Root             string                 `json:"root"`
	Albums           []labelAlbumView       `json:"albums"`
	HiddenAlbums     []labelHiddenAlbumView `json:"hiddenAlbums,omitempty"`
	AlbumsRefreshing bool                   `json:"albumsRefreshing,omitempty"`
	AlbumsWarning    string                 `json:"albumsWarning,omitempty"`
	AlbumsNotice     string                 `json:"albumsNotice,omitempty"`
	Saved            []savedselections.Meta `json:"saved,omitempty"`
	SavedCorrupt     bool                   `json:"savedCorrupt,omitempty"`
	Gate             stepGateView           `json:"gate"`
	Usage            struct {
		Today int    `json:"today"`
		Limit int    `json:"limit"`
		Since string `json:"since"`
	} `json:"usage"`
	Run *labelRunView `json:"run,omitempty"`
}

func (s *Server) labelStateViewLocked() labelStateView {
	s.ensureLabelSavedLocked()
	view := labelStateView{
		Root:   s.rootDir,
		Albums: []labelAlbumView{},
	}
	for _, album := range s.label.albums {
		if s.labelAlbumHiddenLocked(album.id) {
			continue
		}
		av := labelAlbumView{
			ID:          album.id,
			Title:       album.title,
			PickedCount: len(album.items),
			PickStale:   album.stale,
			Loading:     album.loading,
			PickVersion: album.pickVersion,
		}
		switch {
		case album.done:
			av.PickPhase = "done"
		case album.fetching:
			av.PickPhase = "fetching"
		case album.sessionID != "":
			av.PickPhase = "waiting"
			av.PickerURI = album.pickerURI
		}
		if !album.sessionExpires.IsZero() && time.Now().After(album.sessionExpires) {
			av.SessionExpired = true
		}
		view.Albums = append(view.Albums, av)
	}
	// The hidden section, collapsed at the bottom: hidden albums in
	// the same (API) order as the visible list.
	for _, album := range s.label.albums {
		if s.labelAlbumHiddenLocked(album.id) {
			view.HiddenAlbums = append(view.HiddenAlbums, labelHiddenAlbumView{
				ID: album.id, Title: album.title,
			})
		}
	}
	view.AlbumsRefreshing = s.label.refreshing
	view.AlbumsWarning = s.label.cacheWarning
	if s.label.refreshWarning != "" {
		if view.AlbumsWarning != "" {
			view.AlbumsWarning += " "
		}
		view.AlbumsWarning += s.label.refreshWarning
	}
	view.AlbumsNotice = s.label.albumsNotice
	view.Saved = savedselections.Metas(s.label.saved)
	view.SavedCorrupt = s.label.savedCorrupt
	view.Gate = s.stepGateForRoot(view.Root)
	today, limit := photos.UsageToday(s.label.usagePath)
	view.Usage.Today = today
	view.Usage.Limit = limit
	view.Usage.Since = photos.LoadUsage(s.label.usagePath).SinceDisplay()
	view.Run = s.labelRunViewLocked()
	return view
}

func (s *Server) handleLabelIndex(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	if s.endToEnd {
		if gate := s.stepGate(); !gate.LabelEnabled {
			http.Redirect(w, r, gate.Earliest, http.StatusSeeOther)
			return
		}
	}
	s.servePage(w, labelHTML, "label")
}

func (s *Server) handleLabelJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(labelJS)
}

func (s *Server) handleLabelCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Write(labelCSS)
}

func (s *Server) handleLabelState(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	// The album list loads lazily here: from the cache immediately
	// (with a background refresh kicked off), or synchronously from
	// the API on first run. Only a first run with the API down is an
	// error response; a corrupt cache with the API down still
	// serves state, carrying the warning, so the page can say what
	// happened and offer Refresh.
	if err := s.ensureLabelAlbumsLocked(); err != nil && s.label.cacheWarning == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not list albums: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": s.labelStateViewLocked()})
}

// handleLabelAlbumsRefresh kicks off a background album-list
// refresh and returns the current (cached) state immediately; the
// page's state poll picks the refreshed list up when it lands, and
// albumsRefreshing says one is in flight.
func (s *Server) handleLabelAlbumsRefresh(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	if err := s.ensureLabelAlbumsLocked(); err != nil && s.label.cacheWarning == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not list albums: %v", err)})
		return
	}
	s.startAlbumRefreshLocked()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": s.labelStateViewLocked()})
}

// handleLabelPickClear removes an album's pick, taking it out of
// the labelling set (its plan goes with the pick). It is refused
// while a saved-pick load or a Picker pick is in flight into the
// album, since either would land right after the clear and refill
// it. Clearing an album with no pick is a no-op.
func (s *Server) handleLabelPickClear(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	album, err := s.labelVisibleAlbumLocked(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if album.loading {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "a saved pick is loading into this album — wait for it to finish, then clear"})
		return
	}
	if album.sessionID != "" && !album.done {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "a pick is in progress for this album — finish or abandon it in the Picker, then clear"})
		return
	}
	album.sessionID = ""
	album.pickerURI = ""
	album.sessionExpires = time.Time{}
	album.items = nil
	album.done = false
	album.appendMode = false
	album.stale = ""
	album.pickVersion++
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleLabelAlbumHidden hides or unhides one album, in the album
// cache. Hiding needs the album in the list; any pick already made
// is kept, so unhiding restores the album with its plan. Unhiding
// needs only the ID and is a no-op for an album that is not hidden
// (or no longer listed).
func (s *Server) handleLabelAlbumHidden(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	var req struct {
		Hidden bool `json:"hidden"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	id := r.PathValue("id")
	if req.Hidden {
		album, err := s.labelAlbumLocked(id)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if err := s.labelSetAlbumHiddenLocked(album.id, true); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	} else if err := s.labelSetAlbumHiddenLocked(id, false); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLabelPickStart(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	album, err := s.labelVisibleAlbumLocked(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	uri, err := s.labelPickStartLocked(album, false)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not start a Picker session: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pickerUri": uri})
}

func (s *Server) handleLabelPickAdd(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	album, err := s.labelVisibleAlbumLocked(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	uri, err := s.labelPickStartLocked(album, true)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not start a Picker session: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pickerUri": uri})
}

func (s *Server) handleLabelPickStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	album, err := s.labelAlbumLocked(r.PathValue("id"))
	if err != nil {
		s.label.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	s.label.mu.Unlock()
	done, count, phase, err := s.labelPollStep(album)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not fetch the pick: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "done": done, "count": count, "phase": phase})
}

func (s *Server) handleLabelPickSave(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	var req struct {
		Name     string `json:"name"`
		Decision string `json:"decision"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	album, err := s.labelVisibleAlbumLocked(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	saved, duplicate, err := s.labelPickSaveLocked(album, req.Name, req.Decision)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if duplicate != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "duplicate": true, "existing": savedselections.MetaOf(*duplicate)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "saved": savedselections.MetaOf(*saved)})
}

func (s *Server) handleLabelPickLoad(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	var req struct {
		SavedID string `json:"savedId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	// No mutex here: labelPickLoad manages its own locking so loads
	// into different albums run in parallel.
	stale, count, err := s.labelPickLoad(r.PathValue("id"), req.SavedID)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stale": stale, "count": count})
}

// handleLabelSavedDelete removes one saved selection from the
// shared list — the trash control in the Load saved dialog, so
// stale saves can be cleaned up where they are seen. The same file
// findmissing uses: a selection deleted here is gone there too. A
// corrupt file refuses, like saving does, so nothing recoverable is
// overwritten; a failed write rolls the in-memory list back.
func (s *Server) handleLabelSavedDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	var req struct {
		SavedID string `json:"savedId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	s.ensureLabelSavedLocked()
	if s.label.savedCorrupt {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "the saved selections file is corrupt — fix or delete it before deleting, so nothing is overwritten"})
		return
	}
	index := -1
	for i := range s.label.saved {
		if s.label.saved[i].ID == req.SavedID {
			index = i
			break
		}
	}
	if index < 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "that saved selection is gone"})
		return
	}
	previous := s.label.saved
	s.label.saved = append(append([]savedselections.Selection{}, previous[:index]...), previous[index+1:]...)
	if err := savedselections.Write(s.label.savedPath, s.label.saved); err != nil {
		s.label.saved = previous
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not delete the saved selection: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLabelPlan(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	album, err := s.labelVisibleAlbumLocked(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !album.done || len(album.items) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "picked": false, "items": []labelPlanItem{}})
		return
	}
	// Membership defaults only: the page overlays its session
	// checkbox choices and label edits on top.
	preview, _, _ := s.labelPlanLocked(album, nil, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "picked": true, "items": preview})
}

func (s *Server) handleLabelRunStart(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	// The page session's plan state for this album travels with
	// the run request — edited label texts and the unchecked
	// folder ids; both apply to this run only and are never
	// stored. An absent or empty body means the membership
	// defaults (every labelable folder enabled, folder names).
	var req struct {
		Texts     map[string]string `json:"texts"`
		Unchecked []string          `json:"unchecked"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	unchecked := map[string]bool{}
	for _, folderID := range req.Unchecked {
		unchecked[folderID] = true
	}
	if err := s.startLabelRun(r.PathValue("id"), req.Texts, unchecked); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLabelRunStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "run": s.labelRunViewLocked()})
}

func (s *Server) handleLabelRunStop(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	if s.label.run != nil && s.label.run.running {
		s.label.run.stop = true
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// labelRoutes registers the labelling page and its API. Called from
// routes() alongside the naming routes.
func (s *Server) labelRoutes() {
	s.mux.HandleFunc("GET /label", s.handleLabelIndex)
	s.mux.HandleFunc("GET /label.js", s.handleLabelJS)
	s.mux.HandleFunc("GET /label.css", s.handleLabelCSS)
	s.mux.HandleFunc("GET /api/label/state", s.handleLabelState)
	s.mux.HandleFunc("POST /api/label/albums/refresh", s.handleLabelAlbumsRefresh)
	s.mux.HandleFunc("POST /api/label/albums/{id}/pick/clear", s.handleLabelPickClear)
	s.mux.HandleFunc("POST /api/label/albums/{id}/hidden", s.handleLabelAlbumHidden)
	s.mux.HandleFunc("POST /api/label/albums/{id}/pick/start", s.handleLabelPickStart)
	s.mux.HandleFunc("POST /api/label/albums/{id}/pick/add", s.handleLabelPickAdd)
	s.mux.HandleFunc("GET /api/label/albums/{id}/pick/status", s.handleLabelPickStatus)
	s.mux.HandleFunc("POST /api/label/albums/{id}/pick/save", s.handleLabelPickSave)
	s.mux.HandleFunc("POST /api/label/albums/{id}/pick/load", s.handleLabelPickLoad)
	s.mux.HandleFunc("POST /api/label/saved/delete", s.handleLabelSavedDelete)
	s.mux.HandleFunc("GET /api/label/plan/{id}", s.handleLabelPlan)
	s.mux.HandleFunc("GET /api/label/albums/{id}/thumb/{itemId}", s.handleLabelThumb)
	s.mux.HandleFunc("POST /api/label/albums/{id}/visualization", s.handleLabelVisualization)
	s.mux.HandleFunc("POST /api/label/run/{id}", s.handleLabelRunStart)
	s.mux.HandleFunc("GET /api/label/run/status", s.handleLabelRunStatus)
	s.mux.HandleFunc("POST /api/label/run/stop", s.handleLabelRunStop)
}
