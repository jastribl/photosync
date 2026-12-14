package savedselections

import (
	"errors"
	"fmt"
	"log"
	"os"
	"sync"

	"github.com/jastribl/photosync/photos"
)

// ErrCorrupt means the saved-selections file exists but could not be
// read. Writes refuse with it, so a possibly recoverable file is
// never silently overwritten.
var ErrCorrupt = errors.New("the saved selections file is corrupt — fix or delete it before saving, so nothing is overwritten")

// ErrNotFound means no selection has the requested ID.
var ErrNotFound = errors.New("no saved selection with that id")

// Store is the in-process home of the saved-selections list: loaded
// from disk on first use, kept in memory, written back atomically on
// every change. One Store per process is shared by every page that
// lists selections (labelling, sort, album diff when mounted in the
// app), so a save/rename/delete on one page is visible on the others
// immediately. Standalone tools hold their own Store over the same
// file — across processes the usual load-once caveat remains (a save
// in one process may not show in another until it reloads/restarts,
// and the last writer wins on the file).
//
// All methods are safe for concurrent use; callers may hold their
// own locks while calling (the store never calls back out).
type Store struct {
	mu      sync.Mutex
	path    string
	loaded  bool
	corrupt bool
	list    []Selection
}

func NewStore(path string) *Store {
	return &Store{path: path}
}

// Path is the cache file the store reads and writes.
func (s *Store) Path() string { return s.path }

// ensureLoadedLocked loads the list from disk the first time it is
// needed. A missing file just means no saved selections yet. A file
// that exists but cannot be read is different: the list starts
// empty, but the corruption is remembered, so writes refuse until
// it is fixed or removed.
func (s *Store) ensureLoadedLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	list, err := Read(s.path)
	if err == nil {
		s.list = list
		return
	}
	if !os.IsNotExist(err) {
		s.corrupt = true
		log.Printf("saved Picker selections file %s is unreadable (%v); refusing to overwrite it", s.path, err)
	}
	s.list = []Selection{}
}

// Reset drops the in-memory list; the next access reloads from disk.
// The app calls it on a folder switch, as the labelling state always
// did, so changes made by another process are picked up then.
func (s *Store) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = nil
	s.loaded = false
	s.corrupt = false
}

// Corrupt reports whether the file could not be read.
func (s *Store) Corrupt() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoadedLocked()
	return s.corrupt
}

// Metas is the display list, newest first, plus the corrupt flag.
func (s *Store) Metas() ([]Meta, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoadedLocked()
	return Metas(s.list), s.corrupt
}

// Get returns the selection with id, if it exists.
func (s *Store) Get(id string) (Selection, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoadedLocked()
	for _, sel := range s.list {
		if sel.ID == id {
			return sel, true
		}
	}
	return Selection{}, false
}

// Save applies a save (see PrepareSave for the duplicate decision)
// and writes the list. On a duplicate with no decision it returns
// the existing selection and changes nothing.
func (s *Store) Save(sel Selection, decision string) (saved Selection, duplicate *Selection, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoadedLocked()
	if s.corrupt {
		return Selection{}, nil, ErrCorrupt
	}
	next, saved, duplicate := PrepareSave(s.list, sel, decision)
	if duplicate != nil {
		return saved, duplicate, nil
	}
	if err := Write(s.path, next); err != nil {
		return Selection{}, nil, err
	}
	s.list = next
	return saved, nil, nil
}

// Delete removes the selection with id.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoadedLocked()
	if s.corrupt {
		return ErrCorrupt
	}
	next := make([]Selection, 0, len(s.list))
	found := false
	for _, sel := range s.list {
		if sel.ID == id {
			found = true
			continue
		}
		next = append(next, sel)
	}
	if !found {
		return ErrNotFound
	}
	if err := Write(s.path, next); err != nil {
		return err
	}
	s.list = next
	return nil
}

// Rename changes only the selection's name.
func (s *Store) Rename(id, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoadedLocked()
	if s.corrupt {
		return ErrCorrupt
	}
	next := append([]Selection{}, s.list...)
	found := false
	for i := range next {
		if next[i].ID == id {
			next[i].Name = name
			found = true
			break
		}
	}
	if !found {
		return ErrNotFound
	}
	if err := Write(s.path, next); err != nil {
		return err
	}
	s.list = next
	return nil
}

// UpdateItems replaces a selection's stored items (a load refreshed
// them from the live session, keeping the stored copy whole). It is
// best-effort for callers: the load proceeds even if this fails.
func (s *Store) UpdateItems(id string, items []*photos.MediaItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoadedLocked()
	if s.corrupt {
		return ErrCorrupt
	}
	next := append([]Selection{}, s.list...)
	found := false
	for i := range next {
		if next[i].ID == id {
			next[i].Items = items
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if err := Write(s.path, next); err != nil {
		return err
	}
	s.list = next
	return nil
}
