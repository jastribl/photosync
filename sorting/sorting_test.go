package sorting

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jastribl/photosync/matching"
	"github.com/jastribl/photosync/metadata"
	"github.com/jastribl/photosync/photos"
)

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0666); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// stubMetadata replaces extractMetadata for one test.
func stubMetadata(t *testing.T, byName map[string]metadata.Metadata) {
	t.Helper()
	prev := extractMetadata
	extractMetadata = func(_, filename string) metadata.Metadata {
		return byName[filename]
	}
	prevMatching := matching.ExtractMetadata
	matching.ExtractMetadata = extractMetadata
	t.Cleanup(func() {
		extractMetadata = prev
		matching.ExtractMetadata = prevMatching
	})
}

func TestIsMediaFile(t *testing.T) {
	for _, name := range []string{"IMG_1.JPG", "a.heic", "b.mov", "c.mp4", "d.png", "e.dng"} {
		if !IsMediaFile(name) {
			t.Errorf("IsMediaFile(%q) = false, want true", name)
		}
	}
	for _, name := range []string{".DS_Store", ".hidden.jpg", "notes.txt", "IMG_1.AAE", "noext"} {
		if IsMediaFile(name) {
			t.Errorf("IsMediaFile(%q) = true, want false", name)
		}
	}
}

func TestUnsortedFilesTopLevelOnly(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "b.jpg"), "x")
	writeFile(t, filepath.Join(root, "a.heic"), "x")
	writeFile(t, filepath.Join(root, ".DS_Store"), "x")
	writeFile(t, filepath.Join(root, "notes.txt"), "x")
	writeFile(t, filepath.Join(root, "2026-11-20", "c.jpg"), "x")
	writeFile(t, filepath.Join(root, "2026-11-01 - Souvla, Dim Sum King", "d.jpg"), "x")

	got, err := UnsortedFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "a.heic,b.jpg" {
		t.Errorf("UnsortedFiles = %v, want [a.heic b.jpg]", got)
	}
}

func TestByDatesMovesDatedAndLeavesUndated(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "dated.jpg"), "photo")
	writeFile(t, filepath.Join(root, "undated.jpg"), "photo")
	stubMetadata(t, map[string]metadata.Metadata{
		"dated.jpg": {HasDateTime: true, DateTime: time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)},
	})

	results := ByDates(root, []string{"dated.jpg", "undated.jpg"})
	if len(results) != 2 {
		t.Fatalf("results = %+v", results)
	}
	if !results[0].Moved || results[0].Folder != "2026-11-20" {
		t.Errorf("dated result = %+v, want moved into 2026-11-20", results[0])
	}
	if !exists(filepath.Join(root, "2026-11-20", "dated.jpg")) {
		t.Error("dated.jpg not in its date folder")
	}
	if results[1].Moved || results[1].Reason != "no readable date" {
		t.Errorf("undated result = %+v, want left with no-date reason", results[1])
	}
	if !exists(filepath.Join(root, "undated.jpg")) {
		t.Error("undated.jpg should stay at the top level")
	}
}

func TestByDatesNeverOverwrites(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.jpg"), "new")
	writeFile(t, filepath.Join(root, "2026-11-20", "a.jpg"), "existing")
	stubMetadata(t, map[string]metadata.Metadata{
		"a.jpg": {HasDateTime: true, DateTime: time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)},
	})

	results := ByDates(root, []string{"a.jpg"})
	if results[0].Moved || !strings.Contains(results[0].Reason, "already exists") {
		t.Errorf("result = %+v, want collision reason", results[0])
	}
	data, err := os.ReadFile(filepath.Join(root, "2026-11-20", "a.jpg"))
	if err != nil || string(data) != "existing" {
		t.Errorf("existing file = %q, %v; want untouched", data, err)
	}
	if !exists(filepath.Join(root, "a.jpg")) {
		t.Error("colliding file should stay unsorted")
	}
}

func TestByDatesPrefersNamedFolder(t *testing.T) {
	root := t.TempDir()
	named := "2026-11-01 - Souvla, Dim Sum King"
	writeFile(t, filepath.Join(root, named, "already.jpg"), "photo")
	writeFile(t, filepath.Join(root, "loose.jpg"), "photo")
	stubMetadata(t, map[string]metadata.Metadata{
		"loose.jpg": {HasDateTime: true, DateTime: time.Date(2026, 11, 1, 15, 0, 0, 0, time.UTC)},
	})

	results := ByDates(root, []string{"loose.jpg"})
	if !results[0].Moved || results[0].Folder != named {
		t.Errorf("result = %+v, want moved into %q", results[0], named)
	}
	if !exists(filepath.Join(root, named, "loose.jpg")) {
		t.Error("loose.jpg not in the named folder")
	}
	if exists(filepath.Join(root, "2026-11-01")) {
		t.Error("bare date folder should not be created beside the named one")
	}
}

func TestByDatesNamedFolderWinsOverBare(t *testing.T) {
	root := t.TempDir()
	named := "2026-11-01 - Souvla, Dim Sum King"
	writeFile(t, filepath.Join(root, "2026-11-01", "bare.jpg"), "photo")
	writeFile(t, filepath.Join(root, named, "already.jpg"), "photo")
	writeFile(t, filepath.Join(root, "loose.jpg"), "photo")
	stubMetadata(t, map[string]metadata.Metadata{
		"loose.jpg": {HasDateTime: true, DateTime: time.Date(2026, 11, 1, 15, 0, 0, 0, time.UTC)},
	})

	results := ByDates(root, []string{"loose.jpg"})
	if !results[0].Moved || results[0].Folder != named {
		t.Errorf("result = %+v, want moved into %q", results[0], named)
	}
	// Existing contents are not merged or moved.
	if !exists(filepath.Join(root, "2026-11-01", "bare.jpg")) {
		t.Error("bare folder contents should be left alone")
	}
}

func TestByDatesBareFolderOnlyUnchanged(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "2026-11-20", "already.jpg"), "photo")
	writeFile(t, filepath.Join(root, "loose.jpg"), "photo")
	stubMetadata(t, map[string]metadata.Metadata{
		"loose.jpg": {HasDateTime: true, DateTime: time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)},
	})

	results := ByDates(root, []string{"loose.jpg"})
	if !results[0].Moved || results[0].Folder != "2026-11-20" {
		t.Errorf("result = %+v, want moved into 2026-11-20", results[0])
	}
	if !exists(filepath.Join(root, "2026-11-20", "loose.jpg")) {
		t.Error("loose.jpg not in the bare date folder")
	}
}

func TestByDatesMultipleNamedFoldersLeftUnsorted(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "2026-11-01 - Souvla", "a.jpg"), "photo")
	writeFile(t, filepath.Join(root, "2026-11-01 - Dim Sum King", "b.jpg"), "photo")
	writeFile(t, filepath.Join(root, "loose.jpg"), "photo")
	stubMetadata(t, map[string]metadata.Metadata{
		"loose.jpg": {HasDateTime: true, DateTime: time.Date(2026, 11, 1, 15, 0, 0, 0, time.UTC)},
	})

	results := ByDates(root, []string{"loose.jpg"})
	if results[0].Moved || !strings.Contains(results[0].Reason, "multiple named folders for 2026-11-01") {
		t.Errorf("result = %+v, want multiple-named-folders reason", results[0])
	}
	if !exists(filepath.Join(root, "loose.jpg")) {
		t.Error("loose.jpg should stay unsorted for manual handling")
	}
	if exists(filepath.Join(root, "2026-11-01")) {
		t.Error("bare date folder should not be created when the target is ambiguous")
	}
}

func TestByDatesCollisionInNamedFolder(t *testing.T) {
	root := t.TempDir()
	named := "2026-11-01 - Souvla, Dim Sum King"
	writeFile(t, filepath.Join(root, named, "a.jpg"), "existing")
	writeFile(t, filepath.Join(root, "a.jpg"), "new")
	stubMetadata(t, map[string]metadata.Metadata{
		"a.jpg": {HasDateTime: true, DateTime: time.Date(2026, 11, 1, 15, 0, 0, 0, time.UTC)},
	})

	results := ByDates(root, []string{"a.jpg"})
	if results[0].Moved || !strings.Contains(results[0].Reason, "already exists in "+named) {
		t.Errorf("result = %+v, want collision reason naming the named folder", results[0])
	}
	data, err := os.ReadFile(filepath.Join(root, named, "a.jpg"))
	if err != nil || string(data) != "existing" {
		t.Errorf("existing file = %q, %v; want untouched", data, err)
	}
	if !exists(filepath.Join(root, "a.jpg")) {
		t.Error("colliding file should stay unsorted")
	}
}

func item(filename, creationTime string) *photos.MediaItem {
	return &photos.MediaItem{
		Filename:      filename,
		MediaMetadata: photos.MediaMetadata{CreationTime: creationTime},
	}
}

func TestWithPickerMatchesAndReasons(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"match.jpg", "nomatch.jpg", "dupe.jpg"} {
		writeFile(t, filepath.Join(root, name), "photo")
	}
	stubMetadata(t, map[string]metadata.Metadata{}) // no GPS, no EXIF: UTC-date fallback
	items := []*photos.MediaItem{
		item("MATCH.jpg", "2026-11-20T15:04:05Z"), // filename match is case-insensitive
		item("dupe.jpg", "2026-11-20T15:04:05Z"),
		item("dupe.jpg", "2026-11-21T15:04:05Z"),
	}

	results := WithPicker(root, []string{"match.jpg", "nomatch.jpg", "dupe.jpg"}, items, nil)
	if !results[0].Moved || results[0].Folder != "2026-11-20" {
		t.Errorf("match result = %+v, want moved into 2026-11-20", results[0])
	}
	if results[1].Moved || results[1].Reason != "no match in the pick" {
		t.Errorf("nomatch result = %+v", results[1])
	}
	if results[2].Moved || results[2].Reason != "ambiguous duplicate matches in the pick" {
		t.Errorf("dupe result = %+v", results[2])
	}
	if !exists(filepath.Join(root, "nomatch.jpg")) || !exists(filepath.Join(root, "dupe.jpg")) {
		t.Error("unmatched files should stay at the top level")
	}
}

func TestWithPickerGPSTimezoneDate(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "sf.jpg"), "photo")
	// San Francisco GPS; 2026-11-20T05:00Z is still Nov 19 there.
	stubMetadata(t, map[string]metadata.Metadata{
		"sf.jpg": {HasGPS: true, Lat: 37.7749, Long: -122.4194},
	})
	items := []*photos.MediaItem{item("sf.jpg", "2026-11-20T05:00:00Z")}

	results := WithPicker(root, []string{"sf.jpg"}, items, nil)
	if !results[0].Moved || results[0].Folder != "2026-11-19" {
		t.Errorf("result = %+v, want moved into 2026-11-19 (local date)", results[0])
	}
}

func TestWithPickerEXIFFallbackAndNoDate(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "exif.jpg"), "photo")
	writeFile(t, filepath.Join(root, "nodate.jpg"), "photo")
	stubMetadata(t, map[string]metadata.Metadata{
		"exif.jpg": {HasDateTime: true, DateTime: time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)},
	})
	items := []*photos.MediaItem{item("exif.jpg", ""), item("nodate.jpg", "")}

	results := WithPicker(root, []string{"exif.jpg", "nodate.jpg"}, items, nil)
	if !results[0].Moved || results[0].Folder != "2026-11-18" {
		t.Errorf("exif result = %+v, want moved into 2026-11-18", results[0])
	}
	if results[1].Moved || results[1].Reason != "no readable date" {
		t.Errorf("nodate result = %+v, want no-date reason", results[1])
	}
}

func TestWithPickerPrefersNamedFolder(t *testing.T) {
	root := t.TempDir()
	named := "2026-11-01 - Souvla, Dim Sum King"
	writeFile(t, filepath.Join(root, named, "already.jpg"), "photo")
	writeFile(t, filepath.Join(root, "loose.jpg"), "photo")
	stubMetadata(t, map[string]metadata.Metadata{}) // no GPS, no EXIF: UTC-date fallback
	items := []*photos.MediaItem{item("loose.jpg", "2026-11-01T15:04:05Z")}

	results := WithPicker(root, []string{"loose.jpg"}, items, nil)
	if !results[0].Moved || results[0].Folder != named {
		t.Errorf("result = %+v, want moved into %q", results[0], named)
	}
	if !exists(filepath.Join(root, named, "loose.jpg")) {
		t.Error("loose.jpg not in the named folder")
	}
	if exists(filepath.Join(root, "2026-11-01")) {
		t.Error("bare date folder should not be created beside the named one")
	}
}

func TestOneFailureDoesNotAbortRest(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "good.jpg"), "photo")
	// "gone.jpg" is a candidate but not on disk: its move fails, and
	// the file after it still sorts.
	writeFile(t, filepath.Join(root, "also-good.jpg"), "photo")
	stubMetadata(t, map[string]metadata.Metadata{
		"gone.jpg":      {HasDateTime: true, DateTime: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)},
		"good.jpg":      {HasDateTime: true, DateTime: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)},
		"also-good.jpg": {HasDateTime: true, DateTime: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)},
	})

	results := ByDates(root, []string{"gone.jpg", "good.jpg", "also-good.jpg"})
	if results[0].Moved || results[0].Reason == "" {
		t.Errorf("gone result = %+v, want failure reason", results[0])
	}
	if !results[1].Moved || !results[2].Moved {
		t.Errorf("later results = %+v, want both moved", results[1:])
	}
}

func TestByDatesMovesAAESidecarCaseInsensitively(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "IMG_1.HEIC"), "photo")
	writeFile(t, filepath.Join(root, "img_1.aae"), "sidecar")
	writeFile(t, filepath.Join(root, "ORPHAN.AAE"), "orphan")
	stubMetadata(t, map[string]metadata.Metadata{
		"IMG_1.HEIC": {HasDateTime: true, DateTime: time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)},
	})

	results := ByDates(root, []string{"IMG_1.HEIC"})
	if !results[0].Moved || strings.Join(results[0].Sidecars, ",") != "img_1.aae" {
		t.Errorf("result = %+v, want photo moved with img_1.aae", results[0])
	}
	if !exists(filepath.Join(root, "2026-11-20", "img_1.aae")) {
		t.Error("sidecar should move into the date folder with its photo")
	}
	if !exists(filepath.Join(root, "ORPHAN.AAE")) {
		t.Error("orphan sidecar should stay put")
	}
	unsorted, err := UnsortedFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(unsorted) != 0 {
		t.Errorf("leftover .AAE files must not count as loose pictures, got %v", unsorted)
	}
}

func TestWithPickerMovesAAESidecar(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "IMG_2.JPG"), "photo")
	writeFile(t, filepath.Join(root, "IMG_2.AAE"), "sidecar")
	stubMetadata(t, map[string]metadata.Metadata{})
	items := []*photos.MediaItem{item("IMG_2.JPG", "2026-11-20T15:04:05Z")}

	results := WithPicker(root, []string{"IMG_2.JPG"}, items, nil)
	if !results[0].Moved || strings.Join(results[0].Sidecars, ",") != "IMG_2.AAE" {
		t.Errorf("result = %+v, want photo moved with IMG_2.AAE", results[0])
	}
	if !exists(filepath.Join(root, "2026-11-20", "IMG_2.AAE")) {
		t.Error("Picker sort should move the sidecar with its photo")
	}
}

func TestAAESidecarCollisionStaysAndReports(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "IMG_3.HEIC"), "photo")
	writeFile(t, filepath.Join(root, "IMG_3.AAE"), "new sidecar")
	writeFile(t, filepath.Join(root, "2026-11-20", "IMG_3.AAE"), "existing sidecar")
	stubMetadata(t, map[string]metadata.Metadata{
		"IMG_3.HEIC": {HasDateTime: true, DateTime: time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)},
	})

	results := ByDates(root, []string{"IMG_3.HEIC"})
	if !results[0].Moved {
		t.Fatalf("photo should still move: %+v", results[0])
	}
	if len(results[0].Sidecars) != 0 || !strings.Contains(results[0].SidecarReason, "IMG_3.AAE already exists in 2026-11-20") {
		t.Errorf("result = %+v, want sidecar collision reported", results[0])
	}
	if !exists(filepath.Join(root, "IMG_3.AAE")) {
		t.Error("colliding sidecar should stay in the root")
	}
	data, err := os.ReadFile(filepath.Join(root, "2026-11-20", "IMG_3.AAE"))
	if err != nil || string(data) != "existing sidecar" {
		t.Errorf("existing sidecar = %q, %v; want untouched", data, err)
	}
}

// TestWithPickerDuplicateNamesByCaptureTime: a loose file whose
// name matches two picked copies (February and July) sorts by the
// copy its EXIF capture time matches; an equidistant tie stays
// unsorted as ambiguous.
func TestWithPickerDuplicateNamesByCaptureTime(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "IMG_0267.HEIC"), "photo")
	writeFile(t, filepath.Join(root, "tie.jpg"), "photo")
	loc := time.FixedZone("", -7*3600)
	stubMetadata(t, map[string]metadata.Metadata{
		"IMG_0267.HEIC": {HasDateTime: true, DateTime: time.Date(2026, 7, 13, 10, 0, 0, 0, loc)},
		"tie.jpg":       {HasDateTime: true, DateTime: time.Date(2026, 11, 20, 12, 0, 0, 0, time.FixedZone("", 3600))},
	})
	items := []*photos.MediaItem{
		{ID: "feb", Filename: "IMG_0267.HEIC", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-02-01T18:00:00Z"}},
		{ID: "jul", Filename: "IMG_0267.HEIC", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-07-13T17:00:00Z"}},
		{ID: "t1", Filename: "tie.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-20T11:00:00Z"}},
		{ID: "t2", Filename: "tie.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-20T11:00:00Z"}},
	}
	results := WithPicker(root, []string{"IMG_0267.HEIC", "tie.jpg"}, items, nil)
	if !results[0].Moved || results[0].Folder != "2026-07-13" {
		t.Errorf("duplicate result = %+v, want moved into 2026-07-13 (July copy)", results[0])
	}
	if results[1].Moved || results[1].Reason != "ambiguous duplicate matches in the pick" {
		t.Errorf("tie result = %+v, want ambiguous, unsorted", results[1])
	}
	if !exists(filepath.Join(root, "tie.jpg")) {
		t.Error("tie.jpg should stay at the top level")
	}
}
