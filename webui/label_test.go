package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jastribl/photosync/photos"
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
	missingAnchors      map[string]bool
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
		{ID: "1", Filename: "IMG_1.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-20T10:00:00Z"}},
		{ID: "2", Filename: "IMG_2.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-20T11:00:00Z"}},
		{ID: "3", Filename: "IMG_3.jpg", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-11-21T10:00:00Z"}},
	}
}

func newLabelTestServer(t *testing.T) (*Server, *stubPhotosClient) {
	t.Helper()
	root := labelRoot(t)
	s := newTestServer(t, root, suggest.NewStubClient())
	stub := &stubPhotosClient{
		albums: []*photos.Album{
			{ID: "album-1", Title: "Trip A"},
			{ID: "album-2", Title: "Trip B"},
		},
		sessionItems:   labelItems(),
		missingAnchors: map[string]bool{},
	}
	s.photos = stub
	dir := t.TempDir()
	s.label = newLabelState(
		filepath.Join(dir, "saved-picker-sessions.json"),
		filepath.Join(dir, "label-selections.json"),
		filepath.Join(dir, "albums.json"),
		filepath.Join(dir, "hidden-albums.json"),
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
	status, body = getJSON(t, s, "/api/label/albums/"+albumID+"/pick/status")
	if status != http.StatusOK || !body["ok"].(bool) || !body["done"].(bool) {
		t.Fatalf("pick status: status %d, body %v", status, body)
	}
	if body["count"].(float64) != float64(wantCount) {
		t.Fatalf("pick count = %v, want %d", body["count"], wantCount)
	}
}

func TestLabelStateListsAlbumsAndChecksAll(t *testing.T) {
	s, _ := newLabelTestServer(t)
	albums := labelAlbums(t, s)
	if len(albums) != 2 {
		t.Fatalf("albums = %d, want 2", len(albums))
	}
	state := getLabelState(t, s)
	checked := state["checked"].(map[string]any)
	for _, albumID := range []string{"album-1", "album-2"} {
		byFolder := checked[albumID].(map[string]any)
		for _, folderID := range []string{"2026-11-20", "2026-11-21"} {
			if byFolder[folderID] != true {
				t.Errorf("album %s folder %s should start checked, got %v", albumID, folderID, byFolder[folderID])
			}
		}
	}
	if state["usage"].(map[string]any)["limit"].(float64) != 10000 {
		t.Errorf("usage limit = %v, want 10000", state["usage"])
	}
}

func TestLabelMatrixPersistsAcrossServers(t *testing.T) {
	s, _ := newLabelTestServer(t)
	// Uncheck one folder for one album only.
	status, body := postJSON(t, s, "/api/label/matrix", `{"albumId":"album-1","folderIds":["2026-11-20"],"checked":false}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("matrix: status %d, body %v", status, body)
	}
	checked := getLabelState(t, s)["checked"].(map[string]any)
	if checked["album-1"].(map[string]any)["2026-11-20"] != false {
		t.Error("the unchecked box should read back unchecked")
	}
	if checked["album-1"].(map[string]any)["2026-11-21"] != true {
		t.Error("the other folder in the same album should stay checked")
	}
	if checked["album-2"].(map[string]any)["2026-11-20"] != true {
		t.Error("the same folder in the other album should stay checked")
	}
	// The choice survives the server stopping: a new server with the
	// same root dir and the same selections file reads it back.
	selectionsPath := s.label.selectionsPath
	savedPath := s.label.savedPath
	albumsPath := s.label.albumsPath
	hiddenPath := s.label.hiddenPath
	usagePath := s.label.usagePath
	root := s.rootDir
	s2 := newTestServer(t, root, suggest.NewStubClient())
	s2.photos = &stubPhotosClient{albums: []*photos.Album{{ID: "album-1", Title: "Trip A"}, {ID: "album-2", Title: "Trip B"}}, missingAnchors: map[string]bool{}}
	s2.label = newLabelState(savedPath, selectionsPath, albumsPath, hiddenPath, usagePath)
	waitAlbumsRefreshed(t, s2) // the cached list refreshes in the background
	checked = getLabelState(t, s2)["checked"].(map[string]any)
	if checked["album-1"].(map[string]any)["2026-11-20"] != false {
		t.Error("the unchecked box should still be unchecked on a fresh server")
	}
}

func TestLabelPlanPreview(t *testing.T) {
	s, _ := newLabelTestServer(t)
	pickAlbum(t, s, "album-1", 3)
	// Select the album first: the plan is per selected album.
	status, body := postJSON(t, s, "/api/label/albums/album-1/select", `{"selected":true}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("select: status %d, body %v", status, body)
	}
	status, body = getJSON(t, s, "/api/label/plan/album-1")
	if status != http.StatusOK || !body["ok"].(bool) || !body["picked"].(bool) {
		t.Fatalf("plan: status %d, body %v", status, body)
	}
	items := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("plan items = %d, want 2", len(items))
	}
	first := items[0].(map[string]any)
	if first["text"] != "2026-11-20" || first["anchor"] != "IMG_3.jpg" {
		t.Errorf("the first label should go after IMG_3.jpg (the next folder's oldest photo), got %v", first)
	}
	second := items[1].(map[string]any)
	if second["text"] != "2026-11-21" || second["front"] != true {
		t.Errorf("the last folder's label should go at the front, got %v", second)
	}
	// Uncheck the first folder: its label leaves the plan, and the
	// second label stays at the front (its anchor chain is untouched).
	status, body = postJSON(t, s, "/api/label/matrix", `{"albumId":"album-1","folderIds":["2026-11-20"],"checked":false}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("matrix: status %d, body %v", status, body)
	}
	status, body = getJSON(t, s, "/api/label/plan/album-1")
	items = body["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["text"] != "2026-11-21" {
		t.Errorf("after unchecking, the plan should hold only the second label, got %v", items)
	}
}

func TestLabelPlanSkipsFolderWithNoPhotosInAlbum(t *testing.T) {
	s, stub := newLabelTestServer(t)
	// The pick holds only the first folder's photos: the second
	// folder has nothing in the album, so its label is skipped in
	// the preview instead of silently dropped.
	stub.sessionItems = labelItems()[:2]
	pickAlbum(t, s, "album-1", 2)
	_, body := getJSON(t, s, "/api/label/plan/album-1")
	items := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("plan items = %d, want 2 (one added, one skipped)", len(items))
	}
	second := items[1].(map[string]any)
	if second["text"] != "2026-11-21" || second["skipped"] != true {
		t.Errorf("the folder with no photos in the album should be skipped in the preview, got %v", second)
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
	// The save is in the shared file, so findmissing would see it too.
	savedPath := s.label.savedPath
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

	status, body = postJSON(t, s, "/api/label/saved/delete", `{"savedId":"`+savedID+`"}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("delete saved: status %d, body %v", status, body)
	}
	if state := getLabelState(t, s); state["saved"] != nil && len(state["saved"].([]any)) != 0 {
		t.Errorf("saved in state after delete = %v, want none", state["saved"])
	}
	data, err := os.ReadFile(s.label.savedPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "Trip A - 2026/12/11") {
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
		if edited, _ := item["edited"].(bool); edited {
			t.Errorf("plan item %v marked edited; the server preview holds no session edits", item)
		}
		texts = append(texts, item["text"].(string))
	}
	return texts
}

// Edited label text is session-only browser state: the page sends
// its edits with the run request, scoped to that album, and the
// server stores nothing — the preview always defaults to folder
// names, a run without edits writes folder names, and no edit ever
// lands in the selections file.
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

	// Nothing was persisted: the preview still defaults, and the
	// selections file holds no label text.
	if texts := planTexts(t, s, "album-1"); strings.Join(texts, ",") != "2026-11-20,2026-11-21" {
		t.Errorf("album-1 plan texts after the run = %v, want folder names (edits are not cached)", texts)
	}
	if data, err := os.ReadFile(s.label.selectionsPath); err == nil {
		if strings.Contains(string(data), "Beach day") || strings.Contains(string(data), `"texts"`) {
			t.Errorf("selections file holds label text, want matrix state only: %s", data)
		}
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

// A selections file written by the old build, with edited label
// texts cached in it, loads gracefully: the texts are ignored (the
// plan defaults to folder names), the matrix choices still apply,
// and the next save drops the texts from the file.
func TestLabelLegacyCachedTextsIgnored(t *testing.T) {
	s, _ := newLabelTestServer(t)
	legacy := fmt.Sprintf(`{"roots":{%q:{"album-1":["2026-11-21"]}},"texts":{%q:{"album-1":{"2026-11-20":"Beach day"}}}}`,
		s.rootDir, s.rootDir)
	if err := os.WriteFile(s.label.selectionsPath, []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	pickAlbum(t, s, "album-1", 3)

	// The cached edit is not applied; the unchecked box still is.
	if texts := planTexts(t, s, "album-1"); strings.Join(texts, ",") != "2026-11-20" {
		t.Errorf("plan texts = %v, want just the checked folder's name, no cached edit", texts)
	}
	checked := getLabelState(t, s)["checked"].(map[string]any)
	if checked["album-1"].(map[string]any)["2026-11-21"] != false {
		t.Error("the remembered unchecked box should still apply")
	}

	// The next matrix save drops the legacy texts from the file.
	status, body := postJSON(t, s, "/api/label/matrix",
		`{"albumId":"album-1","folderIds":["2026-11-21"],"checked":true}`)
	if status != http.StatusOK || !body["ok"].(bool) {
		t.Fatalf("matrix: status %d, body %v", status, body)
	}
	data, err := os.ReadFile(s.label.selectionsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "Beach day") || strings.Contains(string(data), `"texts"`) {
		t.Errorf("selections file still holds legacy label text after save: %s", data)
	}
}
