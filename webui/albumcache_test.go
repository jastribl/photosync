package webui

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/suggest"
)

func hiddenAlbumsFromState(t *testing.T, s *Server) []any {
	t.Helper()
	hidden, _ := getLabelState(t, s)["hiddenAlbums"].([]any)
	return hidden
}

func seedAlbumCache(t *testing.T, s *Server, entries []cachedAlbum) {
	t.Helper()
	if err := (albumCacheFile{Albums: entries}).save(s.label.albumsPath); err != nil {
		t.Fatal(err)
	}
}

func cachedEntry(t *testing.T, s *Server, id string) cachedAlbum {
	t.Helper()
	cache, exists, err := loadAlbumCache(s.label.albumsPath)
	if err != nil || !exists {
		t.Fatalf("load album cache: exists %v, err %v", exists, err)
	}
	for _, entry := range cache.Albums {
		if entry.ID == id {
			return entry
		}
	}
	t.Fatalf("album %s not in cache %+v", id, cache.Albums)
	return cachedAlbum{}
}

func TestHideAlbumExcludesAndUnhideRestoresSelections(t *testing.T) {
	s, stub := newLabelTestServer(t)
	pickAlbum(t, s, "album-1", 3)
	status, body := postJSON(t, s, "/api/label/albums/album-1/select", `{"selected":true}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("select: status %d, body %v", status, body)
	}
	// Remember a matrix choice for the album before hiding it.
	status, body = postJSON(t, s, "/api/label/matrix", `{"albumId":"album-1","folderIds":["2026-11-20"],"checked":false}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("matrix: status %d, body %v", status, body)
	}

	status, body = postJSON(t, s, "/api/label/albums/album-1/hidden", `{"hidden":true}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("hide: status %d, body %v", status, body)
	}
	state := getLabelState(t, s)
	albums := state["albums"].([]any)
	if len(albums) != 1 || albums[0].(map[string]any)["id"] != "album-2" {
		t.Fatalf("visible albums after hide = %v, want only album-2", albums)
	}
	hidden := hiddenAlbumsFromState(t, s)
	if len(hidden) != 1 || hidden[0].(map[string]any)["id"] != "album-1" ||
		hidden[0].(map[string]any)["title"] != "Trip A" {
		t.Fatalf("hidden albums after hide = %v, want album-1", hidden)
	}
	if _, ok := state["checked"].(map[string]any)["album-1"]; ok {
		t.Error("a hidden album must not appear in the matrix state")
	}
	// A hidden album cannot be planned, matrix-edited, selected, or run.
	if _, body := getJSON(t, s, "/api/label/plan/album-1"); body["ok"].(bool) {
		t.Error("the plan for a hidden album should be refused")
	}
	if _, body := postJSON(t, s, "/api/label/matrix", `{"albumId":"album-1","folderIds":["2026-11-21"],"checked":false}`); body["ok"].(bool) {
		t.Error("matrix edits for a hidden album should be refused")
	}
	if _, body := postJSON(t, s, "/api/label/albums/album-1/select", `{"selected":true}`); body["ok"].(bool) {
		t.Error("selecting a hidden album should be refused")
	}
	if _, body := postJSON(t, s, "/api/label/run/album-1", "{}"); body["ok"].(bool) {
		t.Error("running a hidden album should be refused")
	}
	if len(stub.enrichments) != 0 {
		t.Errorf("no labels should have been added, got %d", len(stub.enrichments))
	}
	// The album cache holds the hidden flag.
	if entry := cachedEntry(t, s, "album-1"); !entry.Hidden || entry.Title != "Trip A" {
		t.Fatalf("cache entry after hide = %+v, want hidden Trip A", entry)
	}

	// Unhiding brings it back deselected, pick and checkboxes intact.
	status, body = postJSON(t, s, "/api/label/albums/album-1/hidden", `{"hidden":false}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("unhide: status %d, body %v", status, body)
	}
	state = getLabelState(t, s)
	albums = state["albums"].([]any)
	if len(albums) != 2 {
		t.Fatalf("visible albums after unhide = %v, want both", albums)
	}
	for _, a := range albums {
		album := a.(map[string]any)
		if album["id"] == "album-1" {
			if album["selected"].(bool) {
				t.Error("hiding should deselect the album, and unhiding should not re-select it")
			}
			if album["pickedCount"].(float64) != 3 {
				t.Errorf("the pick should survive hide/unhide, got %v", album["pickedCount"])
			}
		}
	}
	checked := state["checked"].(map[string]any)["album-1"].(map[string]any)
	if checked["2026-11-20"] != false || checked["2026-11-21"] != true {
		t.Errorf("remembered checkboxes should survive hide/unhide, got %v", checked)
	}
	if len(hiddenAlbumsFromState(t, s)) != 0 {
		t.Error("no albums should be hidden after unhide")
	}

	// Hide again: the choice survives the server stopping (a fresh
	// server serves it from the album cache), and unhiding there
	// still restores the remembered checkboxes.
	if _, body := postJSON(t, s, "/api/label/albums/album-1/hidden", `{"hidden":true}`); !body["ok"].(bool) {
		t.Fatalf("hide again: body %v", body)
	}
	s2 := newTestServer(t, s.rootDir, suggest.NewStubClient())
	s2.photos = &stubPhotosClient{
		albums:         []*photos.Album{{ID: "album-1", Title: "Trip A"}, {ID: "album-2", Title: "Trip B"}},
		missingAnchors: map[string]bool{},
	}
	s2.label = newLabelState(s.label.savedPath, s.label.selectionsPath, s.label.albumsPath, s.label.hiddenPath, s.label.usagePath)
	if albums := labelAlbums(t, s2); len(albums) != 1 || albums[0].(map[string]any)["id"] != "album-2" {
		t.Fatalf("visible albums on a fresh server = %v, want only album-2", albums)
	}
	waitAlbumsRefreshed(t, s2)
	if _, body := postJSON(t, s2, "/api/label/albums/album-1/hidden", `{"hidden":false}`); !body["ok"].(bool) {
		t.Fatalf("unhide on fresh server: body %v", body)
	}
	checked = getLabelState(t, s2)["checked"].(map[string]any)["album-1"].(map[string]any)
	if checked["2026-11-20"] != false || checked["2026-11-21"] != true {
		t.Errorf("remembered checkboxes should survive across servers, got %v", checked)
	}
	if entry := cachedEntry(t, s, "album-1"); entry.Hidden {
		t.Fatalf("cache entry after final unhide = %+v, want shown", entry)
	}

	// Hiding an album that is not in the list is refused; unhiding
	// one that is not hidden is a no-op.
	if _, body := postJSON(t, s, "/api/label/albums/nope/hidden", `{"hidden":true}`); body["ok"].(bool) {
		t.Error("hiding an unknown album should be refused")
	}
	if _, body := postJSON(t, s, "/api/label/albums/nope/hidden", `{"hidden":false}`); !body["ok"].(bool) {
		t.Error("unhiding an album that is not hidden should be a no-op")
	}
}

// The page serves the cached list immediately — hidden status and
// API order included — while the refresh is still in flight, then
// reconciles: gone albums drop out (with a note if one was in use),
// new albums arrive shown, titles update, hidden flags survive.
func TestAlbumCacheServesCacheAndRefreshReconciles(t *testing.T) {
	s, stub := newLabelTestServer(t)
	// The hidden album's cached title matches the API title below:
	// hidden is the (ID, title) pair, so only an unchanged title
	// stays hidden across the refresh.
	seedAlbumCache(t, s, []cachedAlbum{
		{ID: "album-2", Title: "Trip B", MediaItemsCount: "5", Hidden: true},
		{ID: "album-1", Title: "Trip A (cached)", MediaItemsCount: "3"},
		{ID: "album-9", Title: "Gone Trip", MediaItemsCount: "7"},
	})
	stub.albumsGate = make(chan struct{})

	state := getLabelState(t, s)
	if state["albumsRefreshing"] != true {
		t.Fatalf("albumsRefreshing = %v, want true while the refresh is gated", state["albumsRefreshing"])
	}
	albums := state["albums"].([]any)
	if len(albums) != 2 || albums[0].(map[string]any)["id"] != "album-1" ||
		albums[0].(map[string]any)["title"] != "Trip A (cached)" ||
		albums[1].(map[string]any)["id"] != "album-9" {
		t.Fatalf("cached albums served = %v, want album-1 (cached title) then album-9, API order kept", albums)
	}
	hidden := hiddenAlbumsFromState(t, s)
	if len(hidden) != 1 || hidden[0].(map[string]any)["id"] != "album-2" {
		t.Fatalf("hidden from cache = %v, want album-2", hidden)
	}

	// Put the soon-to-be-gone album in use: picked and selected.
	pickAlbum(t, s, "album-9", 3)
	if _, body := postJSON(t, s, "/api/label/albums/album-9/select", `{"selected":true}`); !body["ok"].(bool) {
		t.Fatalf("select album-9: body %v", body)
	}

	// The API now returns album-2 (still hidden), album-1 renamed,
	// and a brand-new album-3; album-9 is gone.
	stub.setAlbums([]*photos.Album{
		{ID: "album-2", Title: "Trip B", MediaItemsCount: "6"},
		{ID: "album-1", Title: "Trip A renamed", MediaItemsCount: "4"},
		{ID: "album-3", Title: "New Trip", MediaItemsCount: "1"},
	})
	close(stub.albumsGate)
	state = waitAlbumsRefreshed(t, s)

	albums = state["albums"].([]any)
	if len(albums) != 2 || albums[0].(map[string]any)["id"] != "album-1" ||
		albums[0].(map[string]any)["title"] != "Trip A renamed" ||
		albums[1].(map[string]any)["id"] != "album-3" {
		t.Fatalf("albums after refresh = %v, want renamed album-1 then new album-3 (shown by default)", albums)
	}
	hidden = hiddenAlbumsFromState(t, s)
	if len(hidden) != 1 || hidden[0].(map[string]any)["id"] != "album-2" ||
		hidden[0].(map[string]any)["title"] != "Trip B" {
		t.Fatalf("hidden after refresh = %v, want album-2 still hidden under its unchanged title", hidden)
	}
	if notice, _ := state["albumsNotice"].(string); !strings.Contains(notice, "Gone Trip") ||
		!strings.Contains(notice, "no longer in your album list") {
		t.Errorf("albumsNotice = %q, want a note that Gone Trip was removed", notice)
	}
	// The cache file reconciled too: gone removed, counts updated,
	// hidden preserved, API order kept.
	cache, exists, err := loadAlbumCache(s.label.albumsPath)
	if err != nil || !exists || len(cache.Albums) != 3 {
		t.Fatalf("cache after refresh = %+v, exists %v, err %v", cache, exists, err)
	}
	if cache.Albums[0].ID != "album-2" || !cache.Albums[0].Hidden || cache.Albums[0].MediaItemsCount != "6" ||
		cache.Albums[1].ID != "album-1" || cache.Albums[1].MediaItemsCount != "4" ||
		cache.Albums[2].ID != "album-3" || cache.Albums[2].Hidden {
		t.Errorf("cache entries after refresh = %+v, want API order with hidden/counts reconciled", cache.Albums)
	}
}

// First build with no album cache absorbs the old hidden-albums
// file: its flags migrate in, albums it names that the API no
// longer returns are dropped, and the file is renamed aside.
func TestAlbumCacheFirstRunMigratesHiddenAlbums(t *testing.T) {
	s, _ := newLabelTestServer(t)
	stored := `{"albums":[{"id":"album-2","title":"Trip B"},{"id":"gone","title":"Old Trip"}]}`
	if err := os.WriteFile(s.label.hiddenPath, []byte(stored), 0644); err != nil {
		t.Fatal(err)
	}
	albums := labelAlbums(t, s)
	if len(albums) != 1 || albums[0].(map[string]any)["id"] != "album-1" {
		t.Fatalf("visible albums after migration = %v, want only album-1", albums)
	}
	hidden := hiddenAlbumsFromState(t, s)
	if len(hidden) != 1 || hidden[0].(map[string]any)["id"] != "album-2" {
		t.Fatalf("hidden after migration = %v, want only album-2 (the gone entry drops)", hidden)
	}
	if entry := cachedEntry(t, s, "album-2"); !entry.Hidden {
		t.Errorf("migrated cache entry = %+v, want hidden", entry)
	}
	if _, err := os.Stat(s.label.hiddenPath); !os.IsNotExist(err) {
		t.Errorf("the old hidden file should be renamed aside, stat err = %v", err)
	}
	data, err := os.ReadFile(s.label.hiddenPath + ".migrated")
	if err != nil || string(data) != stored {
		t.Errorf("migrated file = %q, err %v, want the original contents preserved", data, err)
	}
}

// A corrupt old hidden file cannot migrate: every album shows, the
// page warns, and the file is left exactly as it was.
func TestAlbumCacheCorruptHiddenFileLeftAlone(t *testing.T) {
	s, _ := newLabelTestServer(t)
	corrupt := []byte("{not json")
	if err := os.WriteFile(s.label.hiddenPath, corrupt, 0644); err != nil {
		t.Fatal(err)
	}
	state := getLabelState(t, s)
	if albums := state["albums"].([]any); len(albums) != 2 {
		t.Fatalf("albums with a corrupt hidden file = %v, want both shown", albums)
	}
	if warning, _ := state["albumsWarning"].(string); !strings.Contains(warning, "hidden albums file") ||
		!strings.Contains(warning, "corrupt") {
		t.Errorf("albumsWarning = %q, want the corrupt hidden file named", warning)
	}
	data, err := os.ReadFile(s.label.hiddenPath)
	if err != nil || string(data) != string(corrupt) {
		t.Errorf("the corrupt hidden file must be left untouched, got %q, err %v", data, err)
	}
}

// A corrupt album cache is rebuilt from the API, the page warns,
// and the corrupt bytes are kept aside — never silently destroyed.
func TestAlbumCacheCorruptIsRebuiltAndKeptAside(t *testing.T) {
	s, _ := newLabelTestServer(t)
	corrupt := []byte("{not json")
	if err := os.WriteFile(s.label.albumsPath, corrupt, 0644); err != nil {
		t.Fatal(err)
	}
	state := getLabelState(t, s)
	if albums := state["albums"].([]any); len(albums) != 2 {
		t.Fatalf("albums after corrupt rebuild = %v, want both from the API", albums)
	}
	if warning, _ := state["albumsWarning"].(string); !strings.Contains(warning, "corrupt") ||
		!strings.Contains(warning, ".corrupt") {
		t.Errorf("albumsWarning = %q, want the corrupt cache and its kept-aside name", warning)
	}
	data, err := os.ReadFile(s.label.albumsPath + ".corrupt")
	if err != nil || string(data) != string(corrupt) {
		t.Errorf("kept-aside corrupt file = %q, err %v, want the original bytes", data, err)
	}
	if entry := cachedEntry(t, s, "album-1"); entry.Title != "Trip A" {
		t.Errorf("rebuilt cache entry = %+v, want Trip A", entry)
	}
}

// A failed background refresh keeps serving the cached list and
// warns; the cache file is untouched.
func TestAlbumCacheRefreshFailureKeepsCachedList(t *testing.T) {
	s, stub := newLabelTestServer(t)
	seedAlbumCache(t, s, []cachedAlbum{
		{ID: "album-1", Title: "Trip A (cached)", Hidden: true},
		{ID: "album-2", Title: "Trip B (cached)"},
	})
	stub.setAlbumsErr(errors.New("api down"))
	state := waitAlbumsRefreshed(t, s)
	albums := state["albums"].([]any)
	if len(albums) != 1 || albums[0].(map[string]any)["title"] != "Trip B (cached)" {
		t.Fatalf("albums after failed refresh = %v, want the cached list", albums)
	}
	if hidden := hiddenAlbumsFromState(t, s); len(hidden) != 1 {
		t.Fatalf("hidden after failed refresh = %v, want album-1 still hidden", hidden)
	}
	if warning, _ := state["albumsWarning"].(string); !strings.Contains(warning, "Could not refresh") ||
		!strings.Contains(warning, "cached list") {
		t.Errorf("albumsWarning = %q, want the refresh failure with the cached list noted", warning)
	}
	if entry := cachedEntry(t, s, "album-1"); !entry.Hidden || entry.Title != "Trip A (cached)" {
		t.Errorf("cache after failed refresh = %+v, want untouched", entry)
	}
}

func TestAlbumCacheFileRoundTripAndReconcile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache", "albums.json")
	_, exists, err := loadAlbumCache(path)
	if err != nil || exists {
		t.Fatalf("a missing file should load as not-exists, exists %v, err %v", exists, err)
	}
	cache := albumCacheFile{Albums: []cachedAlbum{
		{ID: "album-2", Title: "Trip B", MediaItemsCount: "5", Hidden: true},
		{ID: "album-1", Title: "Trip A", MediaItemsCount: "3"},
	}}
	if err := cache.save(path); err != nil {
		t.Fatal(err)
	}
	loaded, exists, err := loadAlbumCache(path)
	if err != nil || !exists || len(loaded.Albums) != 2 ||
		loaded.Albums[0].ID != "album-2" || !loaded.Albums[0].Hidden {
		t.Fatalf("round trip = %+v, exists %v, err %v (order must be preserved)", loaded, exists, err)
	}
	// Duplicates collapse; an entry with no ID is corrupt.
	if err := os.WriteFile(path, []byte(`{"albums":[{"id":"x","title":"X"},{"id":"x","title":"X again"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	loaded, _, err = loadAlbumCache(path)
	if err != nil || len(loaded.Albums) != 1 {
		t.Fatalf("duplicates should collapse, got %+v, err %v", loaded, err)
	}
	if err := os.WriteFile(path, []byte(`{"albums":[{"title":"No ID"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadAlbumCache(path); err == nil {
		t.Error("an entry with no ID should be corrupt")
	}

	// Reconcile: hidden survives, title/count update, new shown,
	// gone returned as removed, API order preserved exactly.
	entries, removed := reconcileAlbumCache(cache.Albums, []*photos.Album{
		{ID: "album-1", Title: "Trip A renamed", MediaItemsCount: "4"},
		{ID: "album-3", Title: "New Trip", MediaItemsCount: "1"},
		{ID: "album-2", Title: "Trip B", MediaItemsCount: "6"},
	})
	if len(entries) != 3 || entries[0].ID != "album-1" || entries[1].ID != "album-3" || entries[2].ID != "album-2" {
		t.Fatalf("reconciled entries = %+v, want API order album-1, album-3, album-2", entries)
	}
	if entries[0].Title != "Trip A renamed" || entries[0].MediaItemsCount != "4" || entries[0].Hidden {
		t.Errorf("updated entry = %+v, want renamed, count 4, shown", entries[0])
	}
	if entries[1].Hidden {
		t.Errorf("a new album should arrive shown, got %+v", entries[1])
	}
	if !entries[2].Hidden || entries[2].MediaItemsCount != "6" {
		t.Errorf("hidden entry = %+v, want hidden preserved with count 6", entries[2])
	}
	if len(removed) != 0 {
		t.Errorf("removed = %+v, want none", removed)
	}
	entries, removed = reconcileAlbumCache(entries, []*photos.Album{{ID: "album-1", Title: "Trip A renamed"}})
	if len(entries) != 1 || len(removed) != 2 {
		t.Errorf("after albums vanish: entries %+v, removed %+v, want 1 kept, 2 removed", entries, removed)
	}
}

// A state read long after the list was fetched kicks off another
// background refresh (a page reload hours into a server run), while
// the regular state poll inside the staleness window does not.
func TestAlbumCacheStaleListRefreshesAgain(t *testing.T) {
	s, stub := newLabelTestServer(t)
	seedAlbumCache(t, s, []cachedAlbum{{ID: "album-1", Title: "Trip A (cached)"}})
	waitAlbumsRefreshed(t, s)
	calls := stub.getAlbumsCalls

	// Inside the window: no new refresh.
	getLabelState(t, s)
	if stub.getAlbumsCalls != calls {
		t.Fatalf("state poll inside the staleness window refreshed again (%d -> %d calls)", calls, stub.getAlbumsCalls)
	}

	// Past the window: the next state read refreshes in the
	// background and picks up the API's current list.
	s.label.mu.Lock()
	s.label.lastRefreshTry = s.label.now().Add(-albumRefreshStaleAfter - time.Minute)
	s.label.mu.Unlock()
	stub.setAlbums([]*photos.Album{{ID: "album-1", Title: "Trip A"}, {ID: "album-2", Title: "Trip B"}})
	state := waitAlbumsRefreshed(t, s)
	if stub.getAlbumsCalls <= calls {
		t.Error("a stale list should refresh again on the next state read")
	}
	if albums := state["albums"].([]any); len(albums) != 2 {
		t.Errorf("albums after stale refresh = %v, want both", albums)
	}
}

// Hidden is keyed by the (album ID, title) pair, not the ID alone:
// Justin pre-creates temp albums so they are app-owned and ready,
// hides them under their temp titles, and renames one when he uses
// it — the rename unhides it on the next refresh. An unchanged
// title stays hidden, a shown album's rename is just a title
// update, and renaming back to the temp title does not re-hide.
func TestHiddenAlbumRenameUnhidesOnRefresh(t *testing.T) {
	s, stub := newLabelTestServer(t)
	seedAlbumCache(t, s, []cachedAlbum{
		{ID: "album-1", Title: "NewScriptAlbumTest1", Hidden: true},
		{ID: "album-2", Title: "NewScriptAlbumTest2", Hidden: true},
		{ID: "album-3", Title: "Trip C"},
	})
	// album-1 renamed for use, album-2 still a temp album, album-3
	// renamed while shown.
	stub.setAlbums([]*photos.Album{
		{ID: "album-1", Title: "Japan 2027"},
		{ID: "album-2", Title: "NewScriptAlbumTest2"},
		{ID: "album-3", Title: "Trip C renamed"},
	})
	state := waitAlbumsRefreshed(t, s)
	albums := state["albums"].([]any)
	if len(albums) != 2 ||
		albums[0].(map[string]any)["id"] != "album-1" ||
		albums[0].(map[string]any)["title"] != "Japan 2027" ||
		albums[1].(map[string]any)["id"] != "album-3" ||
		albums[1].(map[string]any)["title"] != "Trip C renamed" {
		t.Fatalf("albums after refresh = %v, want renamed album-1 unhidden and album-3 renamed, both shown", albums)
	}
	hidden := hiddenAlbumsFromState(t, s)
	if len(hidden) != 1 || hidden[0].(map[string]any)["id"] != "album-2" {
		t.Fatalf("hidden after refresh = %v, want only the unrenamed temp album-2", hidden)
	}
	if entry := cachedEntry(t, s, "album-1"); entry.Hidden || entry.Title != "Japan 2027" {
		t.Errorf("cache entry for renamed album = %+v, want shown as Japan 2027", entry)
	}
	if entry := cachedEntry(t, s, "album-2"); !entry.Hidden {
		t.Errorf("cache entry for temp album = %+v, want still hidden", entry)
	}

	// Renaming back to the temp title does not re-hide it: the flag
	// was cleared by the first rename, and only Hide sets it again.
	stub.setAlbums([]*photos.Album{
		{ID: "album-1", Title: "NewScriptAlbumTest1"},
		{ID: "album-2", Title: "NewScriptAlbumTest2"},
		{ID: "album-3", Title: "Trip C renamed"},
	})
	if _, body := postJSON(t, s, "/api/label/albums/refresh", "{}"); !body["ok"].(bool) {
		t.Fatalf("refresh: body %v", body)
	}
	state = waitAlbumsRefreshed(t, s)
	albums = state["albums"].([]any)
	if len(albums) != 2 || albums[0].(map[string]any)["id"] != "album-1" ||
		albums[0].(map[string]any)["title"] != "NewScriptAlbumTest1" {
		t.Fatalf("albums after renaming back = %v, want album-1 still shown", albums)
	}
	if entry := cachedEntry(t, s, "album-1"); entry.Hidden {
		t.Errorf("cache entry after renaming back = %+v, want still shown", entry)
	}
}

// The pair rule applies to the old hidden-albums file too: a flag
// stored under a temp title does not migrate onto an album that has
// since been renamed.
func TestAlbumCacheMigrationHiddenTitleMismatchStaysShown(t *testing.T) {
	s, _ := newLabelTestServer(t)
	// album-2 was hidden as a temp album; the API now calls it
	// "Trip B" (the stub's list), so it was renamed before the
	// migration ever ran and stays shown.
	stored := `{"albums":[{"id":"album-2","title":"NewScriptAlbumTest2"}]}`
	if err := os.WriteFile(s.label.hiddenPath, []byte(stored), 0644); err != nil {
		t.Fatal(err)
	}
	albums := labelAlbums(t, s)
	if len(albums) != 2 {
		t.Fatalf("visible albums after migration = %v, want both shown (renamed temp album unhidden)", albums)
	}
	if hidden := hiddenAlbumsFromState(t, s); len(hidden) != 0 {
		t.Errorf("hidden after migration = %v, want none", hidden)
	}
	if entry := cachedEntry(t, s, "album-2"); entry.Hidden {
		t.Errorf("migrated cache entry = %+v, want shown", entry)
	}
}
