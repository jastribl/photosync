// Package webui is the visual mode for suggestnames: a local web app
// that walks through the same folder-naming flow as the CLI, but shows
// each cluster's photos next to the candidate places so the pick can be
// made by looking instead of by filename.
//
// It is deliberately a thin layer over the suggest package: folders are
// listed, photos loaded and clustered, and names composed with the same
// functions the CLI uses (LoadPhotos, InheritGPS, HasAnyGPS,
// ClusterPhotos, ComposeFolderName). The server only adds HTTP, the
// pick state, the rename, and thumbnails.
//
// The server binds 127.0.0.1 on an OS-assigned port (never 8080 — the
// Photos OAuth callback uses that) and serves only files under the
// root dir passed on the command line. Thumbnails are converted with
// macOS `sips` when it exists; without it, JPEG/PNG files are served
// directly and HEIC files get a placeholder tile, never an error.
package webui

import (
	"context"
	"crypto/sha1"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jastribl/photosync/suggest"
)

//go:embed static/index.html
var indexHTML []byte

//go:embed static/app.js
var appJS []byte

//go:embed static/style.css
var styleCSS []byte

// folderStatus is what the UI shows per folder.
const (
	statusPending   = "pending"   // not looked at yet
	statusRenamed   = "renamed"   // renamed via the UI
	statusSkipped   = "skipped"   // user skipped the folder
	statusNoGPS     = "no-gps"    // opened, but no photo has GPS
	statusEmpty     = "empty"     // opened, but no photos in the folder
	statusUnchanged = "unchanged" // proposed name was already the name
)

// pickMode is how a cluster got its name (or didn't).
const (
	pickNone   = "none"
	pickPlace  = "place"
	pickCustom = "custom"
	pickEdited = "edited" // a candidate picked, then edited in place
	pickSkip   = "skip"
)

// Server is the suggestnames web UI: one root dir of date folders, the
// suggest config for clustering and Places lookups, and the per-folder
// state the UI works through.
type Server struct {
	cfg     suggest.Config
	rootDir string
	mu      sync.Mutex
	folders []*folderState
	mux     *http.ServeMux

	thumbDir string
	hasSips  bool
	// convertImage turns src into a JPEG thumbnail at dst, at most
	// sizePx on its longest side. It defaults to sips on macOS; tests
	// replace it with a stub.
	convertImage func(src, dst string, sizePx int) error
}

type folderState struct {
	id     int
	name   string // current name on disk; changes after a rename
	date   string
	status string

	loaded   bool
	loadErr  string
	clusters []clusterView
	picks    []pickState
}

// clusterView is one cluster as the UI shows it: its photos and the
// Places candidates near it, in time order. ResultCount is how many
// candidates the last search asked for, so the UI can offer to
// re-search with more.
type clusterView struct {
	Index       int         `json:"index"`
	Start       time.Time   `json:"start"`
	End         time.Time   `json:"end"`
	Photos      []photoView `json:"photos"`
	Candidates  []placeView `json:"candidates"`
	ResultCount int         `json:"resultCount"`
	LookupErr   string      `json:"lookupErr,omitempty"`

	centerLat  float64
	centerLong float64
}

type photoView struct {
	Name  string    `json:"name"`
	Taken time.Time `json:"taken"`
	Thumb string    `json:"thumb"`
}

type placeView struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	DistanceM int    `json:"distanceM"`
	Address   string `json:"address"`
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
// anything else is ignored, as in the CLI.
func NewServer(cfg suggest.Config) (*Server, error) {
	rootDir, err := filepath.Abs(cfg.RootDir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:     cfg,
		rootDir: rootDir,
		mux:     http.NewServeMux(),
	}
	s.convertImage = convertWithSips
	if _, err := exec.LookPath("sips"); err == nil {
		s.hasSips = true
	}
	thumbDir, err := os.MkdirTemp("", "photosync-thumbs-*")
	if err != nil {
		return nil, err
	}
	s.thumbDir = thumbDir
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == ".DS_Store" {
			continue
		}
		date, ok := suggest.ParseFolderDate(entry.Name())
		if !ok {
			continue
		}
		s.folders = append(s.folders, &folderState{
			id:     len(s.folders),
			name:   entry.Name(),
			date:   date,
			status: statusPending,
		})
	}
	s.routes()
	return s, nil
}

// Handler returns the server's HTTP handler, for tests and for Serve.
func (s *Server) Handler() http.Handler { return s.mux }

// Cleanup deletes this run's thumbnail cache directory. Thumbnails are
// small, but nothing should linger after the run — Serve calls this on
// every exit, including Ctrl-C.
func (s *Server) Cleanup() error {
	return os.RemoveAll(s.thumbDir)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /", s.handleIndex)
	s.mux.HandleFunc("GET /app.js", s.handleJS)
	s.mux.HandleFunc("GET /style.css", s.handleCSS)
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("GET /api/folders/{id}", s.handleFolder)
	s.mux.HandleFunc("POST /api/folders/{id}/pick", s.handlePick)
	s.mux.HandleFunc("POST /api/folders/{id}/research", s.handleResearch)
	s.mux.HandleFunc("POST /api/folders/{id}/confirm", s.handleConfirm)
	s.mux.HandleFunc("POST /api/folders/{id}/skip", s.handleSkip)
	s.mux.HandleFunc("GET /api/thumb/{id}/{file}", s.handleThumb)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(indexHTML)
}

func (s *Server) handleJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(appJS)
}

func (s *Server) handleCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Write(styleCSS)
}

// folderSummary is the list view: one line per folder.
type folderSummary struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Date   string `json:"date"`
	Status string `json:"status"`
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	folders := make([]folderSummary, 0, len(s.folders))
	for _, f := range s.folders {
		folders = append(folders, folderSummary{ID: f.id, Name: f.name, Date: f.date, Status: f.status})
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": folders})
}

// folderDetail is the full view of one folder: its clusters, the picks
// made so far, and the name those picks compose to.
type folderDetail struct {
	ID           int           `json:"id"`
	Name         string        `json:"name"`
	Date         string        `json:"date"`
	Status       string        `json:"status"`
	LoadErr      string        `json:"loadErr,omitempty"`
	Clusters     []clusterView `json:"clusters"`
	Picks        []pickState   `json:"picks"`
	ProposedName string        `json:"proposedName"`
}

func (s *Server) handleFolder(w http.ResponseWriter, r *http.Request) {
	f, ok := s.folderFromRequest(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadFolderLocked(f)
	writeJSON(w, http.StatusOK, s.detailLocked(f))
}

// loadFolderLocked fills in a folder's clusters and candidates on first
// open. Places is only called for folders the user actually opens, and
// only once per folder — reopening reuses the loaded result.
func (s *Server) loadFolderLocked(f *folderState) {
	if f.loaded || f.status != statusPending {
		return
	}
	f.loaded = true
	folderPath := filepath.Join(s.rootDir, f.name)
	photos, err := suggest.LoadPhotos(folderPath)
	if err != nil {
		f.loadErr = err.Error()
		return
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
	f.picks = make([]pickState, len(clusters))
	for i := range f.picks {
		f.picks[i] = pickState{Mode: pickNone}
	}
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
			centerLat:  cluster.CenterLat,
			centerLong: cluster.CenterLong,
		}
		for _, p := range cluster.Photos {
			view.Photos = append(view.Photos, photoView{
				Name:  p.Name,
				Taken: p.Taken,
				Thumb: fmt.Sprintf("/api/thumb/%d/%s", f.id, url.PathEscape(p.Name)),
			})
		}
		s.searchClusterLocked(&view, suggest.DefaultMaxResults)
		f.clusters = append(f.clusters, view)
	}
}

// searchClusterLocked runs one Nearby Search for a cluster and fills
// in its candidates. count caps how many results come back; the API
// charges per call regardless of count, so re-searching with more
// costs nothing extra. A fresh empty list (never nil) is installed
// first, so a failed or empty search still leaves the cluster
// renderable.
func (s *Server) searchClusterLocked(view *clusterView, count int) {
	places, err := s.cfg.Places.SearchNearby(context.Background(), view.centerLat, view.centerLong, s.cfg.RadiusM, count)
	view.Candidates = []placeView{}
	view.LookupErr = ""
	if err != nil {
		view.LookupErr = err.Error()
		return
	}
	for _, place := range places {
		kind := place.PrimaryType
		if kind == "" && len(place.Types) > 0 {
			kind = place.Types[0]
		}
		view.Candidates = append(view.Candidates, placeView{
			Name:      place.Name,
			Type:      kind,
			DistanceM: int(haversineM(view.centerLat, view.centerLong, place.Lat, place.Long) + 0.5),
			Address:   place.Address,
		})
	}
	view.ResultCount = count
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
	picks := f.picks
	if picks == nil {
		picks = []pickState{}
	}
	return folderDetail{
		ID:           f.id,
		Name:         f.name,
		Date:         f.date,
		Status:       f.status,
		LoadErr:      f.loadErr,
		Clusters:     clusters,
		Picks:        picks,
		ProposedName: s.proposedNameLocked(f),
	}
}

// proposedNameLocked composes the folder name from the picks so far, in
// cluster order, with the same rules as the CLI.
func (s *Server) proposedNameLocked(f *folderState) string {
	names := []string{}
	for _, pick := range f.picks {
		if pick.Mode == pickPlace || pick.Mode == pickCustom || pick.Mode == pickEdited {
			names = append(names, pick.Name)
		}
	}
	return suggest.ComposeFolderName(f.date, names)
}

type pickRequest struct {
	Cluster int    `json:"cluster"`
	Mode    string `json:"mode"`
	// PlaceIndex selects a candidate for mode "place"; Place names the
	// candidate an "edited" pick started from.
	PlaceIndex int    `json:"placeIndex"`
	Place      string `json:"place"`
	Name       string `json:"name"`
}

func (s *Server) handlePick(w http.ResponseWriter, r *http.Request) {
	f, ok := s.folderFromRequest(w, r)
	if !ok {
		return
	}
	var req pickRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request: " + err.Error()})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.status != statusPending {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "folder is already " + f.status})
		return
	}
	s.loadFolderLocked(f)
	if req.Cluster < 0 || req.Cluster >= len(f.clusters) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no such cluster"})
		return
	}
	switch req.Mode {
	case pickPlace:
		candidates := f.clusters[req.Cluster].Candidates
		if req.PlaceIndex < 0 || req.PlaceIndex >= len(candidates) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no such place"})
			return
		}
		f.picks[req.Cluster] = pickState{Mode: pickPlace, Name: candidates[req.PlaceIndex].Name, Place: candidates[req.PlaceIndex].Name}
	case pickEdited:
		// An edited pick starts from a candidate and keeps its name,
		// so the UI can keep highlighting the right row.
		if name, err := validatePickName(req.Name); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		} else if !candidateNamed(f.clusters[req.Cluster].Candidates, req.Place) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no such place"})
			return
		} else {
			f.picks[req.Cluster] = pickState{Mode: pickEdited, Name: name, Place: req.Place}
		}
	case pickCustom:
		name, err := validatePickName(req.Name)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		f.picks[req.Cluster] = pickState{Mode: pickCustom, Name: name}
	case pickSkip:
		f.picks[req.Cluster] = pickState{Mode: pickSkip}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown pick mode"})
		return
	}
	writeJSON(w, http.StatusOK, s.detailLocked(f))
}

// validatePickName trims a typed name and rejects the ones that are
// never a place name. A bare y/n here is almost certainly meant for
// the rename confirmation, not a place name — never accept it as one,
// same rule as the CLI.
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

// candidateNamed reports whether any candidate in the list has this name.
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
	f, ok := s.folderFromRequest(w, r)
	if !ok {
		return
	}
	var req researchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request: " + err.Error()})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.status != statusPending {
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
}

func (s *Server) handleConfirm(w http.ResponseWriter, r *http.Request) {
	f, ok := s.folderFromRequest(w, r)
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.status != statusPending {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "folder is already " + f.status})
		return
	}
	s.loadFolderLocked(f)
	proposed := s.proposedNameLocked(f)
	edited := strings.TrimSpace(req.Name)
	if edited != "" {
		capped, err := capEditedName(f.date, edited)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		proposed = capped
	}
	if proposed == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no picks yet — pick a place for at least one cluster, or skip the folder"})
		return
	}
	if proposed == f.name {
		f.status = statusUnchanged
		writeJSON(w, http.StatusOK, map[string]any{"renamed": false, "oldName": f.name, "newName": f.name, "truncated": false, "detail": s.detailLocked(f)})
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
		"truncated": edited != "" && proposed != edited,
		"detail":    s.detailLocked(f),
	})
}

// capEditedName validates a folder name edited in the UI and caps it
// at MaxFolderNameBytes. The name must keep the folder's date prefix —
// renaming to another date would break the date-folder convention the
// rest of the workflow relies on. The description part is run back
// through ComposeFolderName, so an over-long edit drops trailing
// places and truncates at a UTF-8 rune boundary, exactly as a picked
// name would be capped.
func capEditedName(date, edited string) (string, error) {
	gotDate, ok := suggest.ParseFolderDate(edited)
	if !ok || gotDate != date {
		return "", fmt.Errorf("the name must start with %s", date)
	}
	rest := strings.TrimSpace(strings.TrimPrefix(edited, date))
	rest = strings.TrimPrefix(rest, "-")
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", fmt.Errorf("the name needs at least one place after %s", date)
	}
	parts := strings.Split(rest, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	name := suggest.ComposeFolderName(date, parts)
	if name == "" {
		return "", fmt.Errorf("the name needs at least one place after %s", date)
	}
	return name, nil
}

func (s *Server) handleSkip(w http.ResponseWriter, r *http.Request) {
	f, ok := s.folderFromRequest(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.status != statusPending {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "folder is already " + f.status})
		return
	}
	f.status = statusSkipped
	writeJSON(w, http.StatusOK, s.detailLocked(f))
}

// folderFromRequest parses the {id} path value and returns the folder,
// writing an error response when it does not exist.
func (s *Server) folderFromRequest(w http.ResponseWriter, r *http.Request) (*folderState, bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id < 0 || id >= len(s.folders) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such folder"})
		return nil, false
	}
	return s.folders[id], true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// haversineM returns the great-circle distance between two points in
// meters. (Same formula as suggest's, kept local so the candidate
// distances can be computed here without exporting it there.)
func haversineM(lat1, lng1, lat2, lng2 float64) float64 {
	const earthRadiusM = 6371000
	toRad := func(d float64) float64 { return d * math.Pi / 180 }
	dLat := toRad(lat2 - lat1)
	dLng := toRad(lng2 - lng1)
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(toRad(lat1))*math.Cos(toRad(lat2))*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * earthRadiusM * math.Asin(math.Sqrt(a))
}

// thumbSize is the thumbnail's longest side in pixels; largeSize is
// the enlarged lightbox version. Both go through the same converter
// and cache; the lightbox just asks for the bigger one.
const (
	thumbSize = 800
	largeSize = 1600
)

// handleThumb serves one photo as a thumbnail, or as a larger image
// for the lightbox when ?size=large is passed. Only files under the
// root dir are ever served: the folder comes from the server's own
// list (by id) and the filename must be a plain name with no path
// separators, so a request cannot escape the root.
func (s *Server) handleThumb(w http.ResponseWriter, r *http.Request) {
	f, ok := s.folderFromRequest(w, r)
	if !ok {
		return
	}
	name := r.PathValue("file")
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		http.Error(w, "invalid file name", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	folderName := f.name
	s.mu.Unlock()
	path := filepath.Join(s.rootDir, folderName, name)
	if !strings.HasPrefix(path, s.rootDir+string(filepath.Separator)) {
		http.Error(w, "file is outside the photo folders", http.StatusForbidden)
		return
	}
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

// servePlaceholder renders a small tile explaining why there is no
// photo preview, so the cluster still lays out correctly.
func (s *Server) servePlaceholder(w http.ResponseWriter, message string) {
	w.Header().Set("Content-Type", "image/svg+xml")
	fmt.Fprintf(w, `<svg xmlns="http://www.w3.org/2000/svg" width="400" height="300"><rect width="400" height="300" fill="#e8e8e8"/><text x="200" y="150" font-family="sans-serif" font-size="16" fill="#666" text-anchor="middle">%s</text></svg>`, message)
}
