package managealbums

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
		ProductURL:      fmt.Sprintf("https://photos.google.com/album/created-%d", len(c.created)+1),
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
	store := albumcache.NewStore(client, filepath.Join(dir, "albums.json"))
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

func doJSONBody(t *testing.T, s *Server, path, body string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s status = %d, body %s", path, rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("POST %s: bad JSON %v", path, err)
	}
	return out
}

func stateOf(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	state, ok := body["state"].(map[string]any)
	if !ok {
		t.Fatalf("no state in %v", body)
	}
	return state
}

// Slot computation: exact titles only, duplicates shown, counts,
// hidden and productUrl carried through (the page's Open in
// Google Photos link), old Test names ignored.
func TestComputeSlots(t *testing.T) {
	entries := []albumcache.Album{
		{ID: "a", Title: "NewScriptAlbum1", MediaItemsCount: "0", Hidden: true, ProductURL: "https://photos.google.com/album/stock-1"},
		{ID: "b", Title: "NewScriptAlbum3", MediaItemsCount: "12"},
		{ID: "c", Title: "NewScriptAlbum3", MediaItemsCount: "0", Hidden: true},
		{ID: "d", Title: "NewScriptAlbumTest4", MediaItemsCount: "0", Hidden: true},
		{ID: "e", Title: "Japan 2027", MediaItemsCount: "300"},
		{ID: "f", Title: "NewScriptAlbum6", MediaItemsCount: "0", Hidden: true},
		{ID: "i", Title: "NewScriptAlbum7", MediaItemsCount: "0", Hidden: true},
		{ID: "g", Title: "NewScriptAlbum0", MediaItemsCount: "0"},
		{ID: "h", Title: "NewScriptAlbum11", MediaItemsCount: "0"},
	}
	slots := computeSlots(entries)
	if len(slots) != StockSize {
		t.Fatalf("slots = %d, want %d", len(slots), StockSize)
	}
	if !slots[0].Present || len(slots[0].Albums) != 1 || !slots[0].Albums[0].Hidden ||
		slots[0].Albums[0].ProductURL != "https://photos.google.com/album/stock-1" {
		t.Errorf("slot 1 = %+v, want present, hidden, productUrl carried through", slots[0])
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
	if !slots[5].Present || slots[5].Title != "NewScriptAlbum6" {
		t.Errorf("slot 6 = %+v, want present (7 and up are not stock)", slots[5])
	}
	if ready := readyCount(slots); ready != 3 {
		t.Errorf("ready = %d, want 3", ready)
	}
	missing := missingTitles(slots)
	want := []string{"NewScriptAlbum2", "NewScriptAlbum4", "NewScriptAlbum5"}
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
	if state["ready"].(float64) != 2 || len(state["missing"].([]any)) != 4 {
		t.Fatalf("initial state ready %v missing %v, want 2 and 4", state["ready"], state["missing"])
	}

	body = doJSON(t, s, http.MethodPost, "/api/create-missing")
	if !body["ok"].(bool) {
		t.Fatalf("create missing not ok: %v", body)
	}
	if len(body["created"].([]any)) != 4 || len(body["failed"].([]any)) != 0 {
		t.Fatalf("created %v failed %v, want 4 and 0", body["created"], body["failed"])
	}
	state = stateOf(t, body)
	if state["ready"].(float64) != 6 || len(state["missing"].([]any)) != 0 {
		t.Fatalf("state after create ready %v missing %v, want 6 and 0", state["ready"], state["missing"])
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
	if err != nil || !exists || len(cache.Albums) != 7 {
		t.Fatalf("cache after create: %d albums, exists %v, err %v", len(cache.Albums), exists, err)
	}

	// A second run with full stock creates nothing.
	body = doJSON(t, s, http.MethodPost, "/api/create-missing")
	if len(body["created"].([]any)) != 0 || len(client.created) != 4 {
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
	if len(body["created"].([]any)) != 4 || len(body["failed"].([]any)) != 1 {
		t.Fatalf("created %v failed %v, want 4 and 1", body["created"], body["failed"])
	}
	failed := body["failed"].([]any)[0].(map[string]any)
	if failed["title"] != "NewScriptAlbum3" || failed["error"] != "quota" {
		t.Errorf("failed = %v, want NewScriptAlbum3 with its error", failed)
	}
	state := stateOf(t, body)
	if state["ready"].(float64) != 5 || len(state["missing"].([]any)) != 1 {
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

// Named creation: empty/whitespace refused with no API call; a
// non-stock name is created, refreshed into the cache, and stays
// visible (not auto-hidden), with its productUrl for the
// success link.
func TestCreateNamed(t *testing.T) {
	client := &stubClient{albums: []*photos.Album{
		{ID: "trip", Title: "Japan 2027", MediaItemsCount: "300"},
	}}
	s := newTestServer(t, client)
	for _, body := range []string{`{"title":""}`, `{"title":"   "}`} {
		out := doJSONBody(t, s, "/api/create", body)
		if out["ok"].(bool) {
			t.Fatalf("empty name should refuse: %v", out)
		}
	}
	if len(client.created) != 0 {
		t.Fatalf("empty name made API calls: %v", client.created)
	}
	out := doJSONBody(t, s, "/api/create", `{"title":"  Whistler 2027  "}`)
	if !out["ok"].(bool) {
		t.Fatalf("named create not ok: %v", out)
	}
	created := out["created"].(map[string]any)
	if created["title"] != "Whistler 2027" || created["productUrl"] == "" {
		t.Errorf("created = %v, want trimmed title with productUrl", created)
	}
	found := false
	for _, entry := range s.store.Albums() {
		if entry.Title == "Whistler 2027" {
			found = true
			if entry.Hidden {
				t.Errorf("named album auto-hidden; it is for immediate use")
			}
		}
	}
	if !found {
		t.Errorf("named album not in refreshed cache: %+v", s.store.Albums())
	}
}

// A named album with a stock title is stock creation: it fills
// the slot and auto-hides like create-missing.
func TestCreateNamedStockTitleAutoHides(t *testing.T) {
	client := &stubClient{}
	s := newTestServer(t, client)
	out := doJSONBody(t, s, "/api/create", `{"title":"NewScriptAlbum3"}`)
	if !out["ok"].(bool) {
		t.Fatalf("stock named create not ok: %v", out)
	}
	state := stateOf(t, out)
	if state["ready"].(float64) != 1 {
		t.Errorf("ready = %v, want 1 after stock creation", state["ready"])
	}
	for _, entry := range s.store.Albums() {
		if entry.Title == "NewScriptAlbum3" && !entry.Hidden {
			t.Errorf("stock album not auto-hidden")
		}
	}
}

// Duplicate titles need confirmation: unconfirmed creates
// nothing and flags duplicate; confirmed creates the second.
func TestCreateNamedDuplicateNeedsConfirm(t *testing.T) {
	client := &stubClient{albums: []*photos.Album{
		{ID: "trip", Title: "Japan 2027", MediaItemsCount: "300"},
	}}
	s := newTestServer(t, client)
	out := doJSONBody(t, s, "/api/create", `{"title":"Japan 2027"}`)
	if out["ok"].(bool) || out["duplicate"] != true {
		t.Fatalf("duplicate unconfirmed = %v, want ok=false duplicate=true", out)
	}
	if len(client.created) != 0 {
		t.Fatalf("duplicate created without confirmation: %v", client.created)
	}
	out = doJSONBody(t, s, "/api/create", `{"title":"Japan 2027","confirmDuplicate":true}`)
	if !out["ok"].(bool) || len(client.created) != 1 {
		t.Fatalf("confirmed duplicate = %v created %v, want created", out, client.created)
	}
}

// A failed named create reports the error and creates nothing.
func TestCreateNamedFailure(t *testing.T) {
	client := &stubClient{createErr: map[string]error{"Nope": errors.New("quota")}}
	s := newTestServer(t, client)
	out := doJSONBody(t, s, "/api/create", `{"title":"Nope"}`)
	if out["ok"].(bool) || !strings.Contains(out["error"].(string), "quota") {
		t.Fatalf("failed create = %v, want error with quota", out)
	}
}

// The all-albums list carries every cached album in cache order
// with counts, hidden, and productUrl for the row links.
func TestStateAllAlbums(t *testing.T) {
	client := &stubClient{albums: []*photos.Album{
		{ID: "b", Title: "Beta", MediaItemsCount: "2", ProductURL: "https://photos.google.com/album/beta"},
		{ID: "a", Title: "Alpha", MediaItemsCount: "0"},
		{ID: "s1", Title: "NewScriptAlbum1", MediaItemsCount: "0"},
	}}
	s := newTestServer(t, client)
	// Hide one through the store so the badge state travels.
	doJSON(t, s, http.MethodGet, "/api/state")
	if _, err := s.store.MarkHidden([]string{"s1"}); err != nil {
		t.Fatal(err)
	}
	state := stateOf(t, doJSON(t, s, http.MethodGet, "/api/state"))
	albums := state["albums"].([]any)
	if len(albums) != 3 {
		t.Fatalf("albums = %v, want 3", albums)
	}
	titles := []string{}
	for _, raw := range albums {
		titles = append(titles, raw.(map[string]any)["title"].(string))
	}
	if strings.Join(titles, ",") != "Beta,Alpha,NewScriptAlbum1" {
		t.Errorf("album order = %v, want cache order preserved", titles)
	}
	first := albums[0].(map[string]any)
	if first["mediaItemsCount"] != "2" || first["productUrl"] != "https://photos.google.com/album/beta" {
		t.Errorf("first album = %v, want count + productUrl", first)
	}
	if albums[2].(map[string]any)["hidden"] != true {
		t.Errorf("stock album = %v, want hidden true", albums[2])
	}
}

// Hide/Unhide toggle: flips the shared cache's ID+title hidden
// state (the same store labelling reads), reflected in the
// returned state's all-albums list and stock slots. Hiding an
// unknown album errors; unhiding one is a no-op.
func TestAlbumHiddenToggle(t *testing.T) {
	client := &stubClient{albums: []*photos.Album{
		{ID: "trip", Title: "Japan 2027", MediaItemsCount: "300"},
		{ID: "s1", Title: "NewScriptAlbum1", MediaItemsCount: "0"},
	}}
	s := newTestServer(t, client)
	hiddenOf := func(state map[string]any, id string) bool {
		for _, raw := range state["albums"].([]any) {
			album := raw.(map[string]any)
			if album["id"] == id {
				return album["hidden"] == true
			}
		}
		t.Fatalf("album %s not in state %v", id, state["albums"])
		return false
	}
	slotHidden := func(state map[string]any) bool {
		slots := state["slots"].([]any)
		albums := slots[0].(map[string]any)["albums"].([]any)
		return albums[0].(map[string]any)["hidden"] == true
	}

	body := doJSONBody(t, s, "/api/albums/trip/hidden", `{"hidden":true}`)
	if body["ok"] != true || !hiddenOf(stateOf(t, body), "trip") {
		t.Errorf("hide trip = %v, want ok + hidden in state", body)
	}
	// The store itself carries it — labelling reads this list.
	for _, entry := range s.store.Albums() {
		if entry.ID == "trip" && !entry.Hidden {
			t.Errorf("store entry = %+v, want hidden", entry)
		}
	}
	body = doJSONBody(t, s, "/api/albums/trip/hidden", `{"hidden":false}`)
	if body["ok"] != true || hiddenOf(stateOf(t, body), "trip") {
		t.Errorf("unhide trip = %v, want ok + shown in state", body)
	}
	// Stock slot badge follows the same toggle.
	body = doJSONBody(t, s, "/api/albums/s1/hidden", `{"hidden":true}`)
	if body["ok"] != true || !slotHidden(stateOf(t, body)) || !hiddenOf(stateOf(t, body), "s1") {
		t.Errorf("hide stock = %v, want hidden in slot and list", body)
	}
	// Unknown album: hide errors, unhide is a no-op (labelling
	// semantics via albumcache.SetHidden).
	body = doJSONBody(t, s, "/api/albums/nope/hidden", `{"hidden":true}`)
	if body["ok"] != false {
		t.Errorf("hide unknown = %v, want ok false", body)
	}
	body = doJSONBody(t, s, "/api/albums/nope/hidden", `{"hidden":false}`)
	if body["ok"] != true {
		t.Errorf("unhide unknown = %v, want ok true no-op", body)
	}
}

// The page and assets serve with relative paths, and the
// standalone rail links back to the app steps with this tool
// current.
func TestPageAndStandaloneRail(t *testing.T) {
	s := newTestServer(t, &stubClient{})
	for path, want := range map[string]string{
		"/":                "Manage Albums",
		"/app.js":          "Open in Google Photos ↗",
		"/style.css":       ".slot-list",
		"/shared.css":      ".saved-row",
		"/theme.js":        "data-theme-toggle",
		"/album-filter.js": "PhotosyncAlbumFilter",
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
		`src="app.js"`, `href="shared.css"`, `href="style.css"`, `src="theme.js"`,
		`src="album-filter.js"`, `data-album-filter`,
		"/label",
		`<span class="rail-diff current" aria-current="page">Manage Albums</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

// Standalone, the shared quota header still renders: its state
// endpoint answers here and its link opens the app's quota page.
func TestQuotaHeaderStandalone(t *testing.T) {
	s := newTestServer(t, &stubClient{})
	get := func(path string) (int, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code, rec.Body.String()
	}
	// The header link is rendered by quotas-header.js from the
	// state quotasUrl (same-tab); the rail carries no quotas
	// item.
	if code, body := get("/"); code != http.StatusOK ||
		!strings.Contains(body, `<div data-quota-header></div>`) ||
		!strings.Contains(body, `src="quotas-header.js"`) ||
		strings.Contains(body, "rail-quotas") {
		t.Errorf("standalone page = %d, want quota header, no rail quotas item", code)
	}
	if code, body := get("/quotas-header.js"); code != http.StatusOK || !strings.Contains(body, "data-quota-header") {
		t.Errorf("GET /quotas-header.js = %d, want the shared component", code)
	}
	code, body := get("/api/quotas/state")
	if code != http.StatusOK || !strings.Contains(body, `"quotasUrl":"/quotas"`) {
		t.Errorf("GET /api/quotas/state = %d %s, want app quotasUrl", code, body)
	}
}
