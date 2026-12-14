// Package createalbumui is Manage Albums: it maintains a
// stock of pre-created empty albums (NewScriptAlbum1 …
// NewScriptAlbum6) so one is always ready to rename for use —
// only app-created albums can be labelled, so the stock has to be
// created by the app ahead of time. The page shows which of the
// six slots are present and which are missing, one button
// creates exactly the missing ones, a named album can be
// created from the top of the page, and every cached album is
// listed at the bottom.
//
// It shares the labelling page's album cache (cache/albums.json,
// the albumcache package): the page loads instantly from the
// cache and refreshes from the API in the background, like
// labelling. Newly created stock albums are auto-hidden in the
// cache so they stay out of labelling until one is renamed for
// use (renaming unhides it — hidden is keyed by album ID + title).
// Mounted in the photosync app it shares the app's in-process
// albumcache.Store with the labelling step, so the created albums
// are labelling's list too, already hidden; standalone it has its
// own store over the same file (the usual load-once caveat when
// both run at once).
//
// The frontend uses relative paths throughout (assets, api/
// calls), so the same server works standalone at /
// (cmd/createalbumui, the manual backup) and mounted under a
// subpath in the photosync app (/createalbum/, via
// http.StripPrefix). It needs no root folder and is not a step in
// the sort/name/diff/label flow. The
// createalbum CLI stays as the manual backup for one-off albums.
package createalbumui

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"syscall"

	"github.com/jastribl/photosync/albumcache"
	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/preferences"
	"github.com/jastribl/photosync/quotas"
	"github.com/jastribl/photosync/suggest"
	"github.com/jastribl/photosync/webassets"
)

//go:embed static/index.html
var indexHTML []byte

//go:embed static/app.js
var appJS []byte

//go:embed static/style.css
var styleCSS []byte

// DefaultPort is the port the standalone web UI listens on. The
// other tools use 8765–8768, so this one uses 8769 — they can all
// run at once.
const DefaultPort = 8769

// Client is the Photos calls the tool needs: list albums (through
// the shared cache store) and create one. The real *photos.Client
// satisfies it; tests pass a stub.
type Client interface {
	albumcache.Client
	CreateAlbum(title string) (*photos.Album, error)
}

// Server is the create-album web UI.
type Server struct {
	client Client
	store  *albumcache.Store
	mux    *http.ServeMux
	// createMu serializes create runs: a second Create missing
	// while one is in flight is refused rather than racing it
	// into duplicate titles.
	createMu sync.Mutex
	// railRenderer renders the left sidebar. Mounted in the
	// photosync app, the app supplies its own rail (folder block,
	// steps, theme toggle); standalone, a matching rail links back
	// to the app's steps.
	railRenderer func() string
	// prefsPath is the shared website-preferences file
	// (cache/preferences.json — theme today, extensible), the same
	// one the app reads, so the theme is a single value across
	// mounted and standalone. Tests point it at a temp file.
	prefsPath string
	// quotasURL is where the shared quota header's link opens
	// the management page: the app's page standalone (default),
	// "/quotas" when mounted in the app (SetQuotasURL).
	quotasURL string
}

// NewServer builds the web UI around an already-authenticated
// Photos client. A nil store gets its own over the default cache
// paths (standalone); the photosync app passes the labelling
// step's store so both pages share one in-memory album list.
func NewServer(client Client, store *albumcache.Store) *Server {
	if store == nil {
		store = albumcache.NewStore(client, albumcache.DefaultPath)
	}
	s := &Server{client: client, store: store, mux: http.NewServeMux(), prefsPath: preferences.DefaultPath, quotasURL: quotas.AppURL}
	s.routes()
	return s
}

// Handler returns the server's HTTP handler.
func (s *Server) Handler() http.Handler { return s.mux }

// SetRailRenderer supplies the sidebar HTML for the page,
// replacing the standalone rail. The photosync app uses it so the
// mounted tool carries the app's rail (current folder, steps,
// theme toggle) and looks like part of the app.
func (s *Server) SetRailRenderer(render func() string) {
	s.railRenderer = render
}

// SetPreferencesPath points the tool at a specific website-
// preferences file. The photosync app passes its own path so the
// mounted tool and the app share the one theme value.
func (s *Server) SetPreferencesPath(path string) {
	s.prefsPath = path
}

// SetQuotasURL points the quota header's link at the management
// page. The photosync app passes "/quotas" when mounting the
// tool; standalone it defaults to the app's page.
func (s *Server) SetQuotasURL(url string) {
	s.quotasURL = url
}

// stockView is the pre-created stock in the shared header-state
// shape (quotas.Stock), for the rail badge poll. It warms the
// album cache load in the background when unloaded, so a cold
// start's badge appears on a later poll; unknown never warns.
func (s *Server) stockView() quotas.Stock {
	manageURL := quotas.ManageAlbumsAppURL
	if s.quotasURL == "/quotas" {
		manageURL = "/createalbum/"
	}
	st := quotas.Stock{Total: StockSize, ManageAlbumsURL: manageURL}
	if s.store == nil {
		return st
	}
	if !s.store.Loaded() {
		s.store.EnsureLoadedAsync()
		return st
	}
	st.Ready = ReadyCount(s.store.Albums())
	st.Known = true
	st.Low = StockLow(st.Ready, true)
	return st
}

// standaloneRail is the sidebar when the tool runs on its own
// port: the same shared rail as every other page (webassets.Rail)
// with the steps linking to the photosync app, this tool marked
// current, and the low-stock badge from this server's own album
// cache. Rendering it warms the cache load (stockView).
func (s *Server) standaloneRail(theme string) string {
	stock := s.stockView()
	return webassets.Rail{
		Current: "createalbum",
		Steps: []webassets.RailStep{
			{ID: "sort", Label: "1 · Sort", Href: "http://127.0.0.1:8768/sort"},
			{ID: "name", Label: "2 · Name folders", Href: "http://127.0.0.1:8768/name"},
			{ID: "diff", Label: "3 · Album diff", Href: "http://127.0.0.1:8768/findmissing/"},
			{ID: "label", Label: "4 · Label albums", Href: "http://127.0.0.1:8768/label"},
		},
		ManageAlbumsHref: quotas.ManageAlbumsAppURL,
		StockLow:         stock.Low,
		StockReady:       stock.Ready,
		StockTotal:       stock.Total,
		Theme:            theme,
	}.HTML()
}

// authClient is the Photos client viewed as the re-authentication
// surface, when the real client is installed (tests pass stubs
// without it, and the banner simply never shows there).
func (s *Server) authClient() interface {
	AuthExpired() bool
	Reauthenticate(context.Context) error
} {
	client, _ := s.client.(interface {
		AuthExpired() bool
		Reauthenticate(context.Context) error
	})
	return client
}

func (s *Server) authExpired() bool {
	client := s.authClient()
	return client != nil && client.AuthExpired()
}

func (s *Server) handleReauth(w http.ResponseWriter, r *http.Request) {
	client := s.authClient()
	if client == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "no Google sign-in is configured in this tool"})
		return
	}
	if err := client.Reauthenticate(r.Context()); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /", s.handleIndex)
	s.mux.HandleFunc("GET /app.js", webassets.JSHandler(appJS))
	s.mux.HandleFunc("GET /style.css", webassets.CSSHandler(styleCSS))
	s.mux.HandleFunc("GET /shared.css", webassets.ServeSharedCSS)
	s.mux.HandleFunc("GET /quotas-header.js", webassets.ServeQuotasHeaderJS)
	s.mux.HandleFunc("GET /api/quotas/state", func(w http.ResponseWriter, r *http.Request) {
		quotas.Handler(photos.DefaultUsagePath, suggest.DefaultUsagePath, s.quotasURL, s.stockView, s.authExpired)(w, r)
	})
	s.mux.HandleFunc("GET /theme.js", webassets.ServeThemeJS)
	s.mux.HandleFunc("POST /api/auth/reauth", s.handleReauth)
	s.mux.HandleFunc("GET /api/preferences", s.handlePreferences)
	s.mux.HandleFunc("POST /api/preferences", s.handlePreferences)
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("POST /api/refresh", s.handleRefresh)
	s.mux.HandleFunc("POST /api/create-missing", s.handleCreateMissing)
	s.mux.HandleFunc("POST /api/create", s.handleCreateNamed)
	s.mux.HandleFunc("POST /api/albums/{id}/hidden", s.handleAlbumHidden)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	rail := s.standaloneRail(preferences.Theme(s.prefsPath))
	if s.railRenderer != nil {
		rail = s.railRenderer()
	}
	html := strings.Replace(string(indexHTML), "<!--STEP_NAV-->", rail, 1)
	// Stamp the stored theme on <html> so the first paint is
	// already right — no flash of the wrong theme.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(preferences.InjectTheme([]byte(html), s.prefsPath))
}

// handlePreferences serves the shared website preferences
// (cache/preferences.json): GET the object, POST merges into it.
// Same file the app uses, so the theme toggle here and there are
// one value.
func (s *Server) handlePreferences(w http.ResponseWriter, r *http.Request) {
	preferences.Handler(s.prefsPath)(w, r)
}

// albumRow is one album in the page's all-albums list at the
// bottom: every album in the shared cache, cache (API) order
// preserved exactly, like labelling.
type albumRow struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	MediaItemsCount string `json:"mediaItemsCount"`
	Hidden          bool   `json:"hidden"`
	ProductURL      string `json:"productUrl,omitempty"`
}

// stateJSON is the page's whole state: the stock slots, how many
// are ready, every cached album for the all-albums list, and the
// cache's refreshing/warning status.
type stateJSON struct {
	Slots []slot `json:"slots"`
	Ready int    `json:"ready"`
	Total int    `json:"total"`
	// Low is the low-stock verdict (StockLow) for the ready
	// heading's warning styling — same threshold as the rail
	// badge, one definition.
	Low        bool       `json:"low,omitempty"`
	Missing    []string   `json:"missing"`
	Albums     []albumRow `json:"albums"`
	Refreshing bool       `json:"refreshing,omitempty"`
	Warning    string     `json:"warning,omitempty"`
}

func (s *Server) state() stateJSON {
	entries := s.store.Albums()
	slots := computeSlots(entries)
	missing := missingTitles(slots)
	if missing == nil {
		missing = []string{}
	}
	albums := make([]albumRow, 0, len(entries))
	for _, entry := range entries {
		albums = append(albums, albumRow{
			ID:              entry.ID,
			Title:           entry.Title,
			MediaItemsCount: entry.MediaItemsCount,
			Hidden:          entry.Hidden,
			ProductURL:      entry.ProductURL,
		})
	}
	ready := readyCount(slots)
	return stateJSON{
		Slots:      slots,
		Ready:      ready,
		Low:        StockLow(ready, true),
		Total:      StockSize,
		Missing:    missing,
		Albums:     albums,
		Refreshing: s.store.Refreshing(),
		Warning:    s.store.Warning(),
	}
}

// ensureState makes sure the album list is available and writes
// the error response when it is not: only a first run with the
// API down is an error; a corrupt cache with the API down still
// serves state carrying the warning, like labelling.
func (s *Server) ensureState(w http.ResponseWriter) bool {
	if err := s.store.EnsureLoaded(); err != nil && s.store.CacheWarning() == "" {
		writeJSON(w, map[string]any{"ok": false, "error": fmt.Sprintf("could not list albums: %v", err)})
		return false
	}
	return true
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	if !s.ensureState(w) {
		return
	}
	writeJSON(w, map[string]any{"ok": true, "state": s.state()})
}

// handleRefresh kicks off a background album-list refresh and
// returns the current (cached) state immediately; the page's
// state poll picks the refreshed list up when it lands.
func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if !s.ensureState(w) {
		return
	}
	s.store.RefreshAsync()
	writeJSON(w, map[string]any{"ok": true, "state": s.state()})
}

// createResult is one album a create run made, or failed to make.
type createResult struct {
	Title string `json:"title"`
	ID    string `json:"id,omitempty"`
	Error string `json:"error,omitempty"`
	// ProductURL is the new album's Google Photos page, for the
	// success message's Open in Google Photos link; the page
	// falls back to /lr/album/<id> when it is empty.
	ProductURL string `json:"productUrl,omitempty"`
}

// handleCreateMissing creates exactly the missing stock albums,
// then refreshes the cache from the API right away and auto-hides
// the new albums so they stay out of labelling until renamed for
// use. The list is refreshed synchronously before deciding what
// is missing, so a stale cache cannot create a duplicate of a
// slot that is actually present (or miss one renamed away since
// the cache was written); if that refresh fails nothing is
// created. One failure does not abort the rest: created and
// failed are both reported, and the button remains for whatever
// is still missing.
func (s *Server) handleCreateMissing(w http.ResponseWriter, r *http.Request) {
	if s.client == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "no Photos client"})
		return
	}
	if !s.createMu.TryLock() {
		writeJSON(w, map[string]any{"ok": false, "error": "already creating albums — wait for that to finish"})
		return
	}
	defer s.createMu.Unlock()
	if !s.ensureState(w) {
		return
	}
	if err := s.store.RefreshSync(); err != nil {
		writeJSON(w, map[string]any{
			"ok":    false,
			"error": fmt.Sprintf("could not refresh the album list before creating, so nothing was created: %v", err),
			"state": s.state(),
		})
		return
	}
	missing := missingTitles(computeSlots(s.store.Albums()))
	created := []createResult{}
	failed := []createResult{}
	var createdIDs []string
	for _, title := range missing {
		album, err := s.client.CreateAlbum(title)
		if err != nil {
			log.Printf("create album %q: %v", title, err)
			failed = append(failed, createResult{Title: title, Error: err.Error()})
			continue
		}
		created = append(created, createResult{Title: title, ID: album.ID})
		createdIDs = append(createdIDs, album.ID)
	}
	var warnings []string
	if len(createdIDs) > 0 {
		// Refresh cache + page from the API right away, then
		// auto-hide exactly the albums just created.
		if err := s.store.RefreshSync(); err != nil {
			warnings = append(warnings, fmt.Sprintf(
				"Created %d album(s) but could not refresh the album list (%v), so they were not auto-hidden — press Refresh, and hide them on the Label step if they show there.",
				len(createdIDs), err))
		} else if notHidden, err := s.store.MarkHidden(createdIDs); err != nil {
			warnings = append(warnings, fmt.Sprintf(
				"Created the albums but could not auto-hide them (%v) — hide them on the Label step if they show there.", err))
		} else if len(notHidden) > 0 {
			warnings = append(warnings, fmt.Sprintf(
				"%d created album(s) did not appear in the refreshed list yet, so they were not auto-hidden — press Refresh, and hide them on the Label step if they show there.",
				len(notHidden)))
		}
	}
	writeJSON(w, map[string]any{
		"ok":      true,
		"created": created,
		"failed":  failed,
		"warning": strings.Join(warnings, " "),
		"state":   s.state(),
	})
}

// handleCreateNamed creates one album with a specific name from
// the top of the page. The name is trimmed; empty is refused
// with no API call. The list is refreshed synchronously first
// (like create-missing) so the duplicate-title check runs
// against the current list: Google allows duplicate titles, but
// they confuse the labelling list, so an exact-title match
// needs confirmDuplicate set (the page asks first) before
// another is created. After creating, the cache refreshes from
// the API right away. A specifically-named album is for
// immediate use and is NOT auto-hidden — except a stock title
// (NewScriptAlbum1–6), which is stock creation and auto-hides
// for consistency with create-missing.
func (s *Server) handleCreateNamed(w http.ResponseWriter, r *http.Request) {
	if s.client == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "no Photos client"})
		return
	}
	var req struct {
		Title            string `json:"title"`
		ConfirmDuplicate bool   `json:"confirmDuplicate"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "could not read the album name"})
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "Enter an album name first."})
		return
	}
	if !s.createMu.TryLock() {
		writeJSON(w, map[string]any{"ok": false, "error": "already creating albums — wait for that to finish"})
		return
	}
	defer s.createMu.Unlock()
	if !s.ensureState(w) {
		return
	}
	if err := s.store.RefreshSync(); err != nil {
		writeJSON(w, map[string]any{
			"ok":    false,
			"error": fmt.Sprintf("could not refresh the album list before creating, so nothing was created: %v", err),
			"state": s.state(),
		})
		return
	}
	if !req.ConfirmDuplicate {
		for _, entry := range s.store.Albums() {
			if entry.Title == title {
				writeJSON(w, map[string]any{
					"ok":        false,
					"duplicate": true,
					"error":     fmt.Sprintf("An album named %q already exists.", title),
					"state":     s.state(),
				})
				return
			}
		}
	}
	album, err := s.client.CreateAlbum(title)
	if err != nil {
		log.Printf("create album %q: %v", title, err)
		writeJSON(w, map[string]any{
			"ok":    false,
			"error": fmt.Sprintf("Could not create %q: %v", title, err),
			"state": s.state(),
		})
		return
	}
	created := createResult{Title: title, ID: album.ID, ProductURL: album.ProductURL}
	var warnings []string
	if err := s.store.RefreshSync(); err != nil {
		warning := fmt.Sprintf("Created %q but could not refresh the album list (%v) — press Refresh to see it here.", title, err)
		if isStockTitle(title) {
			warning += " It was not auto-hidden; hide it on the Label step if it shows there."
		}
		warnings = append(warnings, warning)
	} else {
		// Prefer the refreshed cache entry's productUrl for the
		// success link; the create response may not carry one.
		for _, entry := range s.store.Albums() {
			if entry.ID == album.ID && entry.ProductURL != "" {
				created.ProductURL = entry.ProductURL
			}
		}
		if isStockTitle(title) {
			if notHidden, err := s.store.MarkHidden([]string{album.ID}); err != nil {
				warnings = append(warnings, fmt.Sprintf(
					"Created %q but could not auto-hide it (%v) — hide it on the Label step if it shows there.", title, err))
			} else if len(notHidden) > 0 {
				warnings = append(warnings, fmt.Sprintf(
					"Created %q but it did not appear in the refreshed list yet, so it was not auto-hidden — press Refresh, and hide it on the Label step if it shows there.", title))
			}
		}
	}
	writeJSON(w, map[string]any{
		"ok":      true,
		"created": created,
		"warning": strings.Join(warnings, " "),
		"state":   s.state(),
	})
}

// handleAlbumHidden hides or unhides one album in the shared
// album cache — the same ID+title hidden state labelling reads,
// so toggling here is reflected there immediately (mounted, the
// store is shared in-process) and in this page's stock badges.
// Mirrors labelling's handler: hiding an album not in the list
// errors; unhiding is a no-op for an album that is not hidden
// (or no longer listed). Renaming an album in Google Photos
// still unhides it on the next refresh — toggling is the
// explicit action on the current ID+title.
func (s *Server) handleAlbumHidden(w http.ResponseWriter, r *http.Request) {
	if !s.ensureState(w) {
		return
	}
	var req struct {
		Hidden bool `json:"hidden"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	if err := s.store.SetHidden(r.PathValue("id"), req.Hidden); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "state": s.state()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "state": s.state()})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write json: %v", err)
	}
}

// Serve starts the standalone tool on 127.0.0.1:port and blocks
// until Ctrl-C, like findmissing standalone.
func Serve(client Client, port int) error {
	s := NewServer(client, nil)
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return fmt.Errorf("cannot listen on 127.0.0.1:%d (is another create-album web UI already running? use --port to pick another): %w", port, err)
	}
	url := "http://" + listener.Addr().String()
	fmt.Printf("Manage Albums running at %s\n", url)
	fmt.Println("Open that page in your browser, and press Ctrl-C here when done.")
	if runtime.GOOS == "darwin" {
		// Best-effort: the server works fine if the browser open
		// fails and the user pastes the URL by hand.
		_ = exec.Command("open", url).Start()
	}

	server := &http.Server{Handler: s.Handler()}
	go func() {
		_ = server.Serve(listener)
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	fmt.Println("\nStopping the web UI.")
	return server.Close()
}
