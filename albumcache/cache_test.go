package albumcache

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jastribl/photosync/photos"
)

func TestAlbumCacheFileRoundTripAndReconcile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache", "albums.json")
	_, exists, err := Load(path)
	if err != nil || exists {
		t.Fatalf("a missing file should load as not-exists, exists %v, err %v", exists, err)
	}
	cache := File{Albums: []Album{
		{ID: "album-2", Title: "Trip B", MediaItemsCount: "5", Hidden: true},
		{ID: "album-1", Title: "Trip A", MediaItemsCount: "3"},
	}}
	if err := cache.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, exists, err := Load(path)
	if err != nil || !exists || len(loaded.Albums) != 2 ||
		loaded.Albums[0].ID != "album-2" || !loaded.Albums[0].Hidden {
		t.Fatalf("round trip = %+v, exists %v, err %v (order must be preserved)", loaded, exists, err)
	}
	// Duplicates collapse; an entry with no ID is corrupt.
	if err := os.WriteFile(path, []byte(`{"albums":[{"id":"x","title":"X"},{"id":"x","title":"X again"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	loaded, _, err = Load(path)
	if err != nil || len(loaded.Albums) != 1 {
		t.Fatalf("duplicates should collapse, got %+v, err %v", loaded, err)
	}
	if err := os.WriteFile(path, []byte(`{"albums":[{"title":"No ID"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(path); err == nil {
		t.Error("an entry with no ID should be corrupt")
	}

	// Reconcile: hidden survives, title/count update, new shown,
	// gone returned as removed, API order preserved exactly.
	entries, removed := Reconcile(cache.Albums, []*photos.Album{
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
	entries, removed = Reconcile(entries, []*photos.Album{{ID: "album-1", Title: "Trip A renamed"}})
	if len(entries) != 1 || len(removed) != 2 {
		t.Errorf("after albums vanish: entries %+v, removed %+v, want 1 kept, 2 removed", entries, removed)
	}
}

// productUrl is additive in the cache: old entries without it load
// fine, and a refresh fills it in (an API response without one
// does not clear a stored value).
func TestCacheProductURLAdditive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "albums.json")
	if err := os.WriteFile(path, []byte(`{"albums":[{"id":"a","title":"A","hidden":true}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	loaded, exists, err := Load(path)
	if err != nil || !exists || len(loaded.Albums) != 1 || loaded.Albums[0].ProductURL != "" || !loaded.Albums[0].Hidden {
		t.Fatalf("legacy cache load = %+v, exists %v, err %v", loaded, exists, err)
	}
	entries, _ := Reconcile(loaded.Albums, []*photos.Album{
		{ID: "a", Title: "A", ProductURL: "https://photos.google.com/album/xyz"},
	})
	if entries[0].ProductURL != "https://photos.google.com/album/xyz" || !entries[0].Hidden {
		t.Errorf("reconciled = %+v, want productUrl filled, hidden kept", entries[0])
	}
	entries, _ = Reconcile(entries, []*photos.Album{{ID: "a", Title: "A"}})
	if entries[0].ProductURL != "https://photos.google.com/album/xyz" {
		t.Errorf("reconciled without productUrl = %+v, want stored value kept", entries[0])
	}
	if err := (File{Albums: entries}).Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, _, err = Load(path)
	if err != nil || loaded.Albums[0].ProductURL != "https://photos.google.com/album/xyz" {
		t.Errorf("round trip = %+v, err %v, want productUrl persisted", loaded, err)
	}
}
