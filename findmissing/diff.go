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

// Diff splits the two sides into the photos in both (present) and the
// selected photos missing from the album (missing). It is a multiset
// diff: if the album holds one copy of a key and the selection holds
// two, one is present and one is missing. Items indistinguishable by
// the key are interchangeable, so which copy lands where does not
// matter. There is no album-only set: the album pick returns only
// photos already in the picker's library, so an "in the album, not
// picked" list could never show the other contributor's photos —
// the reverse direction was removed on Dec 10, 2026.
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

// MergeItems appends new items to existing, skipping any whose diff
// key is already present — so picking the same photo in two sessions
// does not list it twice. Order is kept: the existing items first,
// then the new ones in the order they were picked.
func MergeItems(existing, newItems []*photos.MediaItem) []*photos.MediaItem {
	seen := map[string]bool{}
	for _, item := range existing {
		seen[diffKey(item)] = true
	}
	out := append([]*photos.MediaItem{}, existing...)
	for _, item := range newItems {
		if key := diffKey(item); !seen[key] {
			seen[key] = true
			out = append(out, item)
		}
	}
	return out
}

// takenDate is the date part (YYYY-MM-DD) of a photo's creation time,
// as Google reports it. Items with no creation time have none.
func takenDate(item *photos.MediaItem) string {
	t := item.MediaMetadata.CreationTime
	if len(t) < 10 {
		return ""
	}
	return t[:10]
}

// ApplyExclusion drops the items whose taken date falls in the
// inclusive [from, to] range (YYYY-MM-DD). Either end may be empty
// for an open-ended range; both empty returns the items unchanged.
// Items with no taken date are never excluded.
func ApplyExclusion(items []*photos.MediaItem, from, to string) []*photos.MediaItem {
	if from == "" && to == "" {
		return items
	}
	var out []*photos.MediaItem
	for _, item := range items {
		date := takenDate(item)
		if date == "" {
			out = append(out, item)
			continue
		}
		if from != "" && date < from {
			out = append(out, item)
			continue
		}
		if to != "" && date > to {
			out = append(out, item)
			continue
		}
		// Inside the range: excluded.
	}
	return out
}
