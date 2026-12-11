// Saved Picker selections: a picked set (the album, or the pictures to
// compare) can be saved under a name and loaded again later, so a batch
// that gets compared against several albums does not have to be
// re-picked in the Picker UI every time.
//
// What is stored is the picked items themselves, plus the Picker
// session they came from. The session ID alone is not enough: a Picker
// session expires (its expireTime is on the session; reports put it at
// roughly a day to a week), and its base URLs die after about an hour.
// The stored items keep working after the session is gone — the diff
// only needs filename + creation time, and the Google Photos link only
// needs the item ID — while loading tries the stored session first, so
// as long as it is still alive the items come back with fresh base
// URLs and the thumbnails keep working. If the session is gone, the
// load falls back to the stored items and the thumbnails just drop,
// the way stale ones already do.
//
// The list lives in cache/saved-picker-sessions.json, the same cache
// dir the other tools use for local state. It is deliberately a plain
// list of named item sets, not tied to this page, so later pages can
// share it.

package findmissing

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jastribl/photosync/photos"
)

// savedSelectionsFile is where the named selections live. It is a
// cache file, not a document — gitignored with the rest of cache/.
const savedSelectionsFile = "cache/saved-picker-sessions.json"

// maxSavedSelections caps the list at five: enough for the batches
// he reuses, and the saved card stays a short, scrollable box
// instead of growing without bound. Saving a sixth is refused
// until one is removed.
const maxSavedSelections = 5

// savedSelection is one named pick: the items as they were picked,
// and the Picker session they came from (for a fresh re-fetch while
// it is still alive), with that session's expiry so a load can tell
// whether the session is still worth calling.
type savedSelection struct {
	ID             string              `json:"id"`
	Name           string              `json:"name"`
	SavedAt        time.Time           `json:"savedAt"`
	SessionID      string              `json:"sessionId"`
	SessionExpires time.Time           `json:"sessionExpires,omitempty"`
	Items          []*photos.MediaItem `json:"items"`
}

// savedMeta is what the page lists: the name, when it was saved, and
// how many photos are in it. The items themselves travel only on load.
type savedMeta struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	SavedAt        time.Time `json:"savedAt"`
	Count          int       `json:"count"`
	SessionExpired bool      `json:"sessionExpired,omitempty"`
}

type savedFile struct {
	Selections []savedSelection `json:"selections"`
}

func readSavedFile(path string) ([]savedSelection, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f savedFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	return f.Selections, nil
}

func writeSavedFile(path string, selections []savedSelection) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(savedFile{Selections: selections}, "", "  ")
	if err != nil {
		return err
	}
	// Write to a temp file in the same directory and rename it over
	// the real one, so a crash mid-write cannot leave a half-written
	// list behind — with one file holding everything, a torn write
	// would lose every saved selection at once.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".saved-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

func newSavedID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("saved-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func defaultSavedName(side string, count int) string {
	if side == "album" {
		return fmt.Sprintf("Album · %d photo%s", count, plural(count))
	}
	return fmt.Sprintf("Pictures · %d photo%s", count, plural(count))
}

// ensureSavedLocked loads the saved list from disk the first time it
// is needed. A missing file just means no saved selections yet. A file
// that exists but cannot be read is different: the list starts empty,
// but the corruption is remembered, so a later save does not silently
// overwrite a possibly recoverable file — saves and deletes refuse
// until it is fixed or removed.
func (s *Server) ensureSavedLocked() {
	if s.savedLoaded {
		return
	}
	s.savedLoaded = true
	selections, err := readSavedFile(s.savedPath)
	if err == nil {
		s.saved = selections
		return
	}
	if !os.IsNotExist(err) {
		s.savedCorrupt = true
		log.Printf("saved Picker selections file %s is unreadable (%v); refusing to overwrite it", s.savedPath, err)
	}
}

func (s *Server) savedMetasLocked() []savedMeta {
	metas := make([]savedMeta, 0, len(s.saved))
	for _, sel := range s.saved {
		metas = append(metas, savedMeta{
			ID:             sel.ID,
			Name:           sel.Name,
			SavedAt:        sel.SavedAt,
			Count:          len(sel.Items),
			SessionExpired: !sel.SessionExpires.IsZero() && time.Now().After(sel.SessionExpires),
		})
	}
	// Newest first, so the selection just saved is at the top of the
	// list instead of the bottom.
	sort.SliceStable(metas, func(i, j int) bool {
		return metas[i].SavedAt.After(metas[j].SavedAt)
	})
	return metas
}

type saveSelectionRequest struct {
	Name string `json:"name"`
	Side string `json:"side"`
}

// handleSavedSave saves the side's current pick under a name. A blank
// name gets a default built from the side and the count.
func (s *Server) handleSavedSave(w http.ResponseWriter, r *http.Request) {
	var req saveSelectionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "could not read the save request", http.StatusBadRequest)
		return
	}
	if req.Side != "album" && req.Side != "pictures" {
		http.Error(w, "side must be album or pictures", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureSavedLocked()
	if s.savedCorrupt {
		http.Error(w, "the saved selections file is unreadable — remove or fix "+s.savedPath+" to save again", http.StatusInternalServerError)
		return
	}
	if len(s.saved) >= maxSavedSelections {
		http.Error(w, "you already have 5 saved selections — remove one to save another", http.StatusBadRequest)
		return
	}
	var items []*photos.MediaItem
	var sessionID string
	var sessionExpires time.Time
	if req.Side == "album" {
		items, sessionID, sessionExpires = s.album.items, s.album.sessionID, s.album.sessionExpires
	} else {
		items, sessionID, sessionExpires = s.pictures.items, s.pictures.sessionID, s.pictures.sessionExpires
	}
	if len(items) == 0 {
		http.Error(w, "nothing picked to save yet", http.StatusBadRequest)
		return
	}
	name := req.Name
	if name == "" {
		name = defaultSavedName(req.Side, len(items))
	}
	sel := savedSelection{
		ID:             newSavedID(),
		Name:           name,
		SavedAt:        time.Now(),
		SessionID:      sessionID,
		SessionExpires: sessionExpires,
		Items:          items,
	}
	next := append(append([]savedSelection{}, s.saved...), sel)
	if err := writeSavedFile(s.savedPath, next); err != nil {
		http.Error(w, fmt.Sprintf("could not save the selection: %v", err), http.StatusInternalServerError)
		return
	}
	s.saved = next
	writeJSON(w, map[string]bool{"ok": true})
}

type loadSelectionRequest struct {
	ID   string `json:"id"`
	Side string `json:"side"`
}

// refreshSavedItems merges a fresh re-list into the stored items:
// the fresh items replace the stored ones with the same key (so
// their base URLs are fresh), and stored items the session did not
// return — earlier batches picked through other sessions — are kept.
// That is what makes a saved selection built from several picks load
// back whole: the stored session only knows its own batch, so
// replacing the stored set with the fresh one would silently drop
// the earlier batches.
func refreshSavedItems(stored, fresh []*photos.MediaItem) []*photos.MediaItem {
	freshByKey := make(map[string]*photos.MediaItem, len(fresh))
	for _, item := range fresh {
		freshByKey[diffKey(item)] = item
	}
	out := make([]*photos.MediaItem, 0, len(stored)+len(fresh))
	seen := make(map[string]bool, len(fresh))
	for _, item := range stored {
		if f, ok := freshByKey[diffKey(item)]; ok {
			out = append(out, f)
			seen[diffKey(item)] = true
		} else {
			out = append(out, item)
		}
	}
	for _, item := range fresh {
		if !seen[diffKey(item)] {
			out = append(out, item)
		}
	}
	return out
}

// stored Picker session first, so the items come back with fresh base
// URLs while the session is still alive; if the session has expired
// (by its stored expiry, so no call is wasted on it) or the re-list
// fails, it falls back to the stored items, which still diff and link
// correctly — the side is marked stale, so the page can say the
// thumbnails may not load. A selection with no usable items at all
// cannot be loaded: the user has to pick the photos again. Loading as
// the album swaps only the album; loading as the pictures replaces the
// pictures and clears the date exclusion, the way reselecting them does.
func (s *Server) handleSavedLoad(w http.ResponseWriter, r *http.Request) {
	var req loadSelectionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "could not read the load request", http.StatusBadRequest)
		return
	}
	if req.Side != "album" && req.Side != "pictures" {
		http.Error(w, "side must be album or pictures", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.ensureSavedLocked()
	var sel *savedSelection
	for i := range s.saved {
		if s.saved[i].ID == req.ID {
			sel = &s.saved[i]
			break
		}
	}
	if sel == nil {
		s.mu.Unlock()
		http.Error(w, "no saved selection with that id", http.StatusNotFound)
		return
	}
	sessionID := sel.SessionID
	sessionExpires := sel.SessionExpires
	stored := sel.Items
	s.mu.Unlock()

	items := stored
	stale := ""
	if !sessionExpires.IsZero() && time.Now().After(sessionExpires) {
		// The session has expired: no point calling it.
		stale = "expired"
	} else if sessionID != "" && s.fetchSessionItems != nil {
		if fresh, err := s.fetchSessionItems(sessionID); err == nil && len(fresh) > 0 {
			// Merge, do not replace: the stored set may hold
			// earlier batches picked through other sessions, which
			// this session never saw. The fresh items win on the
			// keys they share (fresh base URLs), the rest are kept.
			items = refreshSavedItems(stored, fresh)
			// Keep the stored copy whole too, so the next load
			// starts from the full set. If the write fails the
			// load still goes ahead — the in-memory items are
			// what this load uses.
			s.mu.Lock()
			for i := range s.saved {
				if s.saved[i].ID == req.ID {
					s.saved[i].Items = items
					break
				}
			}
			_ = writeSavedFile(s.savedPath, s.saved)
			s.mu.Unlock()
		} else {
			// The session looked alive but could not be re-listed
			// (revoked, network, or already gone): the stored
			// items still work.
			stale = "unreachable"
		}
	}
	if len(items) == 0 {
		http.Error(w, "This saved selection can no longer be used — pick the photos again.", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Side == "album" {
		s.album = pickState{sessionID: sessionID, items: items, done: true, sessionExpires: sessionExpires, stale: stale}
	} else {
		s.pictures = pickState{sessionID: sessionID, items: items, done: true, appendMode: true, sessionExpires: sessionExpires, stale: stale}
		s.excludeFrom, s.excludeTo = "", ""
	}
	for _, item := range items {
		if item.BaseURL != "" {
			s.media[item.ID] = mediaRef{baseURL: item.BaseURL, sessionID: sessionID}
		}
	}
	writeJSON(w, map[string]bool{"ok": true})
}

type deleteSelectionRequest struct {
	ID string `json:"id"`
}

type renameSelectionRequest struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// handleSavedRename renames a saved selection. Only the name
// changes — when it was saved, and the items in it, stay as they are.
func (s *Server) handleSavedRename(w http.ResponseWriter, r *http.Request) {
	var req renameSelectionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "could not read the rename request", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		http.Error(w, "name cannot be empty", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureSavedLocked()
	if s.savedCorrupt {
		http.Error(w, "the saved selections file is unreadable — remove or fix "+s.savedPath+" to rename again", http.StatusInternalServerError)
		return
	}
	found := false
	for i := range s.saved {
		if s.saved[i].ID == req.ID {
			s.saved[i].Name = name
			found = true
			break
		}
	}
	if !found {
		http.Error(w, "no saved selection with that id", http.StatusNotFound)
		return
	}
	if err := writeSavedFile(s.savedPath, s.saved); err != nil {
		http.Error(w, fmt.Sprintf("could not rename the selection: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// handleSavedDelete removes a saved selection from the list, so old
// ones can be cleaned up.
func (s *Server) handleSavedDelete(w http.ResponseWriter, r *http.Request) {
	var req deleteSelectionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "could not read the delete request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureSavedLocked()
	if s.savedCorrupt {
		http.Error(w, "the saved selections file is unreadable — remove or fix "+s.savedPath+" to delete again", http.StatusInternalServerError)
		return
	}
	next := s.saved[:0]
	found := false
	for _, sel := range s.saved {
		if sel.ID == req.ID {
			found = true
			continue
		}
		next = append(next, sel)
	}
	if !found {
		http.Error(w, "no saved selection with that id", http.StatusNotFound)
		return
	}
	// Copy before writing: next shares the backing array with s.saved.
	kept := append([]savedSelection{}, next...)
	if err := writeSavedFile(s.savedPath, kept); err != nil {
		http.Error(w, fmt.Sprintf("could not delete the selection: %v", err), http.StatusInternalServerError)
		return
	}
	s.saved = kept
	writeJSON(w, map[string]bool{"ok": true})
}
