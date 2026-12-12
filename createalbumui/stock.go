package createalbumui

import (
	"fmt"

	"github.com/jastribl/photosync/albumcache"
)

// The stock: StockSize pre-created empty albums titled
// NewScriptAlbum1 … NewScriptAlbum6, kept ready so one can be
// renamed for use whenever a new album is needed (only app-created
// albums can be labelled, and renaming a hidden stock album
// unhides it — the albumcache ID+title rule). Justin takes one at
// random, so any slot in the middle can be missing; this tool
// shows which slots are present and creates exactly the missing
// ones. The old NewScriptAlbumTest* names are not stock anymore
// and are ignored here.
const StockSize = 6

// LowStockThreshold is the ready count at or below which the app
// rail warns that stock is running low (Justin: warn at 4 or
// fewer of 6). The check is automated; creation is not — he
// rejected auto-creation as risky (a logic bug could endlessly
// create albums), so the warning only links to this tool.
const LowStockThreshold = 4

// StockTitle is the title of stock slot n (1-based).
func StockTitle(n int) string {
	return fmt.Sprintf("NewScriptAlbum%d", n)
}

// isStockTitle reports whether title is a stock slot title
// (NewScriptAlbum1–6). A named album created with a stock title
// is stock creation, so it auto-hides like create-missing does;
// any other named album is for immediate use and stays visible.
func isStockTitle(title string) bool {
	for n := 1; n <= StockSize; n++ {
		if title == StockTitle(n) {
			return true
		}
	}
	return false
}

// slotAlbum is one album holding a stock title. Normally one per
// slot; duplicates (the title created twice by hand) are all
// shown rather than hidden, so the extra can be dealt with.
type slotAlbum struct {
	ID              string `json:"id"`
	MediaItemsCount string `json:"mediaItemsCount"`
	Hidden          bool   `json:"hidden"`
	// ProductURL is the album's Google Photos page from the album
	// cache, for the row's "Open in Google Photos" link; empty
	// until a refresh fills it in, when the page falls back to
	// https://photos.google.com/lr/album/<id> (same as labelling).
	ProductURL string `json:"productUrl,omitempty"`
}

// slot is one stock slot as the page shows it.
type slot struct {
	Number  int         `json:"number"`
	Title   string      `json:"title"`
	Present bool        `json:"present"`
	Albums  []slotAlbum `json:"albums,omitempty"`
}

// computeSlots matches the cached album list against the stock
// titles. A slot is present when at least one album carries its
// exact title; albums keep cache (API) order within a slot.
func computeSlots(entries []albumcache.Album) []slot {
	byTitle := map[string][]slotAlbum{}
	for _, entry := range entries {
		byTitle[entry.Title] = append(byTitle[entry.Title], slotAlbum{
			ID:              entry.ID,
			MediaItemsCount: entry.MediaItemsCount,
			Hidden:          entry.Hidden,
			ProductURL:      entry.ProductURL,
		})
	}
	slots := make([]slot, 0, StockSize)
	for n := 1; n <= StockSize; n++ {
		title := StockTitle(n)
		albums := byTitle[title]
		slots = append(slots, slot{
			Number:  n,
			Title:   title,
			Present: len(albums) > 0,
			Albums:  albums,
		})
	}
	return slots
}

// missingTitles is the stock titles with no album, in slot order:
// exactly what Create missing creates.
func missingTitles(slots []slot) []string {
	var missing []string
	for _, s := range slots {
		if !s.Present {
			missing = append(missing, s.Title)
		}
	}
	return missing
}

// readyCount is how many slots hold at least one album.
func readyCount(slots []slot) int {
	ready := 0
	for _, s := range slots {
		if s.Present {
			ready++
		}
	}
	return ready
}

// ReadyCount is how many stock slots the album list fills — the
// one definition of the pattern, shared by this tool's page and
// the app rail's low-stock warning.
func ReadyCount(entries []albumcache.Album) int {
	return readyCount(computeSlots(entries))
}

// StockLow reports whether the ready count should warn: known and
// at or below LowStockThreshold. An unknown count (no cache
// loaded yet)
// never warns, and a refresh failure keeps the last known count
// because the cache keeps serving it.
func StockLow(ready int, known bool) bool {
	return known && ready <= LowStockThreshold
}
