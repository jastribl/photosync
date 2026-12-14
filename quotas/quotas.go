// Package quotas is the shared view of the two tracked API
// tallies — the Photos Library API daily count
// (cache/photos-usage.json, photos.Usage) and the Places Nearby
// Search monthly count (cache/places-usage.json, suggest.Usage).
// One state shape feeds the quota header on every page and the
// API quotas management page, served by the photosync app and by
// the standalone tools alike so the numbers cannot drift between
// pages. The Picker API quota (100,000 requests/minute) is not
// tracked; it is effectively unlimited at this app's volume.
package quotas

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"sort"
	"time"

	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/suggest"
)

// Console quota pages, one per API. No project ID is hardcoded:
// the console asks for (or remembers) the project, and the page
// reminds the user to select the right one.
const (
	LibraryConsoleURL = "https://console.cloud.google.com/apis/api/photoslibrary.googleapis.com/quotas"
	PlacesConsoleURL  = "https://console.cloud.google.com/apis/api/places.googleapis.com/quotas"
)

// AppURL is the quota management page in the photosync app, for
// standalone/backup tools whose own server does not host it (the
// app's default port, like their rail links back to the steps).
const AppURL = "http://127.0.0.1:8768/quotas"

// ManageAlbumsAppURL is Manage Albums in the photosync app, for
// the low-stock badge on standalone/backup tools.
const ManageAlbumsAppURL = "http://127.0.0.1:8768/createalbum/"

type HistoryEntry struct {
	Period  string `json:"period"`  // "2026-12-12" or "2026-12"
	Display string `json:"display"` // "Dec 12, 2026" or "Dec 2026"
	Count   int    `json:"count"`
}

type View struct {
	ID            string         `json:"id"` // "library" or "places"
	Name          string         `json:"name"`
	CountsAgainst string         `json:"countsAgainst"`
	PeriodLabel   string         `json:"periodLabel"` // "today" / "this month"
	PeriodDisplay string         `json:"periodDisplay"`
	Count         int            `json:"count"`
	Limit         int            `json:"limit"`
	Warning       bool           `json:"warning"` // at or past 80% of the limit
	CacheFile     string         `json:"cacheFile"`
	ConsoleURL    string         `json:"consoleUrl"`
	SinceDisplay  string         `json:"sinceDisplay,omitempty"`
	History       []HistoryEntry `json:"history"`
}

// history flattens a per-period tally map into newest-first
// entries, capped at max. Period keys sort lexicographically in
// both tally formats ("2006-01-02" days, "2006-01" months).
func history(counts map[string]int, max int, display func(string) string) []HistoryEntry {
	periods := make([]string, 0, len(counts))
	for p := range counts {
		periods = append(periods, p)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(periods)))
	if len(periods) > max {
		periods = periods[:max]
	}
	entries := make([]HistoryEntry, 0, len(periods))
	for _, p := range periods {
		entries = append(entries, HistoryEntry{Period: p, Display: display(p), Count: counts[p]})
	}
	return entries
}

func dayDisplay(period string) string {
	if t, err := time.Parse("2006-01-02", period); err == nil {
		return t.Format("Jan 2, 2006")
	}
	return period
}

func monthDisplay(period string) string {
	if t, err := time.Parse("2006-01", period); err == nil {
		return t.Format("Jan 2006")
	}
	return period
}

// State reads both tallies fresh from disk, so every display shows
// what is stored right now.
func State(libraryPath, placesPath string, now time.Time) []View {
	library := photos.LoadUsage(libraryPath)
	libraryToday := library.DayCount(now)

	places := suggest.LoadUsage(placesPath)
	placesMonth := places.MonthCount(now)

	return []View{
		{
			ID:            "library",
			Name:          "Photos Library API",
			CountsAgainst: "Every Library API request — listing albums, adding labels, creating albums. Picker calls and token refreshes do not count.",
			PeriodLabel:   "today",
			PeriodDisplay: now.Format("Jan 2, 2006"),
			Count:         libraryToday,
			Limit:         photos.DailyFreeTierCalls,
			Warning:       libraryToday >= photos.DailyFreeTierCalls*4/5,
			CacheFile:     filepath.Base(libraryPath),
			ConsoleURL:    LibraryConsoleURL,
			SinceDisplay:  library.SinceDisplay(),
			History:       history(library.Days, 7, dayDisplay),
		},
		{
			ID:            "places",
			Name:          "Places API (New) — Nearby Search",
			CountsAgainst: "Every real Nearby Search (Pro) from the Name step. Cached lookups and stub mode do not count.",
			PeriodLabel:   "this month",
			PeriodDisplay: now.Format("Jan 2006"),
			Count:         placesMonth,
			Limit:         suggest.MonthlyFreeTierCalls,
			Warning:       placesMonth >= suggest.MonthlyFreeTierCalls*4/5,
			CacheFile:     filepath.Base(placesPath),
			ConsoleURL:    PlacesConsoleURL,
			SinceDisplay:  places.SinceDisplay(),
			History:       history(places.Months, 6, monthDisplay),
		},
	}
}

// Stock is the pre-created album stock as the rail's low-stock
// badge needs it, riding along in the header state poll so the
// badge stays live on every page (Dec 13, 2026: it was missing
// at 4 of 6 on Manage Albums, and only the Label page updated it
// live). Ready is meaningful only when Known; an unknown count
// (album cache never loaded, or a standalone tool with no cache
// access) never warns. Low is the caller's threshold verdict
// (createalbumui.StockLow) so the threshold has one definition.
type Stock struct {
	Ready           int    `json:"ready"`
	Known           bool   `json:"known"`
	Low             bool   `json:"low"`
	Total           int    `json:"total"`
	ManageAlbumsURL string `json:"manageAlbumsUrl,omitempty"`
}

// Handler serves the shared quota state JSON the header polls:
// {"ok":true,"quotas":[...],"quotasUrl":...,"stock":{...},
// "authExpired":bool}. quotasURL is where the header's link opens
// the management page — "/quotas" in the app, AppURL from
// standalone/backup tools. stock supplies the low-stock badge
// state; nil means the count is unknown here and no badge ever
// shows. The provider is expected to warm the album cache load in
// the background when it is not loaded yet, so a cold start's
// badge appears on a later poll without navigation. authExpired
// supplies the sign-in-expired banner state (photos.Client);
// nil means never expired here.
func Handler(libraryPath, placesPath, quotasURL string, stock func() Stock, authExpired func() bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st := Stock{}
		if stock != nil {
			st = stock()
		}
		expired := authExpired != nil && authExpired()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "quotas": State(libraryPath, placesPath, time.Now()), "quotasUrl": quotasURL,
			"stock": st, "authExpired": expired,
		})
	}
}
