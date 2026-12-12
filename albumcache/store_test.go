package albumcache

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jastribl/photosync/photos"
)

type stubClient struct {
	mu     sync.Mutex
	albums []*photos.Album
	err    error
	gate   chan struct{} // when set, GetAllAlbums blocks until it closes
	calls  int
}

func (c *stubClient) GetAllAlbums() ([]*photos.Album, error) {
	c.mu.Lock()
	c.calls++
	gate := c.gate
	c.mu.Unlock()
	if gate != nil {
		<-gate
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.albums, c.err
}

func (c *stubClient) set(albums []*photos.Album, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.albums, c.err = albums, err
}

func newTestStore(t *testing.T, client Client) *Store {
	t.Helper()
	dir := t.TempDir()
	return NewStore(client, filepath.Join(dir, "albums.json"), filepath.Join(dir, "hidden-albums.json"))
}

func waitRefreshing(t *testing.T, s *Store) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if !s.Refreshing() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("background refresh never finished")
}

// First load with no cache fetches synchronously and builds the
// cache; with a cache it serves the cache and refreshes in the
// background.
func TestStoreEnsureLoaded(t *testing.T) {
	client := &stubClient{albums: []*photos.Album{{ID: "a", Title: "A"}}}
	s := newTestStore(t, client)
	if err := s.EnsureLoaded(); err != nil {
		t.Fatal(err)
	}
	if albums := s.Albums(); len(albums) != 1 || albums[0].ID != "a" {
		t.Fatalf("albums after first load = %+v", albums)
	}
	if _, exists, err := Load(s.Path()); err != nil || !exists {
		t.Fatalf("cache file after first load: exists %v, err %v", exists, err)
	}

	// A fresh store over the same file serves the cache even with
	// the API down, and warns instead of erroring.
	client.set(nil, errors.New("api down"))
	s2 := NewStore(client, s.Path(), s.HiddenPath())
	if err := s2.EnsureLoaded(); err != nil {
		t.Fatalf("cached load with API down: %v", err)
	}
	waitRefreshing(t, s2)
	if albums := s2.Albums(); len(albums) != 1 {
		t.Fatalf("cached albums = %+v, want the cached list kept", albums)
	}
	if s2.Warning() == "" {
		t.Error("a failed background refresh should warn")
	}
}

// MarkHidden hides exactly the named albums in one write, reports
// IDs the cache does not hold, and leaves every other flag alone.
func TestStoreMarkHidden(t *testing.T) {
	client := &stubClient{albums: []*photos.Album{
		{ID: "stock-1", Title: "NewScriptAlbum1"},
		{ID: "stock-2", Title: "NewScriptAlbum2"},
		{ID: "trip", Title: "Trip"},
	}}
	s := newTestStore(t, client)
	if err := s.EnsureLoaded(); err != nil {
		t.Fatal(err)
	}
	// The trip album is already hidden by hand; stock-2 is shown.
	if err := s.SetHidden("trip", true); err != nil {
		t.Fatal(err)
	}
	missing, err := s.MarkHidden([]string{"stock-1", "stock-2", "not-there"})
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 1 || missing[0] != "not-there" {
		t.Fatalf("missing = %v, want [not-there]", missing)
	}
	for _, id := range []string{"stock-1", "stock-2", "trip"} {
		if !s.Hidden(id) {
			t.Errorf("%s should be hidden", id)
		}
	}
	// Persisted: a fresh store over the file sees the flags.
	s2 := NewStore(client, s.Path(), s.HiddenPath())
	if err := s2.EnsureLoaded(); err != nil {
		t.Fatal(err)
	}
	waitRefreshing(t, s2)
	if !s2.Hidden("stock-1") || !s2.Hidden("stock-2") {
		t.Error("auto-hidden flags should persist in the cache file")
	}
	// Marking again is a no-op, not an error.
	if missing, err := s.MarkHidden([]string{"stock-1"}); err != nil || len(missing) != 0 {
		t.Errorf("re-mark: missing %v, err %v", missing, err)
	}
}

// A background refresh that started before a synchronous one must
// not land afterwards and reconcile its older list over the newer
// one (the create-album tool creates, then refreshes
// synchronously; a background fetch from before the creation does
// not know the new albums and would drop them from the cache).
func TestStoreRefreshOrdering(t *testing.T) {
	client := &stubClient{albums: []*photos.Album{{ID: "a", Title: "A"}}}
	s := newTestStore(t, client)
	if err := s.EnsureLoaded(); err != nil {
		t.Fatal(err)
	}

	// Background refresh starts and blocks in the API call.
	gate := make(chan struct{})
	client.mu.Lock()
	client.gate = gate
	client.mu.Unlock()
	s.RefreshAsync()
	// Give the goroutine a moment to enter the gated call.
	time.Sleep(50 * time.Millisecond)

	// Meanwhile an album is created and the synchronous refresh
	// sees it. (The gate blocks every call, so swap in an ungated
	// list first by closing over a second client is not possible —
	// instead release the gate after queueing the new list: the
	// background fetch reads the list when it unblocks, so set the
	// old list back before releasing it.)
	client.set([]*photos.Album{{ID: "a", Title: "A"}, {ID: "new", Title: "NewScriptAlbum1"}}, nil)
	client.mu.Lock()
	client.gate = nil
	client.mu.Unlock()
	if err := s.RefreshSync(); err != nil {
		t.Fatal(err)
	}
	if albums := s.Albums(); len(albums) != 2 {
		t.Fatalf("albums after sync refresh = %+v, want both", albums)
	}
	// The background fetch now returns the pre-creation list; it
	// must be dropped, not reconciled over the newer list.
	client.set([]*photos.Album{{ID: "a", Title: "A"}}, nil)
	close(gate)
	waitRefreshing(t, s)
	if albums := s.Albums(); len(albums) != 2 || albums[1].ID != "new" {
		t.Fatalf("albums after stale background refresh = %+v, want the newer list kept", albums)
	}
	if removed := s.DrainRemoved(); len(removed) != 0 {
		t.Errorf("removed = %+v, want none from the dropped refresh", removed)
	}
}

// SetHidden: hiding an unknown album errors, unhiding one is a
// no-op, and the flag survives a refresh while the title does.
func TestStoreSetHidden(t *testing.T) {
	client := &stubClient{albums: []*photos.Album{{ID: "a", Title: "A"}}}
	s := newTestStore(t, client)
	if err := s.EnsureLoaded(); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHidden("nope", true); err == nil {
		t.Error("hiding an unknown album should error")
	}
	if err := s.SetHidden("nope", false); err != nil {
		t.Errorf("unhiding an unknown album should be a no-op, got %v", err)
	}
	if err := s.SetHidden("a", true); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshSync(); err != nil {
		t.Fatal(err)
	}
	if !s.Hidden("a") {
		t.Error("hidden should survive a refresh with the same title")
	}
	client.set([]*photos.Album{{ID: "a", Title: "A renamed"}}, nil)
	if err := s.RefreshSync(); err != nil {
		t.Fatal(err)
	}
	if s.Hidden("a") {
		t.Error("renaming a hidden album should unhide it on refresh")
	}
	if _, err := os.Stat(s.Path()); err != nil {
		t.Errorf("cache file should exist: %v", err)
	}
}
