package webui

import (
	"net/http"
	"net/url"
	"strings"
)

// handleHealth lets the Mac launchers tell "Photosync is already
// serving on this port" apart from some other process holding it.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "app": "photosync"})
}

// handleShutdown is the rail Quit button: gracefully stop the
// server (the same cleanup as Ctrl-C — serve() removes the
// thumbnail temp dir on the way out), so the app can be closed
// from the page however it was launched (terminal or either Mac
// launcher). The endpoint is POST-only and requires the custom
// X-Photosync-Quit header plus a same-origin Origin/Referer when
// the browser sends one, so a random web page cannot trivially
// kill the local app with a cross-origin form post (a custom
// header forces a CORS preflight, which this server never
// answers). It is not authentication — anything already running
// as the user on this machine can stop the app, same as Ctrl-C.
func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Photosync-Quit") != "1" || !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "quit must come from the Photosync page"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	if s.shutdown != nil {
		// After the response: serve() waits on this and shuts
		// the HTTP server down gracefully.
		go s.shutdown()
	}
}

// sameOrigin reports whether the request's Origin (or Referer,
// when no Origin is sent) names this server's own host. Browsers
// always send Origin on POST; a missing one means a non-browser
// client, which the custom-header check already gates.
func sameOrigin(r *http.Request) bool {
	for _, header := range []string{"Origin", "Referer"} {
		value := r.Header.Get(header)
		if value == "" {
			continue
		}
		u, err := url.Parse(value)
		return err == nil && strings.EqualFold(u.Host, r.Host)
	}
	return true
}
