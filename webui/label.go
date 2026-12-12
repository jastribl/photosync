// The labelling UI: pick albums, pick each album's photos through a
// Picker session, choose which folders to label into each album, see
// the plan, and apply the labels. It lives in the same server as the
// naming UI (webui), on the /label page, so one app covers naming
// then labelling for a root dir.
//
// How it works, and why it does not probe: for each album, the user
// picks the album's photos in the Picker — the picked set IS the
// album's known contents, because the Library API cannot list an
// album's user photos. The label plan is built from that known
// membership (labelling.GetTopLevelFolderInfo +
// labelling.BuildLabelPlan over the album's picked set), so every
// anchor is already known to be in the album and the run makes one
// addEnrichment call per label instead of probing each anchor. The
// fallback chain in labelling.AddLabelWithFallback stays as a safety
// net for an incomplete pick. The placement rules are exactly the
// CLI's: a label goes after the next folder's photos (oldest first),
// the last folder's label goes at the front, a label with no working
// anchor is left out, and a folder with no photos in the album gets
// no label.
//
// The folder × album checkboxes are remembered between runs in
// cache/label-selections.json (see labelselections.go), keyed by root
// dir and album. The per-album picks are saved in the shared saved
// selections file (cache/saved-picker-sessions.json), the same list
// findmissing uses, so a pick can be reloaded instead of re-picked.
// Albums can be hidden from the list (cache/hidden-albums.json, see
// hiddenalbums.go): a hidden album leaves the list, the matrix, and
// the plan, and hiding deselects it, but its remembered checkboxes
// are kept, so unhiding restores it as it was left.
package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jastribl/photosync/labelling"
	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/savedselections"
)

// PhotosClient is the Photos calls the labelling UI needs. The real
// *photos.Client satisfies it; tests pass a stub.
type PhotosClient interface {
	labelling.EnrichmentAdder
	GetAllAlbums() ([]*photos.Album, error)
	NewPickerSession() (*photos.PickerSession, error)
	GetSessionInfo(sessionID string) (*photos.PickerSession, error)
	GetAllMediaItemsForSessionID(sessionID string) ([]*photos.MediaItem, error)
}

// labelAlbumState is one album in the labelling run: whether it is
// chosen to label, and its picked photos (its known contents).
type labelAlbumState struct {
	id       string
	title    string
	selected bool
	// The pick: the album's photos, from a Picker session (or a saved
	// selection). sessionID is the latest session the pick came from;
	// items is the accumulated set across batches.
	sessionID      string
	pickerURI      string
	sessionExpires time.Time
	items          []*photos.MediaItem
	fetching       bool
	done           bool
	appendMode     bool
	stale          string // "", "expired", or "unreachable"
}

// labelRunResult is one label in a run, in plan order.
type labelRunResult struct {
	Text   string `json:"text"`
	Status string `json:"status"` // pending, added, skipped, failed
	Note   string `json:"note,omitempty"`
}

// labelRunState is a label run in progress (or finished). The run
// happens in a goroutine: the page polls for progress, and Stop sets
// stop, which the loop checks between labels.
type labelRunState struct {
	albumID    string
	albumTitle string
	running    bool
	stop       bool
	done       bool
	startedAt  time.Time
	finishedAt time.Time
	results    []labelRunResult
	log        []string
	added      int
	skipped    int
	failed     int
	err        string
}

// labelState is the labelling UI's state, guarded by its own mutex so
// a long label run does not block the naming UI (which uses s.mu).
type labelState struct {
	mu               sync.Mutex
	albums           []*labelAlbumState
	byID             map[string]*labelAlbumState
	saved            []savedselections.Selection
	savedLoaded      bool
	savedCorrupt     bool
	savedPath        string
	selections       labelSelections
	selectionsLoaded bool
	selectionsPath   string
	hidden           hiddenAlbums
	hiddenLoaded     bool
	hiddenCorrupt    bool
	hiddenPath       string
	run              *labelRunState
	usagePath        string
}

// labelPlanItem is one row of the plan preview: the label, the anchor
// it will go after (or the front), and whether it will be skipped.
type labelPlanItem struct {
	Text       string `json:"text"`
	Anchor     string `json:"anchor,omitempty"`
	Fallbacks  int    `json:"fallbacks"`
	Front      bool   `json:"front"`
	Skipped    bool   `json:"skipped,omitempty"`
	SkipReason string `json:"skipReason,omitempty"`
}

// newLabelState builds the labelling state for a server that has a
// Photos client attached. The album list loads lazily, on the first
// state read, so a server started without an album list (or with the
// Photos API briefly down) still serves the page.
func newLabelState(savedPath, selectionsPath, hiddenPath, usagePath string) *labelState {
	return &labelState{
		byID:           map[string]*labelAlbumState{},
		savedPath:      savedPath,
		selectionsPath: selectionsPath,
		hiddenPath:     hiddenPath,
		usagePath:      usagePath,
	}
}

// labelEnabled is false when no Photos client is attached (the naming
// server on its own): the labelling handlers refuse with a clear
// message instead of a nil-pointer panic.
func (s *Server) labelEnabled() bool { return s.photos != nil && s.label != nil }

// requireLabel writes a 503 when labelling is not available and
// returns false; handlers call it first.
func (s *Server) requireLabel(w http.ResponseWriter) bool {
	if !s.labelEnabled() {
		http.Error(w, "labelling is not available: start the server with a Photos client (labelui)", http.StatusServiceUnavailable)
		return false
	}
	return true
}

// ensureLabelSavedLocked loads the shared saved selections list once
// (from the same file findmissing uses), under the labelling mutex.
func (s *Server) ensureLabelSavedLocked() {
	if s.label.savedLoaded {
		return
	}
	s.label.savedLoaded = true
	list, err := savedselections.Read(s.label.savedPath)
	if err == nil {
		s.label.saved = list
		return
	}
	if !os.IsNotExist(err) {
		s.label.savedCorrupt = true
		log.Printf("saved Picker selections file %s is unreadable (%v); refusing to overwrite it", s.label.savedPath, err)
	}
	s.label.saved = []savedselections.Selection{}
}

// ensureLabelSelectionsLocked loads the persisted checkbox state once,
// under the labelling mutex.
func (s *Server) ensureLabelSelectionsLocked() {
	if s.label.selectionsLoaded {
		return
	}
	s.label.selectionsLoaded = true
	s.label.selections = loadLabelSelections(s.label.selectionsPath)
}

// ensureLabelHiddenLocked loads the hidden-album list once, under
// the labelling mutex. A file that exists but cannot be read is
// remembered as corrupt: every album shows, the page warns, and
// hide/unhide refuse rather than silently overwriting it — the same
// rule the saved Picker selections use.
func (s *Server) ensureLabelHiddenLocked() {
	if s.label.hiddenLoaded {
		return
	}
	s.label.hiddenLoaded = true
	hidden, err := loadHiddenAlbums(s.label.hiddenPath)
	if err != nil {
		s.label.hiddenCorrupt = true
		s.label.hidden = hiddenAlbums{Albums: []hiddenAlbum{}}
		log.Printf("hidden albums file %s is unreadable (%v); refusing to overwrite it", s.label.hiddenPath, err)
		return
	}
	s.label.hidden = hidden
}

// labelAlbumHiddenLocked is whether an album is hidden from the
// labelling page.
func (s *Server) labelAlbumHiddenLocked(id string) bool {
	s.ensureLabelHiddenLocked()
	return s.label.hidden.contains(id)
}

// labelSetAlbumHiddenLocked hides or unhides one album and saves the
// file, so the choice survives the server stopping and applies in
// the other app (photosync / labelui) too. On a save failure the
// in-memory list is restored, so the page never claims a change that
// did not land. The album's remembered checkboxes are untouched
// either way.
func (s *Server) labelSetAlbumHiddenLocked(id, title string, hidden bool) error {
	s.ensureLabelHiddenLocked()
	if s.label.hiddenCorrupt {
		return errors.New("the hidden albums file is corrupt — fix or delete cache/hidden-albums.json and restart, so nothing is overwritten")
	}
	previous := append([]hiddenAlbum(nil), s.label.hidden.Albums...)
	if !s.label.hidden.set(id, title, hidden) {
		return nil
	}
	if err := s.label.hidden.save(s.label.hiddenPath); err != nil {
		s.label.hidden.Albums = previous
		return fmt.Errorf("could not save the hidden albums list: %w", err)
	}
	return nil
}

// labelVisibleAlbumLocked returns one album by ID, refusing a hidden
// one: a hidden album cannot be selected, picked, planned, or run
// until it is unhidden.
func (s *Server) labelVisibleAlbumLocked(id string) (*labelAlbumState, error) {
	album, err := s.labelAlbumLocked(id)
	if err != nil {
		return nil, err
	}
	if s.labelAlbumHiddenLocked(id) {
		return nil, errors.New("that album is hidden — unhide it first")
	}
	return album, nil
}

// labelCheckedLocked is whether a folder is labelled into an album:
// checked unless the persisted state says he unchecked it.
func (s *Server) labelCheckedLocked(albumID, folderID string) bool {
	s.ensureLabelSelectionsLocked()
	return !s.label.selections.unchecked(s.rootDir, albumID)[folderID]
}

// labelSetCheckedLocked records one checkbox change and saves the
// file, so the choice survives the server stopping.
func (s *Server) labelSetCheckedLocked(albumID, folderID string, checked bool) {
	s.ensureLabelSelectionsLocked()
	s.label.selections.setUnchecked(s.rootDir, albumID, folderID, !checked)
	if err := s.label.selections.save(s.label.selectionsPath); err != nil {
		log.Printf("label selections: cannot save %s: %v", s.label.selectionsPath, err)
	}
}

// ensureLabelAlbumsLocked loads the album list once, under the
// labelling mutex. A failed refresh leaves the list as it was.
func (s *Server) ensureLabelAlbumsLocked() error {
	if len(s.label.albums) > 0 {
		return nil
	}
	return s.labelAlbumsLocked()
}

// labelAlbumLocked returns one album by ID, loading the list first
// if it has not been loaded yet.
func (s *Server) labelAlbumLocked(id string) (*labelAlbumState, error) {
	if err := s.ensureLabelAlbumsLocked(); err != nil {
		return nil, fmt.Errorf("could not list albums: %w", err)
	}
	album, ok := s.label.byID[id]
	if !ok {
		return nil, errors.New("that album is not in the list")
	}
	return album, nil
}

// labelAlbumsLocked refreshes the album list from the Library API
// (app-created albums only — the API cannot list any others) and
// keeps each album's pick and selected flag across refreshes. A
// hidden album is never selected: hiding deselects it, and it stays
// deselected until it is unhidden and ticked again.
func (s *Server) labelAlbumsLocked() error {
	albums, err := s.photos.GetAllAlbums()
	if err != nil {
		return err
	}
	s.ensureLabelHiddenLocked()
	kept := map[string]*labelAlbumState{}
	for _, album := range albums {
		if prev, ok := s.label.byID[album.ID]; ok {
			prev.title = album.Title
			if s.label.hidden.contains(album.ID) {
				prev.selected = false
			}
			kept[album.ID] = prev
			continue
		}
		kept[album.ID] = &labelAlbumState{id: album.ID, title: album.Title}
	}
	s.label.byID = kept
	s.label.albums = nil
	for _, album := range albums {
		s.label.albums = append(s.label.albums, kept[album.ID])
	}
	return nil
}

// labelRootSlash is the root dir with a trailing separator, the form
// BuildLabelPlan expects.
func (s *Server) labelRootSlash() string {
	return s.rootDir + string(filepath.Separator)
}

// labelFoldersSnapshot returns the date folders and their full
// paths, in the order the plan uses (chronological for ISO-date
// names).
func (s *Server) labelFoldersSnapshot() ([]*folderState, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	folders := make([]*folderState, len(s.folders))
	copy(folders, s.folders)
	dirs := make([]string, 0, len(folders))
	for _, f := range folders {
		dirs = append(dirs, filepath.Join(s.rootDir, f.name)+string(filepath.Separator))
	}
	return folders, dirs
}

// labelPlanLocked builds the plan preview for one album from its
// picked photos, filtered to the folders checked in the matrix. It
// also returns the placements the run will apply, in plan order, and
// each label's folder items (for the proven-empty skip).
//
// The full plan is built first, then filtered: an anchor chain stays
// complete because anchors come from later folders regardless of
// whether those folders are themselves checked.
func (s *Server) labelPlanLocked(album *labelAlbumState) (preview []labelPlanItem, placements []labelling.LabelPlacement, folderItems map[string][]*photos.MediaItem) {
	folders, dirs := s.labelFoldersSnapshot()
	infos := labelling.FolderInfosForDirs(dirs, album.items)
	plan := labelling.BuildLabelPlan(infos, s.labelRootSlash())
	byText := map[string]labelling.LabelPlacement{}
	for _, p := range plan {
		byText[p.Text] = p
	}
	folderItems = map[string][]*photos.MediaItem{}
	for _, info := range infos {
		label := strings.TrimSuffix(strings.TrimPrefix(info.Path, s.labelRootSlash()), string(filepath.Separator))
		folderItems[label] = info.MediaItems
	}
	for _, f := range folders {
		if !s.labelCheckedLocked(album.id, f.id) {
			continue
		}
		if p, ok := byText[f.name]; ok {
			item := labelPlanItem{Text: p.Text}
			if len(p.Anchors) > 0 {
				item.Anchor = p.Anchors[0].Filename
				item.Fallbacks = len(p.Anchors) - 1
			} else {
				item.Front = true
			}
			preview = append(preview, item)
			placements = append(placements, p)
			continue
		}
		// Checked but no placement: the folder has no photos in this
		// album, so BuildLabelPlan skipped its label. Say so in the
		// preview instead of silently dropping it.
		preview = append(preview, labelPlanItem{
			Text:       f.name,
			Skipped:    true,
			SkipReason: "no photos from this folder are in the album",
		})
	}
	return preview, placements, folderItems
}

// mergeLabelItems merges a fresh pick batch into an accumulated pick
// (the same key as findmissing's MergeItems): an item already picked
// is counted once, and a fresh copy of it wins — its base URL is the
// live one.
func mergeLabelItems(existing, fresh []*photos.MediaItem) []*photos.MediaItem {
	type key struct {
		filename string
		taken    string
	}
	seen := map[key]bool{}
	out := make([]*photos.MediaItem, 0, len(existing)+len(fresh))
	for _, item := range fresh {
		k := key{strings.ToLower(item.Filename), item.MediaMetadata.CreationTime}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, item)
	}
	for _, item := range existing {
		k := key{strings.ToLower(item.Filename), item.MediaMetadata.CreationTime}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, item)
	}
	return out
}

// labelPickStartLocked opens a Picker session for one album. With
// appendMode, the new pick adds to the album's existing items (an
// album over the 2,000-item per-session cap is built in batches);
// otherwise it replaces them. The picker link gets /autoclose so the
// tab closes after picking.
func (s *Server) labelPickStartLocked(album *labelAlbumState, appendMode bool) (string, error) {
	session, err := s.photos.NewPickerSession()
	if err != nil {
		return "", err
	}
	album.sessionID = session.ID
	album.pickerURI = session.PickerURI
	album.sessionExpires = session.ExpireTime
	album.fetching = false
	album.done = false
	album.appendMode = appendMode
	album.stale = ""
	if !appendMode {
		album.items = nil
	}
	return session.PickerURI + "/autoclose", nil
}

// labelPollStep mirrors findmissing's pollStep for one album's pick:
// it reports the phase the page shows, and fetches the picked items
// once the session is set. A session change mid-fetch is dropped —
// the fresh session's poll picks it up.
func (s *Server) labelPollStep(album *labelAlbumState) (done bool, count int, phase string, err error) {
	s.label.mu.Lock()
	if album.done {
		defer s.label.mu.Unlock()
		return true, len(album.items), "done", nil
	}
	if album.fetching {
		defer s.label.mu.Unlock()
		return false, 0, "fetching", nil
	}
	if album.sessionID == "" {
		defer s.label.mu.Unlock()
		return false, 0, "waiting", nil
	}
	sessionID := album.sessionID
	appendMode := album.appendMode
	s.label.mu.Unlock()

	info, err := s.photos.GetSessionInfo(sessionID)
	if err != nil {
		return false, 0, "", err
	}
	if !info.MediaItemsSet {
		return false, 0, "waiting", nil
	}
	s.label.mu.Lock()
	if album.done {
		defer s.label.mu.Unlock()
		return true, len(album.items), "done", nil
	}
	album.fetching = true
	s.label.mu.Unlock()

	items, err := s.photos.GetAllMediaItemsForSessionID(sessionID)
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	if album.sessionID != sessionID {
		return false, 0, "waiting", nil
	}
	album.fetching = false
	if err != nil {
		return false, 0, "", err
	}
	if appendMode {
		album.items = mergeLabelItems(album.items, items)
	} else {
		album.items = items
	}
	album.done = true
	return true, len(album.items), "done", nil
}

// labelPickSaveLocked saves one album's pick under a name in the
// shared saved selections file (the same list findmissing uses), so
// it can be reloaded instead of re-picked. A blank name defaults to
// the album's title.
func (s *Server) labelPickSaveLocked(album *labelAlbumState, name string) (*savedselections.Selection, error) {
	if len(album.items) == 0 {
		return nil, errors.New("nothing picked to save yet")
	}
	s.ensureLabelSavedLocked()
	if s.label.savedCorrupt {
		return nil, errors.New("the saved selections file is corrupt — fix or delete it before saving, so nothing is overwritten")
	}
	if name == "" {
		name = album.title
	}
	saved := savedselections.Selection{
		ID:             savedselections.NewID(),
		Name:           name,
		SavedAt:        time.Now(),
		SessionID:      album.sessionID,
		SessionExpires: album.sessionExpires,
		Items:          album.items,
	}
	s.label.saved = append([]savedselections.Selection{saved}, s.label.saved...)
	if err := savedselections.Write(s.label.savedPath, s.label.saved); err != nil {
		return nil, err
	}
	return &saved, nil
}

// labelPickLoadLocked loads a saved selection as one album's pick. A
// live session re-lists fresh (merged into the stored items, so
// earlier batches are kept) and an expired one loads from the stored
// items, marked stale — the same rule findmissing uses.
func (s *Server) labelPickLoadLocked(album *labelAlbumState, savedID string) (stale string, err error) {
	s.ensureLabelSavedLocked()
	var saved *savedselections.Selection
	for i := range s.label.saved {
		if s.label.saved[i].ID == savedID {
			saved = &s.label.saved[i]
			break
		}
	}
	if saved == nil {
		return "", errors.New("that saved selection is gone")
	}
	items := saved.Items
	stale = ""
	if !saved.SessionExpires.IsZero() && time.Now().After(saved.SessionExpires) {
		stale = "expired"
	} else if saved.SessionID != "" {
		fresh, fetchErr := s.photos.GetAllMediaItemsForSessionID(saved.SessionID)
		if fetchErr != nil {
			stale = "unreachable"
		} else {
			items = savedselections.RefreshItems(saved.Items, fresh)
			// Refresh the stored copy with the fresh items, so the
			// next load starts from the live list.
			saved.Items = items
			if writeErr := savedselections.Write(s.label.savedPath, s.label.saved); writeErr != nil {
				log.Printf("saved selections: cannot refresh %s: %v", s.label.savedPath, writeErr)
			}
		}
	}
	if len(items) == 0 {
		return "", errors.New("this saved selection can no longer be used — pick the photos again")
	}
	album.items = items
	album.sessionID = saved.SessionID
	album.sessionExpires = saved.SessionExpires
	album.done = true
	album.fetching = false
	album.appendMode = true
	album.stale = stale
	return stale, nil
}

// labelLogfLocked appends one line to a run's log, keeping the last
// 1,000 lines so a long run cannot grow the log without bound.
func (s *Server) labelLogfLocked(run *labelRunState, format string, args ...any) {
	run.log = append(run.log, fmt.Sprintf(format, args...))
	if len(run.log) > 1000 {
		run.log = run.log[len(run.log)-1000:]
	}
}

// labelSetResultLocked records one label's outcome in the run.
func (s *Server) labelSetResultLocked(run *labelRunState, i int, status, note string) {
	run.results[i].Status = status
	run.results[i].Note = note
	switch status {
	case "added":
		run.added++
	case "skipped":
		run.skipped++
	case "failed":
		run.failed++
	}
}

// startLabelRun snapshots the plan for one album and starts the run
// in a goroutine. Only one run at a time: a second start while one is
// running is refused.
func (s *Server) startLabelRun(albumID string) error {
	s.label.mu.Lock()
	if s.label.run != nil && s.label.run.running {
		s.label.mu.Unlock()
		return errors.New("a run is already in progress")
	}
	album, err := s.labelVisibleAlbumLocked(albumID)
	if err != nil {
		s.label.mu.Unlock()
		return err
	}
	if !album.done || len(album.items) == 0 {
		s.label.mu.Unlock()
		return errors.New("pick the album's photos first")
	}
	_, placements, folderItems := s.labelPlanLocked(album)
	if len(placements) == 0 {
		s.label.mu.Unlock()
		return errors.New("nothing to label: no checked folder has photos in this album")
	}
	run := &labelRunState{
		albumID:    album.id,
		albumTitle: album.title,
		running:    true,
		startedAt:  time.Now(),
	}
	for _, p := range placements {
		run.results = append(run.results, labelRunResult{Text: p.Text, Status: "pending"})
	}
	s.label.run = run
	photosClient := s.photos
	s.label.mu.Unlock()

	go s.runLabels(run, albumID, placements, folderItems, photosClient)
	return nil
}

// runLabels applies one label per placement, in plan order, in a
// background goroutine. The mutex is held only to read the stop flag
// and record results, never during an API call, so the naming UI
// stays responsive. A stop finishes the current label, then stops:
// the remaining labels stay pending.
func (s *Server) runLabels(run *labelRunState, albumID string, placements []labelling.LabelPlacement, folderItems map[string][]*photos.MediaItem, photosClient PhotosClient) {
	knownMissing := map[string]bool{}
	for i, placement := range placements {
		s.label.mu.Lock()
		stop := run.stop
		s.label.mu.Unlock()
		if stop {
			s.label.mu.Lock()
			s.labelLogfLocked(run, "Stopped — %d label(s) left unwritten", len(placements)-i)
			s.label.mu.Unlock()
			break
		}
		// A folder whose picked photos are all proven missing (every
		// one failed as an anchor) is skipped, like the CLI: there is
		// nothing in this album to anchor its label to.
		if labelling.FolderProvenEmpty(folderItems[placement.Text], knownMissing) {
			s.label.mu.Lock()
			s.labelSetResultLocked(run, i, "skipped", "no photos from this folder are in the album")
			s.labelLogfLocked(run, "Skipping label '%s': no photos from this folder are in the album", placement.Text)
			s.label.mu.Unlock()
			continue
		}
		err := labelling.AddLabelWithFallback(photosClient, albumID, placement, knownMissing, func(format string, args ...any) {
			s.label.mu.Lock()
			s.labelLogfLocked(run, format, args...)
			s.label.mu.Unlock()
		})
		s.label.mu.Lock()
		if err != nil {
			s.labelSetResultLocked(run, i, "failed", err.Error())
			s.labelLogfLocked(run, "unable to add label '%s': %v", placement.Text, err)
		} else {
			s.labelSetResultLocked(run, i, "added", "")
		}
		s.label.mu.Unlock()
	}
	s.label.mu.Lock()
	run.running = false
	run.done = true
	run.finishedAt = time.Now()
	s.label.mu.Unlock()
}

// labelRunView is a run as the page sees it.
type labelRunView struct {
	AlbumID    string           `json:"albumId"`
	AlbumTitle string           `json:"albumTitle"`
	Running    bool             `json:"running"`
	Done       bool             `json:"done"`
	Results    []labelRunResult `json:"results"`
	Log        []string         `json:"log"`
	Added      int              `json:"added"`
	Skipped    int              `json:"skipped"`
	Failed     int              `json:"failed"`
	Err        string           `json:"err,omitempty"`
}

func (s *Server) labelRunViewLocked() *labelRunView {
	if s.label.run == nil {
		return nil
	}
	r := s.label.run
	view := &labelRunView{
		AlbumID:    r.albumID,
		AlbumTitle: r.albumTitle,
		Running:    r.running,
		Done:       r.done,
		Added:      r.added,
		Skipped:    r.skipped,
		Failed:     r.failed,
		Err:        r.err,
	}
	view.Results = make([]labelRunResult, len(r.results))
	copy(view.Results, r.results)
	view.Log = make([]string, len(r.log))
	copy(view.Log, r.log)
	return view
}

// labelAlbumView is one album as the page sees it.
type labelAlbumView struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Selected       bool   `json:"selected"`
	PickedCount    int    `json:"pickedCount"`
	PickPhase      string `json:"pickPhase"` // "", "waiting", "fetching", "done"
	PickStale      string `json:"pickStale,omitempty"`
	SessionExpired bool   `json:"sessionExpired,omitempty"`
	PickerURI      string `json:"pickerUri,omitempty"`
}

// labelHiddenAlbumView is one hidden album as the page sees it, in
// the collapsed hidden section. Listed is false for a hidden entry
// whose album no longer appears in the album list (deleted, or not
// app-created anymore): it is named from the stored title, and
// unhiding it just drops the entry.
type labelHiddenAlbumView struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Listed bool   `json:"listed"`
}

// labelStateView is the labelling page's whole state, read on every
// poll. Albums holds only the visible albums; hidden ones travel
// separately in HiddenAlbums, so the matrix and plans (built from
// Albums) never include them.
type labelStateView struct {
	Folders []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"folders"`
	Albums        []labelAlbumView           `json:"albums"`
	HiddenAlbums  []labelHiddenAlbumView     `json:"hiddenAlbums,omitempty"`
	HiddenCorrupt bool                       `json:"hiddenCorrupt,omitempty"`
	Checked       map[string]map[string]bool `json:"checked"`
	Saved         []savedselections.Meta     `json:"saved,omitempty"`
	SavedCorrupt  bool                       `json:"savedCorrupt,omitempty"`
	Usage         struct {
		Today int    `json:"today"`
		Limit int    `json:"limit"`
		Since string `json:"since"`
	} `json:"usage"`
	Run *labelRunView `json:"run,omitempty"`
}

func (s *Server) labelStateViewLocked() labelStateView {
	s.ensureLabelSavedLocked()
	s.ensureLabelSelectionsLocked()
	s.ensureLabelHiddenLocked()
	folders, _ := s.labelFoldersSnapshot()
	view := labelStateView{
		Albums:  []labelAlbumView{},
		Checked: map[string]map[string]bool{},
	}
	for _, f := range folders {
		view.Folders = append(view.Folders, struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}{f.id, f.name})
	}
	for _, album := range s.label.albums {
		if s.label.hidden.contains(album.id) {
			continue
		}
		av := labelAlbumView{
			ID:          album.id,
			Title:       album.title,
			Selected:    album.selected,
			PickedCount: len(album.items),
			PickStale:   album.stale,
		}
		switch {
		case album.done:
			av.PickPhase = "done"
		case album.fetching:
			av.PickPhase = "fetching"
		case album.sessionID != "":
			av.PickPhase = "waiting"
			av.PickerURI = album.pickerURI
		}
		if !album.sessionExpires.IsZero() && time.Now().After(album.sessionExpires) {
			av.SessionExpired = true
		}
		view.Albums = append(view.Albums, av)
		checked := map[string]bool{}
		for _, f := range folders {
			checked[f.id] = s.labelCheckedLocked(album.id, f.id)
		}
		view.Checked[album.id] = checked
	}
	// The hidden section: hidden albums still in the list first, in
	// list order and under their current titles, then any stored
	// entries whose album is gone, named from the stored title.
	for _, album := range s.label.albums {
		if s.label.hidden.contains(album.id) {
			view.HiddenAlbums = append(view.HiddenAlbums, labelHiddenAlbumView{
				ID: album.id, Title: album.title, Listed: true,
			})
		}
	}
	for _, entry := range s.label.hidden.Albums {
		if _, listed := s.label.byID[entry.ID]; listed {
			continue
		}
		title := entry.Title
		if title == "" {
			title = entry.ID
		}
		view.HiddenAlbums = append(view.HiddenAlbums, labelHiddenAlbumView{
			ID: entry.ID, Title: title, Listed: false,
		})
	}
	view.HiddenCorrupt = s.label.hiddenCorrupt
	view.Saved = savedselections.Metas(s.label.saved)
	view.SavedCorrupt = s.label.savedCorrupt
	today, limit := photos.UsageToday(s.label.usagePath)
	view.Usage.Today = today
	view.Usage.Limit = limit
	view.Usage.Since = photos.LoadUsage(s.label.usagePath).SinceDisplay()
	view.Run = s.labelRunViewLocked()
	return view
}

func (s *Server) handleLabelIndex(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	if s.endToEnd && s.currentRoot() == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.servePage(w, labelHTML, "label")
}

func (s *Server) handleLabelJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(labelJS)
}

func (s *Server) handleLabelCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Write(labelCSS)
}

func (s *Server) handleLabelState(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	// The album list loads lazily here, so the page shows the albums
	// without a separate refresh click. A failed refresh leaves the
	// list as it was (empty on first load) and the error in the
	// response.
	if err := s.ensureLabelAlbumsLocked(); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not list albums: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": s.labelStateViewLocked()})
}

func (s *Server) handleLabelAlbumsRefresh(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	if err := s.labelAlbumsLocked(); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not list albums: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": s.labelStateViewLocked()})
}

func (s *Server) handleLabelAlbumSelect(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	var req struct {
		Selected bool `json:"selected"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	album, err := s.labelAlbumLocked(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if req.Selected && s.labelAlbumHiddenLocked(album.id) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "that album is hidden — unhide it first"})
		return
	}
	album.selected = req.Selected
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleLabelAlbumHidden hides or unhides one album. Hiding needs
// the album in the list (its title is stored with the ID) and
// deselects it from the current run; its remembered checkboxes and
// any pick already made are kept. Unhiding needs only the ID, so a
// stored entry whose album is gone can still be dropped. Unhiding
// does not re-select the album.
func (s *Server) handleLabelAlbumHidden(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	var req struct {
		Hidden bool `json:"hidden"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	id := r.PathValue("id")
	if req.Hidden {
		album, err := s.labelAlbumLocked(id)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if err := s.labelSetAlbumHiddenLocked(album.id, album.title, true); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		album.selected = false
	} else {
		title := ""
		if album, ok := s.label.byID[id]; ok {
			title = album.title
		}
		if err := s.labelSetAlbumHiddenLocked(id, title, false); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLabelPickStart(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	album, err := s.labelVisibleAlbumLocked(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	uri, err := s.labelPickStartLocked(album, false)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not start a Picker session: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pickerUri": uri})
}

func (s *Server) handleLabelPickAdd(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	album, err := s.labelVisibleAlbumLocked(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	uri, err := s.labelPickStartLocked(album, true)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not start a Picker session: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pickerUri": uri})
}

func (s *Server) handleLabelPickStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	album, err := s.labelAlbumLocked(r.PathValue("id"))
	if err != nil {
		s.label.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	s.label.mu.Unlock()
	done, count, phase, err := s.labelPollStep(album)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("could not fetch the pick: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "done": done, "count": count, "phase": phase})
}

func (s *Server) handleLabelPickSave(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	album, err := s.labelVisibleAlbumLocked(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	saved, err := s.labelPickSaveLocked(album, req.Name)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "saved": savedselections.Metas([]savedselections.Selection{*saved})[0]})
}

func (s *Server) handleLabelPickLoad(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	var req struct {
		SavedID string `json:"savedId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	album, err := s.labelVisibleAlbumLocked(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	stale, err := s.labelPickLoadLocked(album, req.SavedID)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stale": stale, "count": len(album.items)})
}

func (s *Server) handleLabelMatrix(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	var req struct {
		AlbumID   string   `json:"albumId"`
		FolderIDs []string `json:"folderIds"`
		Checked   bool     `json:"checked"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	if _, err := s.labelVisibleAlbumLocked(req.AlbumID); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	for _, folderID := range req.FolderIDs {
		s.labelSetCheckedLocked(req.AlbumID, folderID, req.Checked)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLabelPlan(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	album, err := s.labelVisibleAlbumLocked(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !album.done || len(album.items) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "picked": false, "items": []labelPlanItem{}})
		return
	}
	preview, _, _ := s.labelPlanLocked(album)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "picked": true, "items": preview})
}

func (s *Server) handleLabelRunStart(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	if err := s.startLabelRun(r.PathValue("id")); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLabelRunStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "run": s.labelRunViewLocked()})
}

func (s *Server) handleLabelRunStop(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	defer s.label.mu.Unlock()
	if s.label.run != nil && s.label.run.running {
		s.label.run.stop = true
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// labelRoutes registers the labelling page and its API. Called from
// routes() alongside the naming routes.
func (s *Server) labelRoutes() {
	s.mux.HandleFunc("GET /label", s.handleLabelIndex)
	s.mux.HandleFunc("GET /label.js", s.handleLabelJS)
	s.mux.HandleFunc("GET /label.css", s.handleLabelCSS)
	s.mux.HandleFunc("GET /api/label/state", s.handleLabelState)
	s.mux.HandleFunc("POST /api/label/albums/refresh", s.handleLabelAlbumsRefresh)
	s.mux.HandleFunc("POST /api/label/albums/{id}/select", s.handleLabelAlbumSelect)
	s.mux.HandleFunc("POST /api/label/albums/{id}/hidden", s.handleLabelAlbumHidden)
	s.mux.HandleFunc("POST /api/label/albums/{id}/pick/start", s.handleLabelPickStart)
	s.mux.HandleFunc("POST /api/label/albums/{id}/pick/add", s.handleLabelPickAdd)
	s.mux.HandleFunc("GET /api/label/albums/{id}/pick/status", s.handleLabelPickStatus)
	s.mux.HandleFunc("POST /api/label/albums/{id}/pick/save", s.handleLabelPickSave)
	s.mux.HandleFunc("POST /api/label/albums/{id}/pick/load", s.handleLabelPickLoad)
	s.mux.HandleFunc("POST /api/label/matrix", s.handleLabelMatrix)
	s.mux.HandleFunc("GET /api/label/plan/{id}", s.handleLabelPlan)
	s.mux.HandleFunc("POST /api/label/run/{id}", s.handleLabelRunStart)
	s.mux.HandleFunc("GET /api/label/run/status", s.handleLabelRunStatus)
	s.mux.HandleFunc("POST /api/label/run/stop", s.handleLabelRunStop)
}
