package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jastribl/photosync/suggest"
)

// Map loads tally on the quotas page and in the pinned header
// (header flag on, Dec 14, 2026), seedable like the others, and
// the load endpoint counts what the page reports.
func TestQuotaMapsJSCardSeedAndLoad(t *testing.T) {
	s, _, _ := quotasTestServer(t)
	_, body := getJSON(t, s, "/api/quotas/state")
	mapsjs := quotaByID(t, body, "mapsjs")
	if mapsjs["limit"] != float64(suggest.MonthlyMapsJSFreeTierLoads) {
		t.Errorf("mapsjs limit = %v, want %d", mapsjs["limit"], suggest.MonthlyMapsJSFreeTierLoads)
	}
	if mapsjs["header"] != true {
		t.Error("mapsjs must be in the pinned header")
	}
	seeded := postQuotasSeed(t, s, `{"quota":"mapsjs","count":7}`)
	if seeded["ok"] != true || seeded["new"] != float64(7) {
		t.Fatalf("seed mapsjs = %v", seeded)
	}
	// The page reports three maps created; the tally moves by 3.
	req := httptest.NewRequest(http.MethodPost, "/api/maps-js/load", strings.NewReader(`{"count":3}`))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("maps-js load = %d %s", rec.Code, rec.Body.String())
	}
	if got := suggest.LoadUsage(s.mapsJSUsagePath).MonthCount(time.Now()); got != 10 {
		t.Errorf("mapsjs count = %d, want 10 (7 seeded + 3 loads)", got)
	}
	// Bad counts are refused and count nothing.
	for _, bad := range []string{`{"count":-1}`, `{"count":501}`, `not json`} {
		req := httptest.NewRequest(http.MethodPost, "/api/maps-js/load", strings.NewReader(bad))
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if !strings.Contains(rec.Body.String(), `"ok":false`) {
			t.Errorf("bad count %s accepted: %s", bad, rec.Body.String())
		}
	}
	if got := suggest.LoadUsage(s.mapsJSUsagePath).MonthCount(time.Now()); got != 10 {
		t.Errorf("mapsjs count after bad posts = %d, want 10", got)
	}
}
