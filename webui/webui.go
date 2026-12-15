// Package webui is the visual mode for suggestnames: a local web app
// that walks through the folder-naming flow, showing each cluster's
// photos next to the candidate places so the pick can be made by
// looking instead of by filename.
//
// It is deliberately a thin layer over the suggest package: folders are
// listed, photos loaded and clustered, and names composed with the
// shared suggest functions. The server only adds HTTP, the rename,
// and thumbnails; naming picks live in the browser (localStorage),
// sent back only at confirm. See README.md for the user-facing
// behavior (port, thumbnails, videos, refresh rules).
package webui

import (
	"context"
	"crypto/sha1"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jastribl/photosync/managealbums"
	"github.com/jastribl/photosync/metadata"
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

//go:embed static/label.html
var labelHTML []byte

//go:embed static/label.js
var labelJS []byte

//go:embed static/label.css
var labelCSS []byte

//go:embed static/sort.html
var sortHTML []byte

//go:embed static/sort.js
var sortJS []byte

//go:embed static/sort.css
var sortCSS []byte

//go:embed static/choose.html
var chooseHTML []byte

//go:embed static/choose.js
var chooseJS []byte

//go:embed static/quotas.html
var quotasHTML []byte

//go:embed static/quotas.js
var quotasJS []byte

//go:embed static/quotas.css
var quotasCSS []byte

const (
	statusPending   = "pending"   // not looked at yet
	statusRenamed   = "renamed"   // renamed via the UI
	statusSkipped   = "skipped"   // user skipped the folder
	statusNoGPS     = "no-gps"    // opened, but no photo has GPS
	statusEmpty     = "empty"     // opened, but no photos in the folder
	statusUnchanged = "unchanged" // proposed name was already the name
)

const (
	pickNone   = "none"
	pickPlace  = "place"
	pickCustom = "custom"
	pickEdited = "edited" // a candidate picked, then edited in place
	pickSkip   = "skip"
)

// A folder's identity is its YYYY-MM-DD date prefix, not its full
// name and not a startup-assigned number: renames only ever change
// the description after the date, so the same folder stays addressable
// under the same id across renames — including renames made by hand
// outside the browser.
type Server struct {
	cfg     suggest.Config
	rootDir string
	mu      sync.Mutex
	folders []*folderState
	byID    map[string]*folderState
	mux     *http.ServeMux

	thumbDir  string
	hasSips   bool
	hasFFmpeg bool
	usagePath string
	// geocodingUsagePath is the reverse-geocoding tally file
	// (quotas page card + pinned header).
	geocodingUsagePath string
	// mapsJSUsagePath is the Maps JavaScript API map-load tally
	// file (quotas page card only, not in the pinned header).
	mapsJSUsagePath string
	// geocodeWarned keeps a geocoding failure (usually the API
	// not enabled on the key) to one log line per process
	// instead of one per cluster.
	geocodeWarned bool
	// convertImage turns src into a JPEG thumbnail at dst, at most
	// sizePx on its longest side. It defaults to sips on macOS; tests
	// replace it with a stub.
	convertImage func(src, dst string, sizePx int) error
	// convertVideo remuxes a video file into a browser-playable MP4
	// at dst (stream copy, no re-encode). convertPoster extracts one
	// frame as a JPEG poster at dst. Both default to ffmpeg; tests
	// replace them with stubs.
	convertVideo  func(src, dst string) error
	convertPoster func(src, dst string) error

	// photos is the Photos client for the labelling UI (label.go).
	// Nil on the naming server alone — the labelling handlers refuse
	// then, and label is nil too.
	photos PhotosClient
	label  *labelState

	sort         *sortState
	chooseFolder func() (string, error)

	// prefsPath is the shared website-preferences file
	// (cache/preferences.json — theme and lastFolder today). One
	// value for every tool and origin, not per-website browser
	// storage. Tests point it at a temp file.
	prefsPath string

	// shutdown gracefully stops the HTTP server; serve() wires
	// it to the same path Ctrl-C takes. Nil in tests that do not
	// exercise the rail Quit button.
	shutdown func()
}

// mountTool hosts a side tool (the album diff tool under
// /albumdiff/, Manage Albums under /managealbums/) in
// the photosync app, sharing the app's Photos client. The bare
// path redirects to the trailing-slash form so the tool's
// relative asset/API paths resolve inside the subpath.
func (s *Server) mountTool(prefix string, handler http.Handler) {
	stripped := http.StripPrefix(prefix, handler)
	s.mux.Handle("GET "+prefix+"/", stripped)
	s.mux.Handle("POST "+prefix+"/", stripped)
	s.mux.HandleFunc("GET "+prefix, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, prefix+"/", http.StatusFound)
	})
}

type folderState struct {
	id     string
	name   string // current name on disk; changes after a rename
	date   string
	status string

	loaded   bool
	loadErr  string
	clusters []clusterView
	// contentSig summarizes the folder's files (name, size, modtime)
	// as of the last load or refresh, so a refresh can tell whether
	// its photos changed: a photo moved between folders changes both
	// folders' signatures.
	contentSig string
}

// clusterView is one cluster as the UI shows it: its photos and the
// Places candidates near it, in time order. ResultCount is how many
// candidates the last search asked for, so the UI can offer to
// re-search with more.
type clusterView struct {
	Index int `json:"index"`
	// Key is a stable identity for this cluster (hash of its photos'
	// names/times, time range, and center): the browser keys stored
	// naming picks by it, so a pick only restores onto the same stop.
	Key         string      `json:"key"`
	Start       time.Time   `json:"start"`
	End         time.Time   `json:"end"`
	Photos      []photoView `json:"photos"`
	Candidates  []placeView `json:"candidates"`
	ResultCount int         `json:"resultCount"`
	LookupErr   string      `json:"lookupErr,omitempty"`

	// CenterLat/CenterLong is the cluster's center: the median
	// centroid of its photos' GPS points, the same point the
	// Places search ran from. The page links it to Google Maps so
	// the spot can be looked at by hand.
	CenterLat  float64 `json:"centerLat"`
	CenterLong float64 `json:"centerLong"`
	// NearLabel is the reverse-geocoded sanity line ("near
	// Neighborhood, City"); empty when geocoding is off,
	// unavailable, or found nothing.
	NearLabel string `json:"nearLabel,omitempty"`

	// geocodeName is the pickable locality name behind
	// NearLabel, offered as an area candidate when the Places
	// list is empty or weak. Server-side only; the candidate
	// itself carries the name to the page.
	geocodeName string
}

type photoView struct {
	Name  string    `json:"name"`
	Taken time.Time `json:"taken"`
	Thumb string    `json:"thumb"`
	// Videos only: IsVideo marks the file, Video is the playable MP4
	// URL (empty when no playable version can be made), and
	// DurationSec is the clip length in seconds.
	IsVideo     bool    `json:"isVideo"`
	Video       string  `json:"video,omitempty"`
	DurationSec float64 `json:"durationSec,omitempty"`
}

type placeView struct {
	// ID is the Places place ID. The page builds the Google Maps
	// link from it and the name
	// (maps/search/?api=1&query=<name>&query_place_id=<id>), so
	// opening a place's listing costs no extra API call — both
	// already come back in the Nearby Search response. The name
	// has to be there as the query: Google requires query on every
	// search URL, and a place ID on its own does not load.
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	DistanceM int    `json:"distanceM"`
	Address   string `json:"address"`
	// Lat/Long is the candidate's location from the Nearby
	// Search response, for its pin on the cluster map
	// (mapsjs.go). Zero for the area candidate, which has no
	// single point.
	Lat  float64 `json:"lat,omitempty"`
	Long float64 `json:"long,omitempty"`
	// IsArea marks the reverse-geocoded locality fallback
	// candidate (no place ID, no distance): pickable like any
	// candidate, shown with an "area" badge.
	IsArea bool `json:"isArea,omitempty"`
}

type pickState struct {
	Mode string `json:"mode"`
	Name string `json:"name,omitempty"`
	// Place is the candidate this pick came from, for place and edited
	// picks: the name the edited text started from, so the UI can keep
	// highlighting the right candidate after the text changes.
	Place string `json:"place,omitempty"`
}

// NewServer builds the web UI for the folders under cfg.RootDir. Only
// directories whose name starts with a YYYY-MM-DD date are listed;
// anything else is ignored. An empty cfg.RootDir builds a server
// with no folder chosen yet (the photosync app started without an
// argument): the folder-choice screen sets the root later, via
// setRoot.
func NewServer(cfg suggest.Config) (*Server, error) {
	rootDir := ""
	var entries []os.DirEntry
	if cfg.RootDir != "" {
		abs, err := filepath.Abs(cfg.RootDir)
		if err != nil {
			return nil, err
		}
		rootDir = abs
		entries, err = os.ReadDir(rootDir)
		if err != nil {
			return nil, err
		}
	}
	s := &Server{
		cfg:       cfg,
		rootDir:   rootDir,
		mux:       http.NewServeMux(),
		byID:      map[string]*folderState{},
		prefsPath: preferences.DefaultPath,
	}
	s.usagePath = cfg.UsagePath
	if s.usagePath == "" {
		s.usagePath = suggest.DefaultUsagePath
	}
	s.geocodingUsagePath = cfg.GeocodingUsagePath
	if s.geocodingUsagePath == "" {
		s.geocodingUsagePath = suggest.DefaultGeocodingUsagePath
	}
	s.mapsJSUsagePath = cfg.MapsJSUsagePath
	if s.mapsJSUsagePath == "" {
		s.mapsJSUsagePath = suggest.DefaultMapsJSUsagePath
	}
	s.convertImage = convertWithSips
	if _, err := exec.LookPath("sips"); err == nil {
		s.hasSips = true
	}
	s.convertVideo = convertVideoWithFFmpeg
	s.convertPoster = convertPosterWithFFmpeg
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		s.hasFFmpeg = true
	}
	thumbDir, err := os.MkdirTemp("", "photosync-thumbs-*")
	if err != nil {
		return nil, err
	}
	s.thumbDir = thumbDir
	s.chooseFolder = chooseFolderDialog
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == ".DS_Store" {
			continue
		}
		date, ok := suggest.ParseFolderDate(entry.Name())
		if !ok {
			continue
		}
		f := &folderState{
			id:     folderID(date, s.byID),
			name:   entry.Name(),
			date:   date,
			status: initialStatus(entry.Name()),
		}
		s.folders = append(s.folders, f)
		s.byID[f.id] = f
	}
	s.routes()
	return s, nil
}

// initialStatus is the status a folder starts with: a folder that
// already has a description ("YYYY-MM-DD - <places>") starts as
// renamed — it already has a name, and opening it re-derives its
// picks from that name — while only a bare date starts pending.
func initialStatus(name string) string {
	if folderDescription(name) != "" {
		return statusRenamed
	}
	return statusPending
}

// folderID picks an id for a folder with this date: the date itself
// when it is free, otherwise the date with a "~n" suffix. Two folders
// sharing a date only happens by hand (sortlocal makes one folder per
// date), but the second one still needs a stable, distinct id.
func folderID(date string, taken map[string]*folderState) string {
	if _, ok := taken[date]; !ok {
		return date
	}
	for n := 2; ; n++ {
		id := fmt.Sprintf("%s~%d", date, n)
		if _, ok := taken[id]; !ok {
			return id
		}
	}
}

// refreshLocked re-reads the root dir from disk and reconciles the
// folder list with it, keeping each folder's state (picks, clusters,
// status) attached to its id. Full re-scan each time; these are small
// directories, and there is no filesystem watcher to maintain. It
// returns an error only when the root dir itself cannot be read, in
// which case the old list is kept untouched.
func (s *Server) refreshLocked() error {
	entries, err := os.ReadDir(s.rootDir)
	if err != nil {
		return err
	}
	onDisk := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() && entry.Name() != ".DS_Store" {
			onDisk[entry.Name()] = true
		}
	}
	// Names already claimed by a folder state, so a rename lookup
	// never steals another folder's directory.
	claimed := map[string]bool{}
	for _, f := range s.folders {
		claimed[f.name] = true
	}
	kept := []*folderState{}
	for _, f := range s.folders {
		if onDisk[f.name] {
			kept = append(kept, f)
			continue
		}
		// The folder's name is gone: look for a directory with the
		// same date prefix that no other folder claims — that is
		// this folder under its new name.
		renamed := ""
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() || claimed[name] {
				continue
			}
			if date, ok := suggest.ParseFolderDate(name); ok && date == f.date {
				renamed = name
				break
			}
		}
		if renamed == "" {
			delete(s.byID, f.id)
			continue
		}
		claimed[renamed] = true
		f.name = renamed
		// The name on disk is the source of truth for todo-ness:
		// renamed by hand to include places, the folder is done;
		// renamed back to a bare date, it is todo again. Picks
		// derived from the old name are stale either way, so the
		// next open reloads and derives them from the new name.
		f.status = initialStatus(renamed)
		f.loaded = false
		f.clusters = nil
		f.loadErr = ""
		kept = append(kept, f)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || claimed[name] {
			continue
		}
		date, ok := suggest.ParseFolderDate(name)
		if !ok {
			continue
		}
		f := &folderState{
			id:     folderID(date, s.byID),
			name:   name,
			date:   date,
			status: initialStatus(name),
		}
		kept = append(kept, f)
		s.byID[f.id] = f
	}
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].date != kept[j].date {
			return kept[i].date < kept[j].date
		}
		return kept[i].name < kept[j].name
	})
	s.folders = kept
	// A folder's photos can change without its name changing — a
	// photo moved to another folder, for example — and the list
	// re-scan above only reconciles folder names. Compare each
	// folder's file listing with the one recorded at its last load:
	// when it differs, the cached clusters (and the picks on them,
	// which point at stops that may no longer exist) are stale, so
	// drop them and let the next open load the folder fresh. A
	// folder whose listing is unchanged keeps everything, picks
	// included.
	for _, f := range s.folders {
		sig, err := folderContentSig(filepath.Join(s.rootDir, f.name))
		if err != nil {
			continue
		}
		if f.loaded && sig != f.contentSig {
			f.loaded = false
			f.clusters = nil
			f.loadErr = ""
		}
		f.contentSig = sig
	}
	return nil
}

// folderContentSig summarizes a folder's files (name, size, modtime)
// so a refresh can tell whether its photos changed. Directories and
// .DS_Store are skipped, as in LoadPhotos. A rename moves the file
// out of one folder's listing and into another's, so both folders'
// signatures change; a file edited in place changes size or modtime.
func folderContentSig(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, e := range entries {
		if e.IsDir() || e.Name() == ".DS_Store" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "%s|%d|%d\n", e.Name(), info.Size(), info.ModTime().UnixNano())
	}
	return b.String(), nil
}

func (s *Server) Handler() http.Handler { return s.mux }

func (s *Server) Cleanup() error {
	return os.RemoveAll(s.thumbDir)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /", s.handleIndex)
	s.mux.HandleFunc("GET /name", s.handleNameIndex)
	s.mux.HandleFunc("GET /app.js", webassets.JSHandler(appJS))
	s.mux.HandleFunc("GET /style.css", webassets.CSSHandler(styleCSS))
	s.mux.HandleFunc("GET /theme.js", webassets.ServeThemeJS)
	s.mux.HandleFunc("POST /api/auth/reauth", s.handleReauth)
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("POST /api/shutdown", s.handleShutdown)
	s.mux.HandleFunc("GET /shared.css", webassets.ServeSharedCSS)
	s.mux.HandleFunc("GET /saved.js", webassets.ServeSavedJS)
	s.mux.HandleFunc("GET /picker.js", webassets.ServePickerJS)
	s.mux.HandleFunc("GET /album-filter.js", webassets.ServeAlbumFilterJS)
	s.mux.HandleFunc("GET /quotas-header.js", webassets.ServeQuotasHeaderJS)
	s.mux.HandleFunc("GET /api/preferences", s.handlePreferences)
	s.mux.HandleFunc("POST /api/preferences", s.handlePreferences)
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("POST /api/refresh", s.handleRefresh)
	s.mux.HandleFunc("POST /api/maps-js/load", s.handleMapsJSLoad)
	s.mux.HandleFunc("GET /api/folders/{id}", s.handleFolder)
	s.mux.HandleFunc("POST /api/folders/{id}/research", s.handleResearch)
	s.mux.HandleFunc("POST /api/folders/{id}/confirm", s.handleConfirm)
	s.mux.HandleFunc("POST /api/folders/{id}/skip", s.handleSkip)
	s.mux.HandleFunc("GET /api/thumb/{id}/{file}", s.handleThumb)
	s.mux.HandleFunc("GET /api/video/{id}/{file}", s.handleVideo)
	s.labelRoutes()
	s.sortRoutes()
	s.quotasRoutes()
}

// handleIndex is the landing page. It routes by the landing rule
// (see gating.go): no folder chosen yet -> the
// folder-choice screen; loose pictures -> sort; otherwise naming,
// even when every folder is already named. It never auto-jumps to
// album diff or labelling.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if s.currentRoot() == "" {
		s.servePage(w, chooseHTML, "")
		return
	}
	http.Redirect(w, r, s.stepGate().Landing, http.StatusSeeOther)
}

func (s *Server) handleNameIndex(w http.ResponseWriter, r *http.Request) {
	if gate := s.stepGate(); !gate.NameEnabled {
		http.Redirect(w, r, gate.Earliest, http.StatusSeeOther)
		return
	}
	s.servePage(w, indexHTML, "name")
}

// currentRoot is the root dir in use, or "" when no folder has been
// chosen yet. Guarded by s.mu because setRoot can change it while
// the server runs.
func (s *Server) currentRoot() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rootDir
}

// servePage writes a page with its left-rail chrome filled in: the
// static HTML carries a <!--STEP_NAV--> placeholder where the rail
// goes (inside .app-layout, beside .app-main).
func (s *Server) servePage(w http.ResponseWriter, page []byte, current string) {
	html := strings.Replace(string(page), "<!--STEP_NAV-->", s.stepNav(current), 1)
	// Stamp the stored theme on <html> so the first paint is
	// already right — no flash of the wrong theme.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(preferences.InjectTheme([]byte(html), s.prefsPath))
}

// handlePreferences serves the shared website preferences
// (cache/preferences.json): GET the object, POST merges into it.
// The theme toggle posts here; every tool reads the same file, so
// the choice is one value across app, diff tool, and backups.
func (s *Server) handlePreferences(w http.ResponseWriter, r *http.Request) {
	preferences.Handler(s.prefsPath)(w, r)
}

// stockStatus is the pre-created album stock as the rail warning
// needs it: how many of the NewScriptAlbum1–6 slots the album
// cache fills, whether that count is known yet (cache loaded at
// least once — before that, no warning), and whether it is at or
// below the low-stock threshold. A refresh failure keeps the last known
// count, since the cache keeps serving it. Pages that never read
// albums still warm the cache in the background so the warning
// can appear on a later render.
func (s *Server) stockStatus() (ready int, known, low bool) {
	if s.label == nil || s.label.store == nil {
		return 0, false, false
	}
	if !s.label.store.Loaded() {
		s.label.store.EnsureLoadedAsync()
		return 0, false, false
	}
	ready = managealbums.ReadyCount(s.label.store.Albums())
	return ready, true, managealbums.StockLow(ready, true)
}

// stockView is stockStatus in the shared header-state shape
// (quotas.Stock), for the badge poll. Calling it warms the
// album cache load in the background when unloaded (via
// stockStatus), so a cold start's badge appears on a later
// poll once the load lands; a failed load stays unknown and
// silent until a refresh succeeds.
func (s *Server) stockView() quotas.Stock {
	ready, known, low := s.stockStatus()
	manageURL := "/managealbums/"
	return quotas.Stock{
		Ready: ready, Known: known, Low: low,
		Total: managealbums.StockSize, ManageAlbumsURL: manageURL,
	}
}

// authClient is the Photos client viewed as the re-authentication
// surface, when the real client is installed (tests pass stubs
// without it, and the banner simply never shows there).
func (s *Server) authClient() interface {
	AuthExpired() bool
	Reauthenticate(context.Context) error
} {
	client, _ := s.photos.(interface {
		AuthExpired() bool
		Reauthenticate(context.Context) error
	})
	return client
}

// authExpired feeds the shared header's sign-in-expired banner.
func (s *Server) authExpired() bool {
	client := s.authClient()
	return client != nil && client.AuthExpired()
}

// handleReauth runs the browser sign-in flow for the banner's
// Re-authenticate button and answers {ok} / {ok:false,error}.
func (s *Server) handleReauth(w http.ResponseWriter, r *http.Request) {
	client := s.authClient()
	if client == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "no Google sign-in is configured in this tool"})
		return
	}
	if err := client.Reauthenticate(r.Context()); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// stepNav renders the left rail — the one shared sidebar
// (webassets.Rail) on every page: folder block, the four steps,
// Manage Albums with the low-stock badge, API quotas, theme
// toggle; only the current item differs per page (Dec 13, 2026,
// Justin). In the app the steps are local and gated; the backup
// tools (suggestnames/labelui) keep the same rail with the steps
// they do not serve linking into the app, their own naming (and
// labelling, for labelui) local and ungated, and their fixed
// root shown without a change link. Rendering the rail warms
// the album cache load (stockView), so the badge can appear via
// the header poll on a cold start.
func (s *Server) stepNav(current string) string {
	stock := s.stockView()
	rail := webassets.Rail{
		Current:    current,
		Folder:     s.currentRoot(),
		StockLow:   stock.Low,
		StockReady: stock.Ready,
		StockTotal: stock.Total,
		Theme:      preferences.Theme(s.prefsPath),
	}
	rail.ChangeFolderHref = "/choose"
	rail.ManageAlbumsHref = "/managealbums/"
	// The album diff tool is step 3, between naming and
	// labelling — it helps add pictures to albums before
	// labelling them (Justin's call). It is a helper step,
	// never gated: usable before a folder is chosen and
	// before naming is complete, and the landing route never
	// auto-routes to it.
	gate := s.stepGate()
	rail.Steps = []webassets.RailStep{
		{ID: "sort", Label: "1 · Sort", Href: "/sort"},
		{ID: "name", Label: "2 · Name folders", Href: "/name",
			Disabled: !gate.NameEnabled, DisabledReason: gate.NameReason},
		{ID: "diff", Label: "3 · Album diff", Href: "/albumdiff/"},
		{ID: "label", Label: "4 · Label albums", Href: "/label",
			Disabled: !gate.LabelEnabled, DisabledReason: gate.LabelReason},
	}
	return rail.HTML()
}

type folderSummary struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Date   string `json:"date"`
	Status string `json:"status"`
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// The list re-scans the root dir on every read, so a folder
	// renamed by hand on disk shows up under its new name as soon as
	// the page comes back to the list — no restart, no manual
	// refresh needed. A failed re-scan keeps the old list.
	_ = s.refreshLocked()
	folders := make([]folderSummary, 0, len(s.folders))
	for _, f := range s.folders {
		folders = append(folders, folderSummary{ID: f.id, Name: f.name, Date: f.date, Status: f.status})
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": folders, "gate": s.stepGateForRoot(s.rootDir)})
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refreshLocked(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not read the photo folders: " + err.Error()})
		return
	}
	folders := make([]folderSummary, 0, len(s.folders))
	for _, f := range s.folders {
		folders = append(folders, folderSummary{ID: f.id, Name: f.name, Date: f.date, Status: f.status})
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": folders, "gate": s.stepGateForRoot(s.rootDir)})
}

// folderDetail is the full view of one folder.
type folderDetail struct {
	// Root is the root dir path: the browser keys stored naming
	// picks by root + folder id, so picks never leak between roots.
	Root string `json:"root"`
	// ContentSig summarizes the folder's files (name, size, modtime).
	// The browser includes it in the stored-picks key: the working
	// root is usually the same path ("to sort") with different
	// pictures each batch, so same path + same folder name must not
	// inherit a previous batch's picks.
	ContentSig string `json:"contentSig"`
	ID         string `json:"id"`
	Name       string `json:"name"`
	Date       string `json:"date"`
	Status     string `json:"status"`
	LoadErr    string `json:"loadErr,omitempty"`
	// MapsAPIKey loads the Maps JavaScript API for the cluster
	// maps (mapsjs.go); empty hides them. The key is visible in
	// the page either way — setup docs recommend referrer +
	// API restrictions.
	MapsAPIKey   string        `json:"mapsApiKey,omitempty"`
	Clusters     []clusterView `json:"clusters"`
	Picks        []pickState   `json:"picks"`
	ProposedName string        `json:"proposedName"`
}

// editable reports whether a folder can still be worked on: pending
// folders, skipped ones (skipping is a pause, not a finish — opening
// one puts it back to pending), and renamed ones reopened for more
// edits. No-GPS and empty folders are finished states.
// editable reports whether the folder can be confirmed/skipped.
// No-GPS and empty folders are editable too: gating requires every
// date folder named before labelling, so they must be nameable by
// hand (the name box) even though there is nothing to look up.
func (f *folderState) editable() bool {
	return f.status == statusPending || f.status == statusSkipped || f.status == statusRenamed || f.status == statusUnchanged || f.status == statusNoGPS || f.status == statusEmpty
}

func (s *Server) handleFolder(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.folderFromRequestLocked(w, r)
	if !ok {
		return
	}
	if f.status == statusRenamed || f.status == statusUnchanged {
		// Reopening a folder that was already renamed starts over:
		// reload its photos and re-search Places fresh, then derive
		// the starting picks from the name it has now, so edits
		// continue from where they left off. The folder stays
		// reopenable after every rename.
		f.loaded = false
		f.clusters = nil
		f.loadErr = ""
	}
	if f.status == statusSkipped {
		// Skipping is a pause, not a finish: reopening a skipped
		// folder puts it back in the queue so it can be worked on
		// again, with the picks it already had. It still never
		// auto-advances into — only pending folders do. The
		// cached clusters are still valid (the name never
		// changed), so there is no need to reload or re-search.
		// A bare folder goes back to pending; a folder that
		// already has places in its name goes back to renamed —
		// it was never todo.
		f.status = initialStatus(f.name)
	}
	s.loadFolderLocked(f)
	writeJSON(w, http.StatusOK, s.detailLocked(f))
}

// loadFolderLocked fills in a folder's clusters and candidates on first
// open. Places is only called for folders the user actually opens, and
// only once per folder while it is pending — reopening a renamed folder
// resets loaded first, so it re-searches fresh (see handleFolder).
func (s *Server) loadFolderLocked(f *folderState) {
	if f.loaded {
		return
	}
	f.loaded = true
	folderPath := filepath.Join(s.rootDir, f.name)
	photos, err := suggest.LoadPhotos(folderPath)
	if err != nil {
		f.loadErr = err.Error()
		return
	}
	// Record the file listing this load is based on, so a later
	// refresh can tell whether the folder's photos changed since.
	if sig, err := folderContentSig(folderPath); err == nil {
		f.contentSig = sig
	}
	if len(photos) == 0 {
		f.status = statusEmpty
		return
	}
	suggest.InheritGPS(photos)
	if !suggest.HasAnyGPS(photos) {
		f.status = statusNoGPS
		return
	}
	clusters := suggest.ClusterPhotos(photos, s.cfg.TimeGap, s.cfg.DistanceM)
	for i, cluster := range clusters {
		view := clusterView{
			Index: i,
			Start: cluster.Start,
			End:   cluster.End,
			// Initialize both lists empty, never nil: a Go nil slice
			// encodes as JSON null, and the client reads .length on
			// both — a null on one middle cluster threw mid-render
			// and every cluster after it never rendered (Dec 2026:
			// a 10-stop folder showed only its first 2 stops, the
			// third having zero Nearby Search results).
			Photos:     []photoView{},
			Candidates: []placeView{},
			CenterLat:  cluster.CenterLat,
			CenterLong: cluster.CenterLong,
		}
		for _, p := range cluster.Photos {
			pv := photoView{
				Name:  p.Name,
				Taken: p.Taken,
				Thumb: fmt.Sprintf("/api/thumb/%s/%s", f.id, url.PathEscape(p.Name)),
			}
			if p.IsVideo {
				pv.IsVideo = true
				pv.DurationSec = p.Duration.Seconds()
				// The video URL is only advertised when a playable
				// version can be produced; otherwise the grid shows
				// the poster (or placeholder) with no player.
				if s.playableCodec(p.VideoCodec) {
					pv.Video = fmt.Sprintf("/api/video/%s/%s", f.id, url.PathEscape(p.Name))
				}
			}
			view.Photos = append(view.Photos, pv)
		}
		view.Key = clusterKey(view)
		s.geocodeClusterLocked(&view)
		s.searchClusterLocked(&view, suggest.DefaultMaxResults)
		f.clusters = append(f.clusters, view)
	}
	// A folder that was empty or had no GPS can gain photos (or GPS
	// photos) afterwards — a refresh invalidates it and it reloads
	// here, so it goes back to its name-derived status (pending
	// for a bare date, renamed when it already has places) instead
	// of staying stuck in its finished state.
	if f.status == statusEmpty || f.status == statusNoGPS {
		f.status = initialStatus(f.name)
	}
}

// clusterKey is a cluster's stable identity: a hash of its time
// range, center, and each photo's name and taken time. The same
// stop loaded again (even after a server restart) gets the same
// key; a stop whose photos changed gets a different one, so stored
// browser picks never silently attach to a changed cluster.
func clusterKey(view clusterView) string {
	h := sha1.New()
	fmt.Fprintf(h, "%d|%d|%.6f|%.6f\n", view.Start.UnixNano(), view.End.UnixNano(), view.CenterLat, view.CenterLong)
	for _, photo := range view.Photos {
		fmt.Fprintf(h, "%s|%d\n", photo.Name, photo.Taken.UnixNano())
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// derivePicks returns the starting picks from the folder's current
// description, positionally. These are only a starting point sent to
// the browser; the user's picks live in localStorage there and come
// back with the confirm request — the server stores no pick state. The description was composed by joining
// the picks in cluster order with ", ", so splitting it back on ", "
// maps segment i to cluster i. A segment that matches one of its
// cluster's candidates becomes a place pick; anything else becomes a
// custom pick, so a freeform hand-edited name still maps to something
// sensible. Segments past the last cluster have no cluster to attach
// to and are left out of the picks — the full name still shows in the
// editable name box, so nothing is lost. A folder with no description
// leaves every cluster unpicked.
func derivePicks(f *folderState) []pickState {
	picks := make([]pickState, len(f.clusters))
	for i := range picks {
		picks[i] = pickState{Mode: pickNone}
	}
	desc := folderDescription(f.name)
	if desc == "" {
		return picks
	}
	for i, seg := range strings.Split(desc, ", ") {
		if i >= len(f.clusters) {
			break
		}
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if candidateNamed(f.clusters[i].Candidates, seg) {
			picks[i] = pickState{Mode: pickPlace, Name: seg, Place: seg}
		} else {
			picks[i] = pickState{Mode: pickCustom, Name: seg}
		}
	}
	return picks
}

func folderDescription(name string) string {
	date, ok := suggest.ParseFolderDate(name)
	if !ok {
		return ""
	}
	rest := strings.TrimSpace(strings.TrimPrefix(name, date))
	rest = strings.TrimPrefix(rest, "-")
	return strings.TrimSpace(rest)
}

// searchClusterLocked runs one Nearby Search for a cluster and fills
// in its candidates. count caps how many results come back; the API
// charges per call regardless of count, so re-searching with more
// costs nothing extra. A fresh empty list (never nil) is installed
// first, so a failed or empty search still leaves the cluster
// renderable.
func (s *Server) searchClusterLocked(view *clusterView, count int) {
	places, err := s.cfg.Places.SearchNearby(context.Background(), view.CenterLat, view.CenterLong, s.cfg.RadiusM, count)
	view.Candidates = []placeView{}
	view.LookupErr = ""
	if err != nil {
		// A quota failure is not a bug in the page: say plainly
		// that the daily quota is reached and when it resets,
		// instead of showing the raw API error. The area
		// fallback below still applies — a Places failure is
		// exactly when a locality name beats nothing.
		if errors.Is(err, suggest.ErrQuotaExceeded) {
			view.LookupErr = "Daily Places quota reached — it resets at midnight Pacific. Try again tomorrow."
		} else {
			view.LookupErr = err.Error()
		}
		s.appendAreaCandidate(view)
		return
	}
	for _, place := range places {
		kind := place.PrimaryType
		if kind == "" && len(place.Types) > 0 {
			kind = place.Types[0]
		}
		view.Candidates = append(view.Candidates, placeView{
			ID:        place.ID,
			Name:      place.Name,
			Type:      kind,
			DistanceM: int(suggest.HaversineM(view.CenterLat, view.CenterLong, place.Lat, place.Long) + 0.5),
			Address:   place.Address,
			Lat:       place.Lat,
			Long:      place.Long,
		})
	}
	s.appendAreaCandidate(view)
	view.ResultCount = count
}

// weakCandidateDistanceM: a candidate list whose nearest place is
// farther than this (of the 200 m search radius) is weak — the
// places found are at the edge of the stop, and the locality
// name is at least as likely to be the right folder name.
const weakCandidateDistanceM = 150

// appendAreaCandidate adds the reverse-geocoded locality as a
// pickable candidate when the Places list is empty or weak and
// the locality is not already a candidate by name.
func (s *Server) appendAreaCandidate(view *clusterView) {
	if view.geocodeName == "" || candidateNamed(view.Candidates, view.geocodeName) {
		return
	}
	weak := true
	for _, c := range view.Candidates {
		if c.DistanceM <= weakCandidateDistanceM {
			weak = false
			break
		}
	}
	if !weak {
		return
	}
	view.Candidates = append(view.Candidates, placeView{
		Name:   view.geocodeName,
		Type:   "area",
		IsArea: true,
	})
}

// geocodeClusterLocked reverse-geocodes the cluster center for
// the sanity label and area fallback. Failure is silent in the
// UI (naming as before) and logged once per process — the usual
// cause is the Geocoding API not being enabled on the key.
func (s *Server) geocodeClusterLocked(view *clusterView) {
	if s.cfg.Geocoder == nil {
		return
	}
	result, err := s.cfg.Geocoder.ReverseGeocode(context.Background(), view.CenterLat, view.CenterLong)
	if err != nil {
		if !s.geocodeWarned {
			s.geocodeWarned = true
			log.Printf("reverse geocoding unavailable (naming continues without area labels): %v", err)
		}
		return
	}
	if result != nil {
		view.NearLabel = result.Label
		view.geocodeName = result.Name
	}
}

func (s *Server) detailLocked(f *folderState) folderDetail {
	clusters := f.clusters
	if clusters == nil {
		clusters = []clusterView{}
	}
	// Never hand the client a null list, whatever path built the
	// cluster: the client reads .length on both, and one null aborts
	// the whole folder's render.
	for i := range clusters {
		if clusters[i].Photos == nil {
			clusters[i].Photos = []photoView{}
		}
		if clusters[i].Candidates == nil {
			clusters[i].Candidates = []placeView{}
		}
	}
	picks := derivePicks(f)
	return folderDetail{
		MapsAPIKey:   s.cfg.MapsAPIKey,
		Root:         s.rootDir,
		ContentSig:   f.contentSig,
		ID:           f.id,
		Name:         f.name,
		Date:         f.date,
		Status:       f.status,
		LoadErr:      f.loadErr,
		Clusters:     clusters,
		Picks:        picks,
		ProposedName: proposedName(f.date, picks),
	}
}

func proposedName(date string, picks []pickState) string {
	names := []string{}
	for _, pick := range picks {
		if pick.Mode == pickPlace || pick.Mode == pickCustom || pick.Mode == pickEdited {
			names = append(names, pick.Name)
		}
	}
	return suggest.ComposeFolderName(date, names)
}

// confirmPick is one naming pick as the browser sends it back at
// confirm time, keyed by the cluster's stable key. Picks whose key
// matches no current cluster are ignored (the folder's stops changed
// since the pick was made), never applied to a different stop.
type confirmPick struct {
	ClusterKey string `json:"clusterKey"`
	Mode       string `json:"mode"`
	Name       string `json:"name"`
	Place      string `json:"place"`
}

// picksFromConfirm validates the picks sent with a confirm and
// returns them aligned with f.clusters. A place/edited/custom pick's
// name is validated and trimmed exactly as the old per-pick endpoint
// did; a place pick's name need not still be among the candidates
// (a re-search may have replaced them after the pick was made — the
// name the user chose stands).
func picksFromConfirm(f *folderState, sent []confirmPick) ([]pickState, error) {
	picks := make([]pickState, len(f.clusters))
	for i := range picks {
		picks[i] = pickState{Mode: pickNone}
	}
	byKey := map[string]int{}
	for i, cluster := range f.clusters {
		byKey[cluster.Key] = i
	}
	for _, sentPick := range sent {
		i, ok := byKey[sentPick.ClusterKey]
		if !ok {
			continue
		}
		switch sentPick.Mode {
		case pickPlace, pickEdited, pickCustom:
			name, err := validatePickName(sentPick.Name)
			if err != nil {
				return nil, err
			}
			picks[i] = pickState{Mode: sentPick.Mode, Name: name, Place: sentPick.Place}
			if sentPick.Mode == pickCustom {
				picks[i].Place = ""
			}
		case pickSkip, pickNone:
			picks[i] = pickState{Mode: sentPick.Mode}
		default:
			return nil, fmt.Errorf("unknown pick mode")
		}
	}
	return picks, nil
}

// validatePickName trims a typed name and rejects the ones that are
// never a place name. A bare y/n here is almost certainly meant for
// the rename confirmation, not a place name — never accept it as one.
func validatePickName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("type a name first")
	}
	switch strings.ToLower(name) {
	case "y", "yes", "n", "no":
		return "", fmt.Errorf("that is not a place name")
	}
	return name, nil
}

func candidateNamed(candidates []placeView, name string) bool {
	for _, c := range candidates {
		if c.Name == name {
			return true
		}
	}
	return false
}

type researchRequest struct {
	Cluster int `json:"cluster"`
	Count   int `json:"count"`
}

// handleResearch re-runs the Nearby Search for one cluster with a
// larger result count, when the place the user wants is not in the
// first few candidates. It is an explicit user action, so it may call
// Places again even though folder loading is otherwise once-only.
func (s *Server) handleResearch(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.folderFromRequestLocked(w, r)
	if !ok {
		return
	}
	var req researchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request: " + err.Error()})
		return
	}
	if !f.editable() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "folder is already " + f.status})
		return
	}
	s.loadFolderLocked(f)
	if req.Cluster < 0 || req.Cluster >= len(f.clusters) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no such cluster"})
		return
	}
	if req.Count < 1 || req.Count > 20 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "count must be between 1 and 20"})
		return
	}
	s.searchClusterLocked(&f.clusters[req.Cluster], req.Count)
	writeJSON(w, http.StatusOK, s.detailLocked(f))
}

type confirmRequest struct {
	// Name is the folder name as edited in the UI. Empty means "use the
	// proposed name from the picks". A non-empty name must keep the
	// folder's date prefix, and is capped at MaxFolderNameBytes.
	Name string `json:"name"`
	// Picks are the browser's naming picks, sent only here: the
	// server stores no pick state between requests.
	Picks []confirmPick `json:"picks"`
}

func (s *Server) handleConfirm(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.folderFromRequestLocked(w, r)
	if !ok {
		return
	}
	var req confirmRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request: " + err.Error()})
			return
		}
	}
	if !f.editable() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "folder is already " + f.status})
		return
	}
	// Re-read the root dir first: the folder may have been renamed on
	// disk since it was opened, and the rename must start from the
	// name it has now, not the stale one. If it vanished entirely,
	// there is nothing to rename.
	if err := s.refreshLocked(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not read the photo folders: " + err.Error()})
		return
	}
	if _, ok := s.byID[f.id]; !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "folder no longer exists"})
		return
	}
	s.loadFolderLocked(f)
	picks, err := picksFromConfirm(f, req.Picks)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	proposed := proposedName(f.date, picks)
	edited := strings.TrimSpace(req.Name)
	truncated, sanitized := false, false
	if edited != "" {
		if edited == f.name && folderDescription(edited) != "" {
			// Confirming the exact name it already has is a no-op,
			// not a rename: the name is already right. (Without
			// this, re-capping the name could silently change it —
			// ComposeFolderName drops duplicate segments.) A bare
			// date with no description is not a no-op — it is
			// still rejected below as needing at least one place.
			f.status = statusUnchanged
			writeJSON(w, http.StatusOK, map[string]any{"renamed": false, "oldName": f.name, "newName": f.name, "truncated": false, "sanitized": false, "detail": s.detailLocked(f)})
			return
		}
		capped, trunc, san, err := capEditedName(f.date, edited)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		proposed, truncated, sanitized = capped, trunc, san
	}
	if proposed == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no picks yet — pick a place for at least one cluster, or skip the folder"})
		return
	}
	if proposed == f.name {
		f.status = statusUnchanged
		writeJSON(w, http.StatusOK, map[string]any{"renamed": false, "oldName": f.name, "newName": f.name, "truncated": false, "sanitized": false, "detail": s.detailLocked(f)})
		return
	}
	oldPath := filepath.Join(s.rootDir, f.name)
	newPath := filepath.Join(s.rootDir, proposed)
	if err := os.Rename(oldPath, newPath); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "rename failed: " + err.Error()})
		return
	}
	oldName := f.name
	f.name = proposed
	f.status = statusRenamed
	writeJSON(w, http.StatusOK, map[string]any{
		"renamed":   true,
		"oldName":   oldName,
		"newName":   proposed,
		"truncated": truncated,
		"sanitized": sanitized,
		"detail":    s.detailLocked(f),
	})
}

// capEditedName validates a folder name edited in the UI and caps it
// at MaxFolderNameBytes. The name must keep the folder's date prefix —
// renaming to another date would break the date-folder convention the
// rest of the workflow relies on. The description part is run back
// through ComposeFolderName, so an over-long edit drops trailing
// places and truncates at a UTF-8 rune boundary, exactly as a picked
// name would be capped, and a slash in it is replaced with " - ".
// It reports whether the name was shortened by the cap (truncated)
// or had a slash replaced (sanitized), so the UI can say what
// changed instead of renaming to something else silently.
func capEditedName(date, edited string) (string, bool, bool, error) {
	gotDate, ok := suggest.ParseFolderDate(edited)
	if !ok || gotDate != date {
		return "", false, false, fmt.Errorf("the name must start with %s", date)
	}
	rest := strings.TrimSpace(strings.TrimPrefix(edited, date))
	rest = strings.TrimPrefix(rest, "-")
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", false, false, fmt.Errorf("the name needs at least one place after %s", date)
	}
	parts := strings.Split(rest, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	name := suggest.ComposeFolderName(date, parts)
	if name == "" {
		return "", false, false, fmt.Errorf("the name needs at least one place after %s", date)
	}
	return name, len(edited) > suggest.MaxFolderNameBytes, strings.Contains(edited, "/"), nil
}

func (s *Server) handleSkip(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.folderFromRequestLocked(w, r)
	if !ok {
		return
	}
	if !f.editable() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "folder is already " + f.status})
		return
	}
	f.status = statusSkipped
	writeJSON(w, http.StatusOK, s.detailLocked(f))
}

// folderFromRequestLocked parses the {id} path value and returns the
// folder, writing an error response when it does not exist. Call with
// s.mu held. The id is the folder's date prefix (or date+"~n" for a
// duplicate date), never its full name, so a rename does not
// invalidate it.
func (s *Server) folderFromRequestLocked(w http.ResponseWriter, r *http.Request) (*folderState, bool) {
	f, ok := s.byID[r.PathValue("id")]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such folder"})
		return nil, false
	}
	return f, true
}

// resolveFolderPathLocked returns the current on-disk path of f's
// folder, following a rename made outside the browser: if the
// recorded name no longer exists, it looks for a directory with the
// same date prefix that no other folder claims and adopts it. The
// recorded name is updated when the folder moved, so the next lookup
// is direct again. Call with s.mu held.
func (s *Server) resolveFolderPathLocked(f *folderState) string {
	path := filepath.Join(s.rootDir, f.name)
	if _, err := os.Stat(path); err == nil {
		return path
	}
	entries, err := os.ReadDir(s.rootDir)
	if err != nil {
		return path
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || name == f.name {
			continue
		}
		if date, ok := suggest.ParseFolderDate(name); !ok || date != f.date {
			continue
		}
		claimed := false
		for _, other := range s.folders {
			if other != f && other.name == name {
				claimed = true
				break
			}
		}
		if claimed {
			continue
		}
		f.name = name
		return filepath.Join(s.rootDir, f.name)
	}
	return path
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

const (
	thumbSize = 800
	largeSize = 1600
)

// playableCodec reports whether a video with this codec can be made
// playable in the browser: ffmpeg present, and a codec whose MP4
// remux Chrome and Safari can play. H.264 plays everywhere; HEVC
// remuxes to MP4 and plays in Safari and recent Chrome on Mac, but
// may not play in other browsers — the file is served as-is and the
// limitation is documented, not transcoded (transcoding a whole clip
// on every open would be slow and fragile).
func (s *Server) playableCodec(codec string) bool {
	return s.hasFFmpeg && (codec == "h264" || codec == "hevc")
}

// for the lightbox when ?size=large is passed. Only files under the
// root dir are ever served: the folder comes from the server's own
// list (by id) and the filename must be a plain name with no path
// separators, so a request cannot escape the root.
func (s *Server) handleThumb(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	f, ok := s.folderFromRequestLocked(w, r)
	if !ok {
		s.mu.Unlock()
		return
	}
	name := r.PathValue("file")
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		s.mu.Unlock()
		http.Error(w, "invalid file name", http.StatusBadRequest)
		return
	}
	// Follow a rename made outside the browser: the folder may live
	// under a new name by now, and the thumb URL (keyed by date)
	// stays valid across it.
	folderPath := s.resolveFolderPathLocked(f)
	s.mu.Unlock()
	path := filepath.Join(folderPath, name)
	if !strings.HasPrefix(path, s.rootDir+string(filepath.Separator)) {
		http.Error(w, "file is outside the photo folders", http.StatusForbidden)
		return
	}
	s.serveLocalThumb(w, r, path, name)
}

// serveLocalThumb serves a thumbnail (or poster/placeholder) for a
// local file the caller has already validated as under the root —
// the naming step's folder photos and the sort step's loose files
// share it.
func (s *Server) serveLocalThumb(w http.ResponseWriter, r *http.Request, path, name string) {
	info, err := os.Stat(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	size := thumbSize
	if r.URL.Query().Get("size") == "large" {
		size = largeSize
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".jpg", ".jpeg", ".png":
		if s.hasSips {
			if thumb, ok := s.convertedThumb(path, info, size); ok {
				http.ServeFile(w, r, thumb)
				return
			}
		}
		// No converter (or it failed): serve the original. The
		// browser downscales it with CSS; large files are just slow,
		// not broken.
		http.ServeFile(w, r, path)
	case ".heic", ".heif":
		// Chrome cannot display HEIC. With sips, convert it; without
		// one, a clear placeholder tile — never an error.
		if s.hasSips {
			if thumb, ok := s.convertedThumb(path, info, size); ok {
				http.ServeFile(w, r, thumb)
				return
			}
		}
		s.servePlaceholder(w, "HEIC preview unavailable on this machine")
	case ".mov", ".mp4":
		// Videos show a poster frame from ffmpeg; without it, a
		// clear placeholder tile — never an error. The tile names
		// the fix (brew install ffmpeg): "unavailable" on its own
		// left the cause a mystery, and the tile is where a
		// missing ffmpeg is first noticed.
		if s.hasFFmpeg {
			if poster, ok := s.convertedPoster(path, info); ok {
				http.ServeFile(w, r, poster)
				return
			}
			// ffmpeg is installed but the poster failed (the
			// error is logged by convertedPoster): say so,
			// instead of blaming a missing ffmpeg.
			s.servePlaceholder(w, "Video preview failed\nSee the server log for the ffmpeg error")
			return
		}
		s.servePlaceholder(w, "Video preview needs ffmpeg\nInstall it with: brew install ffmpeg")
	default:
		s.servePlaceholder(w, "No preview for this file")
	}
}

// convertedThumb returns the cached JPEG thumbnail for path at the
// given size, converting it first when the cache misses. The cache
// key is the source path plus its modtime, size, and the requested
// size, so an edited or replaced photo re-converts.
func (s *Server) convertedThumb(path string, info os.FileInfo, sizePx int) (string, bool) {
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d|%d", path, info.ModTime().UnixNano(), info.Size(), sizePx)))
	thumb := filepath.Join(s.thumbDir, hex.EncodeToString(sum[:])+".jpg")
	if _, err := os.Stat(thumb); err == nil {
		return thumb, true
	}
	if err := s.convertImage(path, thumb, sizePx); err != nil {
		return "", false
	}
	return thumb, true
}

// convertWithSips converts src to a JPEG thumbnail at most sizePx on
// its longest side, using macOS's built-in sips tool.
func convertWithSips(src, dst string, sizePx int) error {
	cmd := exec.Command("sips", "-s", "format", "jpeg", "-Z", strconv.Itoa(sizePx), src, "--out", dst)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("sips: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// convertedPoster returns the cached JPEG poster frame for a video,
// extracting it first when the cache misses.
func (s *Server) convertedPoster(path string, info os.FileInfo) (string, bool) {
	sum := sha1.Sum([]byte(fmt.Sprintf("poster|%s|%d|%d", path, info.ModTime().UnixNano(), info.Size())))
	poster := filepath.Join(s.thumbDir, hex.EncodeToString(sum[:])+".jpg")
	if _, err := os.Stat(poster); err == nil {
		return poster, true
	}
	if err := s.convertPoster(path, poster); err != nil {
		// Log the cause: the thumb handler can only say the
		// preview failed, and without this the ffmpeg error
		// would be swallowed silently.
		log.Printf("poster for %s: %v", path, err)
		return "", false
	}
	return poster, true
}

// convertPosterWithFFmpeg extracts the first frame of a video as a
// JPEG poster, using ffmpeg.
func convertPosterWithFFmpeg(src, dst string) error {
	cmd := exec.Command("ffmpeg", "-v", "error", "-ss", "0", "-i", src, "-frames:v", "1", "-q:v", "4", dst)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg poster: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// handleVideo serves one video as a browser-playable MP4. An H.264
// .mp4 is already playable and is served as-is; anything else is
// remuxed with a stream copy (fast, no re-encode) into a cached MP4.
// Only files under the root dir are ever served, as with thumbs.
func (s *Server) handleVideo(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	f, ok := s.folderFromRequestLocked(w, r)
	if !ok {
		s.mu.Unlock()
		return
	}
	name := r.PathValue("file")
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		s.mu.Unlock()
		http.Error(w, "invalid file name", http.StatusBadRequest)
		return
	}
	folderPath := s.resolveFolderPathLocked(f)
	s.mu.Unlock()
	path := filepath.Join(folderPath, name)
	if !strings.HasPrefix(path, s.rootDir+string(filepath.Separator)) {
		http.Error(w, "file is outside the photo folders", http.StatusForbidden)
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !s.hasFFmpeg {
		http.Error(w, "video playback needs ffmpeg — install it with: brew install ffmpeg", http.StatusNotFound)
		return
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext != ".mov" && ext != ".mp4" {
		http.NotFound(w, r)
		return
	}
	if served, ok := s.playableVideo(path, info); ok {
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeFile(w, r, served)
		return
	}
	http.NotFound(w, r)
}

// playableVideo returns the file to serve for a video at path: the
// original when it is already a browser-playable MP4 (H.264), or a
// cached stream-copy remux otherwise. ok is false when no playable
// version can be produced.
func (s *Server) playableVideo(path string, info os.FileInfo) (string, bool) {
	md := metadata.Extract(path, info.Name())
	if !md.IsVideo {
		return "", false
	}
	if strings.ToLower(filepath.Ext(path)) == ".mp4" && md.VideoCodec == "h264" {
		return path, true
	}
	if md.VideoCodec != "h264" && md.VideoCodec != "hevc" {
		return "", false
	}
	sum := sha1.Sum([]byte(fmt.Sprintf("video|%s|%d|%d", path, info.ModTime().UnixNano(), info.Size())))
	out := filepath.Join(s.thumbDir, hex.EncodeToString(sum[:])+".mp4")
	if _, err := os.Stat(out); err == nil {
		return out, true
	}
	if err := s.convertVideo(path, out); err != nil {
		return "", false
	}
	return out, true
}

// convertVideoWithFFmpeg remuxes a video into an MP4 with a stream
// copy: no re-encode, so it is fast. The container change is what
// makes a .mov playable in the browser.
func convertVideoWithFFmpeg(src, dst string) error {
	cmd := exec.Command("ffmpeg", "-v", "error", "-i", src, "-c", "copy", "-movflags", "+faststart", dst)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg remux: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// servePlaceholder renders a small tile explaining why there is no
// photo preview, so the cluster still lays out correctly. The
// message may span lines, separated by "\n" — the tile is 400px
// wide, so a one-liner naming both the cause and the fix would
// not fit.
func (s *Server) servePlaceholder(w http.ResponseWriter, message string) {
	w.Header().Set("Content-Type", "image/svg+xml")
	lines := strings.Split(message, "\n")
	// Center the block vertically: the first line sits above the
	// middle by half the block height, lines 24px apart.
	y := 150 - (len(lines)-1)*12
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="400" height="300"><rect width="400" height="300" fill="#e8e8e8"/>`)
	for _, line := range lines {
		fmt.Fprintf(&b, `<text x="200" y="%d" font-family="sans-serif" font-size="16" fill="#666" text-anchor="middle">%s</text>`, y, html.EscapeString(line))
		y += 24
	}
	b.WriteString(`</svg>`)
	fmt.Fprint(w, b.String())
}
