package photos

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// DailyFreeTierCalls is the Google Photos Library API free tier:
// 10,000 requests per project per day. The usage display measures
// against this.
const DailyFreeTierCalls = 10000

const DefaultUsagePath = "cache/photos-usage.json"

// Usage is the Photos Library API tally: one count per calendar day
// (local time), plus the date counting started. It is stored as plain
// JSON so it can be read — and, in a pinch, edited — by hand:
//
//	{
//	  "days": { "2026-12-10": 12 },
//	  "since": "2026-12-10"
//	}
//
// The Library quota resets daily, so there is no monthly count —
// unlike the Places tally, which measures against a monthly tier.
type Usage struct {
	Days  map[string]int `json:"days"`
	Since string         `json:"since,omitempty"`
}

func dayKey(t time.Time) string { return t.Format("2006-01-02") }

func (u *Usage) ensureMaps() {
	if u.Days == nil {
		u.Days = map[string]int{}
	}
}

// LoadUsage reads the tally at path. A missing file, an unreadable
// file, or a corrupt one all return an empty tally — a bad file never
// stops the tool, it just restarts the count from zero.
func LoadUsage(path string) Usage {
	var u Usage
	data, err := os.ReadFile(path)
	if err != nil {
		return u
	}
	if err := json.Unmarshal(data, &u); err != nil {
		return Usage{}
	}
	u.ensureMaps()
	return u
}

func (u Usage) save(path string) error {
	u.ensureMaps()
	data, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWrite(path, data, ".photos-usage-*.tmp")
}

// atomicWrite writes data to path atomically: temp file in the same
// directory, then rename, so a crash mid-write never leaves a
// half-written file. On any failure the temp file is removed.
func atomicWrite(path string, data []byte, tmpPattern string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

func (u Usage) DayCount(t time.Time) int { return u.Days[dayKey(t)] }

// SinceDate returns the date counting started ("2006-01-02"), or ""
// when nothing has been counted yet. It prefers the stored value and
// falls back to the earliest recorded day, so a tally that predates
// the Since field still reports something sensible.
func (u Usage) SinceDate() string {
	if u.Since != "" {
		return u.Since
	}
	earliest := ""
	for d := range u.Days {
		if earliest == "" || d < earliest {
			earliest = d
		}
	}
	return earliest
}

func (u Usage) SinceDisplay() string {
	since := u.SinceDate()
	if since == "" {
		return ""
	}
	if t, err := time.Parse("2006-01-02", since); err == nil {
		return t.Format("Jan 2, 2006")
	}
	return since
}

var usageMu sync.Mutex

// RecordUsage adds one call to the tally for now (today) and saves
// it, returning the tally afterwards. A save failure is returned, but
// the in-memory tally still counts the call.
func RecordUsage(path string, now time.Time) (Usage, error) {
	usageMu.Lock()
	defer usageMu.Unlock()
	u := LoadUsage(path)
	u.ensureMaps()
	u.Days[dayKey(now)]++
	if u.Since == "" {
		u.Since = dayKey(now)
	}
	if err := u.save(path); err != nil {
		return u, err
	}
	return u, nil
}

// SeedUsage sets today's count to count — overwriting whatever was
// there, never adding — so the tally can start from the real total
// read out of the Cloud Console (e.g. after moving to a new machine
// without the cache files). Since is set to the seed day when it is
// still empty, so the "counting since" note reflects the seed. A
// negative count is rejected and nothing is written. Mirrors
// suggest.SeedUsage for the Places tally.
func SeedUsage(path string, count int, now time.Time) (Usage, error) {
	if count < 0 {
		return Usage{}, fmt.Errorf("usage count must not be negative, got %d", count)
	}
	usageMu.Lock()
	defer usageMu.Unlock()
	u := LoadUsage(path)
	u.ensureMaps()
	u.Days[dayKey(now)] = count
	if u.Since == "" {
		u.Since = dayKey(now)
	}
	if err := u.save(path); err != nil {
		return u, err
	}
	return u, nil
}

// libraryAPIHost is the only host that counts against the Library API
// daily quota. Picker calls go to photospicker.googleapis.com and
// token refreshes to oauth2.googleapis.com — neither counts — so the
// tally filters by host instead of counting every request the client
// makes.
const libraryAPIHost = "photoslibrary.googleapis.com"

// CountingTransport is an http.RoundTripper that counts each Library
// API request against the persistent tally at Path, then passes the
// request through unchanged. A tally failure never fails the request:
// the call still counts in memory for the response, and the disk
// tally just misses one.
type CountingTransport struct {
	Next http.RoundTripper
	Path string
}

func countsHost(host string) bool { return host == libraryAPIHost }

func (t *CountingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.Next.RoundTrip(req)
	if req.URL != nil && countsHost(req.URL.Host) {
		_, _ = RecordUsage(t.Path, time.Now())
	}
	return resp, err
}

// CountUsage wraps the client's transport so every Library API call
// it makes is counted against the persistent tally at path. Call it
// once at startup, before any requests are in flight.
func (m *Client) CountUsage(path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usagePath = path
	if m.httpClient == nil {
		return
	}
	next := m.httpClient.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	m.httpClient.Transport = &CountingTransport{Next: next, Path: path}
}

// UsageToday is the tally for today, for display: how many Library
// API calls have been made today, against the daily free tier.
func UsageToday(path string) (today, limit int) {
	return LoadUsage(path).DayCount(time.Now()), DailyFreeTierCalls
}
