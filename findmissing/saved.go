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
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/savedselections"
)

// The saved list has no hard limit: it can hold as many named
// selections as he wants. The page only ever shows about five rows
// of it — the box scrolls past that (see style.css) — so the page
// stays short no matter how long the list grows.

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
	if s.savedStore.Corrupt() {
		http.Error(w, "the saved selections file is unreadable — remove or fix "+s.savedStore.Path()+" to save again", http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
	saved, duplicate, err := s.savedStore.Save(sel, req.Decision)
	if err != nil {
		http.Error(w, fmt.Sprintf("could not save the selection: %v", err), http.StatusInternalServerError)
		return
	}
	if duplicate != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": false, "duplicate": true, "existing": savedselections.MetaOf(*duplicate),
		})
		return
	}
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
// pictures (the page clears the URL date exclusion, as on reselect).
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
	sel, found := s.savedStore.Get(req.ID)
	if !found {
		http.Error(w, "no saved selection with that id", http.StatusNotFound)
		return
	}
	if !savedselections.MatchesKind(sel.Kind, savedselections.KindForSide(req.Side)) {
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
			_ = s.savedStore.UpdateItems(req.ID, items)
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
	if s.savedStore.Corrupt() {
		http.Error(w, "the saved selections file is unreadable — remove or fix "+s.savedStore.Path()+" to rename again", http.StatusInternalServerError)
		return
	}
	if err := s.savedStore.Rename(req.ID, name); err != nil {
		if errors.Is(err, savedselections.ErrNotFound) {
			http.Error(w, "no saved selection with that id", http.StatusNotFound)
			return
		}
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
	if s.savedStore.Corrupt() {
		http.Error(w, "the saved selections file is unreadable — remove or fix "+s.savedStore.Path()+" to delete again", http.StatusInternalServerError)
		return
	}
	if err := s.savedStore.Delete(req.ID); err != nil {
		if errors.Is(err, savedselections.ErrNotFound) {
			http.Error(w, "no saved selection with that id", http.StatusNotFound)
			return
		}
		http.Error(w, fmt.Sprintf("could not delete the selection: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
