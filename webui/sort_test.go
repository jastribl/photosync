package webui

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jastribl/photosync/albumcache"
	"github.com/jastribl/photosync/albumdiff"
	"github.com/jastribl/photosync/managealbums"
	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/preferences"
	"github.com/jastribl/photosync/savedselections"
	"github.com/jastribl/photosync/suggest"
	"github.com/jastribl/photosync/testutil"
)

// newPhotosyncTestServer is the end-to-end app in test form: sort +
// naming + labelling, stub Photos client, temp cache files. An
// empty root means "started with no folder argument".
func newPhotosyncTestServer(t *testing.T, root string) (*Server, *stubPhotosClient) {
	t.Helper()
	s := newTestServer(t, root, suggest.NewStubClient())
	stub := &stubPhotosClient{
		albums:         []*photos.Album{{ID: "album-1", Title: "Trip A"}},
		missingAnchors: map[string]bool{},
	}
	s.photos = stub
	dir := t.TempDir()
	s.label = newLabelState(
		savedselections.NewStore(filepath.Join(dir, "saved-picker-sessions.json")),
		albumcache.NewStore(stub, filepath.Join(dir, "albums.json")),
		filepath.Join(dir, "photos-usage.json"),
	)
	s.prefsPath = filepath.Join(dir, "preferences.json")
	s.mountTools(albumdiff.NewServer(nil), managealbums.NewServer(stub, s.label.store))
	s.sort = newSortState()
	return s, stub
}

func getPage(t *testing.T, s *Server, path string) (int, string, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	resp := rec.Result()
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header.Get("Location"), string(body)
}

func sortRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	// One loose dated photo, one loose undated file, junk that must
	// not count, and an already-sorted date folder.
	testutil.WritePhoto(t, root, "dated.jpg", 37.7749, -122.4194,
		time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC))
	for _, name := range []string{"undated.jpg", ".DS_Store", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	sorted := filepath.Join(root, "2026-11-19")
	if err := os.Mkdir(sorted, 0755); err != nil {
		t.Fatal(err)
	}
	testutil.WritePhoto(t, sorted, "old.jpg", 37.7749, -122.4194,
		time.Date(2026, 11, 19, 15, 0, 0, 0, time.UTC))
	return root
}

func TestLandingRoutesByUnsorted(t *testing.T) {
	// Unsorted pictures: landing goes to the sort step.
	s, _ := newPhotosyncTestServer(t, sortRoot(t))
	status, location, _ := getPage(t, s, "/")
	if status != http.StatusSeeOther || location != "/sort" {
		t.Errorf("landing with unsorted = %d %q, want 303 /sort", status, location)
	}

	// Nothing unsorted: straight to naming.
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "2026-11-19"), 0755); err != nil {
		t.Fatal(err)
	}
	s2, _ := newPhotosyncTestServer(t, root)
	status, location, _ = getPage(t, s2, "/")
	if status != http.StatusSeeOther || location != "/name" {
		t.Errorf("landing all sorted = %d %q, want 303 /name", status, location)
	}

	// No folder yet: the choice screen.
	s3, _ := newPhotosyncTestServer(t, "")
	status, _, body := getPage(t, s3, "/")
	if status != http.StatusOK || !strings.Contains(body, "Choose folder") {
		t.Errorf("landing no folder = %d, want 200 choice screen", status)
	}
	// And the steps bounce back to it.
	for _, path := range []string{"/sort", "/name", "/label"} {
		status, location, _ = getPage(t, s3, path)
		if status != http.StatusSeeOther || location != "/" {
			t.Errorf("GET %s with no folder = %d %q, want 303 /", path, status, location)
		}
	}
}

func TestSortStateAndByDates(t *testing.T) {
	root := sortRoot(t)
	s, _ := newPhotosyncTestServer(t, root)

	// The sort tab body carries its own folder controls (the rail
	// keeps Change folder too).
	if status, _, page := getPage(t, s, "/sort"); status != http.StatusOK ||
		!strings.Contains(page, `id="folder-choose-btn"`) ||
		!strings.Contains(page, `id="folder-path-input"`) {
		t.Errorf("sort page = %d, want folder controls in the tab body", status)
	}

	_, body := getJSON(t, s, "/api/sort/state")
	state := body["state"].(map[string]any)
	unsorted := state["unsorted"].([]any)
	if len(unsorted) != 2 {
		t.Fatalf("unsorted = %v, want dated.jpg + undated.jpg (junk ignored)", unsorted)
	}

	_, body = postJSON(t, s, "/api/sort/dates", "{}")
	state = body["state"].(map[string]any)
	if state["moved"].(float64) != 1 || state["left"].(float64) != 1 {
		t.Fatalf("moved/left = %v/%v, want 1/1; state %v", state["moved"], state["left"], state)
	}
	if _, err := os.Stat(filepath.Join(root, "2026-11-20", "dated.jpg")); err != nil {
		t.Errorf("dated.jpg should be in its date folder: %v", err)
	}
	left := state["unsorted"].([]any)
	if len(left) != 1 || left[0] != "undated.jpg" {
		t.Errorf("left unsorted = %v, want [undated.jpg]", left)
	}
	last := state["last"].([]any)
	foundReason := false
	for _, r := range last {
		if r.(map[string]any)["name"] == "undated.jpg" &&
			r.(map[string]any)["reason"] == "no readable date" {
			foundReason = true
		}
	}
	if !foundReason {
		t.Errorf("last results should give undated.jpg its reason: %v", last)
	}
	// The new date folder shows up in naming without a restart.
	_, naming := getJSON(t, s, "/api/state")
	names := []string{}
	for _, f := range naming["folders"].([]any) {
		names = append(names, f.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != "2026-11-19,2026-11-20" {
		t.Errorf("naming folders = %v, want both date folders", names)
	}
}

func TestSortWithPicker(t *testing.T) {
	root := sortRoot(t)
	s, stub := newPhotosyncTestServer(t, root)
	stub.sessionItems = []*photos.MediaItem{
		{ID: "1", Filename: "dated.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-20T15:00:00Z"}},
		{ID: "2", Filename: "not-local.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-20T15:00:00Z"}},
	}

	_, body := postJSON(t, s, "/api/sort/picker/start", "{}")
	if !body["ok"].(bool) || !strings.HasSuffix(body["pickerUri"].(string), "/autoclose") {
		t.Fatalf("pick start = %v, want ok + /autoclose uri", body)
	}
	// The state view's fallback link URI carries /autoclose too,
	// exactly once — without it the Picker tab stays open.
	_, body = getJSON(t, s, "/api/sort/state")
	if uri, _ := body["state"].(map[string]any)["pickerUri"].(string); !strings.HasSuffix(uri, "/autoclose") || strings.Count(uri, "/autoclose") != 1 {
		t.Fatalf("state pickerUri = %q, want one /autoclose suffix", uri)
	}
	_, body = getJSON(t, s, "/api/sort/picker/status")
	if !body["done"].(bool) {
		t.Fatalf("pick status = %v, want done", body)
	}
	_, body = getJSON(t, s, "/api/sort/state")
	state := body["state"].(map[string]any)
	if state["moved"].(float64) != 1 || state["left"].(float64) != 1 {
		t.Fatalf("moved/left = %v/%v, want 1/1", state["moved"], state["left"])
	}
	if _, err := os.Stat(filepath.Join(root, "2026-11-20", "dated.jpg")); err != nil {
		t.Errorf("dated.jpg should be sorted by the pick: %v", err)
	}
	// undated.jpg had no match in the pick.
	for _, r := range state["last"].([]any) {
		m := r.(map[string]any)
		if m["name"] == "undated.jpg" && m["reason"] != "no match in the pick" {
			t.Errorf("undated reason = %v, want no match in the pick", m["reason"])
		}
	}
}

func TestSortRefreshAfterManualSort(t *testing.T) {
	root := sortRoot(t)
	s, _ := newPhotosyncTestServer(t, root)
	// He sorts the leftovers by hand, then hits Refresh.
	if err := os.Rename(filepath.Join(root, "undated.jpg"),
		filepath.Join(root, "2026-11-19", "undated.jpg")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "dated.jpg"),
		filepath.Join(root, "2026-11-19", "dated.jpg")); err != nil {
		t.Fatal(err)
	}
	_, body := postJSON(t, s, "/api/sort/refresh", "{}")
	state := body["state"].(map[string]any)
	if len(state["unsorted"].([]any)) != 0 {
		t.Errorf("unsorted after manual sort + refresh = %v, want none", state["unsorted"])
	}
}

func TestRootChoicePastePathAndValidation(t *testing.T) {
	s, _ := newPhotosyncTestServer(t, "")
	root := sortRoot(t)

	// Bad paths are refused with a clear error, root unchanged.
	for _, payload := range []string{
		`{"path":"/definitely/not/here"}`,
		`{"path":"` + filepath.Join(root, "undated.jpg") + `"}`,
		`{"path":"  "}`,
	} {
		_, body := postJSON(t, s, "/api/root", payload)
		if body["ok"].(bool) || body["error"] == "" {
			t.Errorf("POST /api/root %s = %v, want error", payload, body)
		}
	}
	if s.currentRoot() != "" {
		t.Fatalf("root changed on a bad path: %q", s.currentRoot())
	}

	// A good pasted path opens the folder and is remembered.
	_, body := postJSON(t, s, "/api/root", `{"path":"`+root+`"}`)
	if !body["ok"].(bool) || body["root"] != root {
		t.Fatalf("POST /api/root good path = %v", body)
	}
	_, body = getJSON(t, s, "/api/root")
	if body["root"] != root || body["lastFolder"] != root {
		t.Errorf("root state = %v, want root + lastFolder %s", body, root)
	}
	// Landing now routes into the flow (unsorted -> sort).
	status, location, _ := getPage(t, s, "/")
	if status != http.StatusSeeOther || location != "/sort" {
		t.Errorf("landing after choosing = %d %q, want 303 /sort", status, location)
	}
}

func TestRootChooseDialogAndCancel(t *testing.T) {
	s, _ := newPhotosyncTestServer(t, "")
	root := sortRoot(t)

	// Cancel: not an error, still on the choice screen.
	s.chooseFolder = func() (string, error) { return "", errFolderCancelled }
	_, body := postJSON(t, s, "/api/root/choose", "{}")
	if !body["ok"].(bool) || body["cancelled"] != true {
		t.Fatalf("cancel = %v, want ok + cancelled", body)
	}
	if s.currentRoot() != "" {
		t.Fatalf("root changed on cancel: %q", s.currentRoot())
	}

	// Dialog failure surfaces as an error (e.g. non-macOS).
	s.chooseFolder = func() (string, error) { return "", errors.New("the folder dialog is macOS-only") }
	_, body = postJSON(t, s, "/api/root/choose", "{}")
	if body["ok"].(bool) || !strings.Contains(body["error"].(string), "macOS-only") {
		t.Fatalf("dialog error = %v", body)
	}

	// A chosen folder opens (trailing slash from POSIX path of).
	s.chooseFolder = func() (string, error) { return root + "/", nil }
	_, body = postJSON(t, s, "/api/root/choose", "{}")
	if !body["ok"].(bool) || body["root"] != root {
		t.Fatalf("choose = %v, want root %s", body, root)
	}
}

func TestValidateRootPath(t *testing.T) {
	root := t.TempDir()
	got, err := validateRootPath("  " + root + "/  ")
	if err != nil || got != root {
		t.Errorf("validateRootPath(%q) = %q, %v", root, got, err)
	}
	if _, err := validateRootPath(""); err == nil {
		t.Error("empty path should fail")
	}
	if _, err := validateRootPath(filepath.Join(root, "nope")); err == nil {
		t.Error("missing path should fail")
	}
	home, err := os.UserHomeDir()
	if err == nil {
		got, err = validateRootPath("~")
		if err != nil || got != home {
			t.Errorf("validateRootPath(~) = %q, %v; want %q", got, err, home)
		}
	}
}

func TestSetRootResetsPerRootState(t *testing.T) {
	rootA := sortRoot(t)
	s, stub := newPhotosyncTestServer(t, rootA)
	stub.sessionItems = labelItems()
	// Dirty every per-root state: a sort result and a label pick.
	postJSON(t, s, "/api/sort/dates", "{}")
	pickAlbum(t, s, "album-1", 3)

	rootB := t.TempDir()
	if err := os.Mkdir(filepath.Join(rootB, "2026-12-01"), 0755); err != nil {
		t.Fatal(err)
	}
	_, body := postJSON(t, s, "/api/root", `{"path":"`+rootB+`"}`)
	if !body["ok"].(bool) {
		t.Fatalf("switch root = %v", body)
	}

	// Sort state is fresh for the new root.
	_, body = getJSON(t, s, "/api/sort/state")
	state := body["state"].(map[string]any)
	if state["root"] != rootB || state["last"] != nil {
		t.Errorf("sort state after switch = %v, want fresh for %s", state, rootB)
	}
	// Naming sees only the new root's folders.
	_, naming := getJSON(t, s, "/api/state")
	folders := naming["folders"].([]any)
	if len(folders) != 1 || folders[0].(map[string]any)["name"] != "2026-12-01" {
		t.Errorf("naming folders after switch = %v", folders)
	}
	// Labelling: album list reloads and the pick is gone. (Plan
	// checkbox choices are browser session state; the page drops
	// them when the root in the state changes.)
	albums := labelAlbums(t, s)
	if albums[0].(map[string]any)["pickedCount"].(float64) != 0 {
		t.Errorf("label pick leaked across roots: %v", albums[0])
	}
	if state := getLabelState(t, s); state["root"] != rootB {
		t.Errorf("label state root = %v, want %s (the page keys its session state on it)", state["root"], rootB)
	}
	// And the remembered folder is the new one.
	if s.lastFolder() != rootB {
		t.Errorf("lastFolder = %q, want %q", s.lastFolder(), rootB)
	}
}

func TestStepNavOnPages(t *testing.T) {
	// All named and nothing loose, so gating leaves every step open.
	root := gateRoot(t, []string{"2026-11-19 - Souvla"}, nil)
	s, _ := newPhotosyncTestServer(t, root)
	for path, current := range map[string]string{
		"/sort":       "1 · Sort",
		"/name":       "2 · Name folders",
		"/albumdiff/": "3 · Album diff",
		"/label":      "4 · Label albums",
	} {
		status, _, body := getPage(t, s, path)
		if status != http.StatusOK {
			t.Fatalf("GET %s = %d", path, status)
		}
		if !strings.Contains(body, `aria-current="step">`+current) {
			t.Errorf("GET %s: nav does not mark %q current", path, current)
		}
		if !strings.Contains(body, root) || !strings.Contains(body, "Change folder") {
			t.Errorf("GET %s: nav should show the root + change folder", path)
		}
		// The rail sits left of the main content, folder block
		// above the vertical steps.
		rail := strings.Index(body, `class="rail"`)
		folder := strings.Index(body, `class="rail-folder"`)
		steps := strings.Index(body, `class="step-nav"`)
		main := strings.Index(body, `class="app-main"`)
		if rail < 0 || folder < rail || steps < folder || main < steps {
			t.Errorf("GET %s: want rail > folder block > steps, then app-main (rail %d, folder %d, steps %d, main %d)",
				path, rail, folder, steps, main)
		}
	}
	// Sort page offers both methods and the way onward.
	_, _, body := getPage(t, s, "/sort")
	// The two sort buttons render from sort.js (checked in the
	// jsdom harness); the static page carries the way onward.
	for _, want := range []string{"Continue to naming", "/sort.js"} {
		if !strings.Contains(body, want) {
			t.Errorf("sort page missing %q", want)
		}
	}

	// The album diff is step 3 in the same tab; only the
	// Manage Albums is a new-tab side link.
	_, _, body = getPage(t, s, "/label")
	if !strings.Contains(body, `<a class="step" data-step="diff" href="/albumdiff/">3 · Album diff</a>`) {
		t.Error("rail should carry the album diff as step 3, same tab")
	}
	if strings.Contains(body, `href="/albumdiff/" target="_blank"`) {
		t.Error("the album diff should no longer open in a new tab")
	}
	if !strings.Contains(body, `<a class="rail-diff" href="/managealbums/">Manage Albums</a>`) {
		t.Error("rail should link Manage Albums same-tab")
	}
	if strings.Contains(body, "rail-quotas") {
		t.Error("rail should not carry API quotas (header link instead)")
	}

}

// The album diff tool is step 3 in the app, hosted under
// /albumdiff/: page, assets, and API serve under the subpath
// (relative paths inside the tool), the bare path redirects to
// the trailing-slash form, it works before a folder is chosen
// (never gated), and its server-side state survives switching to
// another step and back.
func TestFindmissingMountedInApp(t *testing.T) {
	s, _ := newPhotosyncTestServer(t, "")

	status, location, _ := getPage(t, s, "/albumdiff")
	if status != http.StatusFound || location != "/albumdiff/" {
		t.Errorf("GET /albumdiff = %d -> %q, want redirect to /albumdiff/", status, location)
	}
	status, _, body := getPage(t, s, "/albumdiff/")
	if status != http.StatusOK || !strings.Contains(body, `src="app.js"`) || !strings.Contains(body, `href="style.css"`) {
		t.Errorf("GET /albumdiff/ = %d, want the diff page with relative assets", status)
	}
	for _, path := range []string{"/albumdiff/app.js", "/albumdiff/style.css", "/albumdiff/shared.css", "/albumdiff/saved.js", "/albumdiff/api/state"} {
		if status, _, _ := getPage(t, s, path); status != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, status)
		}
	}
	// The naming API still owns /api/state at the top level.
	if status, _, _ := getPage(t, s, "/api/state"); status != http.StatusOK {
		t.Errorf("GET /api/state = %d, want 200 (naming)", status)
	}
	// The diff page carries the app rail with step 3 current, and
	// the step is not gated even with no folder chosen: on the
	// folder-choice page Name and Label are disabled, Album diff
	// is a live link.
	if !strings.Contains(body, `aria-current="step">3 · Album diff`) {
		t.Error("diff page rail should mark step 3 current")
	}
	_, _, chooseBody := getPage(t, s, "/choose")
	if !strings.Contains(chooseBody, `<a class="step" data-step="diff" href="/albumdiff/">3 · Album diff</a>`) {
		t.Error("album diff step should be enabled with no folder chosen")
	}
	if !strings.Contains(chooseBody, `<span class="step disabled" data-step="label"`) {
		t.Error("label step should stay gated with no folder chosen")
	}
	// The mounted diff shares the app's saved-selections store: a
	// selection saved through the store shows in the diff state
	// immediately, and deleting it through the diff API removes it
	// from the shared list (labelling/sort see the same list).
	if _, _, err := s.label.savedStore.Save(savedselections.Selection{
		ID: "shared-1", Name: "Shared batch", Kind: savedselections.KindRandom,
		Items: labelItems(),
	}, savedselections.DecisionAddNew); err != nil {
		t.Fatal(err)
	}
	_, diffState := getJSON(t, s, "/albumdiff/api/state")
	saved, _ := diffState["saved"].([]any)
	if len(saved) != 1 || saved[0].(map[string]any)["name"] != "Shared batch" {
		t.Errorf("diff saved = %v, want the shared selection visible immediately", diffState["saved"])
	}
	if _, body := postJSON(t, s, "/albumdiff/api/saved/delete", `{"id":"shared-1"}`); !body["ok"].(bool) {
		t.Fatalf("diff delete: %v", body)
	}
	if _, found := s.label.savedStore.Get("shared-1"); found {
		t.Error("selection deleted via diff should be gone from the shared store")
	}
	// The date exclusion is URL state: sent per state request, not
	// stored server-side.
	_, diffState = getJSON(t, s, "/albumdiff/api/state?from=2026-11-01&to=2026-11-30")
	if _, stored := diffState["excludeFrom"]; stored {
		t.Errorf("diff state should not carry a stored exclusion: %v", diffState)
	}
}

// Manage Albums is hosted in the app under /managealbums/:
// page, assets, and API serve under the subpath, the bare path
// redirects, it works before a folder is chosen, and creating the
// missing stock albums auto-hides them in the shared album cache
// so the labelling step lists them as hidden.
func TestCreateAlbumMountedInApp(t *testing.T) {
	s, stub := newPhotosyncTestServer(t, "")
	stub.setAlbums([]*photos.Album{
		{ID: "album-1", Title: "Trip A"},
		{ID: "stock-2", Title: "NewScriptAlbum2", MediaItemsCount: "0"},
	})

	status, location, _ := getPage(t, s, "/managealbums")
	if status != http.StatusFound || location != "/managealbums/" {
		t.Errorf("GET /createalbum = %d -> %q, want redirect to /managealbums/", status, location)
	}
	// Pre-rename bookmarks redirect to the new paths.
	for legacy, want := range map[string]string{
		"/createalbum/": "/managealbums/", "/findmissing/": "/albumdiff/",
		"/createalbum": "/managealbums/", "/findmissing": "/albumdiff/",
	} {
		if status, location, _ := getPage(t, s, legacy); status != http.StatusFound || location != want {
			t.Errorf("GET %s = %d -> %q, want 302 %s", legacy, status, location, want)
		}
	}
	status, _, body := getPage(t, s, "/managealbums/")
	if status != http.StatusOK || !strings.Contains(body, `src="app.js"`) || !strings.Contains(body, `href="style.css"`) {
		t.Errorf("GET /managealbums/ = %d, want the create page with relative assets", status)
	}
	if !strings.Contains(body, `<span class="rail-diff current" aria-current="page">Manage Albums</span>`) {
		t.Error("create page rail should mark Manage Albums current")
	}
	for _, path := range []string{"/managealbums/app.js", "/managealbums/style.css", "/managealbums/shared.css", "/managealbums/album-filter.js", "/album-filter.js", "/managealbums/api/state"} {
		if status, _, _ := getPage(t, s, path); status != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, status)
		}
	}

	// One slot present, nine missing; creating makes exactly those
	// five and hides them (plus only them) in the shared cache.
	_, stateBody := getJSON(t, s, "/managealbums/api/state")
	state := stateBody["state"].(map[string]any)
	if state["ready"].(float64) != 1 || len(state["missing"].([]any)) != 5 {
		t.Fatalf("stock state = ready %v missing %v, want 1 ready, 5 missing", state["ready"], state["missing"])
	}
	_, created := postJSON(t, s, "/managealbums/api/create-missing", "{}")
	if !created["ok"].(bool) || len(created["created"].([]any)) != 5 || len(created["failed"].([]any)) != 0 {
		t.Fatalf("create missing = %v, want 5 created, none failed", created)
	}
	state = created["state"].(map[string]any)
	if state["ready"].(float64) != 6 || len(state["missing"].([]any)) != 0 {
		t.Fatalf("stock after create = ready %v missing %v, want 6 ready", state["ready"], state["missing"])
	}
	if len(stub.createdAlbums) != 5 {
		t.Errorf("stub created %v, want 5 albums", stub.createdAlbums)
	}
	for _, title := range stub.createdAlbums {
		if title == "NewScriptAlbum2" {
			t.Error("the present slot must not be recreated")
		}
	}
	// Labelling sees the new stock albums as hidden; the
	// pre-existing stock album and the trip album stay shown
	// (auto-hide touches only what the tool just created).
	labelState := waitAlbumsRefreshed(t, s)
	hidden := hiddenAlbumsFromState(t, s)
	if len(hidden) != 5 {
		t.Fatalf("hidden albums in labelling = %v, want the 5 created stock albums", hidden)
	}
	visible := labelState["albums"].([]any)
	if len(visible) != 2 {
		t.Fatalf("visible albums in labelling = %v, want Trip A and NewScriptAlbum2", visible)
	}
}

// The rail's low-stock warning: beside Manage Albums on every
// page (Manage Albums itself included) when the cached stock is
// at or below the threshold, hidden above it and while the
// count is unknown. The shared header state carries the count
// so the badge appears live on a cold start once the cache load
// lands, without navigation.
func TestRailLowStockWarning(t *testing.T) {
	root := sortRoot(t)
	s, stub := newPhotosyncTestServer(t, root)
	stock := func(n int) []*photos.Album {
		albums := []*photos.Album{{ID: "album-1", Title: "Trip A"}}
		for i := 1; i <= n; i++ {
			albums = append(albums, &photos.Album{ID: "stock-" + string(rune('0'+i)), Title: managealbums.StockTitle(i)})
		}
		return albums
	}
	// Unknown count (cache never loaded, no client to load from):
	// no warning.
	s.label.store = albumcache.NewStore(nil, filepath.Join(t.TempDir(), "albums.json"))
	_, _, body := getPage(t, s, "/sort")
	if strings.Contains(body, "rail-stock-warning") {
		t.Error("unknown stock count should not warn")
	}
	// 4 of 6 ready: warning beside the link, with count + tooltip.
	s, stub = newPhotosyncTestServer(t, root)
	stub.setAlbums(stock(4))
	if err := s.label.store.EnsureLoaded(); err != nil {
		t.Fatal(err)
	}
	_, _, body = getPage(t, s, "/sort")
	if !strings.Contains(body, `class="rail-stock-warning"`) || !strings.Contains(body, "⚠ 4/6") ||
		!strings.Contains(body, "Only 4 of 6 pre-created albums left") {
		t.Error("4/6 stock should warn in the rail")
	}
	// The header state carries the count for the live badge
	// update on every page, mounted tools included.
	for _, path := range []string{"/api/quotas/state", "/albumdiff/api/quotas/state", "/managealbums/api/quotas/state"} {
		_, stateBody := getJSON(t, s, path)
		stockState, ok := stateBody["stock"].(map[string]any)
		if !ok || stockState["ready"].(float64) != 4 || stockState["known"] != true || stockState["low"] != true {
			t.Errorf("GET %s stock = %v, want ready 4 known low", path, stateBody["stock"])
		}
	}
	// The badge shows on Manage Albums itself and the quotas
	// page too — the rail is the same on all pages.
	for _, path := range []string{"/managealbums/", "/quotas", "/albumdiff/"} {
		_, _, pageBody := getPage(t, s, path)
		if !strings.Contains(pageBody, "⚠ 4/6") {
			t.Errorf("GET %s should carry the ⚠ 4/6 badge", path)
		}
	}
	// 5 of 6: above the threshold, no warning.
	stub.setAlbums(stock(5))
	if err := s.label.store.RefreshSync(); err != nil {
		t.Fatal(err)
	}
	_, _, body = getPage(t, s, "/sort")
	if strings.Contains(body, "rail-stock-warning") {
		t.Error("5/6 stock should not warn")
	}
	// Cold start: a fresh server whose cache has not loaded
	// reports the count unknown in the header state (no false
	// warning) and warms the load; once it lands, the next poll
	// reports low — the badge appears without navigation.
	cold, coldStub := newPhotosyncTestServer(t, root)
	coldStub.setAlbums(stock(4))
	_, coldBody := getJSON(t, cold, "/api/quotas/state")
	coldStock := coldBody["stock"].(map[string]any)
	if coldStock["known"] != false || coldStock["low"] != false {
		t.Errorf("cold stock = %v, want unknown/not low", coldStock)
	}
	if err := cold.label.store.EnsureLoaded(); err != nil {
		t.Fatal(err)
	}
	_, coldBody = getJSON(t, cold, "/api/quotas/state")
	coldStock = coldBody["stock"].(map[string]any)
	if coldStock["known"] != true || coldStock["low"] != true || coldStock["ready"].(float64) != 4 {
		t.Errorf("warmed stock = %v, want ready 4 known low", coldStock)
	}
}

// The remembered folder lives in preferences.json: remembering
// writes the lastFolder key (preserving the theme sharing the
// file), and lastFolder reads it back. The old
// cache/photosync-last-folder.txt is gone for good — nothing
// reads or writes it.
func TestLastFolderInPreferences(t *testing.T) {
	root := gateRoot(t, []string{"2026-11-19 - Souvla"}, nil)
	s, _ := newPhotosyncTestServer(t, "")
	if got := s.lastFolder(); got != "" {
		t.Fatalf("lastFolder with nothing stored = %q, want empty", got)
	}
	if err := preferences.SetTheme(s.prefsPath, preferences.ThemeLight); err != nil {
		t.Fatal(err)
	}
	s.rememberFolder(root)
	if got := preferences.LastFolder(s.prefsPath); got != root {
		t.Errorf("preferences lastFolder = %q, want %q", got, root)
	}
	if got := preferences.Theme(s.prefsPath); got != preferences.ThemeLight {
		t.Errorf("theme after rememberFolder = %q, want light preserved", got)
	}
	if got := s.lastFolder(); got != root {
		t.Errorf("lastFolder = %q, want %q", got, root)
	}
	legacyPath := filepath.Join(filepath.Dir(s.prefsPath), "photosync-last-folder.txt")
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Errorf("the legacy last-folder text file must never be written, stat err = %v", err)
	}
}

// TestSortPickSaveLoadAndClear: a sort pick is retained after
// sorting, saves into the shared list as a random selection
// (duplicate name asks first), loads back to sort newly-loose
// files, and clears. Album selections are neither listed nor
// loadable in the sort step.
func TestSortPickSaveLoadAndClear(t *testing.T) {
	root := sortRoot(t)
	s, stub := newPhotosyncTestServer(t, root)
	// Seed an album selection: it must stay in the file untouched
	// but never show or load in the sort step.
	albumSel := savedselections.Selection{
		ID: "album-1", Name: "Album pick", Kind: savedselections.KindAlbum,
		SavedAt: time.Now(), Items: labelItems(),
	}
	if err := savedselections.Write(s.label.savedStore.Path(), []savedselections.Selection{albumSel}); err != nil {
		t.Fatal(err)
	}
	stub.sessionItems = []*photos.MediaItem{
		{ID: "1", Filename: "dated.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-20T15:00:00Z"}},
		{ID: "2", Filename: "later.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-21T15:00:00Z"}},
	}
	postJSON(t, s, "/api/sort/picker/start", "{}")
	if _, body := getJSON(t, s, "/api/sort/picker/status"); !body["done"].(bool) {
		t.Fatalf("pick status = %v, want done", body)
	}
	_, body := getJSON(t, s, "/api/sort/state")
	state := body["state"].(map[string]any)
	if state["pickCount"].(float64) != 2 {
		t.Fatalf("pickCount = %v, want 2 retained after sorting", state["pickCount"])
	}
	if _, ok := state["saved"]; ok {
		t.Errorf("saved = %v, want none listed (album kind is not offered)", state["saved"])
	}

	// Save under a name; the same name again asks first.
	_, body = postJSON(t, s, "/api/sort/picker/save", `{"name":"Trip"}`)
	if !body["ok"].(bool) || body["saved"].(map[string]any)["kind"] != "random" {
		t.Fatalf("save = %v, want ok random selection", body)
	}
	savedID := body["saved"].(map[string]any)["id"].(string)
	_, body = postJSON(t, s, "/api/sort/picker/save", `{"name":"Trip"}`)
	if body["ok"].(bool) || !body["duplicate"].(bool) {
		t.Fatalf("duplicate save = %v, want duplicate prompt", body)
	}
	_, body = postJSON(t, s, "/api/sort/picker/save", `{"name":"Trip","decision":"overwrite"}`)
	if !body["ok"].(bool) || body["saved"].(map[string]any)["id"] != savedID {
		t.Fatalf("overwrite = %v, want ok keeping ID %s", body, savedID)
	}
	_, body = getJSON(t, s, "/api/sort/state")
	saved := body["state"].(map[string]any)["saved"].([]any)
	if len(saved) != 1 || saved[0].(map[string]any)["name"] != "Trip" {
		t.Fatalf("state saved = %v, want just Trip", saved)
	}

	// Album selections refuse to load here.
	_, body = postJSON(t, s, "/api/sort/picker/load", `{"savedId":"album-1"}`)
	if body["ok"].(bool) || !strings.Contains(body["error"].(string), "album pick") {
		t.Fatalf("album load = %v, want refusal", body)
	}

	// A newly-loose file sorts by loading the saved pick.
	if err := os.WriteFile(filepath.Join(root, "later.jpg"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	_, body = postJSON(t, s, "/api/sort/picker/load", `{"savedId":"`+savedID+`"}`)
	if !body["ok"].(bool) {
		t.Fatalf("load = %v, want ok", body)
	}
	if _, err := os.Stat(filepath.Join(root, "2026-11-21", "later.jpg")); err != nil {
		t.Errorf("later.jpg should be sorted by the loaded pick: %v", err)
	}
	state = body["state"].(map[string]any)
	if state["pickName"] != "Trip" || state["pickCount"].(float64) != 2 {
		t.Errorf("pick after load = %v/%v, want Trip/2", state["pickName"], state["pickCount"])
	}

	// Clear drops the pick; saving then has nothing to save.
	_, body = postJSON(t, s, "/api/sort/picker/clear", "{}")
	if body["state"].(map[string]any)["pickCount"].(float64) != 0 {
		t.Errorf("pickCount after clear = %v, want 0", body["state"])
	}
	_, body = postJSON(t, s, "/api/sort/picker/save", `{"name":"Nope"}`)
	if body["ok"].(bool) {
		t.Errorf("save after clear = %v, want refusal", body)
	}

	// Rename from the dialog (the pencil, matching labelling/diff).
	if _, body := postJSON(t, s, "/api/sort/saved/rename", `{"savedId":"`+savedID+`","name":"Trip renamed"}`); !body["ok"].(bool) {
		t.Fatalf("rename = %v, want ok", body)
	}
	_, body = getJSON(t, s, "/api/sort/state")
	if saved := body["state"].(map[string]any)["saved"].([]any); len(saved) != 1 || saved[0].(map[string]any)["name"] != "Trip renamed" {
		t.Errorf("state saved after rename = %v, want Trip renamed", saved)
	}

	// Delete removes it from the shared list; the album selection
	// seeded earlier is still in the file.
	_, body = postJSON(t, s, "/api/sort/saved/delete", `{"savedId":"`+savedID+`"}`)
	if !body["ok"].(bool) {
		t.Fatalf("delete = %v, want ok", body)
	}
	onDisk, err := savedselections.Read(s.label.savedStore.Path())
	if err != nil || len(onDisk) != 1 || onDisk[0].ID != "album-1" {
		t.Errorf("on disk = %v, %v; want only the album selection", onDisk, err)
	}
}

// TestSortPickLoadExpiredSession: an expired saved session loads
// from the stored items, marked stale, and still sorts.
func TestSortPickLoadExpiredSession(t *testing.T) {
	root := sortRoot(t)
	s, _ := newPhotosyncTestServer(t, root)
	expired := savedselections.Selection{
		ID: "old-1", Name: "Old", Kind: savedselections.KindRandom,
		SavedAt: time.Now(), SessionID: "gone",
		SessionExpires: time.Now().Add(-time.Hour),
		Items: []*photos.MediaItem{
			{ID: "1", Filename: "dated.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-20T15:00:00Z"}},
		},
	}
	if err := savedselections.Write(s.label.savedStore.Path(), []savedselections.Selection{expired}); err != nil {
		t.Fatal(err)
	}
	_, body := postJSON(t, s, "/api/sort/picker/load", `{"savedId":"old-1"}`)
	if !body["ok"].(bool) {
		t.Fatalf("load = %v, want ok from stored items", body)
	}
	state := body["state"].(map[string]any)
	if state["pickStale"] != "expired" {
		t.Errorf("pickStale = %v, want expired", state["pickStale"])
	}
	if _, err := os.Stat(filepath.Join(root, "2026-11-20", "dated.jpg")); err != nil {
		t.Errorf("dated.jpg should be sorted by the expired pick: %v", err)
	}
}

// TestSortBothDatesPlanApplyCancel: the combined sort plans before
// moving anything, Apply sorts agreed + chosen and consumes the
// plan (second Apply refused), Cancel drops a fresh plan.
func TestSortBothDatesPlanApplyCancel(t *testing.T) {
	root := t.TempDir()
	// agree.jpg: file Nov 20 (SF), Google Nov 20 SF — agree.
	// conflict.jpg: file Nov 20, Google Nov 22 — conflict.
	// fileonly.jpg: file Nov 18, not in the pick.
	// undated.jpg: no file date, not in the pick — unsortable.
	testutil.WritePhoto(t, root, "agree.jpg", 37.7749, -122.4194,
		time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC))
	testutil.WritePhoto(t, root, "conflict.jpg", 37.7749, -122.4194,
		time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC))
	testutil.WritePhoto(t, root, "fileonly.jpg", 37.7749, -122.4194,
		time.Date(2026, 11, 18, 15, 0, 0, 0, time.UTC))
	if err := os.WriteFile(filepath.Join(root, "undated.jpg"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	s, stub := newPhotosyncTestServer(t, root)
	stub.sessionItems = []*photos.MediaItem{
		{ID: "1", Filename: "agree.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-20T23:00:00Z"}},
		{ID: "2", Filename: "conflict.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-22T23:00:00Z"}},
	}

	_, body := postJSON(t, s, "/api/sort/picker/start", `{"mode":"both"}`)
	if !body["ok"].(bool) {
		t.Fatalf("both pick start = %v", body)
	}
	_, body = getJSON(t, s, "/api/sort/picker/status")
	if !body["done"].(bool) {
		t.Fatalf("both pick status = %v, want done", body)
	}
	_, body = getJSON(t, s, "/api/sort/state")
	state := body["state"].(map[string]any)
	plan, ok := state["plan"].([]any)
	if !ok || len(plan) != 4 {
		t.Fatalf("plan = %v, want 4 entries", state["plan"])
	}
	statuses := map[string]string{}
	for _, p := range plan {
		m := p.(map[string]any)
		statuses[m["name"].(string)] = m["status"].(string)
	}
	want := map[string]string{
		"agree.jpg": "agree", "conflict.jpg": "conflict",
		"fileonly.jpg": "file-only", "undated.jpg": "unsortable",
	}
	for name, status := range want {
		if statuses[name] != status {
			t.Errorf("%s plan status = %q, want %q (plan %v)", name, statuses[name], status, plan)
		}
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Errorf("planning moved %s — nothing may move before Apply", name)
		}
	}
	// Conflict thumbnail serves the loose file; traversal refused.
	if status, _, _ := getPage(t, s, "/api/sort/thumb/conflict.jpg"); status != http.StatusOK {
		t.Errorf("sort thumb = %d, want 200", status)
	}
	if status, _, _ := getPage(t, s, "/api/sort/thumb/..%2Fsecret.jpg"); status == http.StatusOK {
		t.Error("sort thumb traversal should be refused")
	}

	// Apply: conflict takes the file date, fileonly is skipped.
	_, body = postJSON(t, s, "/api/sort/both/apply",
		`{"choices":{"conflict.jpg":"file","fileonly.jpg":"skip"}}`)
	state = body["state"].(map[string]any)
	if state["lastMethod"] != "both" || state["moved"].(float64) != 2 || state["left"].(float64) != 2 {
		t.Fatalf("after apply method/moved/left = %v/%v/%v, want both/2/2", state["lastMethod"], state["moved"], state["left"])
	}
	if _, err := os.Stat(filepath.Join(root, "2026-11-20", "agree.jpg")); err != nil {
		t.Errorf("agree.jpg should be in 2026-11-20: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "2026-11-20", "conflict.jpg")); err != nil {
		t.Errorf("conflict.jpg should follow the file-date choice into 2026-11-20: %v", err)
	}
	for _, name := range []string{"fileonly.jpg", "undated.jpg"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Errorf("%s should stay loose: %v", name, err)
		}
	}
	sources := map[string]string{}
	for _, r := range state["last"].([]any) {
		m := r.(map[string]any)
		if src, ok := m["source"].(string); ok {
			sources[m["name"].(string)] = src
		}
	}
	if sources["agree.jpg"] != "both" || sources["conflict.jpg"] != "file" {
		t.Errorf("sources = %v, want agree=both conflict=file", sources)
	}
	// Plan consumed: applying again is refused.
	_, body = postJSON(t, s, "/api/sort/both/apply", `{"choices":{}}`)
	if body["ok"].(bool) {
		t.Errorf("second apply = %v, want refused (plan consumed)", body)
	}

	// Retained pick re-plans; Cancel drops it moving nothing.
	_, body = postJSON(t, s, "/api/sort/picker/sort", `{"mode":"both"}`)
	state = body["state"].(map[string]any)
	if _, ok := state["plan"].([]any); !ok {
		t.Fatalf("re-plan = %v, want a plan from the retained pick", state)
	}
	_, body = postJSON(t, s, "/api/sort/both/cancel", `{}`)
	state = body["state"].(map[string]any)
	if _, ok := state["plan"]; ok {
		t.Errorf("after cancel plan = %v, want gone", state["plan"])
	}
	if _, err := os.Stat(filepath.Join(root, "fileonly.jpg")); err != nil {
		t.Errorf("cancel moved fileonly.jpg: %v", err)
	}
	// Folder switch drops a pending plan.
	_, _ = postJSON(t, s, "/api/sort/picker/sort", `{"mode":"both"}`)
	other := t.TempDir()
	_, body = postJSON(t, s, "/api/root", `{"path":"`+other+`"}`)
	if !body["ok"].(bool) {
		t.Fatalf("root switch = %v", body)
	}
	_, body = getJSON(t, s, "/api/sort/state")
	if _, ok := body["state"].(map[string]any)["plan"]; ok {
		t.Error("plan should not survive a folder switch")
	}
}
