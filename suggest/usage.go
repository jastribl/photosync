package suggest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// MonthlyFreeTierCalls is the Google Places API (New) free tier for
// Nearby Search (Pro): 5,000 calls per month per billing account,
// then $32 per 1,000. The usage display measures against this.
const MonthlyFreeTierCalls = 5000

// DefaultUsagePath is where the Places usage tally lives, relative to
// the working directory the tool runs from (the repo root, like
// config/config.json). cache/ is gitignored, so the tally is local
// state, never committed.
const DefaultUsagePath = "cache/places-usage.json"

// Usage is the Places Nearby Search tally: one count per calendar
// month and one per day (local time), plus the date counting started.
// It is stored as plain JSON so it can be read — and, in a pinch,
// edited — by hand:
//
//	{
//	  "months": { "2026-12": 154 },
//	  "days": { "2026-12-09": 12 },
//	  "since": "2026-12-09"
//	}
type Usage struct {
	Months map[string]int `json:"months"`
	Days   map[string]int `json:"days"`
	Since  string         `json:"since,omitempty"`
}

func monthKey(t time.Time) string { return t.Format("2006-01") }
func dayKey(t time.Time) string   { return t.Format("2006-01-02") }

func (u *Usage) ensureMaps() {
	if u.Months == nil {
		u.Months = map[string]int{}
	}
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

// save writes the tally atomically: temp file in the same directory,
// then rename, so a crash mid-write never leaves a half-written file.
func (u Usage) save(path string) error {
	u.ensureMaps()
	data, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".places-usage-*.tmp")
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

// MonthCount returns the calls recorded for t's calendar month.
func (u Usage) MonthCount(t time.Time) int { return u.Months[monthKey(t)] }

// DayCount returns the calls recorded for t's calendar day.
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

// SinceDisplay renders SinceDate as "Dec 9, 2026", or "" when unknown.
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

// RecordUsage adds one call to the tally for now (this month and
// today) and saves it, returning the tally afterwards. A save failure
// is returned, but the in-memory tally still counts the call.
func RecordUsage(path string, now time.Time) (Usage, error) {
	usageMu.Lock()
	defer usageMu.Unlock()
	u := LoadUsage(path)
	u.ensureMaps()
	u.Months[monthKey(now)]++
	u.Days[dayKey(now)]++
	if u.Since == "" {
		u.Since = dayKey(now)
	}
	if err := u.save(path); err != nil {
		return u, err
	}
	return u, nil
}

// SeedUsage sets this month's count to count — overwriting whatever
// was there, never adding — so the tally can start from the real
// total read out of the Cloud Console. The day count is left alone:
// the seeded total covers the whole month so far, not today. Since is
// set to the seed day when it is still empty, so the "counting since"
// note reflects the seed. A negative count is rejected and nothing is
// written.
func SeedUsage(path string, count int, now time.Time) (Usage, error) {
	if count < 0 {
		return Usage{}, fmt.Errorf("usage count must not be negative, got %d", count)
	}
	usageMu.Lock()
	defer usageMu.Unlock()
	u := LoadUsage(path)
	u.ensureMaps()
	u.Months[monthKey(now)] = count
	if u.Since == "" {
		u.Since = dayKey(now)
	}
	if err := u.save(path); err != nil {
		return u, err
	}
	return u, nil
}
