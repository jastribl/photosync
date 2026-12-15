package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/quotas"
	"github.com/jastribl/photosync/suggest"
)

// quotasTestServer is the photosync app with both tally files in a
// temp dir, pre-seeded relative to today so the warning
// assertions hold on any run date. Earlier periods ride along
// to prove seeding preserves them.
func quotasTestServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	s, _ := newPhotosyncTestServer(t, t.TempDir())
	dir := t.TempDir()
	libraryPath := filepath.Join(dir, "photos-usage.json")
	placesPath := filepath.Join(dir, "places-usage.json")
	s.label.usagePath = libraryPath
	s.usagePath = placesPath
	s.geocodingUsagePath = filepath.Join(dir, "geocoding-usage.json")
	s.mapsJSUsagePath = filepath.Join(dir, "maps-js-usage.json")

	now := time.Now()
	days := map[string]int{}
	for i := 0; i < 9; i++ { // today + 8 earlier days
		days[now.AddDate(0, 0, -i).Format("2006-01-02")] = 100 + i
	}
	days[now.Format("2006-01-02")] = 8500 // past the 80% warning line
	writeTally(t, libraryPath, map[string]any{"days": days, "since": "2026-12-01"})

	months := map[string]int{}
	for i := 0; i < 8; i++ { // this month + 7 earlier
		months[now.AddDate(0, -i, 0).Format("2006-01")] = 200 + i
	}
	months[now.Format("2006-01")] = 194
	writeTally(t, placesPath, map[string]any{"months": months, "days": map[string]int{}, "since": "2026-12-09"})
	return s, libraryPath, placesPath
}

func writeTally(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func postQuotasSeed(t *testing.T, s *Server, body string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/quotas/seed", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	var out map[string]any
	if err := json.NewDecoder(rec.Result().Body).Decode(&out); err != nil {
		t.Fatalf("seed %s: decode: %v", body, err)
	}
	return out
}

func quotaByID(t *testing.T, body map[string]any, id string) map[string]any {
	t.Helper()
	quotas, ok := body["quotas"].([]any)
	if !ok {
		t.Fatalf("state has no quotas list: %v", body)
	}
	for _, q := range quotas {
		if m, ok := q.(map[string]any); ok && m["id"] == id {
			return m
		}
	}
	t.Fatalf("quota %q not in state %v", id, quotas)
	return nil
}

func TestQuotasPageAndRailLink(t *testing.T) {
	s, _, _ := quotasTestServer(t)
	status, _, body := getPage(t, s, "/quotas")
	if status != http.StatusOK {
		t.Fatalf("GET /quotas = %d, want 200", status)
	}
	// API quotas is not in the rail (Dec 13, 2026, Justin): it
	// lives in the pinned title/quota header. Manage Albums
	// stays in the rail, same-tab.
	if strings.Contains(body, "rail-quotas") {
		t.Error("quotas page rail should not carry an API quotas item")
	}
	if !strings.Contains(body, "Picker API quota") {
		t.Error("quotas page should note the untracked Picker quota")
	}
	_, _, sortBody := getPage(t, s, "/sort")
	if strings.Contains(sortBody, "rail-quotas") {
		t.Error("sort page rail should not link API quotas")
	}
	if !strings.Contains(sortBody, `<div class="rail-tools"><div class="rail-tool-row"><a class="rail-diff" href="/managealbums/">Manage Albums</a>`) {
		t.Error("sort page rail should carry Manage Albums same-tab in its own row")
	}
	for _, path := range []string{"/quotas.js", "/quotas.css"} {
		if status, _, _ := getPage(t, s, path); status != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, status)
		}
	}
}

func TestQuotasState(t *testing.T) {
	s, _, _ := quotasTestServer(t)
	status, body := getJSON(t, s, "/api/quotas/state")
	if status != http.StatusOK || body["ok"] != true {
		t.Fatalf("GET /api/quotas/state = %d %v", status, body)
	}
	library := quotaByID(t, body, "library")
	if library["count"] != float64(8500) || library["limit"] != float64(photos.DailyFreeTierCalls) {
		t.Errorf("library count/limit = %v/%v, want 8500/%d", library["count"], library["limit"], photos.DailyFreeTierCalls)
	}
	if library["warning"] != true {
		t.Error("library at 85% should warn")
	}
	if library["cacheFile"] != "photos-usage.json" || library["consoleUrl"] != quotas.LibraryConsoleURL {
		t.Errorf("library cache/console = %v / %v", library["cacheFile"], library["consoleUrl"])
	}

	if _, ok := library["history"]; ok {
		t.Error("history should no longer be served")
	}
	places := quotaByID(t, body, "places")
	if places["count"] != float64(194) || places["limit"] != float64(suggest.MonthlyFreeTierCalls) {
		t.Errorf("places count/limit = %v/%v, want 194/%d", places["count"], places["limit"], suggest.MonthlyFreeTierCalls)
	}
	if places["warning"] != false {
		t.Error("places at 194/5000 should not warn")
	}
	if places["cacheFile"] != "places-usage.json" || places["consoleUrl"] != quotas.PlacesConsoleURL {
		t.Errorf("places cache/console = %v / %v", places["cacheFile"], places["consoleUrl"])
	}

}

func TestQuotasSeedBoth(t *testing.T) {
	s, libraryPath, placesPath := quotasTestServer(t)
	now := time.Now()

	out := postQuotasSeed(t, s, `{"quota":"library","count":123}`)
	if out["ok"] != true || out["old"] != float64(8500) || out["new"] != float64(123) {
		t.Fatalf("library seed = %v, want ok old 8500 new 123", out)
	}
	if got := photos.LoadUsage(libraryPath).DayCount(now); got != 123 {
		t.Errorf("library tally on disk = %d, want 123", got)
	}
	if q := quotaByID(t, out, "library"); q["count"] != float64(123) || q["warning"] != false {
		t.Errorf("seed response state should show the new count, got %v", q)
	}

	out = postQuotasSeed(t, s, `{"quota":"places","count":5000}`)
	if out["ok"] != true || out["old"] != float64(194) || out["new"] != float64(5000) {
		t.Fatalf("places seed = %v, want ok old 194 new 5000", out)
	}
	if got := suggest.LoadUsage(placesPath).MonthCount(now); got != 5000 {
		t.Errorf("places tally on disk = %d, want 5000", got)
	}
	if q := quotaByID(t, out, "places"); q["warning"] != true {
		t.Errorf("places seeded to the limit should warn, got %v", q)
	}
}

func TestQuotasSeedValidation(t *testing.T) {
	s, libraryPath, _ := quotasTestServer(t)
	for _, body := range []string{
		`{"quota":"library","count":-1}`,
		`{"quota":"library","count":1.5}`,
		`{"quota":"library","count":"12"}`,
		`{"quota":"library"}`,
		`{"quota":"picker","count":1}`,
		`not json`,
	} {
		out := postQuotasSeed(t, s, body)
		if out["ok"] != false || out["error"] == nil || out["error"] == "" {
			t.Errorf("seed %s = %v, want refusal with an error", body, out)
		}
	}
	if got := photos.LoadUsage(libraryPath).DayCount(time.Now()); got != 8500 {
		t.Errorf("refused seeds must write nothing, tally = %d, want 8500", got)
	}
}

func TestQuotasSeedMissingCacheFiles(t *testing.T) {
	// New machine, no cache files: state reads zero and seeding
	// creates the tally.
	s, _ := newPhotosyncTestServer(t, t.TempDir())
	dir := t.TempDir()
	s.label.usagePath = filepath.Join(dir, "cache", "photos-usage.json")
	s.usagePath = filepath.Join(dir, "cache", "places-usage.json")

	_, body := getJSON(t, s, "/api/quotas/state")
	if q := quotaByID(t, body, "library"); q["count"] != float64(0) {
		t.Errorf("missing library tally should read 0, got %v", q["count"])
	}
	out := postQuotasSeed(t, s, `{"quota":"places","count":42}`)
	if out["ok"] != true || out["old"] != float64(0) {
		t.Fatalf("seed with no cache file = %v, want ok old 0", out)
	}
	if got := suggest.LoadUsage(s.usagePath).MonthCount(time.Now()); got != 42 {
		t.Errorf("seeded places tally = %d, want 42", got)
	}
}

// The shared quota header sits at the top of every app page,
// pinned together with the page title in one sticky header
// (Dec 13, 2026, Justin), and the old per-page usage displays
// are gone.
func TestQuotaHeaderOnEveryPage(t *testing.T) {
	s, _, _ := quotasTestServer(t)
	for _, path := range []string{"/sort", "/name", "/label", "/quotas", "/albumdiff/", "/managealbums/"} {
		status, _, body := getPage(t, s, path)
		if status != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, status)
			continue
		}
		if !strings.Contains(body, `<div data-quota-header></div>`) {
			t.Errorf("GET %s missing the quota header placeholder", path)
		}
		// Quota strip and title header inside the one pinned
		// wrapper, quota first, so both stay visible scrolling.
		pinned := strings.Index(body, `<div class="pinned-header">`)
		quota := strings.Index(body, `<div data-quota-header></div>`)
		title := strings.Index(body, "<header>")
		if pinned < 0 || quota < pinned || title < quota {
			t.Errorf("GET %s quota/title not inside the pinned header (pinned %d, quota %d, title %d)", path, pinned, quota, title)
		}
		if !strings.Contains(body, "quotas-header.js") {
			t.Errorf("GET %s missing the quota header script", path)
		}
		if strings.Contains(body, `id="usage"`) {
			t.Errorf("GET %s still carries the old per-page usage display", path)
		}
	}
	// Mounted tools' header state points the link at the app page.
	for _, path := range []string{"/albumdiff/api/quotas/state", "/managealbums/api/quotas/state"} {
		status, body := getJSON(t, s, path)
		if status != http.StatusOK || body["quotasUrl"] != "/quotas" {
			t.Errorf("GET %s = %d quotasUrl %v, want 200 /quotas", path, status, body["quotasUrl"])
		}
	}
}

// Geocoding tally: quotas-page card and pinned header (Dec 14,
// 2026), seedable like the others.
func TestQuotaGeocodingCardAndSeed(t *testing.T) {
	s, _, _ := quotasTestServer(t)
	_, body := getJSON(t, s, "/api/quotas/state")
	geocoding := quotaByID(t, body, "geocoding")
	if geocoding["limit"] != float64(suggest.MonthlyGeocodingFreeTierCalls) {
		t.Errorf("geocoding limit = %v, want %d", geocoding["limit"], suggest.MonthlyGeocodingFreeTierCalls)
	}
	if geocoding["header"] != true {
		t.Error("geocoding must be in the pinned header")
	}
	if quotaByID(t, body, "library")["header"] != true || quotaByID(t, body, "places")["header"] != true {
		t.Error("library + places stay in the header")
	}
	seeded := postQuotasSeed(t, s, `{"quota":"geocoding","count":42}`)
	if seeded["ok"] != true || seeded["new"] != float64(42) {
		t.Fatalf("seed geocoding = %v", seeded)
	}
	_, body = getJSON(t, s, "/api/quotas/state")
	if got := quotaByID(t, body, "geocoding")["count"]; got != float64(42) {
		t.Errorf("geocoding count after seed = %v, want 42", got)
	}
}
