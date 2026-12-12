package webui

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// DefaultHiddenAlbumsPath is where the hidden-album list lives:
// cache/hidden-albums.json, next to the other local caches. Hiding
// is account-level, not per root dir — an album hidden in the
// photosync app is hidden in labelui too, and vice versa, because
// both read this same file.
const DefaultHiddenAlbumsPath = "cache/hidden-albums.json"

// hiddenAlbum is one hidden album: its ID (the key) and the title it
// had when it was hidden, so the file stays readable and a hidden
// album that no longer appears in the album list can still be named
// (and unhidden, which just drops the entry).
type hiddenAlbum struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
}

// hiddenAlbums is the persisted set of albums kept out of the
// labelling page's album list. It is only a view filter: hiding an
// album does not touch its remembered folder × album selections, so
// unhiding brings it back exactly as it was left.
type hiddenAlbums struct {
	Albums []hiddenAlbum `json:"albums"`
}

// loadHiddenAlbums reads the file. A missing file means nothing is
// hidden yet. A file that exists but cannot be read or parsed is an
// error: the caller remembers that and refuses to overwrite a
// possibly recoverable file, the same rule the saved Picker
// selections use. Duplicate IDs are collapsed; an entry with no ID
// is corrupt, since the ID is the key.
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

// save writes the list atomically (temp file + rename), so a crash
// mid-write cannot leave a half-written file. Entries are sorted by
// title, then ID, so the file reads the same way every time.
func (h *hiddenAlbums) save(path string) error {
	if h.Albums == nil {
		h.Albums = []hiddenAlbum{}
	}
	sort.Slice(h.Albums, func(i, j int) bool {
		if h.Albums[i].Title != h.Albums[j].Title {
			return h.Albums[i].Title < h.Albums[j].Title
		}
		return h.Albums[i].ID < h.Albums[j].ID
	})
	data, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWriteFile(path, data, ".hidden-albums-*.tmp")
}

// contains is whether an album is hidden.
func (h hiddenAlbums) contains(id string) bool {
	for _, album := range h.Albums {
		if album.ID == id {
			return true
		}
	}
	return false
}

// set hides or unhides one album, reporting whether anything
// changed. Hiding an already-hidden album only refreshes its stored
// title; unhiding an album that is not hidden changes nothing.
func (h *hiddenAlbums) set(id, title string, hidden bool) bool {
	for i, album := range h.Albums {
		if album.ID != id {
			continue
		}
		if !hidden {
			h.Albums = append(h.Albums[:i], h.Albums[i+1:]...)
			return true
		}
		if title != "" && album.Title != title {
			h.Albums[i].Title = title
			return true
		}
		return false
	}
	if !hidden {
		return false
	}
	h.Albums = append(h.Albums, hiddenAlbum{ID: id, Title: title})
	return true
}
