package webui

// The API quotas page (Dec 12, 2026, Justin's ask): one place to
// see the tracked tallies — Library daily, Places monthly
// and Geocoding monthly (all also in the shared quota
// header), and Maps JavaScript map loads monthly (page
// only) — check them
// against the Google
// Cloud Console, and seed either count to an exact value. Seeding
// exists for moving the app to a new machine without the cache
// files, or correcting the tally against the console numbers: the
// tallies are local counts, the console is authoritative.
//
// Mounted only in the photosync app (linked from the pinned
// quota header, same-tab) — no standalone cmd, matching the
// single-entry-point direction. The Picker API quota (100,000
// requests/minute) is not tracked; it is effectively unlimited at
// this app's volume.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/quotas"
	"github.com/jastribl/photosync/suggest"
)

// libraryUsagePath is the Library tally file: the labelling
// state's path in the app (the same file the Label step displays).
func (s *Server) libraryUsagePath() string {
	if s.label != nil && s.label.usagePath != "" {
		return s.label.usagePath
	}
	return photos.DefaultUsagePath
}

// quotasState is the shared tally view (quotas.State) over this
// server's tally files.
func (s *Server) quotasState(now time.Time) []quotas.View {
	return quotas.State(s.libraryUsagePath(), s.usagePath, s.geocodingUsagePath, s.mapsJSUsagePath, now)
}

func (s *Server) handleQuotasIndex(w http.ResponseWriter, r *http.Request) {
	s.servePage(w, quotasHTML, "quotas")
}

func (s *Server) handleQuotasJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(quotasJS)
}

func (s *Server) handleQuotasCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Write(quotasCSS)
}

// handleQuotasState serves the shared header state (quotas,
// stock badge, auth-expired banner) the header poll reads.
func (s *Server) handleQuotasState(w http.ResponseWriter, r *http.Request) {
	quotasURL := "/quotas"
	quotas.Handler(s.libraryUsagePath(), s.usagePath, s.geocodingUsagePath, s.mapsJSUsagePath, quotasURL, s.stockView, s.authExpired)(w, r)
}

// handleQuotasSeed sets one tally's current-period count to an
// exact value. The page confirms old → new before posting; the
// response carries both values plus the fresh state so the page
// re-renders from what is stored. Count must be a non-negative
// integer literal — 1.5 and "12" are refused rather than silently
// coerced.
func (s *Server) handleQuotasSeed(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Quota string          `json:"quota"`
		Count json.RawMessage `json:"count"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	// RawMessage, not json.Number: Number happily accepts a quoted
	// "12". Only a bare non-negative integer literal is a count.
	count, err := strconv.ParseInt(string(req.Count), 10, 64)
	if err != nil || count < 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "count must be a non-negative whole number"})
		return
	}
	now := time.Now()
	var old int
	switch req.Quota {
	case "library":
		path := s.libraryUsagePath()
		old = photos.LoadUsage(path).DayCount(now)
		if _, err := photos.SeedUsage(path, int(count), now); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not save the tally: %v", err)})
			return
		}
	case "places":
		old = suggest.LoadUsage(s.usagePath).MonthCount(now)
		if _, err := suggest.SeedUsage(s.usagePath, int(count), now); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not save the tally: %v", err)})
			return
		}
	case "geocoding":
		old = suggest.LoadUsage(s.geocodingUsagePath).MonthCount(now)
		if _, err := suggest.SeedUsage(s.geocodingUsagePath, int(count), now); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not save the tally: %v", err)})
			return
		}
	case "mapsjs":
		old = suggest.LoadUsage(s.mapsJSUsagePath).MonthCount(now)
		if _, err := suggest.SeedUsage(s.mapsJSUsagePath, int(count), now); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not save the tally: %v", err)})
			return
		}
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "unknown quota"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "quota": req.Quota, "old": old, "new": count,
		"quotas": s.quotasState(now),
	})
}

func (s *Server) quotasRoutes() {
	s.mux.HandleFunc("GET /quotas", s.handleQuotasIndex)
	s.mux.HandleFunc("GET /quotas.js", s.handleQuotasJS)
	s.mux.HandleFunc("GET /quotas.css", s.handleQuotasCSS)
	s.mux.HandleFunc("GET /api/quotas/state", s.handleQuotasState)
	s.mux.HandleFunc("POST /api/quotas/seed", s.handleQuotasSeed)
}
