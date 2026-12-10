package findmissing

import (
	"strings"

	"github.com/jastribl/photosync/photos"
)

// diffKey identifies a photo for matching between two Picker sessions:
// the lowercase filename plus the creation time. The two sessions give
// the same photo different Picker IDs (IDs are session-scoped), so the
// ID cannot be the key — the filename and the time the photo was taken
// are the same in both sessions. Two different photos can share a
// filename (his IMG_1234 and hers IMG_1234); the creation time tells
// them apart when it differs, and the multiset count below handles the
// case where it does not.
func diffKey(item *photos.MediaItem) string {
	key := strings.ToLower(item.Filename)
	if t := item.MediaMetadata.CreationTime; t != "" {
		key += "|" + t
	}
	return key
}

// Diff splits selected into the photos already in the album (present)
// and the ones missing from it (missing). It is a multiset diff: if
// the album holds one copy of a key and the selection holds two, one
// is present and one is missing. Items indistinguishable by the key
// are interchangeable, so which copy lands where does not matter.
func Diff(album, selected []*photos.MediaItem) (missing, present []*photos.MediaItem) {
	albumCounts := map[string]int{}
	for _, item := range album {
		albumCounts[diffKey(item)]++
	}
	for _, item := range selected {
		key := diffKey(item)
		if albumCounts[key] > 0 {
			albumCounts[key]--
			present = append(present, item)
		} else {
			missing = append(missing, item)
		}
	}
	return missing, present
}
