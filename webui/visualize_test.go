package webui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jastribl/photosync/photos"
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

func getVisualize(t *testing.T, s *Server, path string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", path, rec.Code)
	}
	return rec.Body.String()
}

// The visualization shows the picked photos newest-first with
// label banners at their planned positions: the last folder's
// label at the front, the first folder's after its anchor photo.
// Session state travels in the URL: an unchecked row ghosts, an
// edited text shows exactly as the run would write it.
func TestLabelVisualize(t *testing.T) {
	s, _ := newLabelTestServer(t)
	pickAlbum(t, s, "album-1", 3)

	body := getVisualize(t, s, "/label/visualize/album-1")
	// Newest first: IMG_3 (Nov 21) before IMG_2, IMG_1 (Nov 20).
	i3 := strings.Index(body, "IMG_3.jpg")
	i2 := strings.Index(body, "IMG_2.jpg")
	i1 := strings.Index(body, "IMG_1.jpg")
	if !(i3 >= 0 && i3 < i2 && i2 < i1) {
		t.Errorf("photos not newest-first: IMG_3 at %d, IMG_2 at %d, IMG_1 at %d", i3, i2, i1)
	}
	// Front banner (2026-11-21) before the first photo; the
	// 2026-11-20 banner after its anchor IMG_3, before IMG_2.
	front := strings.Index(body, ">2026-11-21<")
	anchored := strings.Index(body, ">2026-11-20<")
	if !(front >= 0 && front < i3) {
		t.Errorf("front banner at %d, want before first photo at %d", front, i3)
	}
	if !(anchored > i3 && anchored < i2) {
		t.Errorf("anchored banner at %d, want between IMG_3 (%d) and IMG_2 (%d)", anchored, i3, i2)
	}
	if !strings.Contains(body, `src="/api/label/albums/album-1/thumb/3?w=400"`) ||
		!strings.Contains(body, `loading="lazy"`) {
		t.Error("grid should lazy-load thumbnails through the proxy")
	}
	if strings.Contains(body, "visualize-ghost") {
		t.Error("no ghost banners without unchecked rows")
	}

	// Session state via URL: uncheck the front folder, edit the
	// other label's text.
	q := url.Values{}
	q.Set("unchecked", "2026-11-21")
	q.Set("texts", `{"2026-11-20":"Beach day"}`)
	body = getVisualize(t, s, "/label/visualize/album-1?"+q.Encode())
	if !strings.Contains(body, "visualize-ghost") ||
		!strings.Contains(body, "not enabled for this run") {
		t.Error("unchecked row should show as a ghost banner")
	}
	if !strings.Contains(body, ">Beach day<") {
		t.Error("edited label text should show exactly as written")
	}

	// No pick yet: a friendly page, not an error.
	body = getVisualize(t, s, "/label/visualize/album-2")
	if !strings.Contains(body, "no pick yet") {
		t.Errorf("unpicked visualization should explain itself, got %.200s", body)
	}
}
