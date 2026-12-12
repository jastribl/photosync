package webui

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/suggest"
)

func hiddenAlbumsFromState(t *testing.T, s *Server) []any {
	t.Helper()
	hidden, _ := getLabelState(t, s)["hiddenAlbums"].([]any)
	return hidden
}

func TestHideAlbumExcludesAndUnhideRestoresSelections(t *testing.T) {
	s, stub := newLabelTestServer(t)
	pickAlbum(t, s, "album-1", 3)
	status, body := postJSON(t, s, "/api/label/albums/album-1/select", `{"selected":true}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("select: status %d, body %v", status, body)
	}
	// Remember a matrix choice for the album before hiding it.
	status, body = postJSON(t, s, "/api/label/matrix", `{"albumId":"album-1","folderIds":["2026-11-20"],"checked":false}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("matrix: status %d, body %v", status, body)
	}

	status, body = postJSON(t, s, "/api/label/albums/album-1/hidden", `{"hidden":true}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("hide: status %d, body %v", status, body)
	}
	state := getLabelState(t, s)
	albums := state["albums"].([]any)
	if len(albums) != 1 || albums[0].(map[string]any)["id"] != "album-2" {
		t.Fatalf("visible albums after hide = %v, want only album-2", albums)
	}
	hidden := hiddenAlbumsFromState(t, s)
	if len(hidden) != 1 || hidden[0].(map[string]any)["id"] != "album-1" ||
		hidden[0].(map[string]any)["title"] != "Trip A" || hidden[0].(map[string]any)["listed"] != true {
		t.Fatalf("hidden albums after hide = %v, want album-1 listed", hidden)
	}
	if _, ok := state["checked"].(map[string]any)["album-1"]; ok {
		t.Error("a hidden album must not appear in the matrix state")
	}
	// A hidden album cannot be planned, matrix-edited, selected, or run.
	if _, body := getJSON(t, s, "/api/label/plan/album-1"); body["ok"].(bool) {
		t.Error("the plan for a hidden album should be refused")
	}
	if _, body := postJSON(t, s, "/api/label/matrix", `{"albumId":"album-1","folderIds":["2026-11-21"],"checked":false}`); body["ok"].(bool) {
		t.Error("matrix edits for a hidden album should be refused")
	}
	if _, body := postJSON(t, s, "/api/label/albums/album-1/select", `{"selected":true}`); body["ok"].(bool) {
		t.Error("selecting a hidden album should be refused")
	}
	if _, body := postJSON(t, s, "/api/label/run/album-1", "{}"); body["ok"].(bool) {
		t.Error("running a hidden album should be refused")
	}
	if len(stub.enrichments) != 0 {
		t.Errorf("no labels should have been added, got %d", len(stub.enrichments))
	}
	// The cache file holds the ID and title.
	loaded, err := loadHiddenAlbums(s.label.hiddenPath)
	if err != nil || !loaded.contains("album-1") || len(loaded.Albums) != 1 || loaded.Albums[0].Title != "Trip A" {
		t.Fatalf("hidden cache after hide = %+v, err %v", loaded, err)
	}

	// Unhiding brings it back deselected, pick and checkboxes intact.
	status, body = postJSON(t, s, "/api/label/albums/album-1/hidden", `{"hidden":false}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("unhide: status %d, body %v", status, body)
	}
	state = getLabelState(t, s)
	albums = state["albums"].([]any)
	if len(albums) != 2 {
		t.Fatalf("visible albums after unhide = %v, want both", albums)
	}
	for _, a := range albums {
		album := a.(map[string]any)
		if album["id"] == "album-1" {
			if album["selected"].(bool) {
				t.Error("hiding should deselect the album, and unhiding should not re-select it")
			}
			if album["pickedCount"].(float64) != 3 {
				t.Errorf("the pick should survive hide/unhide, got %v", album["pickedCount"])
			}
		}
	}
	checked := state["checked"].(map[string]any)["album-1"].(map[string]any)
	if checked["2026-11-20"] != false || checked["2026-11-21"] != true {
		t.Errorf("remembered checkboxes should survive hide/unhide, got %v", checked)
	}
	if len(hiddenAlbumsFromState(t, s)) != 0 {
		t.Error("no albums should be hidden after unhide")
	}

	// Hide again: the choice survives the server stopping (a fresh
	// server with the same cache files reads it back), and unhiding
	// there still restores the remembered checkboxes.
	if _, body := postJSON(t, s, "/api/label/albums/album-1/hidden", `{"hidden":true}`); !body["ok"].(bool) {
		t.Fatalf("hide again: body %v", body)
	}
	s2 := newTestServer(t, s.rootDir, suggest.NewStubClient())
	s2.photos = &stubPhotosClient{
		albums:         []*photos.Album{{ID: "album-1", Title: "Trip A"}, {ID: "album-2", Title: "Trip B"}},
		missingAnchors: map[string]bool{},
	}
	s2.label = newLabelState(s.label.savedPath, s.label.selectionsPath, s.label.hiddenPath, s.label.usagePath)
	if albums := labelAlbums(t, s2); len(albums) != 1 || albums[0].(map[string]any)["id"] != "album-2" {
		t.Fatalf("visible albums on a fresh server = %v, want only album-2", albums)
	}
	if _, body := postJSON(t, s2, "/api/label/albums/album-1/hidden", `{"hidden":false}`); !body["ok"].(bool) {
		t.Fatalf("unhide on fresh server: body %v", body)
	}
	checked = getLabelState(t, s2)["checked"].(map[string]any)["album-1"].(map[string]any)
	if checked["2026-11-20"] != false || checked["2026-11-21"] != true {
		t.Errorf("remembered checkboxes should survive across servers, got %v", checked)
	}
	loaded, err = loadHiddenAlbums(s.label.hiddenPath)
	if err != nil || len(loaded.Albums) != 0 {
		t.Fatalf("hidden cache after final unhide = %+v, err %v", loaded, err)
	}
}

func TestHiddenAlbumsCorruptCacheIsNotOverwritten(t *testing.T) {
	s, _ := newLabelTestServer(t)
	corrupt := []byte("{not json")
	if err := os.WriteFile(s.label.hiddenPath, corrupt, 0644); err != nil {
		t.Fatal(err)
	}
	state := getLabelState(t, s)
	if state["hiddenCorrupt"] != true {
		t.Fatalf("hiddenCorrupt = %v, want true", state["hiddenCorrupt"])
	}
	if albums := state["albums"].([]any); len(albums) != 2 {
		t.Fatalf("a corrupt hidden file should show every album, got %v", albums)
	}
	for _, payload := range []string{`{"hidden":true}`, `{"hidden":false}`} {
		_, body := postJSON(t, s, "/api/label/albums/album-1/hidden", payload)
		if body["ok"].(bool) {
			t.Errorf("hide/unhide with a corrupt cache should be refused, payload %s", payload)
		}
		if !strings.Contains(body["error"].(string), "corrupt") {
			t.Errorf("the refusal should name the corrupt file, got %v", body["error"])
		}
	}
	data, err := os.ReadFile(s.label.hiddenPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(corrupt) {
		t.Errorf("the corrupt file must not be overwritten, got %s", data)
	}
}

func TestHiddenAlbumsStaleEntryCanBeUnhidden(t *testing.T) {
	s, _ := newLabelTestServer(t)
	// album-2 hidden under an old title, plus an entry whose album
	// no longer appears in the list.
	stored := `{"albums":[{"id":"album-2","title":"Trip B (old name)"},{"id":"gone","title":"Old Trip"}]}`
	if err := os.WriteFile(s.label.hiddenPath, []byte(stored), 0644); err != nil {
		t.Fatal(err)
	}
	albums := labelAlbums(t, s)
	if len(albums) != 1 || albums[0].(map[string]any)["id"] != "album-1" {
		t.Fatalf("visible albums = %v, want only album-1", albums)
	}
	hidden := hiddenAlbumsFromState(t, s)
	if len(hidden) != 2 {
		t.Fatalf("hidden albums = %v, want album-2 and the stale entry", hidden)
	}
	first := hidden[0].(map[string]any)
	if first["id"] != "album-2" || first["title"] != "Trip B" || first["listed"] != true {
		t.Errorf("a listed hidden album should show its current title, got %v", first)
	}
	second := hidden[1].(map[string]any)
	if second["id"] != "gone" || second["title"] != "Old Trip" || second["listed"] != false {
		t.Errorf("a stale hidden entry should show its stored title, got %v", second)
	}
	// Unhiding the stale entry just drops it.
	if _, body := postJSON(t, s, "/api/label/albums/gone/hidden", `{"hidden":false}`); !body["ok"].(bool) {
		t.Fatalf("unhide stale: body %v", body)
	}
	if hidden := hiddenAlbumsFromState(t, s); len(hidden) != 1 {
		t.Fatalf("hidden albums after dropping the stale entry = %v, want only album-2", hidden)
	}
	// Hiding an album that is not in the list is refused; unhiding
	// one that is not hidden is a no-op.
	if _, body := postJSON(t, s, "/api/label/albums/nope/hidden", `{"hidden":true}`); body["ok"].(bool) {
		t.Error("hiding an unknown album should be refused")
	}
	if _, body := postJSON(t, s, "/api/label/albums/nope/hidden", `{"hidden":false}`); !body["ok"].(bool) {
		t.Error("unhiding an album that is not hidden should be a no-op")
	}
}

func TestHiddenAlbumsFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache", "hidden-albums.json")
	loaded, err := loadHiddenAlbums(path)
	if err != nil || len(loaded.Albums) != 0 {
		t.Fatalf("a missing file should load empty, got %+v, err %v", loaded, err)
	}
	hidden := hiddenAlbums{}
	if !hidden.set("album-2", "Trip B", true) || !hidden.set("album-1", "Trip A", true) {
		t.Fatal("hiding two albums should report changes")
	}
	if hidden.set("album-1", "Trip A", true) {
		t.Error("hiding an already-hidden album under the same title should be a no-op")
	}
	if err := hidden.save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err = loadHiddenAlbums(path)
	if err != nil || len(loaded.Albums) != 2 || !loaded.contains("album-1") || !loaded.contains("album-2") {
		t.Fatalf("round trip = %+v, err %v", loaded, err)
	}
	if loaded.Albums[0].ID != "album-1" || loaded.Albums[1].ID != "album-2" {
		t.Errorf("the file should be sorted by title, got %+v", loaded.Albums)
	}
	if !loaded.set("album-1", "Trip A", false) || loaded.set("album-1", "Trip A", false) {
		t.Error("unhiding should change once, then be a no-op")
	}
	if err := loaded.save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err = loadHiddenAlbums(path)
	if err != nil || len(loaded.Albums) != 1 || loaded.Albums[0].ID != "album-2" {
		t.Fatalf("after unhide = %+v, err %v", loaded, err)
	}
	// Duplicates collapse; an entry with no ID is corrupt.
	if err := os.WriteFile(path, []byte(`{"albums":[{"id":"x","title":"X"},{"id":"x","title":"X again"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	loaded, err = loadHiddenAlbums(path)
	if err != nil || len(loaded.Albums) != 1 {
		t.Fatalf("duplicates should collapse, got %+v, err %v", loaded, err)
	}
	if err := os.WriteFile(path, []byte(`{"albums":[{"title":"No ID"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadHiddenAlbums(path); err == nil {
		t.Error("an entry with no ID should be corrupt")
	}
}
