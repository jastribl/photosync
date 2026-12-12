package webui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jastribl/photosync/photos"
)

// DefaultAlbumCachePath is where the cached album list lives:
// cache/albums.json, next to the other local caches. Listing albums
// through the Library API is slow enough to notice on every page
// load, so the labelling page serves this cache immediately and
// refreshes it from the API in the background. The cache is
// account-level, not per root dir — photosync and labelui share it,
// like the hidden-album list it absorbed.
const DefaultAlbumCachePath = "cache/albums.json"

// DefaultHiddenAlbumsPath is the old hidden-album list
// (cache/hidden-albums.json). It is only read once, to migrate the
// hidden flags into the album cache the first time that cache is
// built; after a successful migration the file is renamed to
// hidden-albums.json.migrated, so it is preserved but never read
// again.
const DefaultHiddenAlbumsPath = "cache/hidden-albums.json"

// cachedAlbum is one album in the cache: what the API last said
// (title, media count) plus the one piece of local state the API
// does not know about — whether he hid it. Hidden is keyed by the
// (ID, title) pair, not the ID alone (Justin's call): he
// pre-creates temp albums so they are app-owned and ready, hides
// them under their temp titles, and renames one when he uses it —
// so a hidden album whose title changes is renamed, and the
// refresh unhides it (see reconcileAlbumCache). The stored title
// is the title the hidden flag belongs to. Album order is the
// API's order, preserved exactly in the cache and on the page: it
// already reads as most-recent-first, so nothing re-sorts it.
type cachedAlbum struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	MediaItemsCount string `json:"mediaItemsCount,omitempty"`
	Hidden          bool   `json:"hidden,omitempty"`
}

// albumCacheFile is the on-disk cache: the full album list (hidden
// and shown) in API order — the same order the page shows — and
// when it was last refreshed from the API.
type albumCacheFile struct {
	Albums    []cachedAlbum `json:"albums"`
	UpdatedAt time.Time     `json:"updatedAt,omitempty"`
}

// loadAlbumCache reads the cache file. The bool reports whether the
// file exists: a missing file means the list has never been cached
// (first run — fetch synchronously), while a file that exists but
// cannot be read or parsed is an error, so the caller can warn and
// rebuild without silently destroying possibly recoverable data.
// Duplicate IDs are collapsed; an entry with no ID is corrupt, since
// the ID is the key.
func loadAlbumCache(path string) (albumCacheFile, bool, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return albumCacheFile{Albums: []cachedAlbum{}}, false, nil
	}
	if err != nil {
		return albumCacheFile{}, true, err
	}
	var cache albumCacheFile
	if err := json.Unmarshal(data, &cache); err != nil {
		return albumCacheFile{}, true, err
	}
	seen := map[string]bool{}
	albums := make([]cachedAlbum, 0, len(cache.Albums))
	for _, album := range cache.Albums {
		if strings.TrimSpace(album.ID) == "" {
			return albumCacheFile{}, true, fmt.Errorf("cached album entry with no id")
		}
		if seen[album.ID] {
			continue
		}
		seen[album.ID] = true
		albums = append(albums, album)
	}
	cache.Albums = albums
	return cache, true, nil
}

// save writes the cache atomically (temp file + rename), so a crash
// mid-write cannot leave a half-written list behind.
func (c albumCacheFile) save(path string) error {
	if c.Albums == nil {
		c.Albums = []cachedAlbum{}
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWriteFile(path, data, ".albums-*.tmp")
}

// atomicWriteFile writes data to path atomically: temp file in the
// same directory, then rename. On any failure the temp file is
// removed.
func atomicWriteFile(path string, data []byte, tmpPattern string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

// reconcileAlbumCache folds a fresh API album list into the cached
// entries: titles and counts update, albums the API no longer
// returns are dropped (and returned as removed, so the caller can
// surface a note if one was in use), and new albums arrive shown.
// Hidden flags survive only while the title does: hidden is the
// (ID, title-at-hide-time) pair, so a hidden album whose API title
// now differs was renamed and becomes shown (renaming it back
// later does not re-hide it — the flag is already cleared, and
// only the Hide button sets it again). The result is in API order,
// exactly as the API returned it.
func reconcileAlbumCache(old []cachedAlbum, apiAlbums []*photos.Album) (entries, removed []cachedAlbum) {
	byID := map[string]cachedAlbum{}
	for _, entry := range old {
		byID[entry.ID] = entry
	}
	seen := map[string]bool{}
	for _, album := range apiAlbums {
		if seen[album.ID] {
			continue
		}
		seen[album.ID] = true
		entry := byID[album.ID] // zero value for a new album: shown by default
		entry.ID = album.ID
		if entry.Hidden && entry.Title != album.Title {
			entry.Hidden = false
		}
		entry.Title = album.Title
		entry.MediaItemsCount = album.MediaItemsCount
		entries = append(entries, entry)
	}
	for _, entry := range old {
		if !seen[entry.ID] {
			removed = append(removed, entry)
		}
	}
	if entries == nil {
		entries = []cachedAlbum{}
	}
	return entries, removed
}

// hiddenAlbum / hiddenAlbums are the old cache/hidden-albums.json
// format, kept only so its hidden flags can be migrated into the
// album cache on first build. Nothing writes this file anymore.
type hiddenAlbum struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
}

type hiddenAlbums struct {
	Albums []hiddenAlbum `json:"albums"`
}

// loadHiddenAlbums reads the old hidden-album file for migration. A
// missing file means nothing was hidden. A file that exists but
// cannot be read or parsed is an error: the caller warns and leaves
// the file exactly as it is. Duplicate IDs are collapsed; an entry
// with no ID is corrupt, since the ID is the key.
func loadHiddenAlbums(path string) (hiddenAlbums, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return hiddenAlbums{Albums: []hiddenAlbum{}}, nil
	}
	if err != nil {
		return hiddenAlbums{}, err
	}
	var hidden hiddenAlbums
	if err := json.Unmarshal(data, &hidden); err != nil {
		return hiddenAlbums{}, err
	}
	seen := map[string]bool{}
	albums := make([]hiddenAlbum, 0, len(hidden.Albums))
	for _, album := range hidden.Albums {
		if strings.TrimSpace(album.ID) == "" {
			return hiddenAlbums{}, fmt.Errorf("hidden album entry with no id")
		}
		if seen[album.ID] {
			continue
		}
		seen[album.ID] = true
		albums = append(albums, album)
	}
	hidden.Albums = albums
	return hidden, nil
}
