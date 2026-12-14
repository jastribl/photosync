package albumdiff

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jastribl/photosync/photos"
)

func TestThumbURL(t *testing.T) {
	photo := &photos.MediaItem{
		ID:       "picker-id-1",
		BaseURL:  "https://example.com/photo",
		MimeType: "image/jpeg",
	}
	if got := thumbURL(photo); got != "api/thumb?item=picker-id-1" {
		t.Errorf("photo thumb should be the proxy URL, got %q", got)
	}
	if got := fullURL(photo); got != "api/thumb?item=picker-id-1&w=1600" {
		t.Errorf("photo lightbox image should be the wider proxy URL, got %q", got)
	}

	video := &photos.MediaItem{
		ID:       "picker-id-2",
		BaseURL:  "https://example.com/video",
		MimeType: "video/mp4",
	}
	if got := thumbURL(video); got != "api/thumb?item=picker-id-2&w=400&h=300&no=1" {
		t.Errorf("video thumb should be the frame proxy URL, got %q", got)
	}
	if got := fullURL(video); got != "" {
		t.Errorf("video should have no lightbox image, got %q", got)
	}
	if got := videoURL(video); got != "api/video?item=picker-id-2" {
		t.Errorf("video should have a video proxy URL, got %q", got)
	}
	if got := videoURL(photo); got != "" {
		t.Errorf("photo should have no video URL, got %q", got)
	}

	noBase := &photos.MediaItem{ID: "picker-id-3", MimeType: "image/jpeg"}
	if got := thumbURL(noBase); got != "" {
		t.Errorf("item with no base URL should have no thumbnail, got %q", got)
	}
}

func TestHandleThumb(t *testing.T) {
	s := NewServer(nil)
	fakeJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}
	s.fetchMedia = func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://example.com/photo=w400" {
			t.Errorf("proxy should fetch the sized base URL, got %q", req.URL.String())
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
			Body:       io.NopCloser(bytes.NewReader(fakeJPEG)),
		}, nil
	}
	s.media["picker-id-1"] = mediaRef{baseURL: "https://example.com/photo", sessionID: "session-1"}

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

func TestHandleThumbWidth(t *testing.T) {
	s := NewServer(nil)
	s.fetchMedia = func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://example.com/photo=w1600" {
			t.Errorf("proxy should fetch the requested width, got %q", req.URL.String())
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
			Body:       io.NopCloser(bytes.NewReader([]byte{1})),
		}, nil
	}
	s.media["picker-id-1"] = mediaRef{baseURL: "https://example.com/photo", sessionID: "session-1"}

	req := httptest.NewRequest("GET", "/api/thumb?item=picker-id-1&w=1600", nil)
	rec := httptest.NewRecorder()
	s.handleThumb(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleThumbVideoParams(t *testing.T) {
	s := NewServer(nil)
	s.fetchMedia = func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://example.com/video=w400-h300-no" {
			t.Errorf("video thumb should request a frame without the overlay, got %q", req.URL.String())
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
			Body:       io.NopCloser(bytes.NewReader([]byte{1})),
		}, nil
	}
	s.media["picker-id-2"] = mediaRef{baseURL: "https://example.com/video", sessionID: "session-1"}

	req := httptest.NewRequest("GET", "/api/thumb?item=picker-id-2&w=400&h=300&no=1", nil)
	rec := httptest.NewRecorder()
	s.handleThumb(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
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

func TestHandleVideo(t *testing.T) {
	s := NewServer(nil)
	fakeMP4 := []byte{0x00, 0x00, 0x00, 0x18, 0x66, 0x74, 0x79, 0x70}
	calls := 0
	s.fetchMedia = func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != "https://example.com/video=dv" {
			t.Errorf("proxy should fetch the video bytes, got %q", req.URL.String())
		}
		if got := req.Header.Get("Range"); got != "bytes=0-1023" {
			t.Errorf("proxy should forward the Range header, got %q", got)
		}
		// The transcode can fail the first time it is requested; the
		// proxy retries once.
		if calls == 1 {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Header:     http.Header{},
				Body:       io.NopCloser(bytes.NewReader(nil)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusPartialContent,
			Header: http.Header{
				"Content-Type":   []string{"video/mp4"},
				"Content-Range":  []string{"bytes 0-1023/4096"},
				"Content-Length": []string{"1024"},
				"Accept-Ranges":  []string{"bytes"},
			},
			Body: io.NopCloser(bytes.NewReader(fakeMP4)),
		}, nil
	}
	s.media["picker-id-2"] = mediaRef{baseURL: "https://example.com/video", sessionID: "session-1"}

	req := httptest.NewRequest("GET", "/api/video?item=picker-id-2", nil)
	req.Header.Set("Range", "bytes=0-1023")
	rec := httptest.NewRecorder()
	s.handleVideo(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206, got %d: %s", rec.Code, rec.Body.String())
	}
	if calls != 2 {
		t.Errorf("expected one retry after the 500, got %d calls", calls)
	}
	if cr := rec.Header().Get("Content-Range"); cr != "bytes 0-1023/4096" {
		t.Errorf("expected Content-Range passthrough, got %q", cr)
	}
	if !bytes.Equal(rec.Body.Bytes(), fakeMP4) {
		t.Errorf("video bytes were not passed through")
	}
}

func TestHandleVideoNotFound(t *testing.T) {
	s := NewServer(nil)
	calls := 0
	s.fetchMedia = func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{},
			Body:       io.NopCloser(bytes.NewReader(nil)),
		}, nil
	}
	s.media["picker-id-2"] = mediaRef{baseURL: "https://example.com/video", sessionID: "session-1"}

	req := httptest.NewRequest("GET", "/api/video?item=picker-id-2", nil)
	rec := httptest.NewRecorder()
	s.handleVideo(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("upstream 404 should be a 502, got %d", rec.Code)
	}
	if calls != 1 {
		t.Errorf("a 4xx is permanent and should not be retried, got %d calls", calls)
	}
}

func TestHandleVideoUnknownItem(t *testing.T) {
	s := NewServer(nil)
	req := httptest.NewRequest("GET", "/api/video?item=nope", nil)
	rec := httptest.NewRecorder()
	s.handleVideo(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown item should be 404, got %d", rec.Code)
	}
}

func TestPollStepPhases(t *testing.T) {
	s := NewServer(nil)

	done := &pickState{done: true, items: []*photos.MediaItem{{ID: "x"}}}
	if _, _, phase, err := s.pollStep(done); err != nil || phase != "done" {
		t.Errorf("a done step should report phase done, got %q, err %v", phase, err)
	}

	fetching := &pickState{sessionID: "session-1", fetching: true}
	if _, _, phase, err := s.pollStep(fetching); err != nil || phase != "fetching" {
		t.Errorf("a fetching step should report phase fetching, got %q, err %v", phase, err)
	}

	empty := &pickState{}
	if _, _, phase, err := s.pollStep(empty); err != nil || phase != "waiting" {
		t.Errorf("a step with no session should report phase waiting, got %q, err %v", phase, err)
	}
}

func TestAlbumAdd(t *testing.T) {
	s := NewServer(nil)
	s.newPickerSession = func() (*photos.PickerSession, error) {
		return &photos.PickerSession{ID: "sess-add", PickerURI: "https://photos.google.com/picker/add"}, nil
	}
	s.album = pickState{sessionID: "sess-1", items: testSavedItems(2), done: true}
	rec := postJSON(t, s, "/api/album/add", `{}`)
	if rec.Code != 200 {
		t.Fatalf("album add should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(s.album.items) != 2 {
		t.Errorf("adding to the album should keep the picked items, got %d", len(s.album.items))
	}
	if s.album.pickerURI != "https://photos.google.com/picker/add/autoclose" {
		t.Errorf("album pickerURI = %q, want /autoclose suffix exactly once", s.album.pickerURI)
	}
	if !strings.Contains(rec.Body.String(), `"pickerUri":"https://photos.google.com/picker/add/autoclose"`) {
		t.Errorf("album add response = %s, want pickerUri with /autoclose", rec.Body.String())
	}
	if !s.album.appendMode || s.album.sessionID != "sess-add" || s.album.done {
		t.Errorf("adding should start an accumulating pick on the new session, got %+v", s.album)
	}
}

func TestReset(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{sessionID: "sess-album", items: testSavedItems(2), done: true}
	s.pictures = pickState{sessionID: "sess-pics", items: testSavedItems(1), done: true}
	if rec := postJSON(t, s, "/api/saved", `{"name":"Keep me","side":"album"}`); rec.Code != 200 {
		t.Fatalf("save should be 200, got %d", rec.Code)
	}
	rec := postJSON(t, s, "/api/reset", `{}`)
	if rec.Code != 200 {
		t.Fatalf("reset should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	st := getState(t, s)
	if st.Step != "album" || st.AlbumCount != 0 || st.PicturesCount != 0 {
		t.Errorf("reset should clear the comparison, got %+v", st)
	}
	if len(st.Saved) != 1 || st.Saved[0].Name != "Keep me" {
		t.Errorf("reset should keep the saved selections, got %+v", st.Saved)
	}
}

func TestStateExclusionFromQueryParams(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{sessionID: "sess-album", items: testSavedItems(1), done: true}
	s.pictures = pickState{sessionID: "sess-pics", items: testSavedItems(2), done: true}
	get := func(path string) (int, stateJSON) {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		var st stateJSON
		_ = json.Unmarshal(rec.Body.Bytes(), &st)
		return rec.Code, st
	}
	// No params: nothing excluded. The exclusion is URL state sent
	// per request; the server stores nothing between requests.
	if code, st := get("/api/state"); code != 200 || st.ExcludedCount != 0 {
		t.Errorf("no params: code %d excluded %d, want 200/0", code, st.ExcludedCount)
	}
	// Both test pictures were taken 2026-11-27.
	if code, st := get("/api/state?from=2026-11-27&to=2026-11-27"); code != 200 || st.ExcludedCount != 2 {
		t.Errorf("range covering the day: code %d excluded %d, want 200/2", code, st.ExcludedCount)
	}
	if code, st := get("/api/state?from=2026-11-28"); code != 200 || st.ExcludedCount != 0 {
		t.Errorf("open-ended after the day: code %d excluded %d, want 200/0", code, st.ExcludedCount)
	}
	if code, _ := get("/api/state?from=not-a-date"); code != http.StatusBadRequest {
		t.Errorf("bad date: code %d, want 400", code)
	}
	// The old exclude endpoints are gone.
	if rec := postJSON(t, s, "/api/pictures/exclude", `{"from":"2026-11-27","to":"2026-11-27"}`); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("old exclude endpoint: code %d, want 404/405", rec.Code)
	}
}

// Mounted in the app as step 3, the diff page ends with a continue
// link to labelling; standalone it has none.
func TestContinueLinkMountedOnly(t *testing.T) {
	get := func(s *Server) string {
		t.Helper()
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET / = %d, want 200", rec.Code)
		}
		return rec.Body.String()
	}
	standalone := NewServer(nil)
	if body := get(standalone); strings.Contains(body, "Continue to labelling") {
		t.Errorf("standalone diff page should not have a continue link")
	}
	mounted := NewServer(nil)
	mounted.SetRailRenderer(func() string { return "<div class=\"rail\"></div>" })
	if body := get(mounted); !strings.Contains(body, `<a class="continue" href="/label">Continue to labelling`) {
		t.Errorf("mounted diff page should end with a continue to labelling link")
	}
}

// Standalone, the shared quota header still renders: its state
// endpoint answers here and its link opens the app's quota page.
func TestQuotaHeaderStandalone(t *testing.T) {
	s := NewServer(nil)
	get := func(path string) (int, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec.Code, rec.Body.String()
	}
	// The header link is rendered by quotas-header.js from the
	// state quotasUrl (same-tab); the rail carries no quotas
	// item.
	if code, body := get("/"); code != http.StatusOK ||
		!strings.Contains(body, `<div data-quota-header></div>`) ||
		!strings.Contains(body, `src="quotas-header.js"`) ||
		strings.Contains(body, "rail-quotas") {
		t.Errorf("standalone page = %d, want quota header, no rail quotas item", code)
	}
	if code, body := get("/quotas-header.js"); code != http.StatusOK || !strings.Contains(body, "data-quota-header") {
		t.Errorf("GET /quotas-header.js = %d, want the shared component", code)
	}
	code, body := get("/api/quotas/state")
	if code != http.StatusOK || !strings.Contains(body, `"quotasUrl":"/quotas"`) {
		t.Errorf("GET /api/quotas/state = %d %s, want app quotasUrl", code, body)
	}
}

func TestMediaMapPrunesExpiredEntries(t *testing.T) {
	s := NewServer(nil)
	old := time.Now().Add(-2 * mediaRefTTL)
	s.media["old"] = mediaRef{baseURL: "https://example.com/old", addedAt: old}
	s.media["live"] = mediaRef{baseURL: "https://example.com/live", addedAt: time.Now()}
	// Access prunes the expired entry and reports it gone.
	s.mu.Lock()
	if _, ok := s.mediaRefLocked("old"); ok {
		t.Error("expired entry should not be returned")
	}
	if _, ok := s.mediaRefLocked("live"); !ok {
		t.Error("live entry should be returned")
	}
	s.mu.Unlock()
	if _, ok := s.media["old"]; ok {
		t.Error("expired entry should be pruned on access")
	}
	// Insert prunes expired entries too, bounding the map by live picks.
	s.media["stale"] = mediaRef{baseURL: "https://example.com/stale", addedAt: old}
	s.mu.Lock()
	s.registerMediaLocked(testSavedItems(1))
	s.mu.Unlock()
	if _, ok := s.media["stale"]; ok {
		t.Error("expired entry should be pruned on insert")
	}
	if _, ok := s.media["picker-1"]; !ok {
		t.Error("newly registered entry missing")
	}
}
