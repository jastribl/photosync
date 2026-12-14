package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jastribl/photosync/suggest"
)

// The health endpoint is how the Mac launchers tell an already
// running Photosync apart from another process on the port.
func TestHealthEndpoint(t *testing.T) {
	s := newTestServer(t, t.TempDir(), suggest.NewStubClient())
	status, body := getJSON(t, s, "/api/health")
	if status != http.StatusOK || body["ok"] != true || body["app"] != "photosync" {
		t.Fatalf("GET /api/health = %d %v, want 200 ok photosync", status, body)
	}
}

// The rail Quit button posts with the custom header and a
// same-origin Origin; that triggers the graceful shutdown serve()
// wired in. Anything else — no header (a cross-origin form post
// cannot set one), or a foreign Origin — is refused and the
// server keeps running.
func TestShutdownEndpoint(t *testing.T) {
	s := newTestServer(t, t.TempDir(), suggest.NewStubClient())
	stopped := make(chan struct{}, 4)
	s.shutdown = func() { stopped <- struct{}{} }

	post := func(headers map[string]string) int {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8768/api/shutdown", nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		var body map[string]any
		_ = json.NewDecoder(rec.Result().Body).Decode(&body)
		return rec.Code
	}

	if code := post(nil); code != http.StatusForbidden {
		t.Fatalf("no header: got %d, want 403", code)
	}
	if code := post(map[string]string{"X-Photosync-Quit": "1", "Origin": "https://evil.example"}); code != http.StatusForbidden {
		t.Fatalf("foreign origin: got %d, want 403", code)
	}
	select {
	case <-stopped:
		t.Fatal("refused quit still triggered shutdown")
	default:
	}

	if code := post(map[string]string{"X-Photosync-Quit": "1", "Origin": "http://127.0.0.1:8768"}); code != http.StatusOK {
		t.Fatalf("same-origin quit: got %d, want 200", code)
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("accepted quit did not trigger shutdown")
	}
}

// Every page's rail carries the Quit button (the shared rail
// renderer), so the server can be closed from any page.
func TestRailHasQuitButton(t *testing.T) {
	s := newTestServer(t, t.TempDir(), suggest.NewStubClient())
	rail := s.stepNav("sort")
	if !strings.Contains(rail, `data-photosync-quit`) || !strings.Contains(rail, "Quit Photosync") {
		t.Fatalf("rail missing Quit button:\n%s", rail)
	}
}
