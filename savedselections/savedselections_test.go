package savedselections

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jastribl/photosync/photos"
)

func testItem(filename, baseURL string) *photos.MediaItem {
	return &photos.MediaItem{
		ID:       filename,
		Filename: filename,
		BaseURL:  baseURL,
		MimeType: "image/jpeg",
		MediaMetadata: photos.MediaMetadata{
			CreationTime: "2026-11-27T10:00:00Z",
		},
	}
}

func TestReadWriteRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "saved.json")
	sels := []Selection{
		{ID: "a", Name: "Album", SavedAt: time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC), SessionID: "sess-1", Items: []*photos.MediaItem{testItem("IMG_2001.HEIC", "https://example.com/1")}},
		{ID: "b", Name: "Pictures", SavedAt: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC), SessionID: "sess-2", Items: []*photos.MediaItem{testItem("IMG_2002.HEIC", "https://example.com/2")}},
	}
	if err := Write(path, sels); err != nil {
		t.Fatal(err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "Album" || got[1].Name != "Pictures" {
		t.Errorf("round trip should keep both selections, got %+v", got)
	}
	if got[0].Items[0].Filename != "IMG_2001.HEIC" {
		t.Errorf("items should survive the round trip, got %+v", got[0].Items)
	}
}

func TestReadMissingFile(t *testing.T) {
	if _, err := Read(filepath.Join(t.TempDir(), "nope.json")); !os.IsNotExist(err) {
		t.Errorf("a missing file should be a not-exist error, got %v", err)
	}
}

func TestReadCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "saved.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(path); err == nil {
		t.Error("a corrupt file should be an error, so callers can refuse to overwrite it")
	}
}

func TestMetasNewestFirst(t *testing.T) {
	sels := []Selection{
		{ID: "old", Name: "Older", Kind: KindRandom, SavedAt: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC), Items: []*photos.MediaItem{testItem("IMG_2001.HEIC", "https://example.com/1")}},
		{ID: "new", Name: "Newer", Kind: KindRandom, SavedAt: time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC), SessionExpires: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Items: []*photos.MediaItem{testItem("IMG_2002.HEIC", "https://example.com/2")}},
	}
	metas := Metas(sels)
	if len(metas) != 2 || metas[0].ID != "new" || metas[1].ID != "old" {
		t.Errorf("metas should be newest first, got %+v", metas)
	}
	if !metas[0].SessionExpired || metas[1].SessionExpired {
		t.Errorf("metas should flag only the expired session, got %+v", metas)
	}
}

func TestRefreshItems(t *testing.T) {
	stored := []*photos.MediaItem{testItem("IMG_2001.HEIC", "https://example.com/old-1"), testItem("IMG_2002.HEIC", "https://example.com/old-2")}
	fresh := []*photos.MediaItem{testItem("IMG_2002.HEIC", "https://example.com/new-2"), testItem("IMG_2003.HEIC", "https://example.com/new-3")}
	got := RefreshItems(stored, fresh)
	if len(got) != 3 {
		t.Fatalf("refresh should keep all three items, got %d", len(got))
	}
	if got[0].Filename != "IMG_2001.HEIC" || got[0].BaseURL != "https://example.com/old-1" {
		t.Errorf("an item the session did not return should be kept as stored, got %+v", got[0])
	}
	if got[1].Filename != "IMG_2002.HEIC" || got[1].BaseURL != "https://example.com/new-2" {
		t.Errorf("a shared item should take the fresh base URL, got %+v", got[1])
	}
	if got[2].Filename != "IMG_2003.HEIC" {
		t.Errorf("a fresh-only item should be appended, got %+v", got[2])
	}
}

func TestDefaultName(t *testing.T) {
	if got := DefaultName("album", 3); got != "Album · 3 photos" {
		t.Errorf("album default name, got %q", got)
	}
	if got := DefaultName("pictures", 1); got != "Pictures · 1 photo" {
		t.Errorf("pictures default name, got %q", got)
	}
}

func TestKindsMatching(t *testing.T) {
	if KindForSide("album") != KindAlbum || KindForSide("pictures") != KindRandom {
		t.Errorf("side kinds = %q/%q", KindForSide("album"), KindForSide("pictures"))
	}
	for _, tc := range []struct {
		sel, want string
		ok        bool
	}{
		{KindAlbum, KindAlbum, true},
		{KindAlbum, KindRandom, false},
		{KindRandom, KindAlbum, false},
		{KindRandom, KindRandom, true},
		{"", KindAlbum, false},
		{"", KindRandom, false},
	} {
		if got := MatchesKind(tc.sel, tc.want); got != tc.ok {
			t.Errorf("MatchesKind(%q,%q) = %v, want %v", tc.sel, tc.want, got, tc.ok)
		}
	}
}

func TestPrepareSaveDuplicateDecisions(t *testing.T) {
	old := Selection{ID: "old", Name: "Trip", Kind: KindAlbum, SavedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Items: []*photos.MediaItem{testItem("a.jpg", "u1")}}
	legacy := Selection{ID: "legacy", Name: "Trip", SavedAt: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)}
	randomSameName := Selection{ID: "rand", Name: "Trip", Kind: KindRandom, SavedAt: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)}
	list := []Selection{old, legacy, randomSameName}
	fresh := Selection{ID: "fresh", Name: "Trip", Kind: KindAlbum, SavedAt: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), Items: []*photos.MediaItem{testItem("b.jpg", "u2"), testItem("c.jpg", "u3")}}

	// Undecided: duplicate reported, nothing applied. Untagged and
	// random same-name selections do not count as duplicates.
	next, _, dup := PrepareSave(list, fresh, "")
	if next != nil || dup == nil || dup.ID != "old" {
		t.Fatalf("undecided = next %v dup %+v, want duplicate old", next, dup)
	}
	// Overwrite: same ID, fresh items/date, list size unchanged.
	next, saved, dup := PrepareSave(list, fresh, DecisionOverwrite)
	if dup != nil || len(next) != 3 || saved.ID != "old" || len(saved.Items) != 2 || !saved.SavedAt.Equal(fresh.SavedAt) {
		t.Errorf("overwrite = saved %+v next %d, want ID old with fresh contents", saved, len(next))
	}
	if list[0].ID != "old" || len(list[0].Items) != 1 {
		t.Errorf("input list mutated: %+v", list[0])
	}
	// Add new: both kept.
	next, saved, dup = PrepareSave(list, fresh, DecisionAddNew)
	if dup != nil || len(next) != 4 || saved.ID != "fresh" {
		t.Errorf("add-new = saved %+v next %d, want fresh appended", saved, len(next))
	}
	// No duplicate: appends without a decision.
	next, _, dup = PrepareSave(list, Selection{ID: "x", Name: "Other", Kind: KindAlbum}, "")
	if dup != nil || len(next) != 4 {
		t.Errorf("no-duplicate save = next %d dup %+v", len(next), dup)
	}
	if meta := MetaOf(fresh); meta.Kind != KindAlbum {
		t.Errorf("meta kind = %q, want album", meta.Kind)
	}
}

func TestMetasIgnoresUntagged(t *testing.T) {
	metas := Metas([]Selection{
		{ID: "a", Name: "Album", Kind: KindAlbum},
		{ID: "u", Name: "Untagged"},
		{ID: "r", Name: "Random", Kind: KindRandom},
	})
	if len(metas) != 2 {
		t.Fatalf("metas = %+v, want album + random only", metas)
	}
	for _, m := range metas {
		if m.ID == "u" {
			t.Errorf("untagged selection listed: %+v", metas)
		}
	}
}
