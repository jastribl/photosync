// Package pickerpick is the one Picker-session lifecycle shared by
// the sort step, the labelling step, and album diff: start a
// session, poll until the user has picked, fetch the items once,
// accumulate batches, save the pick as a named selection, and load
// a saved selection back (re-listing its session while it lives,
// falling back to the stored items once it is gone).
//
// The state machine is deliberately lock-agnostic: each page owns a
// mutex guarding its whole state (sort plan, label run, diff media
// map), so Pick transitions happen under the caller's lock and Poll
// takes lock/unlock hooks for the network calls it makes outside
// it. Page-specific consequences of a landed pick (sorting the
// loose files, registering thumbnails) ride the hooks.
package pickerpick

import (
	"errors"
	"strings"
	"time"

	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/savedselections"
)

// Client is the Picker API surface the lifecycle needs. The real
// *photos.Client satisfies it; tests pass a stub.
type Client interface {
	NewPickerSession() (*photos.PickerSession, error)
	GetSessionInfo(sessionID string) (*photos.PickerSession, error)
	GetAllMediaItemsForSessionID(sessionID string) ([]*photos.MediaItem, error)
}

// Pick is one picked set and the session it came from. The zero
// value is "nothing picked".
type Pick struct {
	SessionID string
	// PickerURI is the autoclose URI handed to the frontend while
	// waiting; empty once the pick has landed or came from a save.
	PickerURI      string
	SessionExpires time.Time
	Items          []*photos.MediaItem
	Fetching       bool // a poll is downloading the picked items
	Done           bool // Items are in (fetched or loaded)
	// Append merges the next fetched batch into Items instead of
	// replacing them (add-more past the 2,000-item session cap).
	Append bool
	// Stale says why Items came from a saved copy instead of a live
	// session: "", "expired", or "unreachable".
	Stale string
	// Loading is a saved-pick load in flight into this pick.
	Loading bool
	// Name is the saved name Items were loaded from ("" fresh).
	Name string
	// Version bumps whenever the picked set changes, so pages can
	// tell a reload with the same count from no change.
	Version int
	// Generation bumps when the pick is replaced or cleared, so a
	// saved-pick load in flight can tell it is orphaned.
	Generation int
}

// Phase is what the page shows: "", "waiting", "fetching", "done".
func (p *Pick) Phase() string {
	switch {
	case p.Done:
		return "done"
	case p.Fetching:
		return "fetching"
	case p.SessionID != "":
		return "waiting"
	}
	return ""
}

// InProgress reports a pick started but not yet landed.
func (p *Pick) InProgress() bool { return p.SessionID != "" && !p.Done }

// Expired reports whether the session behind the pick is past its
// expiry (unknown expiry never counts).
func (p *Pick) Expired(now time.Time) bool {
	return !p.SessionExpires.IsZero() && now.After(p.SessionExpires)
}

// StartOptions shapes Begin: Append merges the next batch, Clear
// drops the previous items now (a replacing pick), ClearStale
// drops the stale note at start (sort/labelling; album diff keeps
// it while adding more, since the existing items are still stale).
type StartOptions struct {
	Append     bool
	Clear      bool
	ClearStale bool
}

// Begin records a fresh Picker session and returns the autoclose
// URI for the frontend. Call under the owner's lock.
func (p *Pick) Begin(session *photos.PickerSession, opts StartOptions) string {
	p.Generation++
	p.SessionID = session.ID
	p.PickerURI = photos.AutocloseURI(session.PickerURI)
	p.SessionExpires = session.ExpireTime
	p.Fetching = false
	p.Done = false
	p.Append = opts.Append
	if opts.ClearStale {
		p.Stale = ""
	}
	if opts.Clear {
		p.Items = nil
		p.Name = ""
	}
	return p.PickerURI
}

// Clear drops the pick. Version and Generation move so watchers and
// in-flight loads notice. Call under the owner's lock.
func (p *Pick) Clear() {
	version, generation := p.Version+1, p.Generation+1
	*p = Pick{Version: version, Generation: generation}
}

// MergeItems merges a fresh batch into an accumulated pick, keyed
// by lowercase filename + creation time (Picker IDs are
// session-scoped, so they cannot key a merge). Fresh-first puts the
// new batch first with its live base URLs winning shared keys
// (labelling); otherwise existing order is kept and only new keys
// append (album diff).
func MergeItems(existing, fresh []*photos.MediaItem, freshFirst bool) []*photos.MediaItem {
	key := func(item *photos.MediaItem) string {
		return strings.ToLower(item.Filename) + "\x00" + item.MediaMetadata.CreationTime
	}
	seen := map[string]bool{}
	first, second := existing, fresh
	if freshFirst {
		first, second = fresh, existing
	}
	out := make([]*photos.MediaItem, 0, len(existing)+len(fresh))
	for _, batch := range [][]*photos.MediaItem{first, second} {
		for _, item := range batch {
			if k := key(item); !seen[k] {
				seen[k] = true
				out = append(out, item)
			}
		}
	}
	return out
}

// Poll error kinds, so pages keep their own wording for a failed
// session check versus a failed download.
var (
	ErrCheck = errors.New("picker session check failed")
	ErrFetch = errors.New("picker fetch failed")
)

type pollError struct{ kind, cause error }

func (e *pollError) Error() string { return e.cause.Error() }
func (e *pollError) Is(target error) bool {
	return target == e.kind || target == e.cause
}
func (e *pollError) Unwrap() error { return e.cause }

// Cause is the underlying API error inside a Poll error, so pages
// keep their own wording around it.
func Cause(err error) error {
	if unwrapped := errors.Unwrap(err); unwrapped != nil {
		return unwrapped
	}
	return err
}

// Hooks adapt Poll to a page. Lock/Unlock guard the pick (the
// owner's mutex). Merge combines an append batch (nil: replace).
// BeforeApply runs unlocked after the fetch, before the items land
// — an error fails the poll and the pick stays unlanded. OnApplied
// runs with the lock held once items are in. UpdateExpiry adopts
// the session info's expiry on landing (sort; the other pages keep
// the start-time expiry their saves already carry).
type Hooks struct {
	Lock         func()
	Unlock       func()
	Merge        func(existing, fresh []*photos.MediaItem) []*photos.MediaItem
	BeforeApply  func(items []*photos.MediaItem) error
	OnApplied    func(fresh []*photos.MediaItem)
	UpdateExpiry bool
}

// Result is one poll's outcome.
type Result struct {
	Done  bool
	Count int
	Phase string
	// Landed is true only on the poll that fetched and applied the
	// items (not on later polls reporting the same done pick).
	Landed bool
}

// Poll checks the pick's session once: waiting while the user is
// still picking, fetching while another poll downloads, and on the
// first poll after the pick is set it downloads the items and
// applies them (merging in append mode). A session replaced
// mid-fetch orphans the result, which is dropped untouched.
func Poll(client Client, p *Pick, hooks Hooks) (Result, error) {
	hooks.Lock()
	if p.Done {
		defer hooks.Unlock()
		return Result{Done: true, Count: len(p.Items), Phase: "done"}, nil
	}
	if p.Fetching {
		defer hooks.Unlock()
		return Result{Phase: "fetching"}, nil
	}
	sessionID := p.SessionID
	hooks.Unlock()
	if sessionID == "" {
		return Result{Phase: "waiting"}, nil
	}
	info, err := client.GetSessionInfo(sessionID)
	if err != nil {
		return Result{}, &pollError{ErrCheck, err}
	}
	if !info.MediaItemsSet {
		return Result{Phase: "waiting"}, nil
	}
	hooks.Lock()
	if p.Done {
		defer hooks.Unlock()
		return Result{Done: true, Count: len(p.Items), Phase: "done"}, nil
	}
	if p.SessionID != sessionID {
		defer hooks.Unlock()
		return Result{Phase: "waiting"}, nil
	}
	if p.Fetching {
		defer hooks.Unlock()
		return Result{Phase: "fetching"}, nil
	}
	p.Fetching = true
	appendMode := p.Append
	hooks.Unlock()

	items, err := client.GetAllMediaItemsForSessionID(sessionID)
	if err == nil && hooks.BeforeApply != nil {
		err = hooks.BeforeApply(items)
	}

	hooks.Lock()
	defer hooks.Unlock()
	if p.SessionID != sessionID {
		return Result{Phase: "waiting"}, nil
	}
	p.Fetching = false
	if err != nil {
		return Result{}, &pollError{ErrFetch, err}
	}
	if appendMode && hooks.Merge != nil {
		p.Items = hooks.Merge(p.Items, items)
	} else {
		p.Items = items
	}
	if hooks.UpdateExpiry {
		p.SessionExpires = info.ExpireTime
	}
	p.Done = true
	p.Version++
	if hooks.OnApplied != nil {
		hooks.OnApplied(items)
	}
	return Result{Done: true, Count: len(p.Items), Phase: "done", Landed: true}, nil
}

// Selection is the pick as a named saved selection.
func (p *Pick) Selection(name, kind string, now time.Time) savedselections.Selection {
	return savedselections.Selection{
		ID:             savedselections.NewID(),
		Name:           name,
		Kind:           kind,
		SavedAt:        now,
		SessionID:      p.SessionID,
		SessionExpires: p.SessionExpires,
		Items:          p.Items,
	}
}

// ErrUnusable is a saved selection with no items to load.
var ErrUnusable = errors.New("this saved selection can no longer be used — pick the photos again")

// ResolveSaved turns a saved selection into loadable items: a live
// session re-lists fresh (merged into the stored items, so earlier
// batches picked through other sessions are kept) and the stored
// copy is refreshed; an expired or unreachable session falls back
// to the stored items with a stale reason. requireFresh treats an
// empty re-list as unreachable (album diff); otherwise an empty
// re-list still refreshes from the stored set (sort/labelling).
// onUpdateErr, when set, hears a failed stored-copy refresh (the
// load proceeds either way).
func ResolveSaved(store *savedselections.Store, sel savedselections.Selection,
	fetch func(sessionID string) ([]*photos.MediaItem, error),
	requireFresh bool, onUpdateErr func(error)) (items []*photos.MediaItem, stale string, err error) {
	items = sel.Items
	switch {
	case sel.SessionExpires.IsZero() && sel.SessionID == "":
		// No session to re-list; the stored items are the pick.
	case !sel.SessionExpires.IsZero() && time.Now().After(sel.SessionExpires):
		stale = "expired"
	case sel.SessionID != "":
		fresh, fetchErr := fetch(sel.SessionID)
		if fetchErr != nil || (requireFresh && len(fresh) == 0) {
			stale = "unreachable"
		} else {
			items = savedselections.RefreshItems(sel.Items, fresh)
			if writeErr := store.UpdateItems(sel.ID, items); writeErr != nil &&
				!errors.Is(writeErr, savedselections.ErrNotFound) && onUpdateErr != nil {
				onUpdateErr(writeErr)
			}
		}
	}
	if len(items) == 0 {
		return nil, "", ErrUnusable
	}
	return items, stale, nil
}

// ApplySaved lands resolved saved items as the pick. Call under the
// owner's lock.
func (p *Pick) ApplySaved(sel savedselections.Selection, items []*photos.MediaItem, stale string, appendMode bool) {
	p.SessionID = sel.SessionID
	p.PickerURI = ""
	p.SessionExpires = sel.SessionExpires
	p.Items = items
	p.Fetching = false
	p.Done = true
	p.Append = appendMode
	p.Stale = stale
	p.Name = sel.Name
	p.Version++
}
