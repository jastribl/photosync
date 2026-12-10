package findmissing

import (
	"testing"

	"github.com/jastribl/photosync/photos"
)

func item(filename, creationTime string) *photos.MediaItem {
	return &photos.MediaItem{
		Filename: filename,
		MediaMetadata: photos.MediaMetadata{
			CreationTime: creationTime,
		},
	}
}

func TestDiff(t *testing.T) {
	album := []*photos.MediaItem{
		item("IMG_1001.HEIC", "2026-11-27T10:00:00Z"),
		item("IMG_1002.HEIC", "2026-11-27T10:05:00Z"),
	}
	selected := []*photos.MediaItem{
		item("IMG_1001.HEIC", "2026-11-27T10:00:00Z"),
		item("IMG_1003.HEIC", "2026-11-27T11:00:00Z"),
	}
	missing, present, albumOnly := Diff(album, selected)
	if len(missing) != 1 || missing[0].Filename != "IMG_1003.HEIC" {
		t.Errorf("missing should be IMG_1003, got %v", filenames(missing))
	}
	if len(present) != 1 || present[0].Filename != "IMG_1001.HEIC" {
		t.Errorf("present should be IMG_1001, got %v", filenames(present))
	}
	if len(albumOnly) != 1 || albumOnly[0].Filename != "IMG_1002.HEIC" {
		t.Errorf("albumOnly should be IMG_1002, got %v", filenames(albumOnly))
	}
}

func TestDiffCaseInsensitiveFilenames(t *testing.T) {
	album := []*photos.MediaItem{item("img_1001.heic", "2026-11-27T10:00:00Z")}
	selected := []*photos.MediaItem{item("IMG_1001.HEIC", "2026-11-27T10:00:00Z")}
	missing, present, albumOnly := Diff(album, selected)
	if len(missing) != 0 {
		t.Errorf("same photo under a different case should be present, got missing %v", filenames(missing))
	}
	if len(present) != 1 {
		t.Errorf("expected 1 present, got %d", len(present))
	}
	if len(albumOnly) != 0 {
		t.Errorf("expected 0 albumOnly, got %v", filenames(albumOnly))
	}
}

func TestDiffSameFilenameDifferentTimeIsMissing(t *testing.T) {
	// His IMG_1001 and hers IMG_1001, taken at different times: the
	// creation time tells them apart.
	album := []*photos.MediaItem{item("IMG_1001.HEIC", "2026-11-27T10:00:00Z")}
	selected := []*photos.MediaItem{item("IMG_1001.HEIC", "2026-11-27T15:30:00Z")}
	missing, present, albumOnly := Diff(album, selected)
	if len(missing) != 1 {
		t.Errorf("same filename, different time should be missing, got present %v", filenames(present))
	}
	if len(present) != 0 {
		t.Errorf("expected 0 present, got %d", len(present))
	}
	if len(albumOnly) != 1 {
		t.Errorf("same filename, different time should be albumOnly, got %v", filenames(albumOnly))
	}
}

func TestDiffMultisetAlbumOnly(t *testing.T) {
	// Two copies in the album, one in the selection: one is present,
	// the other is album-only.
	album := []*photos.MediaItem{
		item("IMG_1001.HEIC", "2026-11-27T10:00:00Z"),
		item("IMG_1001.HEIC", "2026-11-27T10:00:00Z"),
	}
	selected := []*photos.MediaItem{
		item("IMG_1001.HEIC", "2026-11-27T10:00:00Z"),
	}
	missing, present, albumOnly := Diff(album, selected)
	if len(missing) != 0 {
		t.Errorf("expected 0 missing, got %v", filenames(missing))
	}
	if len(present) != 1 {
		t.Errorf("expected 1 present, got %d", len(present))
	}
	if len(albumOnly) != 1 {
		t.Errorf("expected 1 albumOnly, got %v", filenames(albumOnly))
	}
}

func TestDiffDuplicatesAreMultiset(t *testing.T) {
	// The album holds one copy of a key and the selection holds two:
	// one is present, one is missing.
	album := []*photos.MediaItem{item("IMG_1001.HEIC", "2026-11-27T10:00:00Z")}
	selected := []*photos.MediaItem{
		item("IMG_1001.HEIC", "2026-11-27T10:00:00Z"),
		item("IMG_1001.HEIC", "2026-11-27T10:00:00Z"),
	}
	missing, present, albumOnly := Diff(album, selected)
	if len(missing) != 1 || len(present) != 1 {
		t.Errorf("expected 1 missing and 1 present, got %d missing and %d present", len(missing), len(present))
	}
	if len(albumOnly) != 0 {
		t.Errorf("expected 0 albumOnly, got %v", filenames(albumOnly))
	}
}

func TestDiffEmptyAlbumMeansAllMissing(t *testing.T) {
	selected := []*photos.MediaItem{
		item("IMG_1001.HEIC", "2026-11-27T10:00:00Z"),
		item("IMG_1002.HEIC", "2026-11-27T10:05:00Z"),
	}
	missing, present, albumOnly := Diff(nil, selected)
	if len(missing) != 2 || len(present) != 0 {
		t.Errorf("empty album: expected 2 missing, 0 present, got %d and %d", len(missing), len(present))
	}
	if len(albumOnly) != 0 {
		t.Errorf("empty album: expected 0 albumOnly, got %v", filenames(albumOnly))
	}
}

func TestDiffEmptySelectionMeansNoneMissing(t *testing.T) {
	album := []*photos.MediaItem{item("IMG_1001.HEIC", "2026-11-27T10:00:00Z")}
	missing, present, albumOnly := Diff(album, nil)
	if len(missing) != 0 || len(present) != 0 {
		t.Errorf("empty selection: expected 0 and 0, got %d and %d", len(missing), len(present))
	}
	if len(albumOnly) != 1 || albumOnly[0].Filename != "IMG_1001.HEIC" {
		t.Errorf("empty selection: the album photo should be albumOnly, got %v", filenames(albumOnly))
	}
}

func TestDiffKeyWithoutCreationTime(t *testing.T) {
	album := []*photos.MediaItem{item("IMG_1001.HEIC", "")}
	selected := []*photos.MediaItem{item("IMG_1001.HEIC", "")}
	missing, _, _ := Diff(album, selected)
	if len(missing) != 0 {
		t.Errorf("items with no creation time should still match on filename, got missing %v", filenames(missing))
	}
}

func TestMergeItems(t *testing.T) {
	existing := []*photos.MediaItem{
		item("IMG_1001.HEIC", "2026-11-27T10:00:00Z"),
		item("IMG_1002.HEIC", "2026-11-27T10:05:00Z"),
	}
	newItems := []*photos.MediaItem{
		item("IMG_1002.HEIC", "2026-11-27T10:05:00Z"), // already picked: skipped
		item("IMG_1003.HEIC", "2026-11-27T11:00:00Z"),
	}
	merged := MergeItems(existing, newItems)
	if got := filenames(merged); len(got) != 3 ||
		got[0] != "IMG_1001.HEIC" || got[1] != "IMG_1002.HEIC" || got[2] != "IMG_1003.HEIC" {
		t.Errorf("merge should keep order and drop the duplicate, got %v", got)
	}
}

func TestMergeItemsSameFilenameDifferentTimeIsNew(t *testing.T) {
	existing := []*photos.MediaItem{item("IMG_1001.HEIC", "2026-11-27T10:00:00Z")}
	newItems := []*photos.MediaItem{item("IMG_1001.HEIC", "2026-11-27T15:30:00Z")}
	if merged := MergeItems(existing, newItems); len(merged) != 2 {
		t.Errorf("same filename, different time is a different photo: expected 2, got %d", len(merged))
	}
}

func TestApplyExclusion(t *testing.T) {
	items := []*photos.MediaItem{
		item("IMG_1001.HEIC", "2026-11-27T10:00:00Z"),
		item("IMG_1002.HEIC", "2026-11-28T10:00:00Z"),
		item("IMG_1003.HEIC", "2026-11-29T10:00:00Z"),
		item("IMG_1004.HEIC", ""),
	}
	kept := ApplyExclusion(items, "2026-11-28", "2026-11-28")
	if got := filenames(kept); len(got) != 3 ||
		got[0] != "IMG_1001.HEIC" || got[1] != "IMG_1003.HEIC" || got[2] != "IMG_1004.HEIC" {
		t.Errorf("only 11-28 should be excluded, got %v", got)
	}
	// Open-ended: from only.
	if kept := ApplyExclusion(items, "2026-11-29", ""); len(kept) != 3 {
		t.Errorf("from-only exclusion should keep 3, got %d", len(kept))
	}
	// No range: unchanged.
	if kept := ApplyExclusion(items, "", ""); len(kept) != 4 {
		t.Errorf("no range should keep all 4, got %d", len(kept))
	}
}

func filenames(items []*photos.MediaItem) []string {
	var out []string
	for _, item := range items {
		out = append(out, item.Filename)
	}
	return out
}
