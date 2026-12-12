package createalbumui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jastribl/photosync/albumcache"
	"github.com/jastribl/photosync/photos"
)

// stubClient is the Photos client for create-album tests: a fixed
// album list that created albums join (like the real API), with
// per-title create failures and a list failure switch.
type stubClient struct {
	mu        sync.Mutex
	albums    []*photos.Album
	listErr   error
	createErr map[string]error
	created   []string
}

func (c *stubClient) GetAllAlbums() ([]*photos.Album, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.listErr != nil {
		return nil, c.listErr
	}
	albums := make([]*photos.Album, len(c.albums))
	copy(albums, c.albums)
	return albums, nil
}

func (c *stubClient) CreateAlbum(title string) (*photos.Album, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.createErr[title]; err != nil {
		return nil, err
	}
	album := &photos.Album{
		ID:              fmt.Sprintf("created-%d", len(c.created)+1),
		Title:           title,
		MediaItemsCount: "0",
	}
	c.created = append(c.created, title)
	c.albums = append(c.albums, album)
	return album, nil
}

func (c *stubClient) setListErr(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listErr = err
}

func newTestServer(t *testing.T, client *stubClient) *Server {
	t.Helper()
	dir := t.TempDir()
	store := albumcache.NewStore(client, filepath.Join(dir, "albums.json"), filepath.Join(dir, "hidden-albums.json"))
	s := NewServer(client, store)
	s.SetPreferencesPath(filepath.Join(dir, "preferences.json"))
	return s
}

func doJSON(t *testing.T, s *Server, method, path string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s status = %d, body %s", method, path, rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s %s: bad JSON %v", method, path, err)
	}
	return body
}

func stateOf(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	state, ok := body["state"].(map[string]any)
	if !ok {
		t.Fatalf("no state in %v", body)
	}
	return state
}

// Slot computation: exact titles only, duplicates shown, counts
// and hidden carried through, old Test names ignored.
func TestComputeSlots(t *testing.T) {
	entries := []albumcache.Album{
		{ID: "a", Title: "NewScriptAlbum1", MediaItemsCount: "0", Hidden: true},
		{ID: "b", Title: "NewScriptAlbum3", MediaItemsCount: "12"},
		{ID: "c", Title: "NewScriptAlbum3", MediaItemsCount: "0", Hidden: true},
		{ID: "d", Title: "NewScriptAlbumTest4", MediaItemsCount: "0", Hidden: true},
		{ID: "e", Title: "Japan 2027", MediaItemsCount: "300"},
		{ID: "f", Title: "NewScriptAlbum10", MediaItemsCount: "0", Hidden: true},
		{ID: "g", Title: "NewScriptAlbum0", MediaItemsCount: "0"},
		{ID: "h", Title: "NewScriptAlbum11", MediaItemsCount: "0"},
	}
	slots := computeSlots(entries)
	if len(slots) != StockSize {
		t.Fatalf("slots = %d, want %d", len(slots), StockSize)
	}
	if !slots[0].Present || len(slots[0].Albums) != 1 || !slots[0].Albums[0].Hidden {
		t.Errorf("slot 1 = %+v, want present and hidden", slots[0])
	}
	if slots[1].Present {
		t.Errorf("slot 2 = %+v, want missing", slots[1])
	}
	if !slots[2].Present || len(slots[2].Albums) != 2 ||
		slots[2].Albums[0].MediaItemsCount != "12" || slots[2].Albums[1].ID != "c" {
		t.Errorf("slot 3 = %+v, want both duplicates in cache order with counts", slots[2])
	}
	if slots[3].Present {
		t.Errorf("slot 4 = %+v, want missing (the Test name is not stock)", slots[3])
	}
	if !slots[9].Present || slots[9].Title != "NewScriptAlbum10" {
		t.Errorf("slot 10 = %+v, want present", slots[9])
	}
	if ready := readyCount(slots); ready != 3 {
		t.Errorf("ready = %d, want 3", ready)
	}
	missing := missingTitles(slots)
	want := []string{"NewScriptAlbum2", "NewScriptAlbum4", "NewScriptAlbum5", "NewScriptAlbum6",
		"NewScriptAlbum7", "NewScriptAlbum8", "NewScriptAlbum9"}
	if strings.Join(missing, ",") != strings.Join(want, ",") {
		t.Errorf("missing = %v, want %v", missing, want)
	}
}

// Creating makes exactly the missing slots, refreshes the cache,
// and auto-hides only the albums it just created.
func TestCreateMissing(t *testing.T) {
	client := &stubClient{albums: []*photos.Album{
		{ID: "trip", Title: "Japan 2027", MediaItemsCount: "300"},
		{ID: "stock-2", Title: "NewScriptAlbum2", MediaItemsCount: "0"},
		{ID: "stock-5", Title: "NewScriptAlbum5", MediaItemsCount: "3"},
	}}
	s := newTestServer(t, client)

	body := doJSON(t, s, http.MethodGet, "/api/state")
	state := stateOf(t, body)
	if state["ready"].(float64) != 2 || len(state["missing"].([]any)) != 8 {
		t.Fatalf("initial state ready %v missing %v, want 2 and 8", state["ready"], state["missing"])
	}

	body = doJSON(t, s, http.MethodPost, "/api/create-missing")
	if !body["ok"].(bool) {
		t.Fatalf("create missing not ok: %v", body)
	}
	if len(body["created"].([]any)) != 8 || len(body["failed"].([]any)) != 0 {
		t.Fatalf("created %v failed %v, want 8 and 0", body["created"], body["failed"])
	}
	state = stateOf(t, body)
	if state["ready"].(float64) != 10 || len(state["missing"].([]any)) != 0 {
		t.Fatalf("state after create ready %v missing %v, want 10 and 0", state["ready"], state["missing"])
	}
	for _, title := range client.created {
		if title == "NewScriptAlbum2" || title == "NewScriptAlbum5" {
			t.Errorf("present slot %s was recreated", title)
		}
	}
	// Auto-hide: exactly the created albums. The pre-existing
	// stock albums and the trip album keep their shown state.
	for _, entry := range s.store.Albums() {
		created := strings.HasPrefix(entry.ID, "created-")
		if created && !entry.Hidden {
			t.Errorf("created album %s (%s) should be auto-hidden", entry.Title, entry.ID)
		}
		if !created && entry.Hidden {
			t.Errorf("pre-existing album %s should not have been hidden", entry.Title)
		}
	}
	// Persisted in the cache file.
	cache, exists, err := albumcache.Load(s.store.Path())
	if err != nil || !exists || len(cache.Albums) != 11 {
		t.Fatalf("cache after create: %d albums, exists %v, err %v", len(cache.Albums), exists, err)
	}

	// A second run with full stock creates nothing.
	body = doJSON(t, s, http.MethodPost, "/api/create-missing")
	if len(body["created"].([]any)) != 0 || len(client.created) != 8 {
		t.Errorf("second create run made albums: %v", body["created"])
	}
}

// A partial failure reports created and failed, still refreshes
// and auto-hides what landed, and leaves the failed slot missing.
func TestCreateMissingPartialFailure(t *testing.T) {
	client := &stubClient{
		albums:    []*photos.Album{{ID: "stock-1", Title: "NewScriptAlbum1", MediaItemsCount: "0"}},
		createErr: map[string]error{"NewScriptAlbum3": errors.New("quota")},
	}
	s := newTestServer(t, client)
	body := doJSON(t, s, http.MethodPost, "/api/create-missing")
	if !body["ok"].(bool) {
		t.Fatalf("partial create not ok: %v", body)
	}
	if len(body["created"].([]any)) != 8 || len(body["failed"].([]any)) != 1 {
		t.Fatalf("created %v failed %v, want 8 and 1", body["created"], body["failed"])
	}
	failed := body["failed"].([]any)[0].(map[string]any)
	if failed["title"] != "NewScriptAlbum3" || failed["error"] != "quota" {
		t.Errorf("failed = %v, want NewScriptAlbum3 with its error", failed)
	}
	state := stateOf(t, body)
	if state["ready"].(float64) != 9 || len(state["missing"].([]any)) != 1 {
		t.Fatalf("state after partial ready %v missing %v, want 9 and 1", state["ready"], state["missing"])
	}
	for _, entry := range s.store.Albums() {
		if strings.HasPrefix(entry.ID, "created-") && !entry.Hidden {
			t.Errorf("created album %s should be auto-hidden even on partial failure", entry.Title)
		}
	}
}

// If the pre-create refresh fails, nothing is created: deciding
// what is missing from a stale cache could duplicate a slot.
func TestCreateMissingAbortsWhenRefreshFails(t *testing.T) {
	client := &stubClient{albums: []*photos.Album{{ID: "stock-1", Title: "NewScriptAlbum1"}}}
	s := newTestServer(t, client)
	// Load the cache first, then break the API: state still
	// serves from cache, but creating must refuse.
	doJSON(t, s, http.MethodGet, "/api/state")
	client.setListErr(errors.New("api down"))
	body := doJSON(t, s, http.MethodPost, "/api/create-missing")
	if body["ok"].(bool) {
		t.Fatalf("create with API down should refuse: %v", body)
	}
	if len(client.created) != 0 {
		t.Errorf("created %v despite the failed refresh", client.created)
	}
	if !strings.Contains(body["error"].(string), "nothing was created") {
		t.Errorf("error = %v, want it to say nothing was created", body["error"])
	}
}

// The page and assets serve with relative paths, and the
// standalone rail links back to the app steps with this tool
// current.
func TestPageAndStandaloneRail(t *testing.T) {
	s := newTestServer(t, &stubClient{})
	for path, want := range map[string]string{
		"/":          "Create album tool",
		"/app.js":    "create-missing",
		"/style.css": ".slot-list",
		"/theme.js":  "data-theme-toggle",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("GET %s = %d, want 200 containing %q", path, rec.Code, want)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	body := rec.Body.String()
	for _, want := range []string{
		`src="app.js"`, `href="style.css"`, `src="theme.js"`,
		"http://127.0.0.1:8768/label",
		`<span class="rail-diff current" aria-current="page">Create album tool</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}
