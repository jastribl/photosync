package findmissing

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/savedselections"
)

func testSavedServer(t *testing.T) *Server {
	t.Helper()
	s := NewServer(nil)
	s.savedPath = filepath.Join(t.TempDir(), "saved.json")
	return s
}

func testSavedItems(n int) []*photos.MediaItem {
	items := make([]*photos.MediaItem, 0, n)
	for i := 0; i < n; i++ {
		items = append(items, &photos.MediaItem{
			ID:       fmt.Sprintf("picker-%d", i+1),
			Filename: fmt.Sprintf("IMG_200%d.HEIC", i+1),
			BaseURL:  fmt.Sprintf("https://example.com/photo-%d", i+1),
			MimeType: "image/jpeg",
			MediaMetadata: photos.MediaMetadata{
				CreationTime: "2026-11-27T10:00:00Z",
			},
		})
	}
	return items
}

func postJSON(t *testing.T, s *Server, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func getState(t *testing.T, s *Server) stateJSON {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/state", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("state should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var st stateJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("could not decode state: %v", err)
	}
	return st
}

func TestSavedSaveAndList(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{sessionID: "sess-album", items: testSavedItems(2), done: true}

	rec := postJSON(t, s, "/api/saved", `{"name":"My album","side":"album"}`)
	if rec.Code != 200 {
		t.Fatalf("save should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	st := getState(t, s)
	if len(st.Saved) != 1 {
		t.Fatalf("expected 1 saved selection, got %d", len(st.Saved))
	}
	if st.Saved[0].Name != "My album" || st.Saved[0].Count != 2 {
		t.Errorf("saved meta should be My album with 2 photos, got %+v", st.Saved[0])
	}
	onDisk, err := savedselections.Read(s.savedPath)
	if err != nil {
		t.Fatalf("saved file should exist: %v", err)
	}
	if len(onDisk) != 1 || onDisk[0].SessionID != "sess-album" || len(onDisk[0].Items) != 2 {
		t.Errorf("saved file should hold the session and items, got %+v", onDisk)
	}
}

func TestSavedSaveBlankNameGetsDefault(t *testing.T) {
	s := testSavedServer(t)
	s.pictures = pickState{sessionID: "sess-pics", items: testSavedItems(3), done: true}

	rec := postJSON(t, s, "/api/saved", `{"name":"","side":"pictures"}`)
	if rec.Code != 200 {
		t.Fatalf("save should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := getState(t, s).Saved[0].Name; got != "Pictures · 3 photos" {
		t.Errorf("blank name should default to Pictures · 3 photos, got %q", got)
	}
}

func TestSavedSaveEmptyIsRejected(t *testing.T) {
	s := testSavedServer(t)
	rec := postJSON(t, s, "/api/saved", `{"name":"Empty","side":"album"}`)
	if rec.Code != 400 {
		t.Errorf("saving with nothing picked should be 400, got %d", rec.Code)
	}
}

func TestSavedLoadAsAlbumPreservesPictures(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{sessionID: "sess-album", items: testSavedItems(2), done: true}
	s.pictures = pickState{items: testSavedItems(1), done: true}
	if rec := postJSON(t, s, "/api/saved", `{"name":"My album","side":"album"}`); rec.Code != 200 {
		t.Fatalf("save should be 200, got %d", rec.Code)
	}
	id := getState(t, s).Saved[0].ID

	s.album = pickState{}
	if rec := postJSON(t, s, "/api/saved/load", fmt.Sprintf(`{"id":%q,"side":"album"}`, id)); rec.Code != 200 {
		t.Fatalf("load should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(s.album.items) != 2 || !s.album.done {
		t.Errorf("album should be loaded with 2 items and done, got %+v", s.album)
	}
	if len(s.pictures.items) != 1 {
		t.Errorf("loading as album should leave the pictures alone, got %d items", len(s.pictures.items))
	}
}

func TestSavedLoadAsPicturesClearsExclusion(t *testing.T) {
	s := testSavedServer(t)
	s.pictures = pickState{sessionID: "sess-pics", items: testSavedItems(2), done: true}
	s.excludeFrom, s.excludeTo = "2026-11-27", "2026-11-28"
	if rec := postJSON(t, s, "/api/saved", `{"name":"My pics","side":"pictures"}`); rec.Code != 200 {
		t.Fatalf("save should be 200, got %d", rec.Code)
	}
	id := getState(t, s).Saved[0].ID

	s.pictures = pickState{}
	if rec := postJSON(t, s, "/api/saved/load", fmt.Sprintf(`{"id":%q,"side":"pictures"}`, id)); rec.Code != 200 {
		t.Fatalf("load should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(s.pictures.items) != 2 || !s.pictures.done {
		t.Errorf("pictures should be loaded with 2 items and done, got %+v", s.pictures)
	}
	if s.excludeFrom != "" || s.excludeTo != "" {
		t.Errorf("loading pictures should clear the exclusion, got %q to %q", s.excludeFrom, s.excludeTo)
	}
}

func TestSavedLoadRefreshesFromLiveSession(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{sessionID: "sess-album", items: testSavedItems(1), done: true}
	if rec := postJSON(t, s, "/api/saved", `{"name":"My album","side":"album"}`); rec.Code != 200 {
		t.Fatalf("save should be 200, got %d", rec.Code)
	}
	id := getState(t, s).Saved[0].ID

	fresh := testSavedItems(1)
	fresh[0].BaseURL = "https://example.com/photo-1-fresh"
	s.fetchSessionItems = func(sessionID string) ([]*photos.MediaItem, error) {
		if sessionID != "sess-album" {
			t.Errorf("refresh should use the stored session id, got %q", sessionID)
		}
		return fresh, nil
	}
	s.album = pickState{}
	if rec := postJSON(t, s, "/api/saved/load", fmt.Sprintf(`{"id":%q,"side":"album"}`, id)); rec.Code != 200 {
		t.Fatalf("load should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if s.album.items[0].BaseURL != "https://example.com/photo-1-fresh" {
		t.Errorf("load should use the fresh items from the live session, got %q", s.album.items[0].BaseURL)
	}
	onDisk, _ := savedselections.Read(s.savedPath)
	if onDisk[0].Items[0].BaseURL != "https://example.com/photo-1-fresh" {
		t.Errorf("stored copy should be refreshed too, got %q", onDisk[0].Items[0].BaseURL)
	}
}

func TestSavedLoadFallsBackWhenSessionIsGone(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{sessionID: "sess-album", items: testSavedItems(1), done: true}
	if rec := postJSON(t, s, "/api/saved", `{"name":"My album","side":"album"}`); rec.Code != 200 {
		t.Fatalf("save should be 200, got %d", rec.Code)
	}
	id := getState(t, s).Saved[0].ID

	// No Photos client (NewServer(nil)) and no stub: the refresh
	// errors, so the load falls back to the stored items.
	s.album = pickState{}
	if rec := postJSON(t, s, "/api/saved/load", fmt.Sprintf(`{"id":%q,"side":"album"}`, id)); rec.Code != 200 {
		t.Fatalf("load should be 200 even with the session gone, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(s.album.items) != 1 || s.album.items[0].BaseURL != "https://example.com/photo-1" {
		t.Errorf("load should fall back to the stored items, got %+v", s.album.items)
	}
}

func TestSavedLoadSkipsExpiredSession(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{sessionID: "sess-album", items: testSavedItems(1), done: true, sessionExpires: time.Now().Add(-time.Hour)}
	if rec := postJSON(t, s, "/api/saved", `{"name":"My album","side":"album"}`); rec.Code != 200 {
		t.Fatalf("save should be 200, got %d", rec.Code)
	}
	id := getState(t, s).Saved[0].ID

	s.fetchSessionItems = func(sessionID string) ([]*photos.MediaItem, error) {
		t.Error("an expired session should not be re-listed")
		return nil, fmt.Errorf("should not be called")
	}
	s.album = pickState{}
	if rec := postJSON(t, s, "/api/saved/load", fmt.Sprintf(`{"id":%q,"side":"album"}`, id)); rec.Code != 200 {
		t.Fatalf("load should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if s.album.stale != "expired" {
		t.Errorf("loading an expired session should mark the side stale=expired, got %q", s.album.stale)
	}
	if len(s.album.items) != 1 || s.album.items[0].BaseURL != "https://example.com/photo-1" {
		t.Errorf("load should fall back to the stored items, got %+v", s.album.items)
	}
}

func TestSavedLoadUnreachableSession(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{sessionID: "sess-album", items: testSavedItems(1), done: true, sessionExpires: time.Now().Add(time.Hour)}
	if rec := postJSON(t, s, "/api/saved", `{"name":"My album","side":"album"}`); rec.Code != 200 {
		t.Fatalf("save should be 200, got %d", rec.Code)
	}
	id := getState(t, s).Saved[0].ID

	s.fetchSessionItems = func(sessionID string) ([]*photos.MediaItem, error) {
		return nil, fmt.Errorf("session gone")
	}
	s.album = pickState{}
	if rec := postJSON(t, s, "/api/saved/load", fmt.Sprintf(`{"id":%q,"side":"album"}`, id)); rec.Code != 200 {
		t.Fatalf("load should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if s.album.stale != "unreachable" {
		t.Errorf("a failed re-list should mark the side stale=unreachable, got %q", s.album.stale)
	}
	if len(s.album.items) != 1 {
		t.Errorf("load should fall back to the stored items, got %d", len(s.album.items))
	}
}

func TestSavedMetaShowsExpired(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{sessionID: "sess-old", items: testSavedItems(1), done: true, sessionExpires: time.Now().Add(-time.Hour)}
	if rec := postJSON(t, s, "/api/saved", `{"name":"Old","side":"album"}`); rec.Code != 200 {
		t.Fatalf("save should be 200, got %d", rec.Code)
	}
	s.album = pickState{sessionID: "sess-new", items: testSavedItems(1), done: true, sessionExpires: time.Now().Add(time.Hour)}
	if rec := postJSON(t, s, "/api/saved", `{"name":"New","side":"album"}`); rec.Code != 200 {
		t.Fatalf("save should be 200, got %d", rec.Code)
	}
	saved := getState(t, s).Saved
	// Newest first: the live one saved second is on top.
	if len(saved) != 2 || saved[0].SessionExpired || !saved[1].SessionExpired {
		t.Errorf("meta should flag only the expired session, got %+v", saved)
	}
}

func TestSavedCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "saved.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewServer(nil)
	s.savedPath = path

	st := getState(t, s)
	if !st.SavedCorrupt {
		t.Error("state should report the corrupt file")
	}
	if len(st.Saved) != 0 {
		t.Errorf("corrupt file should list no selections, got %d", len(st.Saved))
	}
	s.album = pickState{items: testSavedItems(1), done: true}
	if rec := postJSON(t, s, "/api/saved", `{"name":"X","side":"album"}`); rec.Code != 500 {
		t.Errorf("saving over a corrupt file should be 500, got %d", rec.Code)
	}
	if rec := postJSON(t, s, "/api/saved/delete", `{"id":"x"}`); rec.Code != 500 {
		t.Errorf("deleting with a corrupt file should be 500, got %d", rec.Code)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "{not json" {
		t.Error("a refused save should not overwrite the corrupt file")
	}
}

func TestSavedLoadEmptySelection(t *testing.T) {
	s := testSavedServer(t)
	if err := savedselections.Write(s.savedPath, []savedselections.Selection{{ID: "empty-1", Name: "Empty", SavedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	rec := postJSON(t, s, "/api/saved/load", `{"id":"empty-1","side":"album"}`)
	if rec.Code != 400 {
		t.Fatalf("loading an empty selection should be 400, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "can no longer be used") {
		t.Errorf("the error should say the selection can no longer be used, got %q", rec.Body.String())
	}
}

func TestSavedRename(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{items: testSavedItems(2), done: true}
	if rec := postJSON(t, s, "/api/saved", `{"name":"Old name","side":"album"}`); rec.Code != 200 {
		t.Fatalf("save should be 200, got %d", rec.Code)
	}
	before := getState(t, s).Saved[0]
	if rec := postJSON(t, s, "/api/saved/rename", fmt.Sprintf(`{"id":%q,"name":"New name"}`, before.ID)); rec.Code != 200 {
		t.Fatalf("rename should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	after := getState(t, s).Saved[0]
	if after.Name != "New name" {
		t.Errorf("rename should change the name, got %q", after.Name)
	}
	if !after.SavedAt.Equal(before.SavedAt) || after.Count != before.Count {
		t.Errorf("rename should not change when it was saved or how many items it has, got %+v", after)
	}
	if rec := postJSON(t, s, "/api/saved/rename", fmt.Sprintf(`{"id":%q,"name":"  "}`, before.ID)); rec.Code != 400 {
		t.Errorf("a blank name should be 400, got %d", rec.Code)
	}
	if rec := postJSON(t, s, "/api/saved/rename", `{"id":"nope","name":"X"}`); rec.Code != 404 {
		t.Errorf("an unknown id should be 404, got %d", rec.Code)
	}
	if got := getState(t, s).Saved[0].Name; got != "New name" {
		t.Errorf("a failed rename should not change the name, got %q", got)
	}
}

// The saved list has no hard limit: it can hold as many named
// selections as he wants. The page only ever shows about five rows
// of it — the box scrolls past that — so the page stays short no
// matter how long the list grows.
func TestSavedNoLimit(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{items: testSavedItems(1), done: true}
	for i := 1; i <= 6; i++ {
		if rec := postJSON(t, s, "/api/saved", fmt.Sprintf(`{"name":"Batch %d","side":"album"}`, i)); rec.Code != 200 {
			t.Fatalf("save %d should be 200, got %d", i, rec.Code)
		}
	}
	if len(getState(t, s).Saved) != 6 {
		t.Errorf("the list should hold all six, got %d", len(getState(t, s).Saved))
	}
}

func TestSavedLoadMergesMultiBatch(t *testing.T) {
	s := testSavedServer(t)
	// The pictures were picked in two batches (two Picker sessions):
	// the saved selection holds the union, but only the latest
	// session ID — that session knows just its own batch.
	batch1 := testSavedItems(2)
	batch2 := []*photos.MediaItem{{
		ID:       "picker-3",
		Filename: "IMG_2003.HEIC",
		BaseURL:  "https://example.com/photo-3",
		MimeType: "image/jpeg",
		MediaMetadata: photos.MediaMetadata{
			CreationTime: "2026-11-27T10:00:00Z",
		},
	}}
	s.pictures = pickState{sessionID: "sess-2", items: append(append([]*photos.MediaItem{}, batch1...), batch2...), done: true, sessionExpires: time.Now().Add(time.Hour)}
	if rec := postJSON(t, s, "/api/saved", `{"name":"Two batches","side":"pictures"}`); rec.Code != 200 {
		t.Fatalf("save should be 200, got %d", rec.Code)
	}
	id := getState(t, s).Saved[0].ID

	// The live session returns only its own batch, with a fresh URL.
	s.fetchSessionItems = func(sessionID string) ([]*photos.MediaItem, error) {
		if sessionID != "sess-2" {
			t.Errorf("load should re-list the stored session, got %q", sessionID)
		}
		fresh := *batch2[0]
		fresh.BaseURL = "https://example.com/photo-3-fresh"
		return []*photos.MediaItem{&fresh}, nil
	}
	s.pictures = pickState{}
	if rec := postJSON(t, s, "/api/saved/load", fmt.Sprintf(`{"id":%q,"side":"pictures"}`, id)); rec.Code != 200 {
		t.Fatalf("load should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(s.pictures.items) != 3 {
		t.Fatalf("loading a multi-batch selection should bring back all three items, got %d", len(s.pictures.items))
	}
	if s.pictures.items[2].BaseURL != "https://example.com/photo-3-fresh" {
		t.Errorf("the re-listed batch should have the fresh base URL, got %q", s.pictures.items[2].BaseURL)
	}
	if got := getState(t, s).Saved[0].Count; got != 3 {
		t.Errorf("the stored copy should stay whole too, got count %d", got)
	}
}

func TestSavedMetasNewestFirst(t *testing.T) {
	s := testSavedServer(t)
	if err := savedselections.Write(s.savedPath, []savedselections.Selection{
		{ID: "old", Name: "Older", SavedAt: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC), Items: testSavedItems(1)},
		{ID: "new", Name: "Newer", SavedAt: time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC), Items: testSavedItems(1)},
	}); err != nil {
		t.Fatal(err)
	}
	saved := getState(t, s).Saved
	if len(saved) != 2 || saved[0].ID != "new" || saved[1].ID != "old" {
		t.Errorf("the list should be newest first, got %+v", saved)
	}
}

func TestSavedDelete(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{sessionID: "sess-album", items: testSavedItems(1), done: true}
	if rec := postJSON(t, s, "/api/saved", `{"name":"My album","side":"album"}`); rec.Code != 200 {
		t.Fatalf("save should be 200, got %d", rec.Code)
	}
	id := getState(t, s).Saved[0].ID

	if rec := postJSON(t, s, "/api/saved/delete", fmt.Sprintf(`{"id":%q}`, id)); rec.Code != 200 {
		t.Fatalf("delete should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := getState(t, s).Saved; len(got) != 0 {
		t.Errorf("list should be empty after delete, got %d", len(got))
	}
	onDisk, _ := savedselections.Read(s.savedPath)
	if len(onDisk) != 0 {
		t.Errorf("file should be empty after delete, got %d", len(onDisk))
	}
	if rec := postJSON(t, s, "/api/saved/delete", fmt.Sprintf(`{"id":%q}`, id)); rec.Code != 404 {
		t.Errorf("deleting twice should be 404, got %d", rec.Code)
	}
}

func TestSavedLoadUnknownIs404(t *testing.T) {
	s := testSavedServer(t)
	if rec := postJSON(t, s, "/api/saved/load", `{"id":"nope","side":"album"}`); rec.Code != 404 {
		t.Errorf("loading an unknown id should be 404, got %d", rec.Code)
	}
}

func TestSavedKindsOverwriteAndLoadFiltering(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{sessionID: "sess-album", items: testSavedItems(2), done: true}
	if rec := postJSON(t, s, "/api/saved", `{"name":"Trip","side":"album"}`); rec.Code != 200 {
		t.Fatalf("album save = %d: %s", rec.Code, rec.Body.String())
	}
	saved := getState(t, s).Saved
	if len(saved) != 1 || saved[0].Kind != savedselections.KindAlbum {
		t.Fatalf("album save kind = %+v", saved)
	}
	albumID := saved[0].ID

	// Same name + kind without a decision: 409 duplicate, no write.
	s.album = pickState{sessionID: "sess-album-2", items: testSavedItems(3), done: true}
	rec := postJSON(t, s, "/api/saved", `{"name":"Trip","side":"album"}`)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), `"duplicate":true`) {
		t.Fatalf("duplicate save = %d %s, want 409 duplicate", rec.Code, rec.Body.String())
	}
	if got := getState(t, s).Saved; len(got) != 1 || got[0].Count != 2 {
		t.Fatalf("undecided duplicate changed the list: %+v", got)
	}
	// Overwrite keeps the ID and takes the new items.
	if rec := postJSON(t, s, "/api/saved", `{"name":"Trip","side":"album","decision":"overwrite"}`); rec.Code != 200 {
		t.Fatalf("overwrite = %d: %s", rec.Code, rec.Body.String())
	}
	saved = getState(t, s).Saved
	if len(saved) != 1 || saved[0].ID != albumID || saved[0].Count != 3 {
		t.Fatalf("overwrite result = %+v, want same ID with 3", saved)
	}
	// Add new keeps both.
	if rec := postJSON(t, s, "/api/saved", `{"name":"Trip","side":"album","decision":"add-new"}`); rec.Code != 200 {
		t.Fatalf("add-new = %d: %s", rec.Code, rec.Body.String())
	}
	if got := getState(t, s).Saved; len(got) != 2 {
		t.Fatalf("add-new list = %+v, want 2", got)
	}
	// Same name, pictures side: random kind, no duplicate prompt.
	s.pictures = pickState{sessionID: "sess-pics", items: testSavedItems(1), done: true}
	if rec := postJSON(t, s, "/api/saved", `{"name":"Trip","side":"pictures"}`); rec.Code != 200 {
		t.Fatalf("random same-name save = %d: %s", rec.Code, rec.Body.String())
	}
	var randomID string
	for _, meta := range getState(t, s).Saved {
		if meta.Kind == savedselections.KindRandom {
			randomID = meta.ID
		}
	}
	if randomID == "" {
		t.Fatalf("pictures save should be random kind: %+v", getState(t, s).Saved)
	}
	// Load filtering is enforced server-side.
	if rec := postJSON(t, s, "/api/saved/load", fmt.Sprintf(`{"id":%q,"side":"pictures"}`, albumID)); rec.Code != 400 {
		t.Errorf("album selection as pictures = %d, want 400", rec.Code)
	}
	if rec := postJSON(t, s, "/api/saved/load", fmt.Sprintf(`{"id":%q,"side":"album"}`, randomID)); rec.Code != 400 {
		t.Errorf("random selection as album = %d, want 400", rec.Code)
	}
	if rec := postJSON(t, s, "/api/saved/load", fmt.Sprintf(`{"id":%q,"side":"pictures"}`, randomID)); rec.Code != 200 {
		t.Errorf("random selection as pictures = %d, want 200", rec.Code)
	}
}

func TestSavedLegacyLoadsInBothContexts(t *testing.T) {
	s := testSavedServer(t)
	legacy := savedselections.Selection{
		ID: "legacy-1", Name: "Old save", SavedAt: time.Now(),
		Items: testSavedItems(1),
	}
	if err := savedselections.Write(s.savedPath, []savedselections.Selection{legacy}); err != nil {
		t.Fatal(err)
	}
	if rec := postJSON(t, s, "/api/saved/load", `{"id":"legacy-1","side":"album"}`); rec.Code != 200 {
		t.Errorf("legacy as album = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := postJSON(t, s, "/api/saved/load", `{"id":"legacy-1","side":"pictures"}`); rec.Code != 200 {
		t.Errorf("legacy as pictures = %d: %s", rec.Code, rec.Body.String())
	}
	if meta := getState(t, s).Saved[0]; meta.Kind != "" {
		t.Errorf("legacy kind = %q, want untagged", meta.Kind)
	}
}
