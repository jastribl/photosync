package webui

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/jastribl/photosync/suggest"
)

// Multi-pin cluster maps (Dec 14, 2026, Justin: the single-pin
// Maps Embed preview "isn't very useful"). Each naming stop gets
// a Maps JavaScript API map with every candidate pin plus the
// cluster-average pin; hovering a candidate highlights its pin.
// The page loads the JS API once (lazy, only when a folder with
// stops opens), creates one map per stop, and reuses maps across
// re-renders so picks don't recount loads.
//
// Map loads are Essentials (10,000 free/month), tallied in
// cache/maps-js-usage.json with a quotas-page card only — a
// fourth header bar would clutter every page. The page reports
// how many maps it created via POST /api/maps-js/load; the tally
// is a local count like the others, the console is authoritative.
//
// The API key rides in the script URL and the folder detail, so
// it is visible in the page source — inherent to the JS API; the
// setup docs recommend restricting the key (HTTP referrer
// 127.0.0.1 / localhost plus an API restriction list). With no
// key configured the detail carries none and the page renders no
// maps. If the Maps JavaScript API is not enabled, Google calls
// window.gm_authFailure and the page hides the map boxes —
// naming is unaffected either way.

// handleMapsJSLoad records map loads the page just created.
// Count is capped: a folder's stops are the only maps, and a
// runaway client must not inflate the tally unboundedly.
func (s *Server) handleMapsJSLoad(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Count int `json:"count"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Count < 0 || req.Count > 500 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad count"})
		return
	}
	now := time.Now()
	for i := 0; i < req.Count; i++ {
		if _, err := suggest.RecordUsage(s.mapsJSUsagePath, now); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "could not save the tally"})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
