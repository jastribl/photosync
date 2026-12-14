package webui

import (
	"net/http"
	"net/http/httptest"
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
