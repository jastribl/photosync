package albumcache

import (
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"github.com/jastribl/photosync/photos"
)

// Client is the one Photos call the store needs to refresh the
// list. The real *photos.Client satisfies it; tests pass a stub.
type Client interface {
	GetAllAlbums() ([]*photos.Album, error)
}

// RefreshStaleAfter is how old the album list may get before a
// state read kicks off another background refresh.
const RefreshStaleAfter = 5 * time.Minute

// Store is the in-process album cache: the entries from
// cache/albums.json, loaded once, refreshed from the API in the
// background, and written back atomically on every change. One
// Store is shared by every page in a process that shows albums
// (in the photosync app, the labelling step and the create-album
// tool), so a change made on one page — an album created and
// auto-hidden, a hide/unhide — is the same list the other page
// reads, with no stale in-memory copy to overwrite it. Across
// processes (a standalone tool beside the app) the file is the
// shared state and each process keeps its own copy, refreshed
// from the API — the same load-once caveat as the saved
// selections.
//
// Consumers that keep per-album state of their own (labelling's
// picks) watch Version: it bumps whenever the list is applied or
// a hidden flag changes, and DrainRemoved hands over the albums
// the API stopped returning since the last drain, so the consumer
// can rebuild and surface a note if one was in use.
type Store struct {
	client     Client
	path       string
	hiddenPath string

	mu             sync.Mutex
	cache          File
	cacheLoaded    bool
	cacheCorrupt   bool
	albumsLoaded   bool
	loadInFlight   bool // an EnsureLoadedAsync goroutine is running
	refreshing     bool
	lastRefreshTry time.Time // last background refresh attempt, for staleness
	migrateHidden  bool      // absorb cache/hidden-albums.json on first build
	migratedHidden bool      // rename it aside after the cache saves
	cacheWarning   string
	refreshWarning string
	version        int
	pendingRemoved []Album
	// fetchSeq orders refresh fetches by when they started, so a
	// slow background fetch that started before a newer one (say,
	// the synchronous refresh after creating albums) cannot land
	// afterwards and reconcile its older list over the newer one.
	fetchSeq   int
	appliedSeq int
	now        func() time.Time
}

// NewStore builds a store for client over the cache file at path
// (DefaultPath in production) and the old hidden-album file at
// hiddenPath, read once for migration. The list loads lazily, on
// the first EnsureLoaded, so a server started without an album
// list (or with the Photos API briefly down) still serves its
// page. A nil client is allowed (tests mount pages without one):
// refreshes then simply never run and a first load with no cache
// is an error.
func NewStore(client Client, path, hiddenPath string) *Store {
	return &Store{
		client:     client,
		path:       path,
		hiddenPath: hiddenPath,
		now:        time.Now,
	}
}

// Path is the cache file this store reads and writes.
func (s *Store) Path() string { return s.path }

// HiddenPath is the old hidden-album file, for migration only.
func (s *Store) HiddenPath() string { return s.hiddenPath }

// SetNowFunc replaces the store's clock. Tests use it to age the
// list past the staleness window without waiting.
func (s *Store) SetNowFunc(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

// EnsureLoaded makes sure the album list is available. With a
// cache on disk it serves the cache immediately and refreshes
// from the API in the background — pages poll state, so the
// refreshed list appears on its own. Without a usable cache
// (first run, or a corrupt cache file) it fetches synchronously
// and builds the cache. A failed synchronous fetch is an error; a
// failed background refresh keeps serving the cache with a
// warning. Once loaded, a read long after the last refresh
// attempt kicks off another background refresh; attempts are at
// most one per staleness window (including failed ones, so an API
// outage is not hammered).
func (s *Store) EnsureLoaded() error {
	s.mu.Lock()
	if s.albumsLoaded {
		stale := s.now().Sub(s.lastRefreshTry) > RefreshStaleAfter
		s.mu.Unlock()
		if stale {
			s.RefreshAsync()
		}
		return nil
	}
	if !s.cacheLoaded {
		s.cacheLoaded = true
		cache, exists, err := Load(s.path)
		switch {
		case err == nil && exists:
			s.cache = cache
			s.lastRefreshTry = cache.UpdatedAt
			s.albumsLoaded = true
			s.version++
			s.mu.Unlock()
			s.RefreshAsync()
			return nil
		case err != nil:
			// Corrupt: warn and rebuild from the API below. The
			// corrupt file is moved aside before anything is
			// written (saveLocked), never overwritten.
			s.cacheCorrupt = true
			s.cacheWarning = "The album cache file (cache/albums.json) is corrupt — rebuilding it from Google Photos."
			log.Printf("album cache file %s is unreadable (%v); rebuilding it from the API", s.path, err)
		}
		// No usable cache: the first successful build absorbs the
		// old hidden-albums.json, if there is one.
		s.migrateHidden = true
	}
	s.mu.Unlock()
	return s.RefreshSync()
}

// EnsureLoadedAsync kicks off EnsureLoaded in the background if
// the list is not loaded yet — for callers that only want the
// cache warm soon (the app rail's low-stock check on pages that
// otherwise never read albums) and must not block a page render
// on a first synchronous fetch. One load at a time; a failed load
// can be retried by a later call.
func (s *Store) EnsureLoadedAsync() {
	s.mu.Lock()
	if s.albumsLoaded || s.loadInFlight {
		s.mu.Unlock()
		return
	}
	s.loadInFlight = true
	s.mu.Unlock()
	go func() {
		_ = s.EnsureLoaded()
		s.mu.Lock()
		s.loadInFlight = false
		s.mu.Unlock()
	}()
}

// RefreshAsync refreshes the album list from the Library API in
// the background (app-created albums only — the API cannot list
// any others). One background refresh at a time; Refreshing says
// one is in flight, and the page's state poll picks the
// reconciled list up when it lands. A failed refresh leaves the
// cached list serving, with a warning on the page.
func (s *Store) RefreshAsync() {
	s.mu.Lock()
	if s.refreshing || s.client == nil {
		s.mu.Unlock()
		return
	}
	s.refreshing = true
	s.lastRefreshTry = s.now()
	s.fetchSeq++
	seq := s.fetchSeq
	client := s.client
	s.mu.Unlock()
	go func() {
		albums, err := client.GetAllAlbums()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.refreshing = false
		if err != nil {
			s.refreshWarning = fmt.Sprintf("Could not refresh the album list (%v) — showing the cached list.", err)
			log.Printf("album cache: background refresh failed: %v", err)
			return
		}
		s.refreshWarning = ""
		s.applyLocked(seq, albums)
	}()
}

// RefreshSync fetches the album list now and folds it into the
// cache before returning, so the caller reads the API's current
// list — the create-album tool after creating albums, and the
// first build when there is no cache to serve. It runs even if a
// background refresh is in flight; the fetch ordering in
// applyLocked keeps the older fetch from landing over this one.
func (s *Store) RefreshSync() error {
	if s.client == nil {
		return errors.New("no Photos client")
	}
	s.mu.Lock()
	s.fetchSeq++
	seq := s.fetchSeq
	s.lastRefreshTry = s.now()
	client := s.client
	s.mu.Unlock()
	albums, err := client.GetAllAlbums()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshWarning = ""
	s.applyLocked(seq, albums)
	return nil
}

// applyLocked folds a fresh API album list into the cache: new
// albums arrive shown, gone albums are removed (and queued for
// DrainRemoved), titles/counts update, and hidden flags survive
// (unless the album was renamed — see Reconcile). On the first
// build, the old hidden-albums.json is absorbed (its flags
// migrate in; the file is renamed aside once the cache saves).
// A fetch that started before the last applied one is dropped:
// its list is older than what the cache already holds.
func (s *Store) applyLocked(seq int, apiAlbums []*photos.Album) {
	if seq < s.appliedSeq {
		return
	}
	s.appliedSeq = seq
	entries, removed := Reconcile(s.cache.Albums, apiAlbums)
	if s.migrateHidden {
		s.migrateHidden = false
		if _, err := os.Stat(s.hiddenPath); err == nil {
			hidden, err := LoadHidden(s.hiddenPath)
			if err != nil {
				s.cacheWarning = "The old hidden albums file (cache/hidden-albums.json) is corrupt, so its hidden choices could not be carried into the album cache. The file was left untouched."
				log.Printf("hidden albums file %s is unreadable (%v); leaving it untouched", s.hiddenPath, err)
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
				s.migratedHidden = true
			}
		}
	}
	s.pendingRemoved = append(s.pendingRemoved, removed...)
	s.cache.Albums = entries
	s.cache.UpdatedAt = s.now()
	_ = s.saveLocked() // failures warn on the page; the list still serves
	s.albumsLoaded = true
	s.version++
}

// saveLocked writes the cache atomically. Two kinds of leftovers
// are handled here so no caller can forget them: a corrupt cache
// file is renamed aside (cache/albums.json.corrupt, with a
// timestamp if that name is taken) before the rebuilt cache is
// written, so recoverable data is never silently destroyed — if
// the rename fails, nothing is written; and after the old
// hidden-albums.json has been migrated in, it is renamed to
// hidden-albums.json.migrated, preserved but never read again.
func (s *Store) saveLocked() error {
	if s.cacheCorrupt {
		aside := s.path + ".corrupt"
		if _, err := os.Stat(aside); err == nil {
			aside = fmt.Sprintf("%s.corrupt-%s", s.path, s.now().Format("20060102-150405"))
		}
		if err := os.Rename(s.path, aside); err != nil {
			s.cacheWarning = fmt.Sprintf("The album cache file is corrupt and could not be moved aside (%v), so it was left untouched and the cache was not written.", err)
			log.Printf("album cache: cannot move corrupt file %s aside: %v", s.path, err)
			return err
		}
		s.cacheCorrupt = false
		s.cacheWarning = fmt.Sprintf("The album cache file was corrupt and has been rebuilt from Google Photos. The corrupt file is kept as %s.", aside)
	}
	if err := s.cache.Save(s.path); err != nil {
		s.cacheWarning = fmt.Sprintf("Could not save the album cache (%v) — the album list, hidden choices, and ordering may not persist.", err)
		log.Printf("album cache: cannot save %s: %v", s.path, err)
		return err
	}
	if s.migratedHidden {
		s.migratedHidden = false
		if err := os.Rename(s.hiddenPath, s.hiddenPath+".migrated"); err != nil {
			log.Printf("album cache: cannot rename migrated %s aside: %v", s.hiddenPath, err)
		}
	}
	return nil
}

// Albums is a snapshot of the cached entries, in API order
// (preserved exactly — it already reads as most-recent-first).
func (s *Store) Albums() []Album {
	s.mu.Lock()
	defer s.mu.Unlock()
	albums := make([]Album, len(s.cache.Albums))
	copy(albums, s.cache.Albums)
	return albums
}

// Loaded reports whether the list has been loaded (from cache or
// API) at least once.
func (s *Store) Loaded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.albumsLoaded
}

// Version bumps whenever the applied list or a hidden flag
// changes, so a consumer with per-album state knows to rebuild.
func (s *Store) Version() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.version
}

// DrainRemoved returns the albums the API stopped returning
// since the last drain, and forgets them.
func (s *Store) DrainRemoved() []Album {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := s.pendingRemoved
	s.pendingRemoved = nil
	return removed
}

// Refreshing reports whether a background refresh is in flight.
func (s *Store) Refreshing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshing
}

// Warning is the cache/refresh warning for the page, "" when
// there is none: a corrupt or unsavable cache file, and/or a
// failed background refresh (the cached list keeps serving).
func (s *Store) Warning() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	warning := s.cacheWarning
	if s.refreshWarning != "" {
		if warning != "" {
			warning += " "
		}
		warning += s.refreshWarning
	}
	return warning
}

// CacheWarning is only the cache-file warning (corrupt or
// unsavable), without the refresh warning. The labelling state
// handler uses it to decide whether a failed first load still
// serves state carrying the warning.
func (s *Store) CacheWarning() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cacheWarning
}

// Hidden reports whether an album is hidden, per the cache.
func (s *Store) Hidden(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.cache.Albums {
		if entry.ID == id {
			return entry.Hidden
		}
	}
	return false
}

// SetHidden hides or unhides one album in the cache and saves
// it, so the choice survives the server stopping and applies in
// the other tools too. The flag belongs to the album's current
// title (the ID+title pair): a later rename unhides it in the
// refresh reconcile. On a save failure the in-memory flag is
// restored, so the page never claims a change that did not land.
// Unhiding an album that is not in the cache (already gone) is a
// no-op; hiding one is an error.
func (s *Store) SetHidden(id string, hidden bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.cache.Albums {
		entry := &s.cache.Albums[i]
		if entry.ID != id {
			continue
		}
		if entry.Hidden == hidden {
			return nil
		}
		entry.Hidden = hidden
		if err := s.saveLocked(); err != nil {
			entry.Hidden = !hidden
			return fmt.Errorf("could not save the album cache: %w", err)
		}
		s.version++
		return nil
	}
	if !hidden {
		return nil
	}
	return errors.New("that album is not in the list")
}

// MarkHidden hides the given albums in one cache write — the
// create-album tool auto-hiding the stock albums it just created,
// so they stay out of labelling until one is renamed for use
// (the ID+title rule unhides it then). Only the named albums are
// touched. IDs not in the cache (the refresh after creation did
// not return them yet) are reported back as missing rather than
// silently dropped; the rest still land. On a save failure every
// flag is restored.
func (s *Store) MarkHidden(ids []string) (missing []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var changed []int
	seen := map[string]bool{}
	for i := range s.cache.Albums {
		entry := &s.cache.Albums[i]
		if !want[entry.ID] {
			continue
		}
		seen[entry.ID] = true
		if !entry.Hidden {
			entry.Hidden = true
			changed = append(changed, i)
		}
	}
	reported := map[string]bool{}
	for _, id := range ids {
		if !seen[id] && !reported[id] {
			reported[id] = true
			missing = append(missing, id)
		}
	}
	if len(changed) == 0 {
		return missing, nil
	}
	if err := s.saveLocked(); err != nil {
		for _, i := range changed {
			s.cache.Albums[i].Hidden = false
		}
		return missing, fmt.Errorf("could not save the album cache: %w", err)
	}
	s.version++
	return missing, nil
}
