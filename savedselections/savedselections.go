// Package savedselections is the shared list of named, saved Picker
// selections: a picked set (an album's photos, or a batch to compare)
// saved under a name and loaded again later, so a batch that gets
// used against several albums does not have to be re-picked in the
// Picker UI every time.
//
// What is stored is the picked items themselves, plus the Picker
// session they came from. The session ID alone is not enough: a Picker
// session expires (its expireTime is on the session; reports put it at
// roughly a day to a week), and its base URLs die after about an hour.
// The stored items keep working after the session is gone — the diff
// only needs filename + creation time, and the Google Photos link only
// needs the item ID — while loading tries the stored session first, so
// as long as it is still alive the items come back with fresh base
// URLs. If the session is gone, the load falls back to the stored
// items. A selection with no usable items at all cannot be loaded.
//
// The list lives in one file, cache/saved-picker-sessions.json. It is
// deliberately a plain list of named item sets, not tied to any one
// page, so findmissing and the labelling UI share it. At this scale
// (a handful of named batches, each capped at 2,000 items) one list
// is simpler than one file per selection: one read loads the list,
// one write replaces it, no orphans, easy to inspect. The file's real
// risk is a torn write losing everything at once, so writes are
// atomic (temp file + rename), and a file that exists but cannot be
// read is reported as an error — callers remember that and refuse to
// overwrite a possibly recoverable file.
package savedselections

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jastribl/photosync/photos"
)

// DefaultPath is where the named selections live. It is a cache file,
// not a document — gitignored with the rest of cache/.
const DefaultPath = "cache/saved-picker-sessions.json"

// Selection kinds: whether a saved pick is an entire album or a
// random selection of pictures. The kind is set by the save context
// (an album pick saves as KindAlbum, a pictures pick as KindRandom)
// and filters loading: an album context only offers album selections,
// a pictures context only random ones. An entry with no kind (or an
// unknown one) is ignored: never listed, never loadable.
const (
	KindAlbum  = "album"
	KindRandom = "random"
)

// KindForSide maps a save/load side to its selection kind: the album
// side is an album, the pictures side is a random selection.
func KindForSide(side string) string {
	if side == "album" {
		return KindAlbum
	}
	return KindRandom
}

// MatchesKind reports whether a selection of kind selKind may load
// into a context wanting kind: exact match only.
func MatchesKind(selKind, kind string) bool {
	return selKind == kind
}

// KnownKind reports whether kind is a real selection kind. Entries
// without one are ignored everywhere.
func KnownKind(kind string) bool {
	return kind == KindAlbum || kind == KindRandom
}

// Save decisions for a duplicate (same name and kind already saved):
// the user is asked, never auto-overwritten.
const (
	DecisionOverwrite = "overwrite"
	DecisionAddNew    = "add-new"
)

// Selection is one named pick: the items as they were picked, and the
// Picker session they came from (for a fresh re-fetch while it is
// still alive), with that session's expiry so a load can tell whether
// the session is still worth calling.
type Selection struct {
	ID             string              `json:"id"`
	Name           string              `json:"name"`
	Kind           string              `json:"kind,omitempty"`
	SavedAt        time.Time           `json:"savedAt"`
	SessionID      string              `json:"sessionId"`
	SessionExpires time.Time           `json:"sessionExpires,omitempty"`
	Items          []*photos.MediaItem `json:"items"`
}

// Meta is what a page lists: the name, kind, when it was saved, and
// how many photos are in it. The items themselves travel only on load.
type Meta struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Kind           string    `json:"kind,omitempty"`
	SavedAt        time.Time `json:"savedAt"`
	Count          int       `json:"count"`
	SessionExpired bool      `json:"sessionExpired,omitempty"`
}

// MetaOf is one selection's display form.
func MetaOf(sel Selection) Meta {
	return Meta{
		ID:             sel.ID,
		Name:           sel.Name,
		Kind:           sel.Kind,
		SavedAt:        sel.SavedAt,
		Count:          len(sel.Items),
		SessionExpired: !sel.SessionExpires.IsZero() && time.Now().After(sel.SessionExpires),
	}
}

// FindDuplicate returns the index of the newest selection with the
// same name and kind, or -1.
func FindDuplicate(selections []Selection, name, kind string) int {
	best := -1
	for i, sel := range selections {
		if sel.Name != name || sel.Kind != kind {
			continue
		}
		if best < 0 || !sel.SavedAt.Before(selections[best].SavedAt) {
			best = i
		}
	}
	return best
}

// PrepareSave applies a save to the list. When a selection with the
// same name and kind already exists and decision is empty, it
// returns that duplicate and no next list — the caller asks the user
// (overwrite, add new, or cancel) and retries with the decision.
// Overwrite replaces the duplicate in place, keeping its ID; add-new
// (and no duplicate) appends. The input list is not mutated.
func PrepareSave(selections []Selection, sel Selection, decision string) (next []Selection, saved Selection, duplicate *Selection) {
	if idx := FindDuplicate(selections, sel.Name, sel.Kind); idx >= 0 {
		switch decision {
		case DecisionOverwrite:
			sel.ID = selections[idx].ID
			next = append([]Selection{}, selections...)
			next[idx] = sel
			return next, sel, nil
		case DecisionAddNew:
			// fall through to append
		default:
			dup := selections[idx]
			return nil, sel, &dup
		}
	}
	next = append(append([]Selection{}, selections...), sel)
	return next, sel, nil
}

type file struct {
	Selections []Selection `json:"selections"`
}

// Read loads the list at path. A missing file is not an error — it
// just means no saved selections yet — so callers can treat a nil
// list and a missing file the same. A file that exists but cannot be
// read or parsed returns an error, so the caller can refuse to
// overwrite it.
func Read(path string) ([]Selection, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	return f.Selections, nil
}

// Write replaces the list at path atomically: temp file in the same
// directory, then rename, so a crash mid-write cannot leave a
// half-written list behind.
func Write(path string, selections []Selection) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(file{Selections: selections}, "", "  ")
	if err != nil {
		return err
	}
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

// NewID is a random hex ID for a selection. IDs are unique; names
// are not — duplicates are allowed.
func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("saved-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// Metas turns a list into its display form, newest first (entries
// with no known kind are ignored), so the
// selection just saved is at the top of the list instead of the
// bottom. The on-disk order is untouched — only the display order
// changes.
func Metas(selections []Selection) []Meta {
	metas := make([]Meta, 0, len(selections))
	for _, sel := range selections {
		if !KnownKind(sel.Kind) {
			continue
		}
		metas = append(metas, MetaOf(sel))
	}
	sort.SliceStable(metas, func(i, j int) bool {
		return metas[i].SavedAt.After(metas[j].SavedAt)
	})
	return metas
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// DefaultName is the suggested name for a saved pick when the user
// leaves the name blank: "Album · N photos" or "Pictures · N photos".
func DefaultName(side string, count int) string {
	if side == "album" {
		return fmt.Sprintf("Album · %d photo%s", count, plural(count))
	}
	return fmt.Sprintf("Pictures · %d photo%s", count, plural(count))
}

// diffKey is the key two picked items share when they are the same
// photo: lowercase filename plus creation time when there is one,
// filename alone when there is not. It is findmissing's diff key, so
// a saved selection and a fresh re-list agree on identity.
func diffKey(item *photos.MediaItem) string {
	key := strings.ToLower(item.Filename)
	if t := item.MediaMetadata.CreationTime; t != "" {
		key += "|" + t
	}
	return key
}

// RefreshItems merges a fresh re-list into the stored items: the
// fresh items replace the stored ones with the same key (so their
// base URLs are fresh), and stored items the session did not return
// — earlier batches picked through other sessions — are kept. That
// is what makes a saved selection built from several picks load back
// whole: the stored session only knows its own batch, so replacing
// the stored set with the fresh one would silently drop the earlier
// batches.
func RefreshItems(stored, fresh []*photos.MediaItem) []*photos.MediaItem {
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
