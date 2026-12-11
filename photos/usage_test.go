package photos

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUsageRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photos-usage.json")
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	if _, err := RecordUsage(path, now); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordUsage(path, now); err != nil {
		t.Fatal(err)
	}
	if got := LoadUsage(path).DayCount(now); got != 2 {
		t.Errorf("two recorded calls should count 2 today, got %d", got)
	}
	if got := LoadUsage(path).DayCount(now.Add(24 * time.Hour)); got != 0 {
		t.Errorf("tomorrow should count 0, got %d", got)
	}
	if got := LoadUsage(path).SinceDate(); got != "2026-12-10" {
		t.Errorf("since should be the first day counted, got %q", got)
	}
}

func TestUsageCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photos-usage.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := LoadUsage(path).DayCount(time.Now()); got != 0 {
		t.Errorf("a corrupt tally should count 0, got %d", got)
	}
}

type stubTransport struct {
	status int
}

func (s stubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: s.status, Body: http.NoBody, Header: make(http.Header)}, nil
}

func TestCountingTransportCountsLibraryOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photos-usage.json")
	tr := &CountingTransport{Next: stubTransport{status: 200}, Path: path}

	// A request to the Library host is counted.
	req, _ := http.NewRequest("GET", "https://photoslibrary.googleapis.com/v1/albums", nil)
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := LoadUsage(path).DayCount(time.Now()); got != 1 {
		t.Errorf("one Library call should count 1, got %d", got)
	}

	// A request to another host (Picker, token refresh) passes
	// through and is not counted.
	req, _ = http.NewRequest("GET", "https://photospicker.googleapis.com/v1/sessions/abc", nil)
	resp, err = tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := LoadUsage(path).DayCount(time.Now()); got != 1 {
		t.Errorf("a non-Library host should not be counted, got %d", got)
	}
}
