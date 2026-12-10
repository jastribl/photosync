package photos

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIsInvalidMediaItemID(t *testing.T) {
	missing := &ErrorResponse{Code: 400, Status: "INVALID_ARGUMENT", Message: "Invalid media item ID."}
	if !IsInvalidMediaItemID(missing) {
		t.Error("the observed missing-anchor error should classify as invalid media item ID")
	}
	otherStatus := &ErrorResponse{Code: 403, Status: "PERMISSION_DENIED", Message: "Invalid media item ID."}
	if IsInvalidMediaItemID(otherStatus) {
		t.Error("a different status should not classify as invalid media item ID")
	}
	otherMessage := &ErrorResponse{Code: 400, Status: "INVALID_ARGUMENT", Message: "Something else went wrong."}
	if IsInvalidMediaItemID(otherMessage) {
		t.Error("a different message should not classify as invalid media item ID")
	}
	if IsInvalidMediaItemID(fmt.Errorf("network error")) {
		t.Error("a plain error should not classify as invalid media item ID")
	}
	if IsInvalidMediaItemID(nil) {
		t.Error("a nil error should not classify as invalid media item ID")
	}
	wrapped := fmt.Errorf("add failed: %w", missing)
	if !IsInvalidMediaItemID(wrapped) {
		t.Error("a wrapped missing-anchor error should still classify")
	}
	var apiErr *ErrorResponse
	if !errors.As(missing, &apiErr) {
		t.Error("ErrorResponse should implement error so callers can unwrap it")
	}
}

// apiErrorJSON renders an API error body: {"error": {"code": ..., "status": ..., "message": ...}}.
func apiErrorJSON(code int, status, message string) string {
	return fmt.Sprintf(`{"error": {"code": %d, "status": %q, "message": %q}}`, code, status, message)
}

const addEnrichmentSuccessJSON = `{"enrichmentItem": {"id": "enrich-1"}}`

// retryTestServer returns a client pointed at a local server that
// answers addEnrichment calls from scripted bodies, plus a counter of
// calls made. Bodies are served in order; once the script runs out,
// the last body repeats.
func retryTestServer(t *testing.T, bodies []string, statuses []int) (*Client, *int) {
	t.Helper()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		i := calls - 1
		if i >= len(bodies) {
			i = len(bodies) - 1
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statuses[i])
		fmt.Fprint(w, bodies[i])
	}))
	t.Cleanup(srv.Close)
	oldBase := photosAPIBase
	photosAPIBase = srv.URL
	t.Cleanup(func() { photosAPIBase = oldBase })
	return &Client{httpClient: srv.Client()}, &calls
}

// stubSleep records the durations the retry loop sleeps for instead of
// really sleeping, silences the retry log lines, and restores both when
// the test ends.
func stubSleep(t *testing.T) *[]time.Duration {
	t.Helper()
	var slept []time.Duration
	oldSleep := sleep
	sleep = func(d time.Duration) { slept = append(slept, d) }
	t.Cleanup(func() { sleep = oldSleep })
	oldLog := log.Writer()
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(oldLog) })
	return &slept
}

func TestFastBackoff(t *testing.T) {
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second, 8 * time.Second}
	for i, w := range want {
		if got := fastBackoff(i + 1); got != w {
			t.Errorf("fastBackoff(%d): got %s, want %s", i+1, got, w)
		}
	}
}

func TestRateLimitDelay(t *testing.T) {
	for i := 0; i < 20; i++ {
		d := rateLimitDelay()
		if d < 30*time.Second || d > 35*time.Second {
			t.Errorf("rateLimitDelay should be 30-35s, got %s", d)
		}
	}
}

func TestAddTextEnrichment_RateLimitThenSuccess(t *testing.T) {
	rateLimit := apiErrorJSON(429, "RESOURCE_EXHAUSTED", "Quota exceeded for quota metric 'Requests' and limit 'Requests per minute' of service 'photoslibrary.googleapis.com'.")
	client, calls := retryTestServer(t, []string{rateLimit, rateLimit, addEnrichmentSuccessJSON}, []int{429, 429, 200})
	slept := stubSleep(t)
	resp, err := client.AddTextEnrichmentToAlbum("album-1", &MediaItem{ID: "photo-1"}, "2026-11-27 - Araf")
	if err != nil {
		t.Fatalf("expected success after rate-limit retries, got %v", err)
	}
	if resp.EnrichmentItem == nil || resp.EnrichmentItem.ID != "enrich-1" {
		t.Errorf("unexpected response: %+v", resp)
	}
	if *calls != 3 {
		t.Errorf("expected 3 calls, got %d", *calls)
	}
	if len(*slept) != 2 {
		t.Fatalf("expected 2 sleeps, got %d", len(*slept))
	}
	for _, d := range *slept {
		if d < 30*time.Second || d > 35*time.Second {
			t.Errorf("rate-limit wait should be 30-35s, got %s", d)
		}
	}
}

func TestAddTextEnrichment_DailyQuotaFailsFast(t *testing.T) {
	daily := apiErrorJSON(429, "RESOURCE_EXHAUSTED", "Quota exceeded for quota metric 'Requests' and limit 'Requests per day' of service 'photoslibrary.googleapis.com'.")
	client, calls := retryTestServer(t, []string{daily}, []int{429})
	slept := stubSleep(t)
	_, err := client.AddTextEnrichmentToAlbum("album-1", &MediaItem{ID: "photo-1"}, "2026-11-27 - Araf")
	if err == nil {
		t.Fatal("expected an error for the daily quota")
	}
	if !strings.Contains(err.Error(), "daily") {
		t.Errorf("error should name the daily quota, got %v", err)
	}
	if *calls != 1 {
		t.Errorf("daily quota should not retry: expected 1 call, got %d", *calls)
	}
	if len(*slept) != 0 {
		t.Errorf("daily quota should not sleep, got %d sleeps", len(*slept))
	}
}

func TestAddTextEnrichment_ServerErrorThenSuccess(t *testing.T) {
	unavailable := apiErrorJSON(503, "UNAVAILABLE", "The service is currently unavailable.")
	client, calls := retryTestServer(t, []string{unavailable, unavailable, addEnrichmentSuccessJSON}, []int{503, 503, 200})
	slept := stubSleep(t)
	_, err := client.AddTextEnrichmentToAlbum("album-1", &MediaItem{ID: "photo-1"}, "2026-11-27 - Araf")
	if err != nil {
		t.Fatalf("expected success after server-error retries, got %v", err)
	}
	if *calls != 3 {
		t.Errorf("expected 3 calls, got %d", *calls)
	}
	want := []time.Duration{time.Second, 2 * time.Second}
	if len(*slept) != len(want) {
		t.Fatalf("expected sleeps %v, got %v", want, *slept)
	}
	for i, d := range want {
		if (*slept)[i] != d {
			t.Errorf("sleep %d: got %s, want %s", i, (*slept)[i], d)
		}
	}
}

func TestAddTextEnrichment_RateLimitExhausted(t *testing.T) {
	rateLimit := apiErrorJSON(429, "RESOURCE_EXHAUSTED", "Quota exceeded for quota metric 'Requests' and limit 'Requests per minute' of service 'photoslibrary.googleapis.com'.")
	client, calls := retryTestServer(t, []string{rateLimit}, []int{429})
	slept := stubSleep(t)
	_, err := client.AddTextEnrichmentToAlbum("album-1", &MediaItem{ID: "photo-1"}, "2026-11-27 - Araf")
	if err == nil {
		t.Fatal("expected an error after exhausting rate-limit retries")
	}
	if !strings.Contains(err.Error(), "rate-limited") {
		t.Errorf("error should say rate-limited, got %v", err)
	}
	if *calls != 1+maxRateLimitRetries {
		t.Errorf("expected %d calls, got %d", 1+maxRateLimitRetries, *calls)
	}
	if len(*slept) != maxRateLimitRetries {
		t.Errorf("expected %d sleeps, got %d", maxRateLimitRetries, len(*slept))
	}
}

func TestAddTextEnrichment_AnchorMissNoRetry(t *testing.T) {
	missing := apiErrorJSON(400, "INVALID_ARGUMENT", "Invalid media item ID.")
	client, calls := retryTestServer(t, []string{missing}, []int{400})
	slept := stubSleep(t)
	_, err := client.AddTextEnrichmentToAlbum("album-1", &MediaItem{ID: "photo-1"}, "2026-11-27 - Araf")
	if err == nil {
		t.Fatal("expected the anchor-miss error")
	}
	if !IsInvalidMediaItemID(err) {
		t.Errorf("error should still classify as an anchor miss, got %v", err)
	}
	if *calls != 1 {
		t.Errorf("anchor miss should not retry: expected 1 call, got %d", *calls)
	}
	if len(*slept) != 0 {
		t.Errorf("anchor miss should not sleep, got %d sleeps", len(*slept))
	}
}

func TestAddTextEnrichment_BadResponseRetriesFast(t *testing.T) {
	client, calls := retryTestServer(t, []string{"not json", "not json", addEnrichmentSuccessJSON}, []int{200, 200, 200})
	slept := stubSleep(t)
	_, err := client.AddTextEnrichmentToAlbum("album-1", &MediaItem{ID: "photo-1"}, "2026-11-27 - Araf")
	if err != nil {
		t.Fatalf("expected success after bad-response retries, got %v", err)
	}
	if *calls != 3 {
		t.Errorf("expected 3 calls, got %d", *calls)
	}
	want := []time.Duration{time.Second, 2 * time.Second}
	if len(*slept) != len(want) {
		t.Fatalf("expected sleeps %v, got %v", want, *slept)
	}
	for i, d := range want {
		if (*slept)[i] != d {
			t.Errorf("sleep %d: got %s, want %s", i, (*slept)[i], d)
		}
	}
}
