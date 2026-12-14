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
	for _, tc := range []struct {
		name  string
		item  *photos.MediaItem
		thumb string
		full  string
	}{
		{"photo", &photos.MediaItem{ID: "picker-id-1", BaseURL: "https://example.com/photo", MimeType: "image/jpeg"},
			"api/thumb?item=picker-id-1", "api/thumb?item=picker-id-1&w=1600"},
		{"video frame", &photos.MediaItem{ID: "picker-id-2", BaseURL: "https://example.com/video", MimeType: "video/mp4"},
			"api/thumb?item=picker-id-2&w=400&h=300&no=1", "api/thumb?item=picker-id-2&w=1600&h=1200&no=1"},
		{"no base URL", &photos.MediaItem{ID: "picker-id-3", MimeType: "image/jpeg"}, "", ""},
	} {
		if got := thumbURL(tc.item); got != tc.thumb {
			t.Errorf("%s thumb = %q, want %q", tc.name, got, tc.thumb)
		}
		if got := fullURL(tc.item); got != tc.full {
			t.Errorf("%s full = %q, want %q", tc.name, got, tc.full)
		}
	}
}

// The thumbnail proxy fetches the sized base URL with the token
// (default width, requested width, video frame params) and streams
// the bytes through; an unknown item is a 404.
func TestHandleThumb(t *testing.T) {
	fakeJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}
	for _, tc := range []struct {
		name, itemID, baseURL, query, wantFetch string
		wantCode                                int
	}{
		{"default width", "picker-id-1", "https://example.com/photo", "", "https://example.com/photo=w400", http.StatusOK},
		{"requested width", "picker-id-1", "https://example.com/photo", "&w=1600", "https://example.com/photo=w1600", http.StatusOK},
		{"video frame", "picker-id-2", "https://example.com/video", "&w=400&h=300&no=1", "https://example.com/video=w400-h300-no", http.StatusOK},
		{"unknown item", "nope", "", "", "", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewServer(nil)
			s.fetchMedia = func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != tc.wantFetch {
					t.Errorf("proxy fetch = %q, want %q", req.URL.String(), tc.wantFetch)
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
					Body:       io.NopCloser(bytes.NewReader(fakeJPEG)),
				}, nil
			}
			if tc.baseURL != "" {
				s.media[tc.itemID] = mediaRef{baseURL: tc.baseURL, sessionID: "session-1"}
			}
			req := httptest.NewRequest("GET", "/api/thumb?item="+tc.itemID+tc.query, nil)
			rec := httptest.NewRecorder()
			s.handleThumb(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("code = %d, want %d: %s", rec.Code, tc.wantCode, rec.Body.String())
			}
			if tc.wantCode == http.StatusOK {
				if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
					t.Errorf("Content-Type = %q, want image/jpeg", ct)
				}
				if !bytes.Equal(rec.Body.Bytes(), fakeJPEG) {
					t.Error("thumbnail bytes were not passed through")
				}
			}
		})
	}
}

func TestPollStepPhases(t *testing.T) {
	s := NewServer(nil)
	for _, tc := range []struct {
		name string
		pick *pickState
		want string
	}{
		{"done", &pickState{Done: true, Items: []*photos.MediaItem{{ID: "x"}}}, "done"},
		{"fetching", &pickState{SessionID: "session-1", Fetching: true}, "fetching"},
		{"no session", &pickState{}, "waiting"},
	} {
		if _, _, phase, err := s.pollStep(tc.pick); err != nil || phase != tc.want {
			t.Errorf("%s: phase %q err %v, want %q", tc.name, phase, err, tc.want)
		}
	}
}

func TestAlbumAdd(t *testing.T) {
	s := NewServer(nil)
	s.newPickerSession = func() (*photos.PickerSession, error) {
		return &photos.PickerSession{ID: "sess-add", PickerURI: "https://photos.google.com/picker/add"}, nil
	}
	s.album = pickState{SessionID: "sess-1", Items: testSavedItems(2), Done: true}
	rec := postJSON(t, s, "/api/album/add", `{}`)
	if rec.Code != 200 {
		t.Fatalf("album add should be 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(s.album.Items) != 2 {
		t.Errorf("adding to the album should keep the picked items, got %d", len(s.album.Items))
	}
	if s.album.PickerURI != "https://photos.google.com/picker/add/autoclose" {
		t.Errorf("album pickerURI = %q, want /autoclose suffix exactly once", s.album.PickerURI)
	}
	if !strings.Contains(rec.Body.String(), `"pickerUri":"https://photos.google.com/picker/add/autoclose"`) {
		t.Errorf("album add response = %s, want pickerUri with /autoclose", rec.Body.String())
	}
	if !s.album.Append || s.album.SessionID != "sess-add" || s.album.Done {
		t.Errorf("adding should start an accumulating pick on the new session, got %+v", s.album)
	}
}

func TestReset(t *testing.T) {
	s := testSavedServer(t)
	s.album = pickState{SessionID: "sess-album", Items: testSavedItems(2), Done: true}
	s.pictures = pickState{SessionID: "sess-pics", Items: testSavedItems(1), Done: true}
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
	s.album = pickState{SessionID: "sess-album", Items: testSavedItems(1), Done: true}
	s.pictures = pickState{SessionID: "sess-pics", Items: testSavedItems(2), Done: true}
	get := func(path string) (int, stateJSON) {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		var st stateJSON
		_ = json.Unmarshal(rec.Body.Bytes(), &st)
		return rec.Code, st
	}
	// Both test pictures were taken 2026-11-27.
	for _, tc := range []struct {
		name, path string
		wantCode   int
		wantExcl   int
	}{
		{"no params", "/api/state", 200, 0},
		{"range covering the day", "/api/state?from=2026-11-27&to=2026-11-27", 200, 2},
		{"open-ended after the day", "/api/state?from=2026-11-28", 200, 0},
		{"bad date", "/api/state?from=not-a-date", http.StatusBadRequest, 0},
	} {
		if code, st := get(tc.path); code != tc.wantCode || st.ExcludedCount != tc.wantExcl {
			t.Errorf("%s: code %d excluded %d, want %d/%d", tc.name, code, st.ExcludedCount, tc.wantCode, tc.wantExcl)
		}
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
