package createalbumui

import (
	"testing"

	"github.com/jastribl/photosync/albumcache"
)

func stockEntries(titles ...string) []albumcache.Album {
	entries := make([]albumcache.Album, len(titles))
	for i, title := range titles {
		entries[i] = albumcache.Album{ID: title + "-id", Title: title}
	}
	return entries
}

// The low-stock warning threshold: warn below 8 ready, not at 8,
// and never while the count is unknown.
func TestStockLowThreshold(t *testing.T) {
	if StockLow(8, true) {
		t.Error("8 ready should not warn")
	}
	if !StockLow(7, true) {
		t.Error("7 ready should warn")
	}
	if StockLow(0, false) {
		t.Error("unknown count should not warn")
	}
	if StockLow(10, true) {
		t.Error("full stock should not warn")
	}
}

// ReadyCount uses the same slot computation as the tool page:
// exact titles only, duplicates count once, Test names ignored.
func TestReadyCount(t *testing.T) {
	entries := stockEntries(
		"NewScriptAlbum1", "NewScriptAlbum2", "NewScriptAlbum2",
		"NewScriptAlbumTest3", "Trip A",
	)
	if got := ReadyCount(entries); got != 2 {
		t.Errorf("ReadyCount = %d, want 2", got)
	}
	if got := ReadyCount(nil); got != 0 {
		t.Errorf("ReadyCount(nil) = %d, want 0", got)
	}
}
