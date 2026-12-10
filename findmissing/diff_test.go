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
	missing, present := Diff(album, selected)
	if len(missing) != 1 || missing[0].Filename != "IMG_1003.HEIC" {
		t.Errorf("missing should be IMG_1003, got %v", filenames(missing))
	}
	if len(present) != 1 || present[0].Filename != "IMG_1001.HEIC" {
		t.Errorf("present should be IMG_1001, got %v", filenames(present))
	}
}

func TestDiffCaseInsensitiveFilenames(t *testing.T) {
	album := []*photos.MediaItem{item("img_1001.heic", "2026-11-27T10:00:00Z")}
	selected := []*photos.MediaItem{item("IMG_1001.HEIC", "2026-11-27T10:00:00Z")}
	missing, present := Diff(album, selected)
	if len(missing) != 0 {
		t.Errorf("same photo under a different case should be present, got missing %v", filenames(missing))
	}
	if len(present) != 1 {
		t.Errorf("expected 1 present, got %d", len(present))
	}
}

func TestDiffSameFilenameDifferentTimeIsMissing(t *testing.T) {
	// His IMG_1001 and hers IMG_1001, taken at different times: the
	// creation time tells them apart.
	album := []*photos.MediaItem{item("IMG_1001.HEIC", "2026-11-27T10:00:00Z")}
	selected := []*photos.MediaItem{item("IMG_1001.HEIC", "2026-11-27T15:30:00Z")}
	missing, present := Diff(album, selected)
	if len(missing) != 1 {
		t.Errorf("same filename, different time should be missing, got present %v", filenames(present))
	}
	if len(present) != 0 {
		t.Errorf("expected 0 present, got %d", len(present))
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
	missing, present := Diff(album, selected)
	if len(missing) != 1 || len(present) != 1 {
		t.Errorf("expected 1 missing and 1 present, got %d missing and %d present", len(missing), len(present))
	}
}

func TestDiffEmptyAlbumMeansAllMissing(t *testing.T) {
	selected := []*photos.MediaItem{
		item("IMG_1001.HEIC", "2026-11-27T10:00:00Z"),
		item("IMG_1002.HEIC", "2026-11-27T10:05:00Z"),
	}
	missing, present := Diff(nil, selected)
	if len(missing) != 2 || len(present) != 0 {
		t.Errorf("empty album: expected 2 missing, 0 present, got %d and %d", len(missing), len(present))
	}
}

func TestDiffEmptySelectionMeansNoneMissing(t *testing.T) {
	album := []*photos.MediaItem{item("IMG_1001.HEIC", "2026-11-27T10:00:00Z")}
	missing, present := Diff(album, nil)
	if len(missing) != 0 || len(present) != 0 {
		t.Errorf("empty selection: expected 0 and 0, got %d and %d", len(missing), len(present))
	}
}

func TestDiffKeyWithoutCreationTime(t *testing.T) {
	album := []*photos.MediaItem{item("IMG_1001.HEIC", "")}
	selected := []*photos.MediaItem{item("IMG_1001.HEIC", "")}
	missing, _ := Diff(album, selected)
	if len(missing) != 0 {
		t.Errorf("items with no creation time should still match on filename, got missing %v", filenames(missing))
	}
}

func filenames(items []*photos.MediaItem) []string {
	var out []string
	for _, item := range items {
		out = append(out, item.Filename)
	}
	return out
}
