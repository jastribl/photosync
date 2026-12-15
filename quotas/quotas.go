// Package quotas is the shared view of the four tracked API
// tallies — the Photos Library API daily count
// (cache/photos-usage.json, photos.Usage), the Places Nearby
// Search monthly count (cache/places-usage.json, suggest.Usage),
// the Geocoding reverse-lookup monthly count
// (cache/geocoding-usage.json, also suggest.Usage), and the
// Maps JavaScript API map-load monthly count
// (cache/maps-js-usage.json). The pinned header shows the first
// three (View.Header; Justin pinned geocoding there Dec 14,
// 2026 — there is space, may remove later); map loads live on
// the quotas page only — a fourth bar would clutter every page
// for a 10,000/month Essentials quota naming barely dents.
// One state shape feeds the quota header on every page and the
// API quotas management page, served by the photosync app and by
// the standalone tools alike so the numbers cannot drift between
// pages. The Picker API quota (100,000 requests/minute) is not
// tracked; it is effectively unlimited at this app's volume. Only
// the current period is displayed (history lists were cut Dec 13,
// 2026); the stored per-period maps stay on disk — tiny, and they
// are the seeding/verification record.
package quotas

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"time"

	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/suggest"
)

// Console quota pages, one per API. No project ID is hardcoded:
// the console asks for (or remembers) the project, and the page
// reminds the user to select the right one.
const (
	LibraryConsoleURL   = "https://console.cloud.google.com/apis/api/photoslibrary.googleapis.com/quotas"
	PlacesConsoleURL    = "https://console.cloud.google.com/apis/api/places.googleapis.com/quotas"
	GeocodingConsoleURL = "https://console.cloud.google.com/apis/api/geocoding-backend.googleapis.com/quotas"
	MapsJSConsoleURL    = "https://console.cloud.google.com/apis/api/maps-backend.googleapis.com/quotas"
)

type View struct {
	ID string `json:"id"` // "library", "places", "geocoding", or "mapsjs"
	// Header marks the tallies the pinned header shows; the
	// quotas page shows all of them.
	Header        bool   `json:"header,omitempty"`
	Name          string `json:"name"`
	CountsAgainst string `json:"countsAgainst"`
	PeriodLabel   string `json:"periodLabel"` // "today" / "this month"
	PeriodDisplay string `json:"periodDisplay"`
	Count         int    `json:"count"`
	Limit         int    `json:"limit"`
	Warning       bool   `json:"warning"` // at or past 80% of the limit
	CacheFile     string `json:"cacheFile"`
	ConsoleURL    string `json:"consoleUrl"`
	SinceDisplay  string `json:"sinceDisplay,omitempty"`
}

// State reads the tallies fresh from disk, so every display shows
// what is stored right now.
func State(libraryPath, placesPath, geocodingPath, mapsJSPath string, now time.Time) []View {
	library := photos.LoadUsage(libraryPath)
	libraryToday := library.DayCount(now)

	places := suggest.LoadUsage(placesPath)
	placesMonth := places.MonthCount(now)

	geocoding := suggest.LoadUsage(geocodingPath)
	geocodingMonth := geocoding.MonthCount(now)

	mapsJS := suggest.LoadUsage(mapsJSPath)
	mapsJSMonth := mapsJS.MonthCount(now)

	return []View{
		{
			ID:            "library",
			Header:        true,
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
		},
		{
			ID:            "places",
			Header:        true,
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
		},
		{
			ID:            "geocoding",
			Header:        true,
			Name:          "Geocoding API — reverse lookups",
			CountsAgainst: "Every real reverse-geocode lookup from the Name step (area label + fallback candidate). Cached lookups do not count.",
			PeriodLabel:   "this month",
			PeriodDisplay: now.Format("Jan 2006"),
			Count:         geocodingMonth,
			Limit:         suggest.MonthlyGeocodingFreeTierCalls,
			Warning:       geocodingMonth >= suggest.MonthlyGeocodingFreeTierCalls*4/5,
			CacheFile:     filepath.Base(geocodingPath),
			ConsoleURL:    GeocodingConsoleURL,
			SinceDisplay:  geocoding.SinceDisplay(),
		},
		{
			ID:            "mapsjs",
			Name:          "Maps JavaScript API — map loads",
			CountsAgainst: "Every cluster map created on the Name step (one per stop shown; re-renders reuse the map and do not count). Shown here only, not in the header.",
			PeriodLabel:   "this month",
			PeriodDisplay: now.Format("Jan 2006"),
			Count:         mapsJSMonth,
			Limit:         suggest.MonthlyMapsJSFreeTierLoads,
			Warning:       mapsJSMonth >= suggest.MonthlyMapsJSFreeTierLoads*4/5,
			CacheFile:     filepath.Base(mapsJSPath),
			ConsoleURL:    MapsJSConsoleURL,
			SinceDisplay:  mapsJS.SinceDisplay(),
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
// (managealbums.StockLow) so the threshold has one definition.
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
// the management page ("/quotas"). stock supplies the low-stock badge
// state; nil means the count is unknown here and no badge ever
// shows. The provider is expected to warm the album cache load in
// the background when it is not loaded yet, so a cold start's
// badge appears on a later poll without navigation. authExpired
// supplies the sign-in-expired banner state (photos.Client);
// nil means never expired here.
func Handler(libraryPath, placesPath, geocodingPath, mapsJSPath, quotasURL string, stock func() Stock, authExpired func() bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st := Stock{}
		if stock != nil {
			st = stock()
		}
		expired := authExpired != nil && authExpired()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "quotas": State(libraryPath, placesPath, geocodingPath, mapsJSPath, time.Now()), "quotasUrl": quotasURL,
			"stock": st, "authExpired": expired,
		})
	}
}
