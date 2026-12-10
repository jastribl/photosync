package findmissing

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jastribl/photosync/photos"
)

func TestThumbURL(t *testing.T) {
	photo := &photos.MediaItem{
		ID:       "picker-id-1",
		BaseURL:  "https://example.com/photo",
		MimeType: "image/jpeg",
	}
	if got := thumbURL(photo); got != "/api/thumb?item=picker-id-1" {
		t.Errorf("photo thumb should be the proxy URL, got %q", got)
	}

	video := &photos.MediaItem{
		ID:       "picker-id-2",
		BaseURL:  "https://example.com/video",
		MimeType: "video/mp4",
	}
	if got := thumbURL(video); got != "" {
		t.Errorf("video should have no thumbnail, got %q", got)
	}

	noBase := &photos.MediaItem{ID: "picker-id-3", MimeType: "image/jpeg"}
	if got := thumbURL(noBase); got != "" {
		t.Errorf("item with no base URL should have no thumbnail, got %q", got)
	}
}

func TestHandleThumb(t *testing.T) {
	s := NewServer(nil)
	fakeJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}
	s.fetchThumb = func(url string) (*http.Response, error) {
		if url != "https://example.com/photo=w400" {
			t.Errorf("proxy should fetch the sized base URL, got %q", url)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
			Body:       io.NopCloser(bytes.NewReader(fakeJPEG)),
		}, nil
	}
	s.thumbs["picker-id-1"] = thumbRef{baseURL: "https://example.com/photo", sessionID: "session-1"}

	req := httptest.NewRequest("GET", "/api/thumb?item=picker-id-1", nil)
	rec := httptest.NewRecorder()
	s.handleThumb(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("expected image/jpeg, got %q", ct)
	}
	if !bytes.Equal(rec.Body.Bytes(), fakeJPEG) {
		t.Errorf("thumbnail bytes were not passed through")
	}
}

func TestHandleThumbUnknownItem(t *testing.T) {
	s := NewServer(nil)
	req := httptest.NewRequest("GET", "/api/thumb?item=nope", nil)
	rec := httptest.NewRecorder()
	s.handleThumb(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown item should be 404, got %d", rec.Code)
	}
}
