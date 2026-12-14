package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jastribl/photosync/albumcache"
	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/savedselections"
	"github.com/jastribl/photosync/suggest"
)

// The thumbnail proxy fetches the picked item's base URL with the
// user's token (a plain <img> cannot send the Authorization header
// a base URL needs), sized per the w parameter. Unknown items are
// 404; an expired base URL upstream is a 502 the page degrades
// from.
func TestLabelThumbProxy(t *testing.T) {
	s, stub := newLabelTestServer(t)
	pickAlbum(t, s, "album-1", 3)

	req := httptest.NewRequest(http.MethodGet, "/api/label/albums/album-1/thumb/3?w=320", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "jpeg-bytes" {
		t.Fatalf("thumb = %d %q, want 200 jpeg-bytes", rec.Code, rec.Body.String())
	}
	if len(stub.thumbFetches) != 1 || stub.thumbFetches[0] != "https://example.test/IMG_3=w320" {
		t.Errorf("thumb fetches = %v, want the base URL sized =w320", stub.thumbFetches)
	}

	// An item not in the pick is not fetchable.
	req = httptest.NewRequest(http.MethodGet, "/api/label/albums/album-1/thumb/nope", nil)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown thumb item = %d, want 404", rec.Code)
	}

	// Expired base URL: upstream refuses, the proxy answers 502.
	stub.thumbStatus = http.StatusForbidden
	req = httptest.NewRequest(http.MethodGet, "/api/label/albums/album-1/thumb/3", nil)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("stale thumb = %d, want 502", rec.Code)
	}
}

// A video anchor's thumbnail is a frame: =w-h-no, no play overlay.
func TestLabelThumbVideoSuffix(t *testing.T) {
	item := &photos.MediaItem{MimeType: "video/quicktime"}
	if got := labelThumbSuffix(item, "320"); got != "=w320-h240-no" {
		t.Errorf("video suffix = %q, want =w320-h240-no", got)
	}
	item = &photos.MediaItem{MimeType: "image/jpeg"}
	if got := labelThumbSuffix(item, "99999"); got != "=w1600" {
		t.Errorf("clamped suffix = %q, want =w1600", got)
	}
	if got := labelThumbSuffix(item, ""); got != "=w400" {
		t.Errorf("default suffix = %q, want =w400", got)
	}
}

func postVisualization(t *testing.T, s *Server, albumID, payload string) map[string]any {
	t.Helper()
	_, body := postJSON(t, s, "/api/label/albums/"+albumID+"/visualization", payload)
	return body
}

func visualizeEntries(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	if body["ok"] != true {
		t.Fatalf("visualization not ok: %v", body)
	}
	raw := body["view"].(map[string]any)["entries"].([]any)
	entries := make([]map[string]any, 0, len(raw))
	for _, e := range raw {
		entries = append(entries, e.(map[string]any))
	}
	return entries
}

// The visualization modal data: picked photos newest-first with
// label banners at their planned positions, session state posted
// in-page (unchecked ghosts, edited text), and the labelled-range
// flags the modal filters on.
func TestLabelVisualization(t *testing.T) {
	s, _ := newLabelTestServer(t)
	pickAlbum(t, s, "album-1", 3)

	entries := visualizeEntries(t, postVisualization(t, s, "album-1", `{}`))
	// Front banner (2026-11-21), IMG_3, 2026-11-20 banner after its
	// anchor IMG_3, then IMG_2, IMG_1 newest-first.
	want := []string{"banner:2026-11-21", "photo:IMG_3.jpg", "banner:2026-11-20", "photo:IMG_2.jpg", "photo:IMG_1.jpg"}
	if len(entries) != len(want) {
		t.Fatalf("entries = %v, want %v", entries, want)
	}
	for i, w := range want {
		got := entries[i]["type"].(string) + ":"
		if entries[i]["type"] == "banner" {
			got += entries[i]["text"].(string)
		} else {
			got += entries[i]["filename"].(string)
		}
		if got != w {
			t.Errorf("entry %d = %s, want %s", i, got, w)
		}
		if entries[i]["inRange"] != true {
			t.Errorf("entry %d (%s) should be in the labelled range", i, w)
		}
	}

	// Uncheck the newest folder and edit the other label: the
	// unchecked banner ghosts outside the range, its photo leaves
	// the range, and the enabled banner stays in range even though
	// its anchor photo is outside it.
	body := postVisualization(t, s, "album-1", `{"unchecked":["2026-11-21"],"texts":{"2026-11-20":"Beach day"}}`)
	view := body["view"].(map[string]any)
	if view["rangeAvailable"] != true || view["rangePhotoCount"].(float64) != 2 || view["enabled"].(float64) != 1 || view["ghosts"].(float64) != 1 {
		t.Errorf("view counts = %v", view)
	}
	entries = visualizeEntries(t, body)
	byKey := map[string]map[string]any{}
	for _, e := range entries {
		if e["type"] == "banner" {
			byKey["banner:"+e["folderId"].(string)] = e
		} else {
			byKey["photo:"+e["filename"].(string)] = e
		}
	}
	if ghost := byKey["banner:2026-11-21"]; ghost["ghost"] != true || ghost["inRange"] != false {
		t.Errorf("ghost banner = %v, want ghost outside range", ghost)
	}
	if banner := byKey["banner:2026-11-20"]; banner["text"] != "Beach day" || banner["inRange"] != true {
		t.Errorf("enabled banner = %v, want edited text in range", banner)
	}
	if photo := byKey["photo:IMG_3.jpg"]; photo["inRange"] != false || photo["labelled"] == true {
		t.Errorf("unchecked folder photo = %v, want outside range", photo)
	}
	if photo := byKey["photo:IMG_2.jpg"]; photo["inRange"] != true || photo["labelled"] != true {
		t.Errorf("labelled photo = %v, want labelled in range", photo)
	}

	// Nothing enabled: no range to filter to.
	body = postVisualization(t, s, "album-1", `{"unchecked":["2026-11-20","2026-11-21"]}`)
	if body["view"].(map[string]any)["rangeAvailable"] != false {
		t.Errorf("all unchecked should have no labelled range: %v", body)
	}

	// No pick yet: a friendly error, not an empty grid.
	body = postVisualization(t, s, "album-2", `{}`)
	if body["ok"] != false || !strings.Contains(body["error"].(string), "no pick yet") {
		t.Errorf("unpicked visualization = %v", body)
	}

	// The old new-tab route is retired.
	req := httptest.NewRequest(http.MethodGet, "/label/visualize/album-1", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("old visualization route = %d, want 404", rec.Code)
	}
}

// The labelled range includes photos from folders not being
// labelled between the first and last labelled folders, and their
// ghost banners; photos outside the span stay out.
func TestLabelVisualizationRangeIncludesBetween(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{
		"2026-11-18 - A/IMG_0.jpg",
		"2026-11-19 - B/IMG_1.jpg",
		"2026-11-20 - C/IMG_2.jpg",
		"2026-11-21 - D/IMG_3.jpg",
		"2026-11-22 - E/IMG_4.jpg",
	} {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := newTestServer(t, root, suggest.NewStubClient())
	stub := &stubPhotosClient{
		albums: []*photos.Album{{ID: "album-1", Title: "Trip"}},
		sessionItems: []*photos.MediaItem{
			{ID: "0", Filename: "IMG_0.jpg", BaseURL: "https://example.test/0", MimeType: "image/jpeg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-18T10:00:00Z"}},
			{ID: "1", Filename: "IMG_1.jpg", BaseURL: "https://example.test/1", MimeType: "image/jpeg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-19T10:00:00Z"}},
			{ID: "2", Filename: "IMG_2.jpg", BaseURL: "https://example.test/2", MimeType: "image/jpeg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-20T10:00:00Z"}},
			{ID: "3", Filename: "IMG_3.jpg", BaseURL: "https://example.test/3", MimeType: "image/jpeg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-21T10:00:00Z"}},
			{ID: "4", Filename: "IMG_4.jpg", BaseURL: "https://example.test/4", MimeType: "image/jpeg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-22T10:00:00Z"}},
		},
		missingAnchors: map[string]bool{},
	}
	s.photos = stub
	dir := t.TempDir()
	s.label = newLabelState(
		savedselections.NewStore(filepath.Join(dir, "saved.json")),
		albumcache.NewStore(stub, filepath.Join(dir, "albums.json")),
		filepath.Join(dir, "usage.json"))
	pickAlbum(t, s, "album-1", 5)

	// Label only B and D; A and E are outside, C is between.
	body := postVisualization(t, s, "album-1",
		`{"unchecked":["2026-11-18","2026-11-20","2026-11-22"]}`)
	view := body["view"].(map[string]any)
	if view["rangePhotoCount"].(float64) != 3 {
		t.Errorf("range photos = %v, want 3 (B, C, D)", view["rangePhotoCount"])
	}
	for _, e := range visualizeEntries(t, body) {
		folder := e["folderId"].(string)
		wantIn := folder == "2026-11-19" || folder == "2026-11-20" || folder == "2026-11-21"
		if e["inRange"] != wantIn {
			t.Errorf("entry %v inRange = %v, want %v", e, e["inRange"], wantIn)
		}
		if e["type"] == "photo" && folder == "2026-11-20" && e["labelled"] == true {
			t.Errorf("between-folder photo should be in range but not labelled: %v", e)
		}
	}
}
