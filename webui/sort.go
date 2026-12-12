// The sort step and folder choice of the end-to-end photosync app.
//
// Sort: media files sitting at the top level of the root (not yet
// split into YYYY-MM-DD date folders) are shown, with two ways to
// sort them — with the Picker (sortlocal's exact logic, via the
// sorting package) or by each file's own date (no Picker). Whatever
// is left over stays listed as unsortable: he sorts those by hand
// and hits Refresh. Leftovers gate the flow (see gating.go): naming
// stays disabled until no loose pictures remain.
//
// Folder choice: the browser cannot hand the server an absolute
// path (Chrome obfuscates it), so the server opens the native macOS
// folder dialog itself via osascript and gets the POSIX path back.
// A paste-a-path field covers non-macOS and dialog trouble. The
// last-used folder is remembered in cache/ and offered on the
// choice screen.
package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/preferences"
	"github.com/jastribl/photosync/savedselections"
	"github.com/jastribl/photosync/sorting"
)

// sortState is the sort step's state, guarded by its own mutex so a
// sort (or a Picker wait) does not block naming or labelling.
type sortState struct {
	mu             sync.Mutex
	sessionID      string
	sessionExpires time.Time
	pickerURI      string
	fetching       bool
	done           bool // the current pick has been fetched and sorted
	// items is the current sort pick, retained after sorting so it
	// can be saved (shared saved selections, random kind) or used
	// again on newly-loose files. pickName is the saved name it was
	// loaded from ("" for a fresh pick); pickStale is "expired" or
	// "unreachable" when a loaded pick fell back to stored items.
	items       []*photos.MediaItem
	pickName    string
	pickStale   string
	pickVersion int
	// generation bumps whenever the pick is replaced, cleared, or
	// the root switches, so a saved-pick load in flight can tell
	// its result is orphaned and drop it.
	generation int
	// last is the most recent sort's per-file results, and
	// lastMethod which button ran it ("picker" or "dates").
	last       []sorting.Result
	lastMethod string
}

func newSortState() *sortState { return &sortState{} }

// sortEnabled is false outside the photosync app: the sort page is
// part of the end-to-end flow, not of the backup tools.
func (s *Server) sortEnabled() bool { return s.endToEnd && s.sort != nil && s.photos != nil }

func (s *Server) requireSort(w http.ResponseWriter) bool {
	if !s.sortEnabled() {
		http.Error(w, "the sort step is part of the photosync app (cmd/photosync)", http.StatusServiceUnavailable)
		return false
	}
	return true
}

func unsortedNames(root string) ([]string, error) {
	return sorting.UnsortedFiles(root)
}

// refreshNamingFolders re-scans the root for the naming step, so
// date folders a sort just created (or files moved by hand) show up
// without a restart.
func (s *Server) refreshNamingFolders() {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.refreshLocked()
}

// sortStateView is the sort page's whole state, read on load, on
// refresh, and after a sort.
type sortStateView struct {
	Root       string           `json:"root"`
	Gate       stepGateView     `json:"gate"`
	Unsorted   []string         `json:"unsorted"`
	PickPhase  string           `json:"pickPhase"` // "", "waiting", "fetching", "done"
	PickerURI  string           `json:"pickerUri,omitempty"`
	LastMethod string           `json:"lastMethod,omitempty"`
	Last       []sorting.Result `json:"last,omitempty"`
	Moved      int              `json:"moved"`
	Left       int              `json:"left"`
	// The current pick, retained for saving / re-sorting, and the
	// shared saved selections this step may load: random kind only
	// (ad-hoc picks — album picks are not loadable here).
	PickCount       int                    `json:"pickCount"`
	PickName        string                 `json:"pickName,omitempty"`
	PickStale       string                 `json:"pickStale,omitempty"`
	PickVersion     int                    `json:"pickVersion"`
	PickDefaultName string                 `json:"pickDefaultName,omitempty"`
	Saved           []savedselections.Meta `json:"saved,omitempty"`
	SavedCorrupt    bool                   `json:"savedCorrupt,omitempty"`
}

func (s *Server) sortStateView() (sortStateView, error) {
	root := s.currentRoot()
	view := sortStateView{Root: root, Gate: s.stepGateForRoot(root), Unsorted: []string{}}
	if root == "" {
		return view, nil
	}
	unsorted, err := unsortedNames(root)
	if err != nil {
		return view, err
	}
	view.Unsorted = unsorted
	view.Saved, view.SavedCorrupt = s.sortSavedMetas()
	s.sort.mu.Lock()
	defer s.sort.mu.Unlock()
	switch {
	case s.sort.done:
		view.PickPhase = "done"
	case s.sort.fetching:
		view.PickPhase = "fetching"
	case s.sort.sessionID != "":
		view.PickPhase = "waiting"
		view.PickerURI = s.sort.pickerURI
	}
	view.LastMethod = s.sort.lastMethod
	view.Last = s.sort.last
	view.PickCount = len(s.sort.items)
	view.PickName = s.sort.pickName
	view.PickStale = s.sort.pickStale
	view.PickVersion = s.sort.pickVersion
	if view.PickCount > 0 {
		view.PickDefaultName = savedselections.DefaultName("pictures", view.PickCount)
	}
	for _, r := range s.sort.last {
		if r.Moved {
			view.Moved++
		} else {
			view.Left++
		}
	}
	return view, nil
}

func (s *Server) writeSortState(w http.ResponseWriter) {
	view, err := s.sortStateView()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not read the folder: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": view})
}

func (s *Server) handleSortIndex(w http.ResponseWriter, r *http.Request) {
	if !s.requireSort(w) {
		return
	}
	if s.currentRoot() == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.servePage(w, sortHTML, "sort")
}

func (s *Server) handleSortJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(sortJS)
}

func (s *Server) handleSortCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Write(sortCSS)
}

func (s *Server) handleSortState(w http.ResponseWriter, r *http.Request) {
	if !s.requireSort(w) {
		return
	}
	s.writeSortState(w)
}

// handleSortRefresh re-scans the root: unsorted files he moved by
// hand drop off the list, and the naming folders pick up whatever
// changed on disk.
func (s *Server) handleSortRefresh(w http.ResponseWriter, r *http.Request) {
	if !s.requireSort(w) {
		return
	}
	s.refreshNamingFolders()
	s.writeSortState(w)
}

// handleSortByDates runs the no-Picker sort over the currently
// unsorted files.
func (s *Server) handleSortByDates(w http.ResponseWriter, r *http.Request) {
	if !s.requireSort(w) {
		return
	}
	root := s.currentRoot()
	if root == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "choose a folder first"})
		return
	}
	unsorted, err := unsortedNames(root)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not read the folder: %v", err)})
		return
	}
	s.sort.mu.Lock()
	s.sort.last = sorting.ByDates(root, unsorted)
	s.sort.lastMethod = "dates"
	s.sort.mu.Unlock()
	s.refreshNamingFolders()
	s.writeSortState(w)
}

// handleSortPickStart opens a Picker session for the sort pick. The
// picker link gets /autoclose so the tab closes after picking, like
// the labelling and findmissing picks.
func (s *Server) handleSortPickStart(w http.ResponseWriter, r *http.Request) {
	if !s.requireSort(w) {
		return
	}
	if s.currentRoot() == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "choose a folder first"})
		return
	}
	session, err := s.photos.NewPickerSession()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not start a Picker session: %v", err)})
		return
	}
	s.sort.mu.Lock()
	s.sort.generation++
	s.sort.sessionID = session.ID
	s.sort.sessionExpires = session.ExpireTime
	s.sort.pickerURI = session.PickerURI
	s.sort.fetching = false
	s.sort.done = false
	s.sort.items = nil
	s.sort.pickName = ""
	s.sort.pickStale = ""
	s.sort.pickVersion++
	s.sort.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pickerUri": session.PickerURI + "/autoclose"})
}

// handleSortPickStatus polls the sort pick; once the pick is set it
// fetches the picked items and runs the Picker sort over the files
// unsorted at that moment. A session change mid-fetch is dropped —
// the fresh session's poll picks it up (the labelling poll's rule).
func (s *Server) handleSortPickStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireSort(w) {
		return
	}
	s.sort.mu.Lock()
	if s.sort.done {
		s.sort.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "done": true, "phase": "done"})
		return
	}
	if s.sort.fetching {
		s.sort.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "done": false, "phase": "fetching"})
		return
	}
	sessionID := s.sort.sessionID
	s.sort.mu.Unlock()
	if sessionID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "done": false, "phase": "waiting"})
		return
	}
	info, err := s.photos.GetSessionInfo(sessionID)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not check the pick: %v", err)})
		return
	}
	if !info.MediaItemsSet {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "done": false, "phase": "waiting"})
		return
	}
	s.sort.mu.Lock()
	if s.sort.done {
		s.sort.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "done": true, "phase": "done"})
		return
	}
	s.sort.fetching = true
	s.sort.mu.Unlock()

	items, err := s.photos.GetAllMediaItemsForSessionID(sessionID)
	root := s.currentRoot()
	var unsorted []string
	if err == nil {
		unsorted, err = unsortedNames(root)
	}

	s.sort.mu.Lock()
	if s.sort.sessionID != sessionID {
		s.sort.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "done": false, "phase": "waiting"})
		return
	}
	s.sort.fetching = false
	if err != nil {
		s.sort.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not fetch the pick: %v", err)})
		return
	}
	s.sort.items = items
	s.sort.sessionExpires = info.ExpireTime
	s.sort.pickName = ""
	s.sort.pickStale = ""
	s.sort.pickVersion++
	s.sort.last = sorting.WithPicker(root, unsorted, items, log.Printf)
	s.sort.lastMethod = "picker"
	s.sort.done = true
	s.sort.mu.Unlock()
	s.refreshNamingFolders()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "done": true, "phase": "done"})
}

// --- Saved sort picks ---
//
// A sort pick is an ad-hoc selection, so it saves and loads through
// the shared saved selections list as kind "random" — the same list
// and file findmissing and labelling use, held in the labelling
// state so every step in this process sees the same list. Album
// selections are neither offered nor loadable here.

// sortSavedMetas lists the saved selections the sort step may load
// (random kind only), newest first.
func (s *Server) sortSavedMetas() ([]savedselections.Meta, bool) {
	if s.label == nil {
		return nil, false
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	s.ensureLabelSavedLocked()
	var metas []savedselections.Meta
	for _, meta := range savedselections.Metas(s.label.saved) {
		if meta.Kind == savedselections.KindRandom {
			metas = append(metas, meta)
		}
	}
	return metas, s.label.savedCorrupt
}

// handleSortWithCurrentPick re-runs the Picker sort with the
// retained pick — for files that became loose after the pick was
// made or loaded, without picking again.
func (s *Server) handleSortWithCurrentPick(w http.ResponseWriter, r *http.Request) {
	if !s.requireSort(w) {
		return
	}
	root := s.currentRoot()
	if root == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "choose a folder first"})
		return
	}
	unsorted, err := unsortedNames(root)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not read the folder: %v", err)})
		return
	}
	s.sort.mu.Lock()
	if len(s.sort.items) == 0 {
		s.sort.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "no pick yet — Sort with Picker or load a saved pick first"})
		return
	}
	if s.sort.fetching {
		s.sort.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "a pick is loading — wait for it to finish"})
		return
	}
	s.sort.last = sorting.WithPicker(root, unsorted, s.sort.items, log.Printf)
	s.sort.lastMethod = "picker"
	s.sort.done = true
	s.sort.mu.Unlock()
	s.refreshNamingFolders()
	s.writeSortState(w)
}

// handleSortPickSave saves the current sort pick under a name in
// the shared list, as a random selection. A blank name defaults
// like a findmissing pictures save; a same name + kind duplicate
// asks overwrite / add new / cancel, never auto-overwrites.
func (s *Server) handleSortPickSave(w http.ResponseWriter, r *http.Request) {
	if !s.requireSort(w) {
		return
	}
	var req struct {
		Name     string `json:"name"`
		Decision string `json:"decision"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	s.sort.mu.Lock()
	items := s.sort.items
	sessionID := s.sort.sessionID
	sessionExpires := s.sort.sessionExpires
	s.sort.mu.Unlock()
	if len(items) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "nothing picked to save yet"})
		return
	}
	if s.label == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "saved selections are unavailable"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = savedselections.DefaultName("pictures", len(items))
	}
	saved := savedselections.Selection{
		ID:             savedselections.NewID(),
		Name:           name,
		Kind:           savedselections.KindRandom,
		SavedAt:        time.Now(),
		SessionID:      sessionID,
		SessionExpires: sessionExpires,
		Items:          items,
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	s.ensureLabelSavedLocked()
	if s.label.savedCorrupt {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "the saved selections file is corrupt — fix or delete it before saving, so nothing is overwritten"})
		return
	}
	next, saved, duplicate := savedselections.PrepareSave(s.label.saved, saved, req.Decision)
	if duplicate != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "duplicate": true, "existing": savedselections.MetaOf(*duplicate)})
		return
	}
	previous := s.label.saved
	s.label.saved = next
	if err := savedselections.Write(s.label.savedPath, s.label.saved); err != nil {
		s.label.saved = previous
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not save the pick: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "saved": savedselections.MetaOf(saved)})
}

// handleSortPickLoad loads a saved random selection as the current
// sort pick and sorts the loose files with it, exactly as a fresh
// pick would. A live session re-lists fresh (merged into the stored
// items); an expired or unreachable one loads from the stored
// items, marked stale — the labelling/findmissing rule. The
// re-list happens without the sort mutex; a folder switch or a
// newer pick mid-load orphans the result, which is then dropped.
func (s *Server) handleSortPickLoad(w http.ResponseWriter, r *http.Request) {
	if !s.requireSort(w) {
		return
	}
	root := s.currentRoot()
	if root == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "choose a folder first"})
		return
	}
	var req struct {
		SavedID string `json:"savedId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	if s.label == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "saved selections are unavailable"})
		return
	}
	s.sort.mu.Lock()
	if s.sort.fetching || (s.sort.sessionID != "" && !s.sort.done) {
		s.sort.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "a pick is already in progress — wait for it to finish"})
		return
	}
	s.sort.generation++
	generation := s.sort.generation
	s.sort.fetching = true
	s.sort.mu.Unlock()

	s.label.mu.Lock()
	s.ensureLabelSavedLocked()
	var saved savedselections.Selection
	found := false
	for i := range s.label.saved {
		if s.label.saved[i].ID == req.SavedID {
			saved = s.label.saved[i]
			found = true
			break
		}
	}
	s.label.mu.Unlock()

	fail := func(msg string) {
		s.sort.mu.Lock()
		if s.sort.generation == generation {
			s.sort.fetching = false
		}
		s.sort.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": msg})
	}
	if !found {
		fail("that saved selection is gone")
		return
	}
	if saved.Kind != savedselections.KindRandom {
		fail("that saved selection is an album pick — the sort step loads ad-hoc picks only")
		return
	}

	items := saved.Items
	stale := ""
	refreshed := false
	if !saved.SessionExpires.IsZero() && time.Now().After(saved.SessionExpires) {
		stale = "expired"
	} else if saved.SessionID != "" {
		fresh, fetchErr := s.photos.GetAllMediaItemsForSessionID(saved.SessionID)
		if fetchErr != nil {
			stale = "unreachable"
		} else {
			items = savedselections.RefreshItems(saved.Items, fresh)
			refreshed = true
		}
	}
	if len(items) == 0 {
		fail("this saved selection can no longer be used — pick the photos again")
		return
	}
	if refreshed {
		// Refresh the stored copy with the fresh items, unless the
		// selection was deleted while the load was in flight.
		s.label.mu.Lock()
		for i := range s.label.saved {
			if s.label.saved[i].ID == req.SavedID {
				s.label.saved[i].Items = items
				if writeErr := savedselections.Write(s.label.savedPath, s.label.saved); writeErr != nil {
					log.Printf("saved selections: cannot refresh %s: %v", s.label.savedPath, writeErr)
				}
				break
			}
		}
		s.label.mu.Unlock()
	}
	unsorted, err := unsortedNames(root)
	if err != nil {
		fail(fmt.Sprintf("could not read the folder: %v", err))
		return
	}
	s.sort.mu.Lock()
	if s.sort.generation != generation || s.currentRoot() != root {
		s.sort.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "the folder changed while the pick was loading — load it again"})
		return
	}
	s.sort.fetching = false
	s.sort.items = items
	s.sort.sessionID = saved.SessionID
	s.sort.sessionExpires = saved.SessionExpires
	s.sort.pickerURI = ""
	s.sort.pickName = saved.Name
	s.sort.pickStale = stale
	s.sort.pickVersion++
	s.sort.last = sorting.WithPicker(root, unsorted, items, log.Printf)
	s.sort.lastMethod = "picker"
	s.sort.done = true
	s.sort.mu.Unlock()
	s.refreshNamingFolders()
	s.writeSortState(w)
}

// handleSortPickClear drops the current pick (and its save row).
// The last sort's results stay on screen.
func (s *Server) handleSortPickClear(w http.ResponseWriter, r *http.Request) {
	if !s.requireSort(w) {
		return
	}
	s.sort.mu.Lock()
	s.sort.generation++
	s.sort.sessionID = ""
	s.sort.sessionExpires = time.Time{}
	s.sort.pickerURI = ""
	s.sort.fetching = false
	s.sort.done = false
	s.sort.items = nil
	s.sort.pickName = ""
	s.sort.pickStale = ""
	s.sort.pickVersion++
	s.sort.mu.Unlock()
	s.writeSortState(w)
}

// handleSortSavedDelete removes one saved selection from the
// shared list — the trash control in the sort Load saved dialog.
func (s *Server) handleSortSavedDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireSort(w) {
		return
	}
	var req struct {
		SavedID string `json:"savedId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	if s.label == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "saved selections are unavailable"})
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	s.ensureLabelSavedLocked()
	if s.label.savedCorrupt {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "the saved selections file is corrupt — fix or delete it before deleting, so nothing is overwritten"})
		return
	}
	index := -1
	for i := range s.label.saved {
		if s.label.saved[i].ID == req.SavedID {
			index = i
			break
		}
	}
	if index < 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "that saved selection is gone"})
		return
	}
	previous := s.label.saved
	s.label.saved = append(append([]savedselections.Selection{}, previous[:index]...), previous[index+1:]...)
	if err := savedselections.Write(s.label.savedPath, s.label.saved); err != nil {
		s.label.saved = previous
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not delete the saved selection: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Folder choice ---

// errFolderCancelled is the user cancelling the native dialog: not
// an error state, just back to the choice screen.
var errFolderCancelled = errors.New("folder dialog cancelled")

// chooseFolderDialog opens the native macOS folder dialog via
// osascript and returns the chosen absolute POSIX path. The browser
// cannot provide this (Chrome obfuscates paths), but the server is
// local, so it can ask the OS itself.
func chooseFolderDialog() (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("the folder dialog is macOS-only — paste the folder path instead")
	}
	out, err := exec.Command("osascript", "-e",
		`POSIX path of (choose folder with prompt "Choose the photos folder")`).Output()
	if err != nil {
		if isDialogCancel(err) {
			return "", errFolderCancelled
		}
		return "", fmt.Errorf("could not open the folder dialog: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// isDialogCancel reports whether an osascript failure is the user
// cancelling (error -128, "User canceled").
func isDialogCancel(err error) bool {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		stderr := string(exitErr.Stderr)
		return strings.Contains(stderr, "-128") ||
			strings.Contains(strings.ToLower(stderr), "cancel")
	}
	return false
}

// validateRootPath cleans up a chosen/typed path (trim, ~ expansion,
// absolute) and checks it exists and is a directory.
func validateRootPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("no folder path given")
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("that folder does not exist: %s", abs)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("that is a file, not a folder: %s", abs)
	}
	return abs, nil
}

// setRoot switches the app to a new root folder, re-initializing
// every per-root piece of state — naming folders and picks, sort
// state, labelling albums/picks — so nothing leaks from the
// previous root. (Plan checkbox choices and label edits are
// browser session state; the page drops them on the switch.) A
// label run in progress refuses the switch (stop it first) rather
// than being orphaned.
func (s *Server) setRoot(root string) error {
	if s.label != nil {
		s.label.mu.Lock()
		if s.label.run != nil && s.label.run.running {
			s.label.mu.Unlock()
			return errors.New("a label run is in progress — stop it before changing folder")
		}
		s.resetLabelForRootLocked()
		s.label.mu.Unlock()
	}
	if s.sort != nil {
		s.sort.mu.Lock()
		s.sort.generation++
		s.sort.sessionID = ""
		s.sort.sessionExpires = time.Time{}
		s.sort.pickerURI = ""
		s.sort.fetching = false
		s.sort.done = false
		s.sort.items = nil
		s.sort.pickName = ""
		s.sort.pickStale = ""
		s.sort.pickVersion++
		s.sort.last = nil
		s.sort.lastMethod = ""
		s.sort.mu.Unlock()
	}
	s.mu.Lock()
	s.rootDir = root
	s.cfg.RootDir = root
	s.folders = nil
	s.byID = map[string]*folderState{}
	err := s.refreshLocked()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.rememberFolder(root)
	return nil
}

// rememberFolder records the last-used root for the choice screen's
// "open last folder" offer, as the lastFolder preference.
// Best-effort: a failure only loses the convenience.
func (s *Server) rememberFolder(root string) {
	if s.prefsPath == "" {
		return
	}
	if err := preferences.SetLastFolder(s.prefsPath, root); err != nil {
		log.Printf("last folder: cannot save to %s: %v", s.prefsPath, err)
	}
}

// lastFolder is the remembered root, or "" when there is none (or
// it no longer exists).
func (s *Server) lastFolder() string {
	if s.prefsPath == "" {
		return ""
	}
	root, err := validateRootPath(preferences.LastFolder(s.prefsPath))
	if err != nil {
		return ""
	}
	return root
}

func (s *Server) handleChooseIndex(w http.ResponseWriter, r *http.Request) {
	if !s.endToEnd {
		http.Error(w, "folder choice is part of the photosync app (cmd/photosync)", http.StatusServiceUnavailable)
		return
	}
	s.servePage(w, chooseHTML, "")
}

func (s *Server) handleChooseJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(chooseJS)
}

// handleRootState tells the choice screen where things stand: the
// current root (when changing folder) and the remembered one.
func (s *Server) handleRootState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"root":       s.currentRoot(),
		"lastFolder": s.lastFolder(),
	})
}

// handleRootSet takes a pasted/typed path (or the remembered one),
// validates it, and switches the app to it.
func (s *Server) handleRootSet(w http.ResponseWriter, r *http.Request) {
	if !s.endToEnd {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "folder choice is part of the photosync app (cmd/photosync)"})
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	root, err := validateRootPath(req.Path)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := s.setRoot(root); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "root": root})
}

// handleRootChoose opens the native folder dialog on the server and
// switches to the chosen folder. Cancelling is not an error: the
// page just stays on the choice screen. The handler blocks while
// the dialog is open — that is the point of it.
func (s *Server) handleRootChoose(w http.ResponseWriter, r *http.Request) {
	if !s.endToEnd {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "folder choice is part of the photosync app (cmd/photosync)"})
		return
	}
	path, err := s.chooseFolder()
	if errors.Is(err, errFolderCancelled) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cancelled": true})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	root, err := validateRootPath(path)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := s.setRoot(root); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "root": root})
}

// sortRoutes registers the sort step and folder choice. Called from
// routes() alongside the naming and labelling routes; the handlers
// refuse outside the photosync app.
func (s *Server) sortRoutes() {
	s.mux.HandleFunc("GET /sort", s.handleSortIndex)
	s.mux.HandleFunc("GET /sort.js", s.handleSortJS)
	s.mux.HandleFunc("GET /sort.css", s.handleSortCSS)
	s.mux.HandleFunc("GET /api/sort/state", s.handleSortState)
	s.mux.HandleFunc("POST /api/sort/refresh", s.handleSortRefresh)
	s.mux.HandleFunc("POST /api/sort/dates", s.handleSortByDates)
	s.mux.HandleFunc("POST /api/sort/picker/start", s.handleSortPickStart)
	s.mux.HandleFunc("GET /api/sort/picker/status", s.handleSortPickStatus)
	s.mux.HandleFunc("POST /api/sort/picker/sort", s.handleSortWithCurrentPick)
	s.mux.HandleFunc("POST /api/sort/picker/save", s.handleSortPickSave)
	s.mux.HandleFunc("POST /api/sort/picker/load", s.handleSortPickLoad)
	s.mux.HandleFunc("POST /api/sort/picker/clear", s.handleSortPickClear)
	s.mux.HandleFunc("POST /api/sort/saved/delete", s.handleSortSavedDelete)
	s.mux.HandleFunc("GET /choose", s.handleChooseIndex)
	s.mux.HandleFunc("GET /choose.js", s.handleChooseJS)
	s.mux.HandleFunc("GET /api/root", s.handleRootState)
	s.mux.HandleFunc("POST /api/root", s.handleRootSet)
	s.mux.HandleFunc("POST /api/root/choose", s.handleRootChoose)
}
