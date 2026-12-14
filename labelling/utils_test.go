package labelling

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/jastribl/photosync/matching"
	"github.com/jastribl/photosync/metadata"
	"github.com/jastribl/photosync/photos"
)

func TestGetTopLevelFolderInfo(t *testing.T) {
	root := t.TempDir()
	for _, relPath := range []string{
		"Trip A/IMG_001.jpg",
		"Trip A/IMG_002.jpg",
		"Trip B/IMG_003.jpg",
	} {
		fullPath := filepath.Join(root, relPath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	mediaItems := []*photos.MediaItem{
		{ID: "1", Filename: "IMG_001.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2021-01-02T10:00:00Z"}},
		{ID: "2", Filename: "IMG_002.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2021-01-03T10:00:00Z"}},
		{ID: "3", Filename: "IMG_003.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2021-01-01T10:00:00Z"}},
		{ID: "9", Filename: "IMG_999.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2020-12-31T10:00:00Z"}},
	}

	// The client argument is unused by GetTopLevelFolderInfo.
	folders := GetTopLevelFolderInfo(root+"/", nil, mediaItems)
	if len(folders) != 2 {
		t.Fatalf("GetTopLevelFolderInfo() returned %d folders, want 2", len(folders))
	}

	// Items are sorted newest-first, so the "last" media item of a
	// folder is its oldest item in the album order.
	if folders[0].NumMediaItems != 2 || folders[0].LastMediaItem == nil || folders[0].LastMediaItem.Filename != "IMG_001.jpg" {
		t.Errorf("Trip A folder = %+v, want 2 items with last IMG_001.jpg", folders[0])
	}
	// MediaItems is the folder's picked photos oldest first.
	if len(folders[0].MediaItems) != 2 || folders[0].MediaItems[0].Filename != "IMG_001.jpg" || folders[0].MediaItems[1].Filename != "IMG_002.jpg" {
		t.Errorf("Trip A MediaItems = %+v, want [IMG_001.jpg IMG_002.jpg] oldest first", folders[0].MediaItems)
	}
	if folders[1].NumMediaItems != 1 || folders[1].LastMediaItem == nil || folders[1].LastMediaItem.Filename != "IMG_003.jpg" {
		t.Errorf("Trip B folder = %+v, want 1 item with last IMG_003.jpg", folders[1])
	}
}

func TestGetTopLevelFolderInfoIncludesAllFolders(t *testing.T) {
	root := t.TempDir()
	for _, relPath := range []string{
		"Trip A/IMG_001.jpg",
		"Pictures from John/IMG_002.jpg",
	} {
		fullPath := filepath.Join(root, relPath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "Empty"), 0755); err != nil {
		t.Fatal(err)
	}

	mediaItems := []*photos.MediaItem{
		{ID: "1", Filename: "IMG_001.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2021-01-02T10:00:00Z"}},
		{ID: "2", Filename: "IMG_002.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2021-01-03T10:00:00Z"}},
	}

	// Folders come back in directory order: Empty, Pictures from John,
	// then Trip A. No folders are ignored anymore (the old deny/allow
	// rules are gone), so "Pictures from John" is included like any
	// other folder.
	folders := GetTopLevelFolderInfo(root+"/", nil, mediaItems)
	if len(folders) != 3 {
		t.Fatalf("GetTopLevelFolderInfo() returned %d folders, want 3", len(folders))
	}
	if folders[0].NumMediaItems != 0 || folders[0].LastMediaItem != nil {
		t.Errorf("Empty folder = %+v, want 0 items and no last media item", folders[0])
	}
	if folders[1].NumMediaItems != 1 || folders[1].LastMediaItem == nil || folders[1].LastMediaItem.Filename != "IMG_002.jpg" {
		t.Errorf("Pictures from John folder = %+v, want 1 item with last IMG_002.jpg", folders[1])
	}
	if folders[2].NumMediaItems != 1 {
		t.Errorf("Trip A NumMediaItems = %d, want 1", folders[2].NumMediaItems)
	}
}

func TestFolderInfosForDirsSubset(t *testing.T) {
	root := t.TempDir()
	for _, relPath := range []string{
		"2026-11-20/IMG_001.jpg",
		"2026-11-21/IMG_002.jpg",
		"2026-11-22/IMG_003.jpg",
	} {
		fullPath := filepath.Join(root, relPath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	mediaItems := []*photos.MediaItem{
		{ID: "1", Filename: "IMG_001.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-20T10:00:00Z"}},
		{ID: "2", Filename: "IMG_002.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-21T10:00:00Z"}},
	}
	// Only the first two folders are asked for: the third comes back
	// only when it is in the list, so the web UI can build folder
	// info for its date folders without re-reading the root.
	dirs := []string{filepath.Join(root, "2026-11-20") + "/", filepath.Join(root, "2026-11-21") + "/"}
	folders := FolderInfosForDirs(dirs, mediaItems)
	if len(folders) != 2 {
		t.Fatalf("FolderInfosForDirs returned %d folders, want 2", len(folders))
	}
	if folders[0].NumMediaItems != 1 || folders[1].NumMediaItems != 1 {
		t.Errorf("each folder should hold its one picked photo, got %+v", folders)
	}
	// A folder with no picked photos still comes back, with zero
	// items — BuildLabelPlan skips its label, and the plan preview
	// can say so.
	folders = FolderInfosForDirs([]string{filepath.Join(root, "2026-11-22") + "/"}, mediaItems)
	if len(folders) != 1 || folders[0].NumMediaItems != 0 {
		t.Errorf("a folder with no picked photos should come back empty, got %+v", folders)
	}
}

// Duplicate-filename matching (match.go). stubExtract replaces
// metadata.Extract with per-path canned metadata and counts calls,
// so tests can also prove unique names never read EXIF.
func stubExtract(t *testing.T, byPath map[string]metadata.Metadata) *int {
	t.Helper()
	calls := 0
	orig := matching.ExtractMetadata
	matching.ExtractMetadata = func(filePath, filename string) metadata.Metadata {
		calls++
		return byPath[filePath]
	}
	t.Cleanup(func() { matching.ExtractMetadata = orig })
	return &calls
}

func makeFolders(t *testing.T, relPaths ...string) (string, []string) {
	t.Helper()
	root := t.TempDir()
	seen := map[string]bool{}
	var dirs []string
	for _, relPath := range relPaths {
		fullPath := filepath.Join(root, relPath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Dir(fullPath) + "/"
		if !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	sort.Strings(dirs)
	return root, dirs
}

func exifAt(t *testing.T, rfc3339 string) metadata.Metadata {
	t.Helper()
	dt, err := time.Parse(time.RFC3339, rfc3339)
	if err != nil {
		t.Fatal(err)
	}
	// A non-UTC location stands for an EXIF offset being present.
	return metadata.Metadata{DateTime: dt, HasDateTime: true}
}

func picked(id, filename, creationTime string) *photos.MediaItem {
	return &photos.MediaItem{ID: id, Filename: filename, MediaMetadata: photos.MediaMetadata{CreationTime: creationTime}}
}

// The reported bug: IMG_0267.HEIC in both February and July
// folders, both copies in the album. Each folder must claim only
// its own copy, so the February label anchors after the July copy.
func TestDuplicateFilenameFebJuly(t *testing.T) {
	root, dirs := makeFolders(t,
		"2026-02-01/IMG_0267.HEIC",
		"2026-02-01/IMG_0001.HEIC",
		"2026-07-13/IMG_0267.HEIC",
		"2026-07-13/IMG_9000.HEIC",
	)
	stubExtract(t, map[string]metadata.Metadata{
		filepath.Join(root, "2026-02-01/IMG_0267.HEIC"): exifAt(t, "2026-02-01T10:00:00-08:00"),
		filepath.Join(root, "2026-07-13/IMG_0267.HEIC"): exifAt(t, "2026-07-13T10:00:00-07:00"),
	})
	items := []*photos.MediaItem{
		picked("feb-copy", "IMG_0267.HEIC", "2026-02-01T18:00:00Z"),
		picked("feb-unique", "IMG_0001.HEIC", "2026-02-01T19:00:00Z"),
		picked("jul-copy", "IMG_0267.HEIC", "2026-07-13T17:00:00Z"),
		picked("jul-unique", "IMG_9000.HEIC", "2026-07-13T18:00:00Z"),
	}
	folders := FolderInfosForDirs(dirs, items)
	if folders[0].NumMediaItems != 2 || folders[1].NumMediaItems != 2 {
		t.Fatalf("counts = %d/%d, want 2/2 (not inflated by duplicates)", folders[0].NumMediaItems, folders[1].NumMediaItems)
	}
	ids := func(f *FolderInfo) []string {
		var out []string
		for _, item := range f.MediaItems {
			out = append(out, item.ID)
		}
		return out
	}
	if got := ids(folders[0]); len(got) != 2 || got[0] != "feb-copy" || got[1] != "feb-unique" {
		t.Errorf("February items = %v, want [feb-copy feb-unique] oldest first", got)
	}
	if got := ids(folders[1]); len(got) != 2 || got[0] != "jul-copy" || got[1] != "jul-unique" {
		t.Errorf("July items = %v, want [jul-copy jul-unique] oldest first", got)
	}
	if folders[0].AmbiguousDuplicates != 0 || folders[1].AmbiguousDuplicates != 0 {
		t.Errorf("ambiguous = %d/%d, want 0/0", folders[0].AmbiguousDuplicates, folders[1].AmbiguousDuplicates)
	}
	plan := BuildLabelPlan(folders, root+"/")
	if len(plan) != 2 || len(plan[0].Anchors) == 0 || plan[0].Anchors[0].ID != "jul-copy" {
		t.Errorf("February label should anchor after the July copy, plan = %+v", plan)
	}
}

// Duplicate local files, only one copy in the album: the matching
// folder claims it; the other folder does not appear present and
// reports the unmatched duplicate.
func TestDuplicateLocalOnlyOneCopyInAlbum(t *testing.T) {
	root, dirs := makeFolders(t,
		"2026-02-01/IMG_0267.HEIC",
		"2026-07-13/IMG_0267.HEIC",
	)
	stubExtract(t, map[string]metadata.Metadata{
		filepath.Join(root, "2026-02-01/IMG_0267.HEIC"): exifAt(t, "2026-02-01T10:00:00-08:00"),
		filepath.Join(root, "2026-07-13/IMG_0267.HEIC"): exifAt(t, "2026-07-13T10:00:00-07:00"),
	})
	folders := FolderInfosForDirs(dirs, []*photos.MediaItem{
		picked("jul-copy", "IMG_0267.HEIC", "2026-07-13T17:00:00Z"),
	})
	if folders[0].NumMediaItems != 0 {
		t.Errorf("February count = %d, want 0 (only the July copy is in the album)", folders[0].NumMediaItems)
	}
	if folders[0].AmbiguousDuplicates != 1 {
		t.Errorf("February ambiguous = %d, want 1 reported", folders[0].AmbiguousDuplicates)
	}
	if folders[1].NumMediaItems != 1 || folders[1].MediaItems[0].ID != "jul-copy" || folders[1].AmbiguousDuplicates != 0 {
		t.Errorf("July = %+v, want the July copy matched, nothing ambiguous", folders[1])
	}
}

// One local file, two picked copies: the time-matching copy is
// claimed; the extra copy counts for no folder and is reported.
func TestDuplicatePickedOnly(t *testing.T) {
	root, dirs := makeFolders(t, "2026-02-01/IMG_0267.HEIC")
	stubExtract(t, map[string]metadata.Metadata{
		filepath.Join(root, "2026-02-01/IMG_0267.HEIC"): exifAt(t, "2026-02-01T10:00:00-08:00"),
	})
	folders := FolderInfosForDirs(dirs, []*photos.MediaItem{
		picked("feb-copy", "IMG_0267.HEIC", "2026-02-01T18:00:00Z"),
		picked("other-copy", "IMG_0267.HEIC", "2026-07-13T17:00:00Z"),
	})
	if folders[0].NumMediaItems != 1 || folders[0].MediaItems[0].ID != "feb-copy" {
		t.Errorf("folder items = %+v, want only feb-copy", folders[0].MediaItems)
	}
	if folders[0].AmbiguousDuplicates != 1 {
		t.Errorf("ambiguous = %d, want the extra copy reported", folders[0].AmbiguousDuplicates)
	}
}

// Genuinely ambiguous duplicates are not guessed: same folder date
// on both sides with no EXIF (date-only tie), and copies whose
// times were edited to match nothing.
func TestDuplicateAmbiguousLeftUnmatched(t *testing.T) {
	_, dirs := makeFolders(t,
		"2026-02-01 - A/IMG_0267.HEIC",
		"2026-02-01 - B/IMG_0267.HEIC",
	)
	stubExtract(t, nil) // no EXIF anywhere: folder-date signal only
	folders := FolderInfosForDirs(dirs, []*photos.MediaItem{
		picked("morning", "IMG_0267.HEIC", "2026-02-01T16:00:00Z"),
		picked("evening", "IMG_0267.HEIC", "2026-02-02T02:00:00Z"),
	})
	for i, f := range folders {
		if f.NumMediaItems != 0 || f.AmbiguousDuplicates != 1 {
			t.Errorf("folder %d = %d items, %d ambiguous; want 0/1 (tie not guessed)", i, f.NumMediaItems, f.AmbiguousDuplicates)
		}
	}

	root, dirs := makeFolders(t,
		"2026-02-01/IMG_0267.HEIC",
		"2026-07-13/IMG_0267.HEIC",
	)
	stubExtract(t, map[string]metadata.Metadata{
		filepath.Join(root, "2026-02-01/IMG_0267.HEIC"): exifAt(t, "2026-02-01T10:00:00-08:00"),
		filepath.Join(root, "2026-07-13/IMG_0267.HEIC"): exifAt(t, "2026-07-13T10:00:00-07:00"),
	})
	folders = FolderInfosForDirs(dirs, []*photos.MediaItem{
		picked("edited-1", "IMG_0267.HEIC", "2025-01-01T00:00:00Z"),
		picked("edited-2", "IMG_0267.HEIC", "2025-06-01T00:00:00Z"),
	})
	for i, f := range folders {
		if f.NumMediaItems != 0 || f.AmbiguousDuplicates != 1 {
			t.Errorf("edited folder %d = %d items, %d ambiguous; want 0/1 (edited times match nothing)", i, f.NumMediaItems, f.AmbiguousDuplicates)
		}
	}
}

// A unique name matches with no time check and no EXIF read: an
// edited-in-Google time, or a file with no EXIF, keeps working.
func TestUniqueNameMatchesWithoutTimeCheck(t *testing.T) {
	_, dirs := makeFolders(t, "2026-02-01/IMG_0001.HEIC")
	calls := stubExtract(t, nil)
	folders := FolderInfosForDirs(dirs, []*photos.MediaItem{
		picked("edited", "IMG_0001.HEIC", "2020-01-01T00:00:00Z"),
	})
	if folders[0].NumMediaItems != 1 || folders[0].AmbiguousDuplicates != 0 {
		t.Errorf("unique edited-time photo = %+v, want matched", folders[0])
	}
	if *calls != 0 {
		t.Errorf("EXIF read %d times for a unique name, want 0", *calls)
	}
}

// No EXIF offset: the GPS timezone interprets the EXIF wall clock.
func TestDuplicateGPSTimezone(t *testing.T) {
	root, dirs := makeFolders(t,
		"2026-02-01/IMG_0267.HEIC",
		"2026-07-13/IMG_0267.HEIC",
	)
	// Wall clock 10:00 in Tokyo (UTC+9) is 01:00Z; no offset, so
	// Extract reports the wall clock in UTC location.
	tokyo := metadata.Metadata{
		DateTime:    time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC),
		HasDateTime: true,
		Lat:         35.68, Long: 139.69, HasGPS: true,
	}
	stubExtract(t, map[string]metadata.Metadata{
		filepath.Join(root, "2026-02-01/IMG_0267.HEIC"): tokyo,
		filepath.Join(root, "2026-07-13/IMG_0267.HEIC"): exifAt(t, "2026-07-13T10:00:00+09:00"),
	})
	folders := FolderInfosForDirs(dirs, []*photos.MediaItem{
		picked("tokyo-copy", "IMG_0267.HEIC", "2026-02-01T01:00:00Z"),
		picked("jul-copy", "IMG_0267.HEIC", "2026-07-13T01:00:00Z"),
	})
	if folders[0].NumMediaItems != 1 || folders[0].MediaItems[0].ID != "tokyo-copy" {
		t.Errorf("February items = %+v, want tokyo-copy via GPS timezone", folders[0].MediaItems)
	}
	if folders[1].NumMediaItems != 1 || folders[1].MediaItems[0].ID != "jul-copy" {
		t.Errorf("July items = %+v, want jul-copy", folders[1].MediaItems)
	}
}

// No EXIF at all: the folder date separates distant duplicates.
func TestDuplicateFolderDateFallback(t *testing.T) {
	_, dirs := makeFolders(t,
		"2026-02-01/IMG_0267.HEIC",
		"2026-07-13/IMG_0267.HEIC",
	)
	stubExtract(t, nil)
	folders := FolderInfosForDirs(dirs, []*photos.MediaItem{
		picked("feb-copy", "IMG_0267.HEIC", "2026-02-01T18:00:00Z"),
		picked("jul-copy", "IMG_0267.HEIC", "2026-07-13T17:00:00Z"),
	})
	if folders[0].NumMediaItems != 1 || folders[0].MediaItems[0].ID != "feb-copy" {
		t.Errorf("February items = %+v, want feb-copy by folder date", folders[0].MediaItems)
	}
	if folders[1].NumMediaItems != 1 || folders[1].MediaItems[0].ID != "jul-copy" {
		t.Errorf("July items = %+v, want jul-copy by folder date", folders[1].MediaItems)
	}
}
