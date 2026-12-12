// Saved Picker selections: a picked set (the album, or the pictures to
// compare) can be saved under a name and loaded again later, so a batch
// that gets compared against several albums does not have to be
// re-picked in the Picker UI every time. The list itself lives in the
// shared savedselections package (cache/saved-picker-sessions.json),
// so the labelling UI reads and writes the same file — this file is
// only the findmissing page's side of it: saving and loading into the
// album or pictures pick.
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

package findmissing

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/savedselections"
)

// The saved list has no hard limit: it can hold as many named
// selections as he wants. The page only ever shows about five rows
// of it — the box scrolls past that (see style.css) — so the page
// stays short no matter how long the list grows.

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
	selections, err := savedselections.Read(s.savedPath)
	if err == nil {
		s.saved = selections
		return
	}
	if !os.IsNotExist(err) {
		s.savedCorrupt = true
		log.Printf("saved Picker selections file %s is unreadable (%v); refusing to overwrite it", s.savedPath, err)
	}
}

func (s *Server) savedMetasLocked() []savedselections.Meta {
	return savedselections.Metas(s.saved)
}

type saveSelectionRequest struct {
	Name     string `json:"name"`
	Side     string `json:"side"`
	Decision string `json:"decision"`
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
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = savedselections.DefaultName(req.Side, len(items))
	}
	sel := savedselections.Selection{
		ID:             savedselections.NewID(),
		Name:           name,
		Kind:           savedselections.KindForSide(req.Side),
		SavedAt:        time.Now(),
		SessionID:      sessionID,
		SessionExpires: sessionExpires,
		Items:          items,
	}
	// Same name + kind already saved: ask first (the page prompts
	// overwrite / add new / cancel) — never auto-overwrite. The
	// conflict travels as JSON so the page can prompt and retry.
	next, saved, duplicate := savedselections.PrepareSave(s.saved, sel, req.Decision)
	if duplicate != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": false, "duplicate": true, "existing": savedselections.MetaOf(*duplicate),
		})
		return
	}
	if err := savedselections.Write(s.savedPath, next); err != nil {
		http.Error(w, fmt.Sprintf("could not save the selection: %v", err), http.StatusInternalServerError)
		return
	}
	s.saved = next
	writeJSON(w, map[string]any{"ok": true, "saved": savedselections.MetaOf(saved)})
}

type loadSelectionRequest struct {
	ID   string `json:"id"`
	Side string `json:"side"`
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
	var sel *savedselections.Selection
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
	if !savedselections.MatchesKind(sel.Kind, savedselections.KindForSide(req.Side)) {
		s.mu.Unlock()
		if req.Side == "album" {
			http.Error(w, "that saved selection is a random selection, not an album pick", http.StatusBadRequest)
		} else {
			http.Error(w, "that saved selection is an album pick, not a random selection", http.StatusBadRequest)
		}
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
			items = savedselections.RefreshItems(stored, fresh)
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
			_ = savedselections.Write(s.savedPath, s.saved)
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
	if err := savedselections.Write(s.savedPath, s.saved); err != nil {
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
	kept := append([]savedselections.Selection{}, next...)
	if err := savedselections.Write(s.savedPath, kept); err != nil {
		http.Error(w, fmt.Sprintf("could not delete the selection: %v", err), http.StatusInternalServerError)
		return
	}
	s.saved = kept
	writeJSON(w, map[string]bool{"ok": true})
}
