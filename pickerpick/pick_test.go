package pickerpick

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/savedselections"
)

type stubClient struct {
	mu       sync.Mutex
	info     *photos.PickerSession
	infoErr  error
	items    []*photos.MediaItem
	itemsErr error
	fetches  int
}

func (c *stubClient) NewPickerSession() (*photos.PickerSession, error) {
	return &photos.PickerSession{ID: "s1", PickerURI: "https://picker.example/s1"}, nil
}
func (c *stubClient) GetSessionInfo(string) (*photos.PickerSession, error) {
	return c.info, c.infoErr
}
func (c *stubClient) GetAllMediaItemsForSessionID(string) ([]*photos.MediaItem, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fetches++
	return c.items, c.itemsErr
}

func item(name, taken string) *photos.MediaItem {
	it := &photos.MediaItem{Filename: name}
	it.MediaMetadata.CreationTime = taken
	return it
}

func hooks(mu *sync.Mutex) Hooks {
	return Hooks{Lock: mu.Lock, Unlock: mu.Unlock}
}

func TestBeginPhaseClear(t *testing.T) {
	var p Pick
	if p.Phase() != "" || p.InProgress() {
		t.Fatalf("zero pick phase = %q", p.Phase())
	}
	uri := p.Begin(&photos.PickerSession{ID: "s1", PickerURI: "https://picker.example/s1/"}, StartOptions{Clear: true, ClearStale: true})
	if uri != "https://picker.example/s1/autoclose" || p.PickerURI != uri {
		t.Errorf("uri = %q, want autoclose", uri)
	}
	if p.Phase() != "waiting" || !p.InProgress() {
		t.Errorf("phase = %q, want waiting", p.Phase())
	}
	gen, version := p.Generation, p.Version
	p.Clear()
	if p.Phase() != "" || p.SessionID != "" || p.Generation != gen+1 || p.Version != version+1 {
		t.Errorf("after clear = %+v", p)
	}
}

func TestPollLifecycle(t *testing.T) {
	var mu sync.Mutex
	client := &stubClient{info: &photos.PickerSession{ID: "s1"}}
	var p Pick
	p.Begin(&photos.PickerSession{ID: "s1", PickerURI: "u"}, StartOptions{Clear: true})

	res, err := Poll(client, &p, hooks(&mu))
	if err != nil || res.Phase != "waiting" || res.Done {
		t.Fatalf("waiting poll = %+v, %v", res, err)
	}
	client.info.MediaItemsSet = true
	client.items = []*photos.MediaItem{item("a.jpg", "2026-01-01T00:00:00Z")}
	res, err = Poll(client, &p, hooks(&mu))
	if err != nil || !res.Done || !res.Landed || res.Count != 1 || p.Phase() != "done" {
		t.Fatalf("landing poll = %+v, %v, pick %+v", res, err, p)
	}
	res, err = Poll(client, &p, hooks(&mu))
	if err != nil || !res.Done || res.Landed || client.fetches != 1 {
		t.Fatalf("repeat poll = %+v, %v, fetches %d", res, err, client.fetches)
	}
}

func TestPollAppendMergeAndOrphan(t *testing.T) {
	var mu sync.Mutex
	client := &stubClient{
		info:  &photos.PickerSession{ID: "s2", MediaItemsSet: true},
		items: []*photos.MediaItem{item("A.jpg", "t1"), item("b.jpg", "t2")},
	}
	p := Pick{Items: []*photos.MediaItem{item("a.jpg", "t1")}, Done: true}
	p.Begin(&photos.PickerSession{ID: "s2", PickerURI: "u"}, StartOptions{Append: true})
	h := hooks(&mu)
	h.Merge = func(existing, fresh []*photos.MediaItem) []*photos.MediaItem {
		return MergeItems(existing, fresh, false)
	}
	res, err := Poll(client, &p, h)
	if err != nil || res.Count != 2 {
		t.Fatalf("append poll = %+v, %v", res, err)
	}

	// A session replaced mid-fetch orphans the result.
	p2 := Pick{}
	p2.Begin(&photos.PickerSession{ID: "old", PickerURI: "u"}, StartOptions{Clear: true})
	h2 := hooks(&mu)
	h2.BeforeApply = func([]*photos.MediaItem) error {
		mu.Lock()
		p2.Begin(&photos.PickerSession{ID: "new", PickerURI: "u2"}, StartOptions{Clear: true})
		mu.Unlock()
		return nil
	}
	res, err = Poll(client, &p2, h2)
	if err != nil || res.Phase != "waiting" || p2.SessionID != "new" || p2.Done || p2.Fetching {
		t.Fatalf("orphan poll = %+v, %v, pick %+v", res, err, p2)
	}
}

func TestPollErrors(t *testing.T) {
	var mu sync.Mutex
	var p Pick
	p.Begin(&photos.PickerSession{ID: "s1", PickerURI: "u"}, StartOptions{Clear: true})
	client := &stubClient{infoErr: errors.New("boom")}
	if _, err := Poll(client, &p, hooks(&mu)); err == nil {
		t.Fatal("info error swallowed")
	}
	client = &stubClient{
		info:     &photos.PickerSession{ID: "s1", MediaItemsSet: true},
		itemsErr: errors.New("fetch boom"),
	}
	if _, err := Poll(client, &p, hooks(&mu)); err == nil || p.Fetching || p.Done {
		t.Fatalf("fetch error = %v, pick %+v", err, p)
	}
	// BeforeApply error also leaves the pick unlanded.
	client.itemsErr = nil
	client.items = []*photos.MediaItem{item("a.jpg", "t")}
	h := hooks(&mu)
	h.BeforeApply = func([]*photos.MediaItem) error { return errors.New("nope") }
	if _, err := Poll(client, &p, h); err == nil || p.Done || len(p.Items) != 0 {
		t.Fatalf("before-apply error = %v, pick %+v", err, p)
	}
}

func TestMergeItemsOrder(t *testing.T) {
	existing := []*photos.MediaItem{item("a.jpg", "t1"), item("b.jpg", "t2")}
	fresh := []*photos.MediaItem{item("B.jpg", "t2"), item("c.jpg", "t3")}
	got := MergeItems(existing, fresh, false)
	if len(got) != 3 || got[0].Filename != "a.jpg" || got[1].Filename != "b.jpg" || got[2].Filename != "c.jpg" {
		t.Errorf("existing-first merge = %v", got)
	}
	got = MergeItems(existing, fresh, true)
	if len(got) != 3 || got[0].Filename != "B.jpg" || got[1].Filename != "c.jpg" || got[2].Filename != "a.jpg" {
		t.Errorf("fresh-first merge = %v", got)
	}
}

func TestResolveSaved(t *testing.T) {
	store := savedselections.NewStore(filepath.Join(t.TempDir(), "saved.json"))
	stored := []*photos.MediaItem{item("a.jpg", "t1")}
	sel := savedselections.Selection{ID: "1", Name: "Trip", Kind: savedselections.KindAlbum,
		SessionID: "s1", Items: stored}
	if _, _, err := store.Save(sel, ""); err != nil {
		t.Fatal(err)
	}
	fetch := func(string) ([]*photos.MediaItem, error) {
		return []*photos.MediaItem{item("a.jpg", "t1"), item("b.jpg", "t2")}, nil
	}
	items, stale, err := ResolveSaved(store, sel, fetch, false, nil)
	if err != nil || stale != "" || len(items) != 2 {
		t.Fatalf("live resolve = %d items, stale %q, %v", len(items), stale, err)
	}
	if got, _ := store.Get("1"); len(got.Items) != 2 {
		t.Errorf("stored copy not refreshed: %d items", len(got.Items))
	}

	expired := sel
	expired.SessionExpires = time.Now().Add(-time.Hour)
	items, stale, err = ResolveSaved(store, expired, fetch, false, nil)
	if err != nil || stale != "expired" || len(items) != 1 {
		t.Fatalf("expired resolve = %d, %q, %v", len(items), stale, err)
	}

	broken := func(string) ([]*photos.MediaItem, error) { return nil, errors.New("gone") }
	items, stale, err = ResolveSaved(store, sel, broken, false, nil)
	if err != nil || stale != "unreachable" || len(items) != 1 {
		t.Fatalf("unreachable resolve = %d, %q, %v", len(items), stale, err)
	}

	emptyFresh := func(string) ([]*photos.MediaItem, error) { return nil, nil }
	if _, stale, _ = ResolveSaved(store, sel, emptyFresh, true, nil); stale != "unreachable" {
		t.Errorf("requireFresh empty stale = %q, want unreachable", stale)
	}
	if _, stale, _ = ResolveSaved(store, sel, emptyFresh, false, nil); stale != "" {
		t.Errorf("empty fresh stale = %q, want fresh", stale)
	}

	none := savedselections.Selection{ID: "2", SessionExpires: time.Now().Add(-time.Hour)}
	if _, _, err := ResolveSaved(store, none, fetch, false, nil); !errors.Is(err, ErrUnusable) {
		t.Errorf("empty selection err = %v, want ErrUnusable", err)
	}
}

func TestApplySavedAndSelection(t *testing.T) {
	var p Pick
	sel := savedselections.Selection{ID: "1", Name: "Trip", SessionID: "s1"}
	p.ApplySaved(sel, []*photos.MediaItem{item("a.jpg", "t")}, "expired", true)
	if !p.Done || p.Name != "Trip" || p.Stale != "expired" || !p.Append || p.Phase() != "done" {
		t.Errorf("applied pick = %+v", p)
	}
	out := p.Selection("New name", savedselections.KindAlbum, time.Now())
	if out.Name != "New name" || out.SessionID != "s1" || len(out.Items) != 1 || out.ID == "" {
		t.Errorf("selection = %+v", out)
	}
}
