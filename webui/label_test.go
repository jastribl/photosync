package webui

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jastribl/photosync/albumcache"
	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/savedselections"
	"github.com/jastribl/photosync/suggest"
)

// stubPhotosClient is the Photos client for labelling tests: fixed
// albums, a Picker session per start that returns the session's
// items, and an enrichment log instead of real API calls.
type stubPhotosClient struct {
	mu             sync.Mutex
	albums         []*photos.Album
	albumsErr      error
	getAlbumsCalls int
	albumsGate     chan struct{} // when set, GetAllAlbums blocks until it closes
	sessionItems   []*photos.MediaItem
	sessions       map[string][]*photos.MediaItem
	// sessionGate, when set, blocks GetAllMediaItemsForSessionID
	// until it closes; sessionFetchEntered (buffered) receives the
	// session ID as each fetch starts. Together they hold a
	// saved-pick load in flight for the parallel-load test.
	sessionGate         chan struct{}
	sessionFetchEntered chan string
	enrichments         []enrichmentCall
	// enrichGate, when set, blocks each AddTextEnrichmentToAlbum
	// until a token is sent (one per call); enrichEntered
	// (buffered) receives the label text as each attempt starts.
	// Together they hold a label attempt in flight — the retry
	// wait case — for the current-label spinner test.
	enrichGate    chan struct{}
	enrichEntered chan string
	// createdAlbums records CreateAlbum titles (the create-album
	// tool); created albums join the stub's list like the real API.
	createdAlbums  []string
	createErr      error
	missingAnchors map[string]bool
	// thumbFetches records the URLs DoWithAuth was asked for (the
	// thumbnail proxy); thumbStatus is the upstream status it
	// answers with (0 means 200).
	thumbFetches []string
	thumbStatus  int
}

type enrichmentCall struct {
	albumID  string
	anchorID string // "" for a front placement
	text     string
}

func (c *stubPhotosClient) GetAllAlbums() ([]*photos.Album, error) {
	c.mu.Lock()
	c.getAlbumsCalls++
	gate := c.albumsGate
	c.mu.Unlock()
	if gate != nil {
		<-gate
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.albums, c.albumsErr
}

// setAlbums swaps the stub's album list, for refresh tests where a
// background goroutine may be reading it.
func (c *stubPhotosClient) setAlbums(albums []*photos.Album) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.albums = albums
}

func (c *stubPhotosClient) setAlbumsErr(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.albumsErr = err
}

// CreateAlbum stands in for albums.create: the new album joins
// the stub's list (empty, app-created) so a following list refresh
// returns it, as the real API does.
func (c *stubPhotosClient) CreateAlbum(title string) (*photos.Album, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.createErr != nil {
		return nil, c.createErr
	}
	album := &photos.Album{
		ID:              fmt.Sprintf("created-%d", len(c.createdAlbums)+1),
		Title:           title,
		MediaItemsCount: "0",
	}
	c.createdAlbums = append(c.createdAlbums, title)
	c.albums = append(c.albums, album)
	return album, nil
}

func (c *stubPhotosClient) NewPickerSession() (*photos.PickerSession, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessions == nil {
		c.sessions = map[string][]*photos.MediaItem{}
	}
	id := fmt.Sprintf("sess-%d", len(c.sessions)+1)
	c.sessions[id] = c.sessionItems
	return &photos.PickerSession{
		ID:         id,
		PickerURI:  "https://photos.google.com/picker/" + id,
		ExpireTime: time.Now().Add(24 * time.Hour),
	}, nil
}

func (c *stubPhotosClient) GetSessionInfo(sessionID string) (*photos.PickerSession, error) {
	return &photos.PickerSession{ID: sessionID, MediaItemsSet: true}, nil
}

func (c *stubPhotosClient) GetAllMediaItemsForSessionID(sessionID string) ([]*photos.MediaItem, error) {
	c.mu.Lock()
	gate := c.sessionGate
	entered := c.sessionFetchEntered
	c.mu.Unlock()
	if entered != nil {
		entered <- sessionID
	}
	if gate != nil {
		<-gate
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessions[sessionID], nil
}

func (c *stubPhotosClient) AddTextEnrichmentToAlbum(albumID string, after *photos.MediaItem, text string) (*photos.AddEnrichmentResponse, error) {
	c.mu.Lock()
	gate, entered := c.enrichGate, c.enrichEntered
	c.mu.Unlock()
	if entered != nil {
		entered <- text
	}
	if gate != nil {
		<-gate
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	anchorID := ""
	if after != nil {
		anchorID = after.ID
		if c.missingAnchors[after.ID] {
			return nil, &photos.ErrorResponse{Status: "INVALID_ARGUMENT", Message: "Invalid media item ID."}
		}
	}
	c.enrichments = append(c.enrichments, enrichmentCall{albumID: albumID, anchorID: anchorID, text: text})
	return &photos.AddEnrichmentResponse{}, nil
}

// labelRoot builds a root dir with two date folders whose files match
// the stub's picked items by filename.
func labelRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, relPath := range []string{
		"2026-11-20/IMG_1.jpg",
		"2026-11-20/IMG_2.jpg",
		"2026-11-21/IMG_3.jpg",
	} {
		fullPath := filepath.Join(root, relPath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func labelItems() []*photos.MediaItem {
	return []*photos.MediaItem{
		{ID: "1", Filename: "IMG_1.jpg", BaseURL: "https://example.test/IMG_1", MimeType: "image/jpeg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-20T10:00:00Z"}},
		{ID: "2", Filename: "IMG_2.jpg", BaseURL: "https://example.test/IMG_2", MimeType: "image/jpeg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-20T11:00:00Z"}},
		{ID: "3", Filename: "IMG_3.jpg", BaseURL: "https://example.test/IMG_3", MimeType: "image/jpeg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-21T10:00:00Z"}},
	}
}

// DoWithAuth stands in for the authenticated media fetch behind
// the thumbnail proxy: it records the URL and answers canned JPEG
// bytes (or thumbStatus, for the stale-base-URL case).
func (c *stubPhotosClient) DoWithAuth(req *http.Request) (*http.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.thumbFetches = append(c.thumbFetches, req.URL.String())
	status := c.thumbStatus
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
		Body:       io.NopCloser(strings.NewReader("jpeg-bytes")),
	}, nil
}

func newLabelTestServer(t *testing.T) (*Server, *stubPhotosClient) {
	t.Helper()
	root := labelRoot(t)
	s := newTestServer(t, root, suggest.NewStubClient())
	stub := &stubPhotosClient{
		albums: []*photos.Album{
			{ID: "album-1", Title: "Trip A", ProductURL: "https://photos.google.com/album/trip-a"},
			{ID: "album-2", Title: "Trip B"},
		},
		sessionItems:   labelItems(),
		missingAnchors: map[string]bool{},
	}
	s.photos = stub
	dir := t.TempDir()
	s.label = newLabelState(
		savedselections.NewStore(filepath.Join(dir, "saved-picker-sessions.json")),
		albumcache.NewStore(stub, filepath.Join(dir, "albums.json")),
		filepath.Join(dir, "photos-usage.json"),
	)
	return s, stub
}

func getLabelState(t *testing.T, s *Server) map[string]any {
	t.Helper()
	status, body := getJSON(t, s, "/api/label/state")
	if status != http.StatusOK {
		t.Fatalf("label state status = %d", status)
	}
	if !body["ok"].(bool) {
		t.Fatalf("label state not ok: %v", body["error"])
	}
	return body["state"].(map[string]any)
}

// waitAlbumsRefreshed polls state until no background album refresh
// is in flight, so refresh assertions are deterministic.
func waitAlbumsRefreshed(t *testing.T, s *Server) map[string]any {
	t.Helper()
	for i := 0; i < 100; i++ {
		state := getLabelState(t, s)
		if state["albumsRefreshing"] != true {
			return state
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the background album refresh did not finish")
	return nil
}

func labelAlbums(t *testing.T, s *Server) []any {
	t.Helper()
	return getLabelState(t, s)["albums"].([]any)
}

// pickAlbum drives a pick for one album to done (start, then poll
// the status once — the stub session is already set).
func pickAlbum(t *testing.T, s *Server, albumID string, wantCount int) {
	t.Helper()
	status, body := postJSON(t, s, "/api/label/albums/"+albumID+"/pick/start", "{}")
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("pick start: status %d, body %v", status, body)
	}
	// Start response and the waiting state view (the fallback
	// link) both carry /autoclose exactly once.
	if uri, _ := body["pickerUri"].(string); !strings.HasSuffix(uri, "/autoclose") || strings.Count(uri, "/autoclose") != 1 {
		t.Fatalf("pick start pickerUri = %q, want one /autoclose suffix", uri)
	}
	for _, a := range labelAlbums(t, s) {
		album := a.(map[string]any)
		if album["id"] == albumID {
			if uri, _ := album["pickerUri"].(string); !strings.HasSuffix(uri, "/autoclose") || strings.Count(uri, "/autoclose") != 1 {
				t.Fatalf("state pickerUri = %q, want one /autoclose suffix", uri)
			}
		}
	}
	status, body = getJSON(t, s, "/api/label/albums/"+albumID+"/pick/status")
	if status != http.StatusOK || !body["ok"].(bool) || !body["done"].(bool) {
		t.Fatalf("pick status: status %d, body %v", status, body)
	}
	if body["count"].(float64) != float64(wantCount) {
		t.Fatalf("pick count = %v, want %d", body["count"], wantCount)
	}
}

func TestLabelStateListsAlbums(t *testing.T) {
	s, _ := newLabelTestServer(t)
	albums := labelAlbums(t, s)
	if len(albums) != 2 {
		t.Fatalf("albums = %d, want 2", len(albums))
	}
	state := getLabelState(t, s)
	// Plan checkbox choices are browser session state: the server
	// state carries neither them nor a folder list for a matrix.
	if _, ok := state["checked"]; ok {
		t.Errorf("state carries checked = %v, want no server-side checkbox state", state["checked"])
	}
	if _, ok := state["folders"]; ok {
		t.Errorf("state carries folders = %v, want no matrix folder list", state["folders"])
	}
	if _, ok := state["usage"]; ok {
		t.Errorf("label state still carries usage = %v, want header-only display", state["usage"])
	}
}

// Plan checkbox choices are session state sent with the run: an
// unchecked folder's label is left out, and unchecking it does not
// shift the other labels' anchors (anchors come from membership).
// Nothing is persisted, so a fresh server defaults every labelable
// folder back to enabled.
func TestLabelPlanUncheckedExcludesWithoutShiftingAnchors(t *testing.T) {
	s, stub := newLabelTestServer(t)
	// A third folder, so the middle folder's label has a distinct
	// anchor to protect: 2026-11-20 labels after IMG_3.jpg (the
	// middle folder's photo), 2026-11-21 after IMG_4.jpg, and
	// 2026-11-22 at the front.
	if err := os.MkdirAll(filepath.Join(s.rootDir, "2026-11-22"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.rootDir, "2026-11-22", "IMG_4.jpg"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	stub.sessionItems = append(labelItems(), &photos.MediaItem{
		ID: "4", Filename: "IMG_4.jpg",
		MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-22T10:00:00Z"},
	})
	getJSON(t, s, "/api/state") // naming rescan picks up the new folder
	pickAlbum(t, s, "album-1", 4)

	// The preview defaults: every folder a row, all labelable.
	_, body := getJSON(t, s, "/api/label/plan/album-1")
	items := body["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("plan items = %d, want one row per folder (3)", len(items))
	}
	for _, raw := range items {
		if item := raw.(map[string]any); item["labelable"] != true {
			t.Errorf("plan row %v should be labelable by default", item)
		}
	}

	// Run with the middle folder unchecked (and an edited text on
	// the first): the middle label is absent, the first label
	// still anchors after the middle folder's photo (IMG_3.jpg,
	// id 3 — not shifted to IMG_4.jpg), and the last stays front.
	status, body := postJSON(t, s, "/api/label/run/album-1",
		`{"texts":{"2026-11-20":"Day one"},"unchecked":["2026-11-21"]}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("run start: status %d, body %v", status, body)
	}
	waitLabelRunDone(t, s)
	if len(stub.enrichments) != 2 {
		t.Fatalf("enrichments = %+v, want 2 (middle folder unchecked)", stub.enrichments)
	}
	if stub.enrichments[0].text != "Day one" || stub.enrichments[0].anchorID != "3" {
		t.Errorf("first enrichment = %+v, want the edited label after IMG_3.jpg (anchor unshifted)", stub.enrichments[0])
	}
	if stub.enrichments[1].text != "2026-11-22" || stub.enrichments[1].anchorID != "" {
		t.Errorf("second enrichment = %+v, want the last folder's label at the front", stub.enrichments[1])
	}

	// Unchecking everything labelable refuses the run.
	status, body = postJSON(t, s, "/api/label/run/album-1",
		`{"unchecked":["2026-11-20","2026-11-21","2026-11-22"]}`)
	if status != http.StatusOK || body["ok"].(bool) {
		t.Errorf("run with every folder unchecked should be refused, body %v", body)
	}
}

func TestLabelPlanPreview(t *testing.T) {
	s, _ := newLabelTestServer(t)
	pickAlbum(t, s, "album-1", 3)
	status, body := getJSON(t, s, "/api/label/plan/album-1")
	if status != http.StatusOK || !body["ok"].(bool) || !body["picked"].(bool) {
		t.Fatalf("plan: status %d, body %v", status, body)
	}
	items := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("plan items = %d, want 2", len(items))
	}
	first := items[0].(map[string]any)
	if first["text"] != "2026-11-20" || first["anchor"] != "IMG_3.jpg" || first["labelable"] != true {
		t.Errorf("the first label should go after IMG_3.jpg (the next folder's oldest photo), got %v", first)
	}
	second := items[1].(map[string]any)
	if second["text"] != "2026-11-21" || second["front"] != true || second["labelable"] != true {
		t.Errorf("the last folder's label should go at the front, got %v", second)
	}
}

func TestLabelPlanFolderWithNoPhotosInAlbumNotLabelable(t *testing.T) {
	s, stub := newLabelTestServer(t)
	// The pick holds only the first folder's photos: the second
	// folder has nothing in the album, so its plan row is not
	// labelable (the page greys it and locks its checkbox off)
	// instead of silently dropping the folder.
	stub.sessionItems = labelItems()[:2]
	pickAlbum(t, s, "album-1", 2)
	_, body := getJSON(t, s, "/api/label/plan/album-1")
	items := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("plan items = %d, want 2 (one labelable, one not)", len(items))
	}
	if first := items[0].(map[string]any); first["labelable"] != true {
		t.Errorf("the folder with photos in the album should be labelable, got %v", first)
	}
	second := items[1].(map[string]any)
	if second["text"] != "2026-11-21" || second["labelable"] != false ||
		second["skipReason"] != "no photos from this folder are in the album" {
		t.Errorf("the folder with no photos in the album should be not labelable with its reason, got %v", second)
	}
}

func TestLabelRunAddsLabels(t *testing.T) {
	s, stub := newLabelTestServer(t)
	pickAlbum(t, s, "album-1", 3)
	status, body := postJSON(t, s, "/api/label/run/album-1", "{}")
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("run start: status %d, body %v", status, body)
	}
	// The run is a goroutine: poll until it finishes.
	var run map[string]any
	for i := 0; i < 50; i++ {
		status, body = getJSON(t, s, "/api/label/run/status")
		if status != http.StatusOK || !body["ok"].(bool) {
			t.Fatalf("run status: status %d, body %v", status, body)
		}
		run = body["run"].(map[string]any)
		if run["done"].(bool) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !run["done"].(bool) {
		t.Fatal("the run did not finish")
	}
	if run["added"].(float64) != 2 {
		t.Errorf("added = %v, want 2", run["added"])
	}
	if run["pending"].(float64) != 0 {
		t.Errorf("pending = %v, want 0 after a completed run", run["pending"])
	}
	if _, ok := run["log"]; ok {
		t.Error("the run view should not carry the CLI-style log to the page")
	}
	if len(stub.enrichments) != 2 {
		t.Fatalf("enrichments = %d, want 2", len(stub.enrichments))
	}
	// The first label goes after IMG_3.jpg; the second goes at the
	// front (no anchor).
	if stub.enrichments[0].text != "2026-11-20" || stub.enrichments[0].anchorID != "3" {
		t.Errorf("first enrichment = %+v, want the 2026-11-20 label after IMG_3.jpg", stub.enrichments[0])
	}
	if stub.enrichments[1].text != "2026-11-21" || stub.enrichments[1].anchorID != "" {
		t.Errorf("second enrichment = %+v, want the 2026-11-21 label at the front", stub.enrichments[1])
	}
}

func TestLabelRunStopsBetweenLabels(t *testing.T) {
	s, stub := newLabelTestServer(t)
	// The anchor for the first label is missing, so the run falls
	// back through the chain; the stop flag is set while the run is
	// in flight.
	stub.missingAnchors["3"] = true
	pickAlbum(t, s, "album-1", 3)
	status, body := postJSON(t, s, "/api/label/run/album-1", "{}")
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("run start: status %d, body %v", status, body)
	}
	// Stop immediately: the run may finish the first label, but it
	// must not start the second.
	status, body = postJSON(t, s, "/api/label/run/stop", "{}")
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("run stop: status %d, body %v", status, body)
	}
	var run map[string]any
	for i := 0; i < 50; i++ {
		status, body = getJSON(t, s, "/api/label/run/status")
		run = body["run"].(map[string]any)
		if run["done"].(bool) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !run["done"].(bool) {
		t.Fatal("the run did not finish after stop")
	}
	if len(stub.enrichments) > 1 {
		t.Errorf("after stop, at most one label should have been added, got %d", len(stub.enrichments))
	}
	// When the stop lands mid-run, the run reports itself stopped
	// with the unwritten labels still pending for the progress
	// line. (The run can also finish naturally before the stop
	// POST lands; then there is nothing pending.)
	if run["stopped"] == true && run["pending"].(float64) < 1 {
		t.Errorf("stopped run pending = %v, want the unwritten label(s) counted", run["pending"])
	}
}

// The run view names the label being attempted (current index)
// while the attempt is in flight — anchor fallback and retry
// waits included — so the page can spin that row. Stop pressed
// mid-attempt keeps it current until the label lands, then the
// run ends with current cleared and the rest still pending.
func TestLabelRunCurrentLabel(t *testing.T) {
	s, stub := newLabelTestServer(t)
	stub.enrichGate = make(chan struct{})
	stub.enrichEntered = make(chan string, 4)
	pickAlbum(t, s, "album-1", 3)
	status, body := postJSON(t, s, "/api/label/run/album-1", "{}")
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("run start: status %d, body %v", status, body)
	}
	// First attempt in flight (blocked in the stub, like a retry
	// wait): current points at it, its result still pending and
	// carrying its folder id for row mapping after a reload.
	if text := <-stub.enrichEntered; text != "2026-11-20" {
		t.Fatalf("first attempt = %q, want 2026-11-20", text)
	}
	_, body = getJSON(t, s, "/api/label/run/status")
	run := body["run"].(map[string]any)
	if run["current"].(float64) != 0 {
		t.Errorf("current = %v, want 0 while the first label is attempted", run["current"])
	}
	first := run["results"].([]any)[0].(map[string]any)
	if first["status"] != "pending" || first["folderId"] != "2026-11-20" {
		t.Errorf("first result = %v, want pending with folderId 2026-11-20", first)
	}
	// Stop mid-attempt: the row stays current until it lands.
	if status, body := postJSON(t, s, "/api/label/run/stop", "{}"); status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("run stop: status %d, body %v", status, body)
	}
	_, body = getJSON(t, s, "/api/label/run/status")
	if run = body["run"].(map[string]any); run["current"].(float64) != 0 {
		t.Errorf("current after stop = %v, want 0 until the label lands", run["current"])
	}
	stub.enrichGate <- struct{}{}
	for i := 0; i < 50; i++ {
		_, body = getJSON(t, s, "/api/label/run/status")
		run = body["run"].(map[string]any)
		if run["done"].(bool) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !run["done"].(bool) {
		t.Fatal("the run did not finish after stop")
	}
	if run["current"].(float64) != -1 {
		t.Errorf("current = %v, want -1 once the run is done", run["current"])
	}
	if run["added"].(float64) != 1 || run["pending"].(float64) != 1 {
		t.Errorf("added/pending = %v/%v, want 1/1 after stopping mid-run", run["added"], run["pending"])
	}
}

// The run view counts pending results and carries the stopped
// flag, for the walkthrough progress line.
func TestLabelRunViewPendingAndStopped(t *testing.T) {
	r := &labelRunState{
		albumID: "album-1", done: true, stop: true, added: 1,
		results: []labelRunResult{
			{Text: "a", Status: "added"},
			{Text: "b", Status: "pending"},
			{Text: "c", Status: "pending"},
		},
	}
	s := &Server{label: &labelState{run: r}}
	view := s.labelRunViewLocked()
	if view.Pending != 2 || !view.Stopped {
		t.Errorf("pending/stopped = %d/%v, want 2/true", view.Pending, view.Stopped)
	}
}

func TestLabelPickSaveAndLoad(t *testing.T) {
	s, _ := newLabelTestServer(t)
	pickAlbum(t, s, "album-1", 3)
	status, body := postJSON(t, s, "/api/label/albums/album-1/pick/save", `{"name":"Trip A pick"}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("save: status %d, body %v", status, body)
	}
	savedID := body["saved"].(map[string]any)["id"].(string)
	// Load the same pick into the second album: it should hold the
	// same three photos without re-picking.
	status, body = postJSON(t, s, "/api/label/albums/album-2/pick/load", `{"savedId":"`+savedID+`"}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("load: status %d, body %v", status, body)
	}
	if body["count"].(float64) != 3 {
		t.Fatalf("loaded pick count = %v, want 3", body["count"])
	}
	albums := labelAlbums(t, s)
	for _, a := range albums {
		album := a.(map[string]any)
		if album["id"] == "album-2" && album["pickedCount"].(float64) != 3 {
			t.Errorf("album-2 should hold the loaded pick, got %v", album)
		}
	}
	// The save is in the shared file, so albumdiff would see it too.
	savedPath := s.label.savedStore.Path()
	data, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) == "" || !strings.Contains(string(data), "Trip A pick") {
		t.Errorf("the shared saved selections file should hold the pick, got %s", string(data))
	}
}

// postJSONAsync posts in a goroutine and delivers the decoded body
// on the returned channel, for requests that block in flight (a
// saved-pick load held open by the stub's session gate).
func postJSONAsync(s *Server, path, payload string) chan map[string]any {
	ch := make(chan map[string]any, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		var body map[string]any
		_ = json.NewDecoder(rec.Result().Body).Decode(&body)
		ch <- body
	}()
	return ch
}

func waitBody(t *testing.T, ch chan map[string]any, what string) map[string]any {
	t.Helper()
	select {
	case body := <-ch:
		return body
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not finish", what)
		return nil
	}
}

func albumViewFromState(t *testing.T, s *Server, albumID string) map[string]any {
	t.Helper()
	for _, raw := range labelAlbums(t, s) {
		album := raw.(map[string]any)
		if album["id"] == albumID {
			return album
		}
	}
	t.Fatalf("album %s not in state", albumID)
	return nil
}

// Saved-pick loads into different albums run in parallel: the
// re-list happens outside the labelling mutex, so a load in flight
// neither blocks the state poll nor another album's load. A second
// load into the same album (or a pick start) is refused until the
// first lands.
func TestLabelPickLoadParallelAcrossAlbums(t *testing.T) {
	s, stub := newLabelTestServer(t)
	stub.setAlbums([]*photos.Album{
		{ID: "album-1", Title: "Trip A"},
		{ID: "album-2", Title: "Trip B"},
		{ID: "album-3", Title: "Trip C"},
	})
	pickAlbum(t, s, "album-1", 3)
	_, body := postJSON(t, s, "/api/label/albums/album-1/pick/save", `{"name":"Trip A pick"}`)
	savedID := body["saved"].(map[string]any)["id"].(string)

	// Hold the session re-list open so loads stay in flight.
	gate := make(chan struct{})
	var openOnce sync.Once
	openGate := func() { openOnce.Do(func() { close(gate) }) }
	defer openGate()
	stub.mu.Lock()
	stub.sessionGate = gate
	stub.sessionFetchEntered = make(chan string, 4)
	stub.mu.Unlock()
	waitFetch := func(what string) {
		t.Helper()
		select {
		case <-stub.sessionFetchEntered:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s never reached the session re-list", what)
		}
	}

	loadB := postJSONAsync(s, "/api/label/albums/album-2/pick/load", `{"savedId":"`+savedID+`"}`)
	waitFetch("the album-2 load")

	// The state poll is not blocked behind the load, and album-2
	// reads as loading while album-3 does not.
	if view := albumViewFromState(t, s, "album-2"); view["loading"] != true {
		t.Errorf("album-2 should read as loading, got %v", view)
	}
	if view := albumViewFromState(t, s, "album-3"); view["loading"] == true {
		t.Errorf("album-3 should not read as loading, got %v", view)
	}
	// A second load into the same album is refused, as is a pick
	// start (it would race the load's result).
	if _, body := postJSON(t, s, "/api/label/albums/album-2/pick/load", `{"savedId":"`+savedID+`"}`); body["ok"].(bool) {
		t.Error("a second load into the same album should be refused while one is in flight")
	}
	if _, body := postJSON(t, s, "/api/label/albums/album-2/pick/start", "{}"); body["ok"].(bool) {
		t.Error("pick start should be refused while a load is in flight into that album")
	}

	// A load into another album proceeds in parallel.
	loadC := postJSONAsync(s, "/api/label/albums/album-3/pick/load", `{"savedId":"`+savedID+`"}`)
	waitFetch("the album-3 load")

	openGate()
	for name, ch := range map[string]chan map[string]any{"album-2": loadB, "album-3": loadC} {
		body := waitBody(t, ch, "the "+name+" load")
		if !body["ok"].(bool) || body["count"].(float64) != 3 {
			t.Errorf("%s load = %v, want ok with 3 photos", name, body)
		}
	}
	for _, albumID := range []string{"album-2", "album-3"} {
		view := albumViewFromState(t, s, albumID)
		if view["pickedCount"].(float64) != 3 || view["loading"] == true {
			t.Errorf("%s after load = %v, want 3 picked and not loading", albumID, view)
		}
		if view["pickVersion"].(float64) < 1 {
			t.Errorf("%s pickVersion should have bumped on load, got %v", albumID, view["pickVersion"])
		}
	}
}

// A blank save name defaults to "<album title> - yyyy/mm/dd" with
// today's date (the page pre-fills the same), and a saved selection
// can be deleted from the labelling page — the trash control in the
// Load saved dialog — which removes it from the shared file.
func TestLabelPickSaveDefaultNameAndDelete(t *testing.T) {
	s, _ := newLabelTestServer(t)
	s.label.now = func() time.Time { return time.Date(2026, 12, 11, 21, 30, 0, 0, time.Local) }
	pickAlbum(t, s, "album-1", 3)
	status, body := postJSON(t, s, "/api/label/albums/album-1/pick/save", `{"name":""}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("save with blank name: status %d, body %v", status, body)
	}
	saved := body["saved"].(map[string]any)
	if saved["name"] != "Trip A - 2026/12/11" {
		t.Errorf("default save name = %v, want %q", saved["name"], "Trip A - 2026/12/11")
	}
	savedID := saved["id"].(string)
	if state := getLabelState(t, s); len(state["saved"].([]any)) != 1 {
		t.Fatalf("saved in state = %v, want 1", state["saved"])
	}
	// Rename from the dialog (the pencil, matching sort/diff):
	// blank refused, a real name lands in state and the shared file.
	if _, body := postJSON(t, s, "/api/label/saved/rename", `{"savedId":"`+savedID+`","name":"  "}`); body["ok"].(bool) {
		t.Error("renaming to a blank name should be refused")
	}
	if _, body := postJSON(t, s, "/api/label/saved/rename", `{"savedId":"`+savedID+`","name":"Renamed trip"}`); !body["ok"].(bool) {
		t.Fatalf("rename saved: %v", body)
	}
	if state := getLabelState(t, s); state["saved"].([]any)[0].(map[string]any)["name"] != "Renamed trip" {
		t.Errorf("saved after rename = %v, want Renamed trip", state["saved"])
	}

	status, body = postJSON(t, s, "/api/label/saved/delete", `{"savedId":"`+savedID+`"}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("delete saved: status %d, body %v", status, body)
	}
	if state := getLabelState(t, s); state["saved"] != nil && len(state["saved"].([]any)) != 0 {
		t.Errorf("saved in state after delete = %v, want none", state["saved"])
	}
	data, err := os.ReadFile(s.label.savedStore.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "Renamed trip") {
		t.Errorf("the shared saved file should no longer hold the deleted pick, got %s", data)
	}
	// Deleting again (or an unknown ID) is refused, and loading the
	// deleted selection fails instead of resurrecting it.
	if _, body := postJSON(t, s, "/api/label/saved/delete", `{"savedId":"`+savedID+`"}`); body["ok"].(bool) {
		t.Error("deleting a gone saved selection should be refused")
	}
	if _, body := postJSON(t, s, "/api/label/albums/album-2/pick/load", `{"savedId":"`+savedID+`"}`); body["ok"].(bool) {
		t.Error("loading a deleted saved selection should be refused")
	}
}

// waitLabelRunDone polls the run status until the run finishes.
func waitLabelRunDone(t *testing.T, s *Server) {
	t.Helper()
	for i := 0; i < 50; i++ {
		_, body := getJSON(t, s, "/api/label/run/status")
		if body["run"].(map[string]any)["done"].(bool) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the label run did not finish")
}

// planTexts returns one album's plan preview texts in order.
func planTexts(t *testing.T, s *Server, albumID string) []string {
	t.Helper()
	_, body := getJSON(t, s, "/api/label/plan/"+albumID)
	var texts []string
	for _, raw := range body["items"].([]any) {
		item := raw.(map[string]any)
		texts = append(texts, item["text"].(string))
	}
	return texts
}

// Edited label text is session-only browser state: the page sends
// its edits with the run request, scoped to that album, and the
// server stores nothing — the preview always defaults to folder
// names and a run without edits writes folder names.
func TestLabelEditedTextSessionOnly(t *testing.T) {
	s, stub := newLabelTestServer(t)
	pickAlbum(t, s, "album-1", 3)
	pickAlbum(t, s, "album-2", 3)

	// The preview defaults to folder names for both albums.
	for _, albumID := range []string{"album-1", "album-2"} {
		if texts := planTexts(t, s, albumID); strings.Join(texts, ",") != "2026-11-20,2026-11-21" {
			t.Errorf("%s plan texts = %v, want folder names", albumID, texts)
		}
	}

	// The run carries the session edits for album-1 only.
	status, body := postJSON(t, s, "/api/label/run/album-1",
		`{"texts":{"2026-11-20":"Beach day"}}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("run start: status %d, body %v", status, body)
	}
	waitLabelRunDone(t, s)
	if len(stub.enrichments) != 2 || stub.enrichments[0].text != "Beach day" ||
		stub.enrichments[1].text != "2026-11-21" {
		t.Fatalf("enrichments = %+v, want the edited text then the folder name", stub.enrichments)
	}

	// Nothing was persisted: the preview still defaults to folder
	// names after the run.
	if texts := planTexts(t, s, "album-1"); strings.Join(texts, ",") != "2026-11-20,2026-11-21" {
		t.Errorf("album-1 plan texts after the run = %v, want folder names (edits are not cached)", texts)
	}

	// A run with no edits writes folder names (the other album was
	// never edited), and empty/unknown edits are ignored.
	stub.enrichments = nil
	status, body = postJSON(t, s, "/api/label/run/album-2",
		`{"texts":{"2026-11-20":"   ","nope":"x"}}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("run start: status %d, body %v", status, body)
	}
	waitLabelRunDone(t, s)
	if len(stub.enrichments) != 2 || stub.enrichments[0].text != "2026-11-20" ||
		stub.enrichments[1].text != "2026-11-21" {
		t.Fatalf("enrichments = %+v, want folder names", stub.enrichments)
	}
}

// A cache/label-selections.json left by the old build (remembered
// matrix checkboxes, cached label texts) is ignored entirely:
// plan defaults come from membership alone, and the file is never
// read or rewritten.
func TestLabelLegacySelectionsFileIgnored(t *testing.T) {
	s, stub := newLabelTestServer(t)
	legacyPath := filepath.Join(filepath.Dir(s.label.store.Path()), "label-selections.json")
	legacy := fmt.Sprintf(`{"roots":{%q:{"album-1":["2026-11-21"]}},"texts":{%q:{"album-1":{"2026-11-20":"Beach day"}}}}`,
		s.rootDir, s.rootDir)
	if err := os.WriteFile(legacyPath, []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	pickAlbum(t, s, "album-1", 3)

	// Neither the remembered unchecked box nor the cached edit
	// applies: both folders are labelable rows with folder names.
	if texts := planTexts(t, s, "album-1"); strings.Join(texts, ",") != "2026-11-20,2026-11-21" {
		t.Errorf("plan texts = %v, want both folder names (legacy file ignored)", texts)
	}
	// A run with no session state labels both folders.
	status, body := postJSON(t, s, "/api/label/run/album-1", "{}")
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("run start: status %d, body %v", status, body)
	}
	waitLabelRunDone(t, s)
	if len(stub.enrichments) != 2 {
		t.Errorf("enrichments = %+v, want both labels (legacy unchecked ignored)", stub.enrichments)
	}
	// The legacy file is untouched.
	data, err := os.ReadFile(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != legacy {
		t.Errorf("legacy selections file was rewritten: %s", data)
	}
}

// There are no album tick boxes: a pick puts an album in the
// labelling set, and Clear removes the pick (and with it the
// plan). Clearing an unpicked album is a no-op; clearing while a
// pick is in flight is refused, since the pick would land right
// after and refill the album.
func TestLabelPickClear(t *testing.T) {
	s, _ := newLabelTestServer(t)
	pickAlbum(t, s, "album-1", 3)

	status, body := postJSON(t, s, "/api/label/albums/album-1/pick/clear", "{}")
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("clear: status %d, body %v", status, body)
	}
	if view := albumViewFromState(t, s, "album-1"); view["pickedCount"].(float64) != 0 {
		t.Errorf("pickedCount after clear = %v, want 0", view["pickedCount"])
	}
	if _, body := getJSON(t, s, "/api/label/plan/album-1"); body["picked"].(bool) {
		t.Errorf("plan after clear should report not picked, body %v", body)
	}
	// Clearing again (no pick) is a no-op, not an error.
	if _, body := postJSON(t, s, "/api/label/albums/album-1/pick/clear", "{}"); !body["ok"].(bool) {
		t.Errorf("clearing an unpicked album should be a no-op, body %v", body)
	}
	// A run with no pick is refused.
	if _, body := postJSON(t, s, "/api/label/run/album-1", "{}"); body["ok"].(bool) {
		t.Error("running an album with no pick should be refused")
	}

	// Mid-pick, clear is refused.
	if _, body := postJSON(t, s, "/api/label/albums/album-2/pick/start", "{}"); !body["ok"].(bool) {
		t.Fatalf("pick start: body %v", body)
	}
	if _, body := postJSON(t, s, "/api/label/albums/album-2/pick/clear", "{}"); body["ok"].(bool) {
		t.Error("clearing while a pick is in flight should be refused")
	}
}

func TestLabelSavedKindOverwriteAndRandomRefused(t *testing.T) {
	s, _ := newLabelTestServer(t)
	pickAlbum(t, s, "album-1", 3)
	_, body := postJSON(t, s, "/api/label/albums/album-1/pick/save", `{"name":"Trip"}`)
	saved := body["saved"].(map[string]any)
	if saved["kind"] != "album" {
		t.Fatalf("labelling save kind = %v, want album", saved["kind"])
	}
	savedID := saved["id"].(string)

	// Same name + kind, no decision: duplicate prompt data, no write.
	_, body = postJSON(t, s, "/api/label/albums/album-1/pick/save", `{"name":"Trip"}`)
	if body["ok"].(bool) || body["duplicate"] != true {
		t.Fatalf("duplicate save = %v, want duplicate prompt", body)
	}
	if existing := body["existing"].(map[string]any); existing["id"] != savedID {
		t.Errorf("existing = %v, want %s", existing, savedID)
	}
	// Overwrite keeps the ID; add-new keeps both.
	_, body = postJSON(t, s, "/api/label/albums/album-1/pick/save", `{"name":"Trip","decision":"overwrite"}`)
	if !body["ok"].(bool) || body["saved"].(map[string]any)["id"] != savedID {
		t.Fatalf("overwrite = %v, want same ID", body)
	}
	_, body = postJSON(t, s, "/api/label/albums/album-1/pick/save", `{"name":"Trip","decision":"add-new"}`)
	if !body["ok"].(bool) || body["saved"].(map[string]any)["id"] == savedID {
		t.Fatalf("add-new = %v, want a new ID", body)
	}

	// A random selection in the shared list cannot load as an album;
	// neither can an untagged one (ignored since Dec 12, 2026).
	for _, sel := range []savedselections.Selection{
		{ID: "rand-1", Name: "Random", Kind: savedselections.KindRandom, Items: labelItems()},
		{ID: "legacy-1", Name: "Legacy", Items: labelItems()},
	} {
		if _, _, err := s.label.savedStore.Save(sel, savedselections.DecisionAddNew); err != nil {
			t.Fatal(err)
		}
	}
	if _, body := postJSON(t, s, "/api/label/albums/album-2/pick/load", `{"savedId":"rand-1"}`); body["ok"].(bool) {
		t.Errorf("random selection should not load into an album: %v", body)
	}
	if _, body := postJSON(t, s, "/api/label/albums/album-2/pick/load", `{"savedId":"legacy-1"}`); body["ok"].(bool) {
		t.Errorf("untagged selection should not load into an album: %v", body)
	}
}
