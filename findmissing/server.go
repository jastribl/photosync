// Command findmissing: which of a set of pictures are missing from an
// album. It opens Picker sessions — first the album, then the pictures
// to compare, as many picture picks as needed — and shows the diff in
// a web page.
//
// The two sides are the point: a Picker session returns a flat list of
// picked items with no record of where each came from, so one session
// cannot separate "the album" from "my pictures". The album pick is
// how the app learns exactly what is in an album at all — the Library
// API cannot list it, since user-added photos in an album are invisible
// to the app (verified Nov 2026), and the shared-album API is gone. In
// the Picker, albums are not shown directly: the user searches for the
// album title (or opens it under Collections) and selects its photos.
//
// The diff itself is by lowercase filename plus creation time (see
// Diff): Picker IDs are session-scoped, so the same photo gets a
// different ID in each session and cannot be matched on ID. The
// pictures side accumulates across sessions (each pick is capped at
// 2,000 items), merging by the same key so a photo picked twice is
// counted once.
//
// Thumbnails are proxied through this server (/api/thumb): a Picker
// base URL needs an Authorization header to download, which a plain
// <img> cannot send, so handing the base URL to the page shows broken
// images. The server fetches the sized JPEG (=w400 by default, which
// also converts HEIC) with the user's token and streams it to the
// page; the lightbox asks for a wider one (=w1600) through the same
// endpoint. Videos go through /api/video the same way, fetching the
// video bytes (=dv) with the token and forwarding the browser's Range
// header so seeking works. The sessions are deliberately not deleted
// after the fetch — deleting a session revokes access to its picked
// items' base URLs, which the thumbnails need while the page is open.
//
// The Picker cannot pre-fill a selection: PickingConfig holds only
// maxItemCount, so every pick starts empty. Editing a selection is
// therefore done here, not in the Picker — more picks accumulate, and
// a date-range exclusion drops a range from the comparison without
// re-picking.
//
// The frontend uses relative paths throughout (assets, api/ calls,
// thumbnail URLs), so the same server works standalone at /
// (cmd/findmissing, the manual backup) and mounted under a subpath
// in the photosync app (/findmissing/, via http.StripPrefix),
// where it is step 3 of the flow (sort, name, album diff, label —
// it helps add pictures to albums before labelling). It needs no
// root folder and is never gated, so in the app it works before a
// folder is chosen and before naming is complete; its state lives
// in this server, so switching steps and back loses nothing. Saved
// selections are the shared cache/saved-picker-sessions.json list,
// same as the labelling page — one shared store in-process when
// mounted; running standalone and in-app at once has the usual
// cross-process load-once caveat.
package findmissing

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/preferences"
	"github.com/jastribl/photosync/quotas"
	"github.com/jastribl/photosync/savedselections"
	"github.com/jastribl/photosync/suggest"
	"github.com/jastribl/photosync/webassets"
)

//go:embed static/index.html
var indexHTML []byte

//go:embed static/app.js
var appJS []byte

//go:embed static/style.css
var styleCSS []byte

//go:embed static/theme.js
var themeJS []byte

// DefaultPort is the port the web UI listens on. suggestnames uses
// 8765, so this one uses 8766 — the two can run at once.
const DefaultPort = 8766

// pickState is one side of the diff: the Picker session for it, and
// the items fetched from it once the user has picked.
type pickState struct {
	sessionID string
	pickerURI string
	fetching  bool
	// done means this session's items have been fetched. For the
	// pictures side that does not finish the step — the user can
	// pick again to add more, and finishes with "Show the diff".
	done bool
	// appendMode merges fetched items into items (the pictures side,
	// which accumulates across sessions) instead of replacing them
	// (the album side, which is one pick).
	appendMode bool
	items      []*photos.MediaItem
	// sessionExpires is when the Picker session that produced these
	// items expires (zero when unknown). A saved selection keeps it,
	// so loading can tell whether the session is still worth
	// re-listing without calling it.
	sessionExpires time.Time
	// stale says why these items came from the saved copy instead of
	// a live session: "" (fresh), "expired" (the session had
	// expired), "unreachable" (the session looked alive but the
	// re-list failed). Stale items still diff and link correctly;
	// only their thumbnails may not load.
	stale string
}

// mediaRef is what the media proxy needs for one picked item: the
// base URL to fetch, and the session it came from (kept for the day
// the proxy needs it; the fetch itself only needs the base URL and
// the user's token). It covers photos and videos alike.
type mediaRef struct {
	baseURL   string
	sessionID string
	// addedAt is when the base URL was registered. Base URLs live
	// about 60 minutes; entries older than mediaRefTTL are pruned
	// (on insert and on access) so the map stays bounded by live
	// picks instead of growing until Start over. A zero addedAt
	// (tests) is treated as unknown age and kept.
	addedAt time.Time
}

// mediaRefTTL is how long a registered base URL is kept: Google's
// base URLs expire after about 60 minutes, and an expired entry
// only fails to load, so pruning it loses nothing.
const mediaRefTTL = time.Hour

// registerMediaLocked records picked items for the thumbnail/video
// proxy, pruning expired entries first. Call with s.mu held.
func (s *Server) registerMediaLocked(items []*photos.MediaItem, sessionID string) {
	s.pruneMediaLocked(time.Now())
	for _, item := range items {
		if item.BaseURL != "" {
			s.media[item.ID] = mediaRef{baseURL: item.BaseURL, sessionID: sessionID, addedAt: time.Now()}
		}
	}
}

func (s *Server) pruneMediaLocked(now time.Time) {
	for id, ref := range s.media {
		if !ref.addedAt.IsZero() && now.Sub(ref.addedAt) > mediaRefTTL {
			delete(s.media, id)
		}
	}
}

// mediaRefLocked looks up one proxy entry, pruning it first if its
// base URL has expired. Call with s.mu held.
func (s *Server) mediaRefLocked(id string) (mediaRef, bool) {
	ref, ok := s.media[id]
	if ok && !ref.addedAt.IsZero() && time.Since(ref.addedAt) > mediaRefTTL {
		delete(s.media, id)
		return mediaRef{}, false
	}
	return ref, ok
}

// Server is the findmissing web UI: the album pick, the accumulating
// pictures picks, and the diff between them.
type Server struct {
	client *photos.Client
	mux    *http.ServeMux
	// fetchMedia fetches a media URL with the user's token. It is a
	// field so tests can stub it; in production it is the client's
	// authenticated request.
	fetchMedia func(req *http.Request) (*http.Response, error)

	mu       sync.Mutex
	album    pickState
	pictures pickState
	media    map[string]mediaRef
	// savedStore is the named Picker selections (see saved.go).
	// Mounted in the app it is the app's shared store (SetSavedStore),
	// so saves here are visible in labelling/sort immediately;
	// standalone it is this process's own store over the same file.
	savedStore *savedselections.Store
	// fetchSessionItems re-lists a Picker session's items. It is a
	// field so tests can stub it; in production it is the client's
	// authenticated call.
	fetchSessionItems func(sessionID string) ([]*photos.MediaItem, error)
	// newPickerSession creates a Picker session. It is a field so
	// tests can stub it; in production it is the client's call.
	newPickerSession func() (*photos.PickerSession, error)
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
	// stockProvider supplies the rail low-stock badge state for
	// the header poll. Mounted in the app, the app passes its
	// album-cache-backed provider; standalone this server has no
	// album cache, so it stays nil and the count reports unknown
	// — no badge, never a false warning.
	stockProvider func() quotas.Stock
}

// NewServer builds the web UI around an already-authenticated Photos
// client.
func NewServer(client *photos.Client) *Server {
	s := &Server{client: client, mux: http.NewServeMux(), media: map[string]mediaRef{}, savedStore: savedselections.NewStore(savedselections.DefaultPath), prefsPath: preferences.DefaultPath, quotasURL: quotas.AppURL}
	s.fetchMedia = func(req *http.Request) (*http.Response, error) {
		return client.DoWithAuth(req)
	}
	s.fetchSessionItems = func(sessionID string) ([]*photos.MediaItem, error) {
		if s.client == nil {
			return nil, fmt.Errorf("no Photos client")
		}
		return s.client.GetAllMediaItemsForSessionID(sessionID)
	}
	s.newPickerSession = func() (*photos.PickerSession, error) {
		if s.client == nil {
			return nil, fmt.Errorf("no Photos client")
		}
		return s.client.NewPickerSession()
	}
	s.routes()
	return s
}

// Handler returns the server's HTTP handler.
func (s *Server) Handler() http.Handler { return s.mux }

// SetRailRenderer supplies the sidebar HTML for the page, replacing
// the standalone rail. The photosync app uses it so the mounted
// diff tool carries the app's rail (current folder, steps, theme
// toggle) and looks like part of the app.
func (s *Server) SetRailRenderer(render func() string) {
	s.railRenderer = render
}

// SetPreferencesPath points the tool at a specific website-
// preferences file. The photosync app passes its own path so the
// mounted diff tool and the app share the one theme value.
func (s *Server) SetPreferencesPath(path string) {
	s.prefsPath = path
}

// SetQuotasURL points the quota header's link at the management
// page. The photosync app passes "/quotas" when mounting the
// tool; standalone it defaults to the app's page.
func (s *Server) SetQuotasURL(url string) {
	s.quotasURL = url
}

// SetStockProvider supplies the low-stock badge state for the
// header poll. The photosync app passes its own provider when
// mounting the tool, so the mounted diff page's badge matches
// every other app page; standalone it is never set.
func (s *Server) SetStockProvider(provider func() quotas.Stock) {
	s.stockProvider = provider
}

// SetSavedStore supplies the shared saved-selections store. The
// photosync app passes its own when mounting the tool, so the diff
// page and labelling/sort share one list in-process; standalone the
// server keeps its own store over the same file.
func (s *Server) SetSavedStore(store *savedselections.Store) {
	s.savedStore = store
}

// standaloneRail is the sidebar when the tool runs on its own
// port: the same shared rail as every other page (webassets.Rail)
// with the steps and side tools linking to the photosync app and
// the diff tool marked current. No folder block (this server has
// no folder) and no low-stock badge (no album cache here; the
// header poll reports the count unknown).
func standaloneRail(theme string) string {
	return webassets.Rail{
		Current: "diff",
		Steps: []webassets.RailStep{
			{ID: "sort", Label: "1 · Sort", Href: "http://127.0.0.1:8768/sort"},
			{ID: "name", Label: "2 · Name folders", Href: "http://127.0.0.1:8768/name"},
			{ID: "diff", Label: "3 · Album diff", Href: "http://127.0.0.1:8768/findmissing/"},
			{ID: "label", Label: "4 · Label albums", Href: "http://127.0.0.1:8768/label"},
		},
		ManageAlbumsHref: quotas.ManageAlbumsAppURL,
		Theme:            theme,
	}.HTML()
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /", s.handleIndex)
	s.mux.HandleFunc("GET /app.js", s.handleJS)
	s.mux.HandleFunc("GET /style.css", s.handleCSS)
	s.mux.HandleFunc("GET /theme.js", s.handleThemeJS)
	s.mux.HandleFunc("GET /shared.css", webassets.ServeSharedCSS)
	s.mux.HandleFunc("GET /saved.js", webassets.ServeSavedJS)
	s.mux.HandleFunc("GET /quotas-header.js", webassets.ServeQuotasHeaderJS)
	s.mux.HandleFunc("GET /api/quotas/state", func(w http.ResponseWriter, r *http.Request) {
		quotas.Handler(photos.DefaultUsagePath, suggest.DefaultUsagePath, s.quotasURL, s.stockProvider)(w, r)
	})
	s.mux.HandleFunc("GET /api/preferences", s.handlePreferences)
	s.mux.HandleFunc("POST /api/preferences", s.handlePreferences)
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("GET /api/thumb", s.handleThumb)
	s.mux.HandleFunc("GET /api/video", s.handleVideo)
	s.mux.HandleFunc("POST /api/album/start", s.handleAlbumStart)
	s.mux.HandleFunc("POST /api/album/add", s.handleAlbumAdd)
	s.mux.HandleFunc("GET /api/album/status", s.handleAlbumStatus)
	s.mux.HandleFunc("POST /api/reset", s.handleReset)
	s.mux.HandleFunc("POST /api/pictures/start", s.handlePicturesStart)
	s.mux.HandleFunc("GET /api/pictures/status", s.handlePicturesStatus)
	s.mux.HandleFunc("POST /api/pictures/reselect", s.handlePicturesReselect)
	s.mux.HandleFunc("POST /api/saved", s.handleSavedSave)
	s.mux.HandleFunc("POST /api/saved/load", s.handleSavedLoad)
	s.mux.HandleFunc("POST /api/saved/delete", s.handleSavedDelete)
	s.mux.HandleFunc("POST /api/saved/rename", s.handleSavedRename)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	rail := standaloneRail(preferences.Theme(s.prefsPath))
	if s.railRenderer != nil {
		rail = s.railRenderer()
	}
	html := strings.Replace(string(indexHTML), "<!--STEP_NAV-->", rail, 1)
	// Mounted in the app as step 3, the page ends with a continue
	// link to labelling (step 4), completing the step chain.
	// Standalone there is no next step on this server, so no link.
	continueLink := ""
	if s.railRenderer != nil {
		continueLink = `<p class="continue-row"><a class="continue" href="/label">Continue to labelling →</a></p>`
	}
	html = strings.Replace(html, "<!--CONTINUE-->", continueLink, 1)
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

func (s *Server) handleThemeJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(themeJS)
}

func (s *Server) handleJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(appJS)
}

func (s *Server) handleCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Write(styleCSS)
}

// itemJSON is one photo in the diff, as the page shows it. Thumb is
// the list thumbnail, Full the wider lightbox image, Video the
// playable video — only the ones that apply to the item are set.
type itemJSON struct {
	ID       string `json:"id"`
	Filename string `json:"filename"`
	Taken    string `json:"taken"`
	Thumb    string `json:"thumb"`
	Full     string `json:"full"`
	Video    string `json:"video"`
	IsVideo  bool   `json:"isVideo"`
}

type stateJSON struct {
	// Step is album (pick the album), pictures (pick the pictures to
	// compare), or done (both picked, diff shown). It is derived from
	// what has been picked, not stored, so it cannot go stale.
	Step             string                 `json:"step"`
	AlbumPicker      string                 `json:"albumPicker"`
	AlbumDone        bool                   `json:"albumDone"`
	AlbumCount       int                    `json:"albumCount"`
	PicturesPicker   string                 `json:"picturesPicker"`
	PicturesPickDone bool                   `json:"picturesPickDone"`
	PicturesCount    int                    `json:"picturesCount"`
	ExcludedCount    int                    `json:"excludedCount"`
	Saved            []savedselections.Meta `json:"saved,omitempty"`
	SavedCorrupt     bool                   `json:"savedCorrupt,omitempty"`
	AlbumStale       string                 `json:"albumStale,omitempty"`
	PicturesStale    string                 `json:"picturesStale,omitempty"`
	Missing          []itemJSON             `json:"missing,omitempty"`
	Present          []itemJSON             `json:"present,omitempty"`
}

// thumbURL is the thumbnail URL for a picked item: the same-origin
// proxy, which fetches the sized JPEG with the user's token. A
// video's base URL serves a thumbnail frame with the image
// parameters; -no drops the play-button overlay Google bakes into
// video thumbnails. An item with no base URL gets none.
func thumbURL(item *photos.MediaItem) string {
	if item.BaseURL == "" {
		return ""
	}
	if strings.HasPrefix(item.MimeType, "video/") {
		return "api/thumb?item=" + url.QueryEscape(item.ID) + "&w=400&h=300&no=1"
	}
	return "api/thumb?item=" + url.QueryEscape(item.ID)
}

// fullURL is the lightbox image for a picked photo: the same proxy at
// 1600px wide, which also converts HEIC to JPEG.
func fullURL(item *photos.MediaItem) string {
	if item.BaseURL == "" || strings.HasPrefix(item.MimeType, "video/") {
		return ""
	}
	return "api/thumb?item=" + url.QueryEscape(item.ID) + "&w=1600"
}

// videoURL is the playable video for a picked video: the video proxy,
// which fetches the video bytes with the user's token.
func videoURL(item *photos.MediaItem) string {
	if item.BaseURL == "" || !strings.HasPrefix(item.MimeType, "video/") {
		return ""
	}
	return "api/video?item=" + url.QueryEscape(item.ID)
}

func toItemJSON(item *photos.MediaItem) itemJSON {
	return itemJSON{
		// The Picker ID is the Library media item ID, and it builds
		// the direct Google Photos link (photos.google.com/lr/photo/<id>)
		// the row shows. It is not displayed in the UI anymore.
		ID:       item.ID,
		Filename: item.Filename,
		Taken:    item.MediaMetadata.CreationTime,
		Thumb:    thumbURL(item),
		Full:     fullURL(item),
		Video:    videoURL(item),
		IsVideo:  strings.HasPrefix(item.MimeType, "video/"),
	}
}

// exclusionRange reads the date-range exclusion from the request's
// from/to query parameters. The exclusion is URL state owned by the
// page (?from=YYYY-MM-DD&to=YYYY-MM-DD), sent with every state
// request; the server stores nothing. Either end may be empty.
func exclusionRange(r *http.Request) (from, to string, err error) {
	from, to = r.URL.Query().Get("from"), r.URL.Query().Get("to")
	for _, d := range []string{from, to} {
		if d == "" {
			continue
		}
		if _, err := time.Parse("2006-01-02", d); err != nil {
			return "", "", fmt.Errorf("not a date (YYYY-MM-DD): %q", d)
		}
	}
	return from, to, nil
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	excludeFrom, excludeTo, err := exclusionRange(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	savedMetas, savedCorrupt := s.savedStore.Metas()
	s.mu.Lock()
	defer s.mu.Unlock()
	st := stateJSON{
		AlbumPicker:      s.album.pickerURI,
		AlbumDone:        s.album.done,
		AlbumCount:       len(s.album.items),
		PicturesPicker:   s.pictures.pickerURI,
		PicturesPickDone: s.pictures.done,
		PicturesCount:    len(s.pictures.items),
		Saved:            savedMetas,
		SavedCorrupt:     savedCorrupt,
		AlbumStale:       s.album.stale,
		PicturesStale:    s.pictures.stale,
	}
	compared := ApplyExclusion(s.pictures.items, excludeFrom, excludeTo)
	st.ExcludedCount = len(s.pictures.items) - len(compared)
	st.Step = "album"
	if s.album.done {
		st.Step = "pictures"
	}
	// The diff shows as soon as there are pictures to compare — there
	// is no "show the diff" step anymore. Adding more pictures just
	// grows the set and the diff updates.
	if s.album.done && len(s.pictures.items) > 0 {
		st.Step = "done"
		missing, present := Diff(s.album.items, compared)
		for _, item := range missing {
			st.Missing = append(st.Missing, toItemJSON(item))
		}
		for _, item := range present {
			st.Present = append(st.Present, toItemJSON(item))
		}
	}
	writeJSON(w, st)
}

// thumbSuffix builds the size suffix for a base URL from the w, h
// and no query parameters: "=w400" for a photo, "=w400-h300-no" for
// a video thumbnail frame (the -no drops the play-button overlay).
// Widths and heights are clamped to [100, 4000].
func thumbSuffix(w, h, no string) string {
	width := 400
	if n, err := strconv.Atoi(w); err == nil {
		width = min(max(n, 100), 4000)
	}
	suffix := fmt.Sprintf("=w%d", width)
	if n, err := strconv.Atoi(h); err == nil && n >= 100 && n <= 4000 {
		suffix += fmt.Sprintf("-h%d", n)
	}
	if no == "1" {
		suffix += "-no"
	}
	return suffix
}

// handleThumb serves one thumbnail through the server: it fetches the
// picked item's base URL (sized per the w/h/no parameters, 400px wide
// by default, which also converts HEIC to JPEG) with the user's token
// and streams it to the page. A plain <img> to the base URL cannot
// send the Authorization header, so the browser gets a 403 and the
// thumbnail breaks — that is why this proxy exists. Base URLs live
// about 60 minutes, so a stale page's thumbnails fail here with a 502
// and the page drops the image.
func (s *Server) handleThumb(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("item")
	if id == "" {
		http.Error(w, "missing item", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	ref, ok := s.mediaRefLocked(id)
	s.mu.Unlock()
	if !ok {
		http.Error(w, "unknown thumbnail", http.StatusNotFound)
		return
	}
	q := r.URL.Query()
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, ref.baseURL+thumbSuffix(q.Get("w"), q.Get("h"), q.Get("no")), nil)
	if err != nil {
		http.Error(w, fmt.Sprintf("could not build the thumbnail request: %v", err), http.StatusInternalServerError)
		return
	}
	resp, err := s.fetchMedia(req)
	if err != nil {
		log.Printf("findmissing: thumbnail %s: fetch failed: %v", id, err)
		http.Error(w, fmt.Sprintf("could not fetch the thumbnail: %v", err), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("findmissing: thumbnail %s: upstream %d", id, resp.StatusCode)
		http.Error(w, "could not fetch the thumbnail", http.StatusBadGateway)
		return
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if _, err := io.Copy(w, resp.Body); err != nil {
		log.Printf("could not stream thumbnail %s: %v", id, err)
	}
}

// fetchWithRetry fetches req, retrying once after 2s on a transport
// error or a 5xx — Google's video transcode can fail the first time a
// video is requested. A 4xx is permanent (an expired base URL, a
// video that has not finished processing) and is not retried.
func (s *Server) fetchWithRetry(req *http.Request) (*http.Response, error) {
	var resp *http.Response
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			time.Sleep(2 * time.Second)
		}
		resp, err = s.fetchMedia(req)
		if err != nil {
			continue
		}
		if resp.StatusCode < 500 {
			return resp, nil
		}
		resp.Body.Close()
	}
	return resp, err
}

// handleVideo serves one picked video through the server: it fetches
// the video bytes (=dv) with the user's token and streams them to the
// page's <video> element, which cannot send the Authorization header
// itself. The browser's Range header is forwarded and the upstream
// status and range headers are passed back, so seeking works.
func (s *Server) handleVideo(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("item")
	if id == "" {
		http.Error(w, "missing item", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	ref, ok := s.mediaRefLocked(id)
	s.mu.Unlock()
	if !ok {
		http.Error(w, "unknown video", http.StatusNotFound)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, ref.baseURL+"=dv", nil)
	if err != nil {
		http.Error(w, fmt.Sprintf("could not build the video request: %v", err), http.StatusInternalServerError)
		return
	}
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}
	start := time.Now()
	resp, err := s.fetchWithRetry(req)
	if err != nil {
		log.Printf("findmissing: video %s: fetch failed: %v", id, err)
		http.Error(w, fmt.Sprintf("could not fetch the video: %v", err), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		log.Printf("findmissing: video %s: upstream %d after %s", id, resp.StatusCode, time.Since(start).Round(time.Millisecond))
		http.Error(w, "could not fetch the video", http.StatusBadGateway)
		return
	}
	log.Printf("findmissing: video %s: upstream %d %s (%s) in %s", id, resp.StatusCode, resp.Header.Get("Content-Type"), resp.Header.Get("Content-Length"), time.Since(start).Round(time.Millisecond))
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(w, resp.Body); err != nil {
		log.Printf("could not stream video %s: %v", id, err)
	}
}

func (s *Server) handleAlbumStart(w http.ResponseWriter, r *http.Request) {
	session, err := s.newPickerSession()
	if err != nil {
		http.Error(w, fmt.Sprintf("could not create a Picker session: %v", err), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	// Picking the album only swaps the album: the pictures stay
	// exactly as they are, and so does the page's URL date
	// exclusion. The diff
	// re-runs on the same pictures once the new album is picked, so
	// swapping albums never forces a re-pick of the pictures. The
	// pictures only change when they are re-picked on purpose.
	s.album = pickState{sessionID: session.ID, pickerURI: session.PickerURI + "/autoclose", sessionExpires: session.ExpireTime}
	s.mu.Unlock()
	writeJSON(w, map[string]string{"pickerUri": session.PickerURI + "/autoclose"})
}

// handleAlbumAdd picks another batch into the album on top of what is
// already there, instead of replacing it — the mirror of adding more
// pictures. That is how an album bigger than the 2,000-item
// per-session cap is built: pick, pick again, and the sets merge
// (MergeItems dedupes by filename + creation time, so a photo picked
// in both batches is counted once). The pictures and the date
// exclusion (URL state) is untouched.
func (s *Server) handleAlbumAdd(w http.ResponseWriter, r *http.Request) {
	session, err := s.newPickerSession()
	if err != nil {
		http.Error(w, fmt.Sprintf("could not create a Picker session: %v", err), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	s.album.sessionID = session.ID
	s.album.pickerURI = session.PickerURI + "/autoclose"
	s.album.sessionExpires = session.ExpireTime
	s.album.fetching = false
	s.album.done = false
	s.album.appendMode = true
	s.mu.Unlock()
	writeJSON(w, map[string]string{"pickerUri": session.PickerURI + "/autoclose"})
}

// handleReset clears the current comparison — the album, the
// pictures and the thumbnail cache — and puts the
// page back at the start. The saved selections are untouched: they
// are how he gets back to where he was.
func (s *Server) handleReset(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.album = pickState{}
	s.pictures = pickState{}
	s.media = map[string]mediaRef{}
	s.mu.Unlock()
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handlePicturesStart(w http.ResponseWriter, r *http.Request) {
	session, err := s.newPickerSession()
	if err != nil {
		http.Error(w, fmt.Sprintf("could not create a Picker session: %v", err), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	// A new pictures pick adds to the ones already picked — it never
	// clears them. That is how a comparison bigger than the 2,000-item
	// per-session cap is built: pick, pick again, and the sets merge.
	s.pictures.sessionID = session.ID
	s.pictures.pickerURI = session.PickerURI + "/autoclose"
	s.pictures.sessionExpires = session.ExpireTime
	s.pictures.fetching = false
	s.pictures.done = false
	s.pictures.appendMode = true
	s.mu.Unlock()
	writeJSON(w, map[string]string{"pickerUri": session.PickerURI + "/autoclose"})
}

// handlePicturesReselect drops the picked pictures and starts a fresh
// pictures pick: the album stays (the page clears the URL date
// exclusion, which belonged to the old pictures), and the diff is
// hidden until the new
// pick lands — the step goes back to pictures because the pictures
// are empty, and it goes to done again as soon as the new pick has
// items. The in-flight fetch guard in pollStep drops a fetch for the
// old session, so a reselect mid-poll is safe.
func (s *Server) handlePicturesReselect(w http.ResponseWriter, r *http.Request) {
	session, err := s.newPickerSession()
	if err != nil {
		http.Error(w, fmt.Sprintf("could not create a Picker session: %v", err), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	s.pictures = pickState{sessionID: session.ID, pickerURI: session.PickerURI + "/autoclose", appendMode: true, sessionExpires: session.ExpireTime}
	s.mu.Unlock()
	writeJSON(w, map[string]string{"pickerUri": session.PickerURI + "/autoclose"})
}

// pollStep checks one pick's session: if the user has picked, it
// fetches the picked items once and records them. It is called from
// the status endpoints, which the page polls every few seconds. The
// fetch runs outside the lock (it takes a while for a big pick), and
// the fetching flag keeps two concurrent polls from fetching twice.
// Fetched items are registered for the thumbnail proxy, and on an
// accumulating side they merge into the items already picked instead
// of replacing them. It also reports the phase — "waiting" while the
// pick is still open or Google is processing it, "fetching" while the
// picked items are being downloaded, "done" once they are in — so the
// page can say what it is doing instead of looping a bare countdown
// while the download runs.
func (s *Server) pollStep(st *pickState) (done bool, count int, phase string, err error) {
	s.mu.Lock()
	if st.done {
		defer s.mu.Unlock()
		return true, len(st.items), "done", nil
	}
	if st.fetching {
		defer s.mu.Unlock()
		return false, 0, "fetching", nil
	}
	if st.sessionID == "" {
		defer s.mu.Unlock()
		return false, 0, "waiting", nil
	}
	sessionID := st.sessionID
	appendMode := st.appendMode
	s.mu.Unlock()

	info, err := s.client.GetSessionInfo(sessionID)
	if err != nil {
		return false, 0, "", err
	}
	if !info.MediaItemsSet {
		return false, 0, "waiting", nil
	}

	s.mu.Lock()
	if st.done {
		defer s.mu.Unlock()
		return true, len(st.items), "done", nil
	}
	st.fetching = true
	s.mu.Unlock()

	items, err := s.client.GetAllMediaItemsForSessionID(sessionID)

	s.mu.Lock()
	defer s.mu.Unlock()
	if st.sessionID != sessionID {
		// The user restarted this step while the fetch was running,
		// so the fetched items belong to the old session — drop them
		// and leave the new step's state untouched.
		return false, 0, "waiting", nil
	}
	st.fetching = false
	if err != nil {
		return false, 0, "", err
	}
	if appendMode {
		st.items = MergeItems(st.items, items)
	} else {
		st.items = items
	}
	s.registerMediaLocked(items, sessionID)
	st.done = true
	return true, len(st.items), "done", nil
}

func (s *Server) handleAlbumStatus(w http.ResponseWriter, r *http.Request) {
	done, count, phase, err := s.pollStep(&s.album)
	if err != nil {
		http.Error(w, fmt.Sprintf("could not check the Picker session: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"done": done, "count": count, "phase": phase})
}

func (s *Server) handlePicturesStatus(w http.ResponseWriter, r *http.Request) {
	done, count, phase, err := s.pollStep(&s.pictures)
	if err != nil {
		http.Error(w, fmt.Sprintf("could not check the Picker session: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"done": done, "count": count, "phase": phase})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("could not write JSON response: %v", err)
	}
}

// Serve starts the web UI and blocks until the user stops it with
// Ctrl-C. It listens on 127.0.0.1:port — 8766 by default, so the URL is
// the same every run and can be bookmarked (never 8080, which the
// Photos OAuth callback uses) — prints the URL, and opens it in the
// browser on macOS (best-effort; elsewhere it just prints the URL). If
// the port is already in use it says so plainly instead of silently
// picking another one: use --port to pick a different port.
func Serve(client *photos.Client, port int) error {
	s := NewServer(client)
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return fmt.Errorf("cannot listen on 127.0.0.1:%d (is another findmissing web UI already running? use --port to pick another): %w", port, err)
	}
	url := "http://" + listener.Addr().String()
	fmt.Printf("Findmissing web UI running at %s\n", url)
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
