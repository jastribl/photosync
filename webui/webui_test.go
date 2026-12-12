package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jastribl/photosync/suggest"
	"github.com/jastribl/photosync/testutil"
)

// countingClient wraps a PlacesClient and counts SearchNearby calls, so
// tests can prove folders are loaded lazily and only once.
type countingClient struct {
	inner suggest.PlacesClient
	calls int
}

func (c *countingClient) SearchNearby(ctx context.Context, lat, lng, radiusM float64, maxResults int) ([]suggest.Place, error) {
	c.calls++
	return c.inner.SearchNearby(ctx, lat, lng, radiusM, maxResults)
}

// fixtureRoot builds a root dir with two date folders (two clusters
// each), one folder with no GPS, and one non-date folder (ignored).
func fixtureRoot(t *testing.T) (root string, places *countingClient) {
	t.Helper()
	root = t.TempDir()
	day1 := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	d1 := filepath.Join(root, "2026-11-27")
	if err := os.Mkdir(d1, 0755); err != nil {
		t.Fatal(err)
	}
	testutil.WritePhoto(t, d1, "a.jpg", 41.0082, 28.9784, day1.Add(19*time.Hour+30*time.Minute))
	testutil.WritePhoto(t, d1, "b.jpg", 41.0082, 28.9784, day1.Add(19*time.Hour+32*time.Minute))
	testutil.WritePhoto(t, d1, "c.jpg", 41.0082, 28.9784, day1.Add(21*time.Hour))
	day2 := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	d2 := filepath.Join(root, "2026-11-28")
	if err := os.Mkdir(d2, 0755); err != nil {
		t.Fatal(err)
	}
	testutil.WritePhoto(t, d2, "a.jpg", 37.7749, -122.4194, day2.Add(12*time.Hour))
	testutil.WritePhoto(t, d2, "b.jpg", 37.7749, -122.4194, day2.Add(13*time.Hour+30*time.Minute))
	noGPS := filepath.Join(root, "2026-11-29")
	if err := os.Mkdir(noGPS, 0755); err != nil {
		t.Fatal(err)
	}
	testutil.WritePhoto(t, noGPS, "a.jpg", 0, 0, day2.Add(12*time.Hour))
	if err := os.Mkdir(filepath.Join(root, "notes"), 0755); err != nil {
		t.Fatal(err)
	}
	places = &countingClient{inner: suggest.NewStubClient()}
	return root, places
}

func newTestServer(t *testing.T, root string, places suggest.PlacesClient) *Server {
	t.Helper()
	cfg := suggest.Config{
		RootDir:   root,
		TimeGap:   45 * time.Minute,
		DistanceM: 100,
		RadiusM:   200,
		Places:    places,
	}
	s, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	s.prefsPath = filepath.Join(t.TempDir(), "preferences.json")
	t.Cleanup(func() { s.Cleanup() })
	return s
}

func getJSON(t *testing.T, s *Server, path string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	resp := rec.Result()
	defer resp.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil && resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET %s: decode: %v", path, err)
	}
	return resp.StatusCode, body
}

func postJSON(t *testing.T, s *Server, path, payload string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	resp := rec.Result()
	defer resp.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("POST %s: decode: %v", path, err)
	}
	return resp.StatusCode, body
}

func TestStateListsDateFoldersOnly(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	status, body := getJSON(t, s, "/api/state")
	if status != http.StatusOK {
		t.Fatalf("state status = %d", status)
	}
	folders, ok := body["folders"].([]any)
	if !ok || len(folders) != 3 {
		t.Fatalf("folders = %v, want 3 date folders", body["folders"])
	}
	names := []string{}
	for _, f := range folders {
		names = append(names, f.(map[string]any)["name"].(string))
	}
	if want := "2026-11-27,2026-11-28,2026-11-29"; strings.Join(names, ",") != want {
		t.Errorf("folder names = %v, want %s", names, want)
	}
}

func TestNamedFoldersStartRenamed(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"2026-11-27", "2026-11-28 - Dumpling Kitchen", "2026-11-29 - "} {
		if err := os.Mkdir(filepath.Join(root, name), 0755); err != nil {
			t.Fatal(err)
		}
	}
	s := newTestServer(t, root, suggest.NewStubClient())
	status, body := getJSON(t, s, "/api/state")
	if status != http.StatusOK {
		t.Fatalf("state status = %d", status)
	}
	folders, ok := body["folders"].([]any)
	if !ok || len(folders) != 3 {
		t.Fatalf("folders = %v, want 3", body["folders"])
	}
	got := map[string]string{}
	for _, f := range folders {
		m := f.(map[string]any)
		got[m["name"].(string)] = m["status"].(string)
	}
	want := map[string]string{
		"2026-11-27":                    "pending",
		"2026-11-28 - Dumpling Kitchen": "renamed",
		"2026-11-29 - ":                 "pending", // dash with no description is still bare
	}
	for name, wantStatus := range want {
		if got[name] != wantStatus {
			t.Errorf("folder %q status = %q, want %q", name, got[name], wantStatus)
		}
	}
	// A named folder added later by refresh starts renamed too.
	if err := os.Mkdir(filepath.Join(root, "2026-11-30 - Sourdough Bakery"), 0755); err != nil {
		t.Fatal(err)
	}
	status, body = postJSON(t, s, "/api/refresh", "")
	if status != http.StatusOK {
		t.Fatalf("refresh status = %d", status)
	}
	folders = body["folders"].([]any)
	for _, f := range folders {
		m := f.(map[string]any)
		if m["name"] == "2026-11-30 - Sourdough Bakery" && m["status"] != "renamed" {
			t.Errorf("refreshed folder status = %q, want renamed", m["status"])
		}
	}
}

func TestCandidatesCarryPlaceID(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	clusters, ok := body["clusters"].([]any)
	if !ok || len(clusters) == 0 {
		t.Fatalf("clusters = %v, want at least 1", body["clusters"])
	}
	first := clusters[0].(map[string]any)
	candidates, ok := first["candidates"].([]any)
	if !ok || len(candidates) == 0 {
		t.Fatalf("candidates = %v, want at least 1", first["candidates"])
	}
	// The page builds each candidate's Google Maps link from this ID,
	// so every candidate must carry one.
	for _, c := range candidates {
		m := c.(map[string]any)
		if id, ok := m["id"].(string); !ok || id == "" {
			t.Errorf("candidate %v has no place ID, want a non-empty id", m["name"])
		}
	}
	if id := candidates[0].(map[string]any)["id"]; id != "stub-1" {
		t.Errorf("first candidate id = %v, want stub-1", id)
	}
}

// countPhotos counts the photos across all clusters in a folder
// detail response.
func countPhotos(body map[string]any) int {
	clusters, ok := body["clusters"].([]any)
	if !ok {
		return 0
	}
	n := 0
	for _, c := range clusters {
		photos, _ := c.(map[string]any)["photos"].([]any)
		n += len(photos)
	}
	return n
}

func TestRefreshReloadsMovedPhotos(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	// Open 2026-11-27 (3 photos) so its clusters are cached.
	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	if n := countPhotos(body); n != 3 {
		t.Fatalf("photos in 2026-11-27 = %d, want 3", n)
	}
	// Move one photo to 2026-11-28 (2 photos).
	if err := os.Rename(filepath.Join(root, "2026-11-27", "c.jpg"), filepath.Join(root, "2026-11-28", "c.jpg")); err != nil {
		t.Fatal(err)
	}
	// Refresh, then re-open both folders: the moved photo must show
	// in its new folder and be gone from the old one.
	if status, _ := postJSON(t, s, "/api/refresh", ""); status != http.StatusOK {
		t.Fatalf("refresh status = %d", status)
	}
	status, body = getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	if n := countPhotos(body); n != 2 {
		t.Errorf("photos in 2026-11-27 after move = %d, want 2", n)
	}
	status, body = getJSON(t, s, "/api/folders/2026-11-28")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	if n := countPhotos(body); n != 3 {
		t.Errorf("photos in 2026-11-28 after move = %d, want 3", n)
	}
}

func TestRefreshKeepsPicksWhenNothingMoved(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	if status, body := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"place","placeIndex":0}`); status != http.StatusOK {
		t.Fatalf("pick status = %d: %v", status, body)
	}
	// Refresh with nothing moved must not drop the pick: the folder's
	// file listing is unchanged, so its cached clusters stay.
	if status, _ := postJSON(t, s, "/api/refresh", ""); status != http.StatusOK {
		t.Fatalf("refresh status = %d", status)
	}
	status, body = getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	picks, ok := body["picks"].([]any)
	if !ok || len(picks) == 0 {
		t.Fatalf("picks = %v, want at least 1", body["picks"])
	}
	if mode := picks[0].(map[string]any)["mode"]; mode != "place" {
		t.Errorf("pick mode after refresh = %v, want place", mode)
	}
}

func TestFolderLoadIsLazyAndOnce(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	if places.calls != 0 {
		t.Fatalf("calls = %d before any folder opened, want 0", places.calls)
	}
	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	// Two clusters in folder 0, one Places call each.
	if places.calls != 2 {
		t.Errorf("calls = %d after first open, want 2", places.calls)
	}
	clusters, ok := body["clusters"].([]any)
	if !ok || len(clusters) != 2 {
		t.Fatalf("clusters = %v, want 2", body["clusters"])
	}
	first := clusters[0].(map[string]any)
	candidates, ok := first["candidates"].([]any)
	if !ok || len(candidates) != suggest.DefaultMaxResults {
		t.Fatalf("candidates = %v, want the %d stub places", first["candidates"], suggest.DefaultMaxResults)
	}
	if name := candidates[0].(map[string]any)["name"]; name != "Stub Restaurant" {
		t.Errorf("first candidate = %v, want Stub Restaurant", name)
	}
	if typ := candidates[0].(map[string]any)["type"]; typ != "restaurant" {
		t.Errorf("first candidate type = %v, want restaurant", typ)
	}
	photos, ok := first["photos"].([]any)
	if !ok || len(photos) != 2 {
		t.Fatalf("photos in first cluster = %v, want 2", first["photos"])
	}
	// Reopening must not call Places again.
	if _, _ = getJSON(t, s, "/api/folders/2026-11-27"); places.calls != 2 {
		t.Errorf("calls = %d after reopen, want still 2", places.calls)
	}
}

func TestPickPlaceAndConfirmRenames(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)

	status, _ := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"place","placeIndex":0}`)
	if status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	status, body := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":1,"mode":"place","placeIndex":1}`)
	if status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	if got := body["proposedName"]; got != "2026-11-27 - Stub Restaurant, Stub Cafe" {
		t.Fatalf("proposedName = %q, want the two picks in cluster order", got)
	}
	status, body = postJSON(t, s, "/api/folders/2026-11-27/confirm", `{}`)
	if status != http.StatusOK {
		t.Fatalf("confirm status = %d: %v", status, body)
	}
	if body["renamed"] != true || body["newName"] != "2026-11-27 - Stub Restaurant, Stub Cafe" {
		t.Fatalf("confirm body = %v", body)
	}
	if _, err := os.Stat(filepath.Join(root, "2026-11-27 - Stub Restaurant, Stub Cafe")); err != nil {
		t.Errorf("renamed folder missing on disk: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "2026-11-27")); !os.IsNotExist(err) {
		t.Errorf("old folder still exists")
	}
	status, body = getJSON(t, s, "/api/state")
	folders := body["folders"].([]any)
	if folders[0].(map[string]any)["status"] != "renamed" {
		t.Errorf("folder status = %v, want renamed", folders[0].(map[string]any)["status"])
	}
}

func TestPickCustomRejectsBareYesNo(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	for _, bad := range []string{"y", "yes", "n", "no", "Y"} {
		status, body := postJSON(t, s, "/api/folders/2026-11-27/pick", fmt.Sprintf(`{"cluster":0,"mode":"custom","name":%q}`, bad))
		if status != http.StatusBadRequest {
			t.Errorf("custom name %q: status = %d, want 400: %v", bad, status, body)
		}
	}
	status, body := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"custom","name":"My Cafe"}`)
	if status != http.StatusOK {
		t.Fatalf("custom pick status = %d: %v", status, body)
	}
	if got := body["proposedName"]; got != "2026-11-27 - My Cafe" {
		t.Errorf("proposedName = %q, want the custom name", got)
	}
}

func TestPickSkipAndSkipFolder(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	status, body := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"skip"}`)
	if status != http.StatusOK {
		t.Fatalf("skip pick status = %d", status)
	}
	if got := body["proposedName"]; got != "" {
		t.Errorf("proposedName = %q after skipping the only picked cluster, want empty", got)
	}
	status, body = postJSON(t, s, "/api/folders/2026-11-27/confirm", `{}`)
	if status != http.StatusBadRequest {
		t.Errorf("confirm with no picks: status = %d, want 400", status)
	}
	status, _ = postJSON(t, s, "/api/folders/2026-11-27/skip", `{}`)
	if status != http.StatusOK {
		t.Fatalf("skip folder status = %d", status)
	}
	status, body = getJSON(t, s, "/api/state")
	if body["folders"].([]any)[0].(map[string]any)["status"] != "skipped" {
		t.Errorf("folder status = %v, want skipped", body["folders"])
	}
}

func TestConfirmEditedName(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	// Pick something first; the edited name below replaces it.
	if status, _ := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"place","placeIndex":0}`); status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	status, body := postJSON(t, s, "/api/folders/2026-11-27/confirm", `{"name":"2026-11-27 - My Edited Place"}`)
	if status != http.StatusOK {
		t.Fatalf("confirm status = %d: %v", status, body)
	}
	if body["newName"] != "2026-11-27 - My Edited Place" {
		t.Fatalf("newName = %v, want the edited name", body["newName"])
	}
	if _, err := os.Stat(filepath.Join(root, "2026-11-27 - My Edited Place")); err != nil {
		t.Errorf("renamed folder missing on disk: %v", err)
	}
}

func TestConfirmEditedNameValidatesDateAndCaps(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	if status, _ := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"place","placeIndex":0}`); status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	// Wrong date prefix.
	status, _ := postJSON(t, s, "/api/folders/2026-11-27/confirm", `{"name":"2026-12-25 - Christmas"}`)
	if status != http.StatusBadRequest {
		t.Errorf("wrong-date edit: status = %d, want 400", status)
	}
	// No description at all.
	status, _ = postJSON(t, s, "/api/folders/2026-11-27/confirm", `{"name":"2026-11-27"}`)
	if status != http.StatusBadRequest {
		t.Errorf("date-only edit: status = %d, want 400", status)
	}
	// Over-long edit: capped at 255 bytes, flagged as truncated.
	long := "2026-11-27 - " + strings.Repeat("a", 300)
	status, body := postJSON(t, s, "/api/folders/2026-11-27/confirm", fmt.Sprintf(`{"name":%q}`, long))
	if status != http.StatusOK {
		t.Fatalf("long edit: status = %d: %v", status, body)
	}
	if body["truncated"] != true {
		t.Errorf("truncated = %v, want true", body["truncated"])
	}
	newName := body["newName"].(string)
	if len(newName) > suggest.MaxFolderNameBytes {
		t.Errorf("newName is %d bytes, over the %d cap", len(newName), suggest.MaxFolderNameBytes)
	}
	if _, err := os.Stat(filepath.Join(root, newName)); err != nil {
		t.Errorf("capped folder missing on disk: %v", err)
	}
}

func TestConfirmEditedNameReplacesSlash(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	if status, _ := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"place","placeIndex":0}`); status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	// A slash cannot appear in a folder name at all — on macOS it
	// is the path separator, so the rename used to fail as if the
	// name were a subdirectory that does not exist. It is now
	// replaced with " - ", the rename succeeds, and the response
	// says so (without also claiming the name was shortened).
	status, body := postJSON(t, s, "/api/folders/2026-11-27/confirm", `{"name":"2026-11-27 - Zübeyir Ocakbaşı/Taksim"}`)
	if status != http.StatusOK {
		t.Fatalf("confirm status = %d: %v", status, body)
	}
	if body["sanitized"] != true {
		t.Errorf("sanitized = %v, want true", body["sanitized"])
	}
	if body["truncated"] != false {
		t.Errorf("truncated = %v, want false — the name fits, only the slash changed", body["truncated"])
	}
	if body["newName"] != "2026-11-27 - Zübeyir Ocakbaşı - Taksim" {
		t.Errorf("newName = %v, want the slash replaced with \" - \"", body["newName"])
	}
	if _, err := os.Stat(filepath.Join(root, "2026-11-27 - Zübeyir Ocakbaşı - Taksim")); err != nil {
		t.Errorf("renamed folder missing on disk: %v", err)
	}
}

func TestReopenSkippedFolder(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	// Open the folder, then skip it: it leaves the queue.
	if status, _ := getJSON(t, s, "/api/folders/2026-11-27"); status != http.StatusOK {
		t.Fatalf("open status = %d", status)
	}
	if status, _ := postJSON(t, s, "/api/folders/2026-11-27/skip", `{}`); status != http.StatusOK {
		t.Fatalf("skip status = %d", status)
	}
	status, body := getJSON(t, s, "/api/state")
	if body["folders"].([]any)[0].(map[string]any)["status"] != "skipped" {
		t.Fatalf("folder status = %v, want skipped", body["folders"])
	}
	// Reopening puts it back to pending, with its cached clusters
	// still there — no fresh Places search — and it can be renamed.
	callsBeforeReopen := places.calls
	status, body = getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("reopen status = %d: %v", status, body)
	}
	if body["status"] != "pending" {
		t.Errorf("status = %v, want pending", body["status"])
	}
	if n := countPhotos(body); n != 3 {
		t.Errorf("photos = %d, want 3", n)
	}
	if places.calls != callsBeforeReopen {
		t.Errorf("calls = %d, want %d — reopening a skipped folder reuses its cached clusters", places.calls, callsBeforeReopen)
	}
	if status, body := postJSON(t, s, "/api/folders/2026-11-27/confirm", `{"name":"2026-11-27 - Stub Restaurant"}`); status != http.StatusOK || body["renamed"] != true {
		t.Fatalf("confirm after reopen = %d %v", status, body)
	}
}

func TestClustersCarryCenter(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	clusters := body["clusters"].([]any)
	if len(clusters) != 2 {
		t.Fatalf("clusters = %d, want 2", len(clusters))
	}
	// The fixture's 2026-11-27 photos are all at 41.0082, 28.9784
	// (Sultanahmet, Istanbul), so both clusters center there — the
	// point the page links to Google Maps. Compared with a small
	// tolerance: the centroid arithmetic leaves the last bits of
	// the longitude inexact (28.978399999999997).
	for i, c := range clusters {
		cl := c.(map[string]any)
		lat, _ := cl["centerLat"].(float64)
		lng, _ := cl["centerLong"].(float64)
		if math.Abs(lat-41.0082) > 1e-6 || math.Abs(lng-28.9784) > 1e-6 {
			t.Errorf("cluster %d center = %v, %v, want 41.0082, 28.9784", i, lat, lng)
		}
	}
}

func TestReopenFolderUsesLookupCache(t *testing.T) {
	root, places := fixtureRoot(t)
	cachePath := filepath.Join(t.TempDir(), "places-lookups.json")
	cached := suggest.CachingClient(places, cachePath)
	s := newTestServer(t, root, cached)

	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	// One call, not two: both clusters are at the same point
	// (41.0082, 28.9784), so the second cluster's search is the
	// first cluster's cached lookup.
	if places.calls != 1 {
		t.Fatalf("calls after first open = %d, want 1 (both clusters share one location)", places.calls)
	}
	// Rename, then reopen: the fresh search hits the cache, so no
	// new API calls happen — and the candidates are still there.
	if status, body := postJSON(t, s, "/api/folders/2026-11-27/confirm", `{"name":"2026-11-27 - Stub Restaurant"}`); status != http.StatusOK || body["renamed"] != true {
		t.Fatalf("confirm = %d %v", status, body)
	}
	status, body = getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("reopen status = %d: %v", status, body)
	}
	if places.calls != 1 {
		t.Errorf("calls after reopen = %d, want 1 — the reopen must reuse the cached lookups", places.calls)
	}
	clusters := body["clusters"].([]any)
	for i, c := range clusters {
		if len(c.(map[string]any)["candidates"].([]any)) == 0 {
			t.Errorf("cluster %d has no candidates after reopen", i)
		}
	}
}

func TestNoGPSFolder(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	status, body := getJSON(t, s, "/api/folders/2026-11-29")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d", status)
	}
	if body["status"] != "no-gps" {
		t.Errorf("status = %v, want no-gps", body["status"])
	}
	if places.calls != 0 {
		t.Errorf("calls = %d, want 0 — no Places lookup for a folder with no GPS", places.calls)
	}
}

func TestThumbServesJPEGAndPlaceholderForHEIC(t *testing.T) {
	root, places := fixtureRoot(t)
	// A fake HEIC file in folder 0: no converter on Linux, so it must
	// degrade to a placeholder, not an error.
	if err := os.WriteFile(filepath.Join(root, "2026-11-27", "fake.heic"), []byte("not a real heic"), 0644); err != nil {
		t.Fatal(err)
	}
	s := newTestServer(t, root, places)

	req := httptest.NewRequest(http.MethodGet, "/api/thumb/2026-11-27/a.jpg", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	resp := rec.Result()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("jpeg thumb status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("jpeg thumb content-type = %q, want image/jpeg", ct)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/thumb/2026-11-27/fake.heic", nil)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	resp = rec.Result()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("heic thumb status = %d, want 200 with a placeholder", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "svg") {
		t.Errorf("heic thumb content-type = %q, want an SVG placeholder", ct)
	}
}

func TestThumbRejectsTraversal(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	// A request that tries to climb out of the root must never serve a
	// file: the mux cleans the path, so this lands on a 404/redirect,
	// never a 200 with content.
	for _, path := range []string{
		"/api/thumb/2026-11-27/..%2F..%2Fconfig.json",
		"/api/thumb/2026-11-27/%2E%2E%2Fsecret.txt",
		"/api/thumb/2026-11-27/nonexistent.jpg",
		"/api/thumb/2026-12-31/a.jpg",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		resp := rec.Result()
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Errorf("GET %s: status 200, want it rejected (body %q)", path, string(body))
		}
	}
}

func TestThumbConversionUsesCache(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	conversions := 0
	var sizes []int
	s.convertImage = func(src, dst string, sizePx int) error {
		conversions++
		sizes = append(sizes, sizePx)
		return os.WriteFile(dst, []byte("fake jpeg"), 0644)
	}
	s.hasSips = true
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/thumb/2026-11-27/a.jpg", nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		resp := rec.Result()
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("thumb status = %d on request %d", resp.StatusCode, i)
		}
	}
	if conversions != 1 {
		t.Errorf("conversions = %d, want 1 — the second request should hit the cache", conversions)
	}
	// The lightbox asks for the larger size: a separate cache entry,
	// converted once at the larger size.
	req := httptest.NewRequest(http.MethodGet, "/api/thumb/2026-11-27/a.jpg?size=large", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	resp := rec.Result()
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("large thumb status = %d", resp.StatusCode)
	}
	if conversions != 2 || len(sizes) != 2 || sizes[1] != largeSize {
		t.Errorf("conversions = %d sizes = %v, want a second conversion at %d", conversions, sizes, largeSize)
	}
}

func TestCleanupRemovesThumbDir(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	if _, err := os.Stat(s.thumbDir); err != nil {
		t.Fatalf("thumb dir missing after NewServer: %v", err)
	}
	if err := os.WriteFile(filepath.Join(s.thumbDir, "x.jpg"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := s.Cleanup(); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if _, err := os.Stat(s.thumbDir); !os.IsNotExist(err) {
		t.Errorf("thumb dir still exists after Cleanup")
	}
}

// makeTestMOV generates a small H.264 .mov with creation_time and
// location metadata, the way an iPhone clip carries them. It skips
// the test when ffmpeg is not installed.
func makeTestMOV(t *testing.T, dir, name string, taken time.Time) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	path := filepath.Join(dir, name)
	cmd := exec.Command("ffmpeg", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=320x240:rate=10",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-metadata", "creation_time="+taken.Format("2006-01-02T15:04:05Z"),
		"-metadata", "location=+41.0082+028.9784/",
		"-y", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
}

func getRaw(t *testing.T, s *Server, path string) (int, string, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	resp := rec.Result()
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Content-Type"), body
}

func TestVideoInClusterPlays(t *testing.T) {
	root := t.TempDir()
	day := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	d := filepath.Join(root, "2026-11-27")
	if err := os.Mkdir(d, 0755); err != nil {
		t.Fatal(err)
	}
	testutil.WritePhoto(t, d, "a.jpg", 41.0082, 28.9784, day.Add(19*time.Hour+30*time.Minute))
	testutil.WritePhoto(t, d, "b.jpg", 41.0082, 28.9784, day.Add(19*time.Hour+32*time.Minute))
	makeTestMOV(t, d, "clip.mov", day.Add(19*time.Hour+31*time.Minute))
	s := newTestServer(t, root, &countingClient{inner: suggest.NewStubClient()})
	if !s.hasFFmpeg {
		t.Fatal("expected ffmpeg on this machine")
	}

	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	clusters := body["clusters"].([]any)
	if len(clusters) != 1 {
		t.Fatalf("clusters = %d, want 1 — the clip belongs with the photos", len(clusters))
	}
	photos := clusters[0].(map[string]any)["photos"].([]any)
	if len(photos) != 3 {
		t.Fatalf("photos = %d, want 3 (2 photos + the clip)", len(photos))
	}
	var clip map[string]any
	for _, p := range photos {
		if p.(map[string]any)["name"] == "clip.mov" {
			clip = p.(map[string]any)
		}
	}
	if clip == nil {
		t.Fatal("clip.mov not in the cluster")
	}
	if clip["isVideo"] != true {
		t.Errorf("isVideo = %v, want true", clip["isVideo"])
	}
	if clip["video"] == "" || clip["video"] == nil {
		t.Fatalf("video URL empty, want a playable URL: %v", clip)
	}
	if dur, ok := clip["durationSec"].(float64); !ok || dur < 1.5 || dur > 2.5 {
		t.Errorf("durationSec = %v, want ~2", clip["durationSec"])
	}
	// The playable MP4 serves as video/mp4.
	status, ct, _ := getRaw(t, s, clip["video"].(string))
	if status != http.StatusOK {
		t.Fatalf("video status = %d", status)
	}
	if !strings.HasPrefix(ct, "video/mp4") {
		t.Errorf("video content-type = %q, want video/mp4", ct)
	}
	// The poster frame serves as a JPEG.
	status, ct, _ = getRaw(t, s, "/api/thumb/2026-11-27/clip.mov")
	if status != http.StatusOK {
		t.Fatalf("poster status = %d", status)
	}
	if ct != "image/jpeg" {
		t.Errorf("poster content-type = %q, want image/jpeg", ct)
	}
}

func TestVideoWithoutFFmpegDegrades(t *testing.T) {
	root := t.TempDir()
	day := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	d := filepath.Join(root, "2026-11-27")
	if err := os.Mkdir(d, 0755); err != nil {
		t.Fatal(err)
	}
	testutil.WritePhoto(t, d, "a.jpg", 41.0082, 28.9784, day.Add(19*time.Hour+30*time.Minute))
	makeTestMOV(t, d, "clip.mov", day.Add(19*time.Hour+31*time.Minute))
	s := newTestServer(t, root, &countingClient{inner: suggest.NewStubClient()})
	s.hasFFmpeg = false

	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	clusters := body["clusters"].([]any)
	if len(clusters) != 1 {
		t.Fatalf("clusters = %d, want 1 — the clip still clusters by its own metadata", len(clusters))
	}
	photos := clusters[0].(map[string]any)["photos"].([]any)
	if len(photos) != 2 {
		t.Fatalf("photos = %d, want 2 (photo + clip)", len(photos))
	}
	var clip map[string]any
	for _, p := range photos {
		if p.(map[string]any)["name"] == "clip.mov" {
			clip = p.(map[string]any)
		}
	}
	if clip == nil {
		t.Fatal("clip.mov not in the cluster")
	}
	// No player without ffmpeg, but the clip is still there with its
	// real taken time and GPS.
	if clip["video"] != nil && clip["video"] != "" {
		t.Errorf("video URL = %v, want empty without ffmpeg", clip["video"])
	}
	// The thumb degrades to a placeholder tile, not an error — and
	// the tile names the fix, instead of the old "unavailable on
	// this machine" that left the cause a mystery.
	status, ct, thumbBody := getRaw(t, s, "/api/thumb/2026-11-27/clip.mov")
	if status != http.StatusOK {
		t.Fatalf("thumb status = %d, want 200 with a placeholder", status)
	}
	if !strings.Contains(ct, "svg") {
		t.Errorf("thumb content-type = %q, want an SVG placeholder", ct)
	}
	if !strings.Contains(string(thumbBody), "brew install ffmpeg") {
		t.Errorf("placeholder tile = %q, want it to name the fix (brew install ffmpeg)", string(thumbBody))
	}
	status, _, _ = getRaw(t, s, "/api/video/2026-11-27/clip.mov")
	if status == http.StatusOK {
		t.Errorf("video status = %d, want it rejected without ffmpeg", status)
	}
}

// emptyMiddleClient returns stub places for every cluster except one
// (by call order), where it returns zero results — the shape a real
// Nearby Search produces for a stop with nothing nearby. It reproduces
// Justin's report: a folder with several clusters where a middle one
// has no candidates at all.
type emptyMiddleClient struct {
	calls     int
	emptyCall int // which call (1-based) returns zero results
}

func (c *emptyMiddleClient) SearchNearby(ctx context.Context, lat, lng, radiusM float64, maxResults int) ([]suggest.Place, error) {
	c.calls++
	if c.calls == c.emptyCall {
		return []suggest.Place{}, nil
	}
	return suggest.NewStubClient().SearchNearby(ctx, lat, lng, radiusM, maxResults)
}

func TestPickEditedKeepsCandidateAndTrimsName(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	status, _ := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"place","placeIndex":0}`)
	if status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	// Edit the picked candidate in place: "Stub Restaurant" -> "Stub".
	status, body := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"edited","place":"Stub Restaurant","name":"Stub"}`)
	if status != http.StatusOK {
		t.Fatalf("edited pick status = %d: %v", status, body)
	}
	if got := body["proposedName"]; got != "2026-11-27 - Stub" {
		t.Fatalf("proposedName = %q, want the edited name", got)
	}
	picks := body["picks"].([]any)
	pick := picks[0].(map[string]any)
	if pick["mode"] != "edited" || pick["name"] != "Stub" || pick["place"] != "Stub Restaurant" {
		t.Errorf("pick = %v, want mode edited, name Stub, place Stub Restaurant", pick)
	}
	// The edited name lands in the actual rename.
	status, body = postJSON(t, s, "/api/folders/2026-11-27/confirm", `{}`)
	if status != http.StatusOK || body["newName"] != "2026-11-27 - Stub" {
		t.Fatalf("confirm = %d %v, want rename to the edited name", status, body)
	}
}

func TestPickEditedRejectsBadInput(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	if status, _ := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"place","placeIndex":0}`); status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	for _, bad := range []string{
		`{"cluster":0,"mode":"edited","place":"No Such Place","name":"Stub"}`,
		`{"cluster":0,"mode":"edited","place":"Stub Restaurant","name":""}`,
		`{"cluster":0,"mode":"edited","place":"Stub Restaurant","name":"y"}`,
	} {
		if status, body := postJSON(t, s, "/api/folders/2026-11-27/pick", bad); status != http.StatusBadRequest {
			t.Errorf("edited pick %s: status = %d, want 400: %v", bad, status, body)
		}
	}
}

func TestResearchWithMoreResults(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d", status)
	}
	clusters := body["clusters"].([]any)
	if got := clusters[0].(map[string]any)["resultCount"]; got != float64(5) {
		t.Fatalf("resultCount = %v, want 5 by default", got)
	}
	if places.calls != 2 {
		t.Fatalf("calls = %d after open, want 2", places.calls)
	}
	// Re-search the first cluster with 10: more candidates come back.
	status, body = postJSON(t, s, "/api/folders/2026-11-27/research", `{"cluster":0,"count":10}`)
	if status != http.StatusOK {
		t.Fatalf("research status = %d: %v", status, body)
	}
	clusters = body["clusters"].([]any)
	first := clusters[0].(map[string]any)
	if got := first["resultCount"]; got != float64(10) {
		t.Errorf("resultCount = %v, want 10 after re-search", got)
	}
	if got := len(first["candidates"].([]any)); got != 10 {
		t.Errorf("candidates = %d, want 10 after re-search", got)
	}
	if places.calls != 3 {
		t.Errorf("calls = %d, want 3 — the re-search is one more call", places.calls)
	}
	// The other cluster is untouched.
	if got := clusters[1].(map[string]any)["resultCount"]; got != float64(5) {
		t.Errorf("second cluster resultCount = %v, want still 5", got)
	}
	// Invalid counts are rejected.
	for _, bad := range []string{`{"cluster":0,"count":0}`, `{"cluster":0,"count":25}`, `{"cluster":9,"count":10}`} {
		if status, _ := postJSON(t, s, "/api/folders/2026-11-27/research", bad); status != http.StatusBadRequest {
			t.Errorf("research %s: status = %d, want 400", bad, status)
		}
	}
}

func TestZeroResultClusterDoesNotNullTheFolder(t *testing.T) {
	root := t.TempDir()
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	d := filepath.Join(root, "2026-12-01")
	if err := os.Mkdir(d, 0755); err != nil {
		t.Fatal(err)
	}
	// Three clusters, two hours apart: the middle one has no places.
	testutil.WritePhoto(t, d, "a.jpg", 41.0082, 28.9784, day.Add(10*time.Hour))
	testutil.WritePhoto(t, d, "b.jpg", 41.0082, 28.9784, day.Add(12*time.Hour))
	testutil.WritePhoto(t, d, "c.jpg", 41.0082, 28.9784, day.Add(14*time.Hour))
	s := newTestServer(t, root, &emptyMiddleClient{emptyCall: 2})

	status, body := getJSON(t, s, "/api/folders/2026-12-01")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	clusters, ok := body["clusters"].([]any)
	if !ok || len(clusters) != 3 {
		t.Fatalf("clusters = %v, want 3", body["clusters"])
	}
	for i, c := range clusters {
		cl := c.(map[string]any)
		// A JSON null decodes to a nil interface; an empty array
		// decodes to a non-nil empty slice. The client reads
		// .length on both, so null aborts the whole render loop
		// and every cluster after the bad one never renders.
		if cl["candidates"] == nil {
			t.Errorf("cluster %d: candidates is null, want [] — a null aborts rendering of the rest of the folder", i)
		}
		if cl["photos"] == nil {
			t.Errorf("cluster %d: photos is null, want []", i)
		}
	}
	middle := clusters[1].(map[string]any)
	if cands, ok := middle["candidates"].([]any); !ok || len(cands) != 0 {
		t.Errorf("middle cluster candidates = %v, want an empty array", middle["candidates"])
	}
}

func TestPickCustomTrimsTrailingSpace(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	// The page sends the raw value while typing (a trailing space is
	// part of the name being typed); the server trims it when the
	// pick is stored, so the proposed name never carries it.
	status, body := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"custom","name":"My Cafe "}`)
	if status != http.StatusOK {
		t.Fatalf("pick status = %d: %v", status, body)
	}
	if got := body["proposedName"]; got != "2026-11-27 - My Cafe" {
		t.Errorf("proposedName = %q, want the trailing space trimmed at submit", got)
	}
	picks := body["picks"].([]any)
	if picks[0].(map[string]any)["name"] != "My Cafe" {
		t.Errorf("pick = %v, want the stored name trimmed", picks[0])
	}
	// A whitespace-only name still counts as clearing the pick.
	status, body = postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"custom","name":"   "}`)
	if status != http.StatusBadRequest {
		t.Errorf("whitespace-only custom: status = %d, want 400: %v", status, body)
	}
}

func folderNamesFromState(t *testing.T, s *Server) map[string]map[string]any {
	t.Helper()
	_, body := getJSON(t, s, "/api/state")
	folders := body["folders"].([]any)
	out := map[string]map[string]any{}
	for _, f := range folders {
		m := f.(map[string]any)
		out[m["id"].(string)] = m
	}
	return out
}

func TestRefreshShowsExternalRename(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	// Rename folder 0 by hand on disk, outside the browser.
	if err := os.Rename(filepath.Join(root, "2026-11-27"), filepath.Join(root, "2026-11-27 - Hand Renamed")); err != nil {
		t.Fatal(err)
	}
	status, body := postJSON(t, s, "/api/refresh", `{}`)
	if status != http.StatusOK {
		t.Fatalf("refresh status = %d: %v", status, body)
	}
	folders := folderNamesFromState(t, s)
	f, ok := folders["2026-11-27"]
	if !ok {
		t.Fatalf("folders = %v, want the 2026-11-27 id still present", folders)
	}
	if f["name"] != "2026-11-27 - Hand Renamed" {
		t.Errorf("name = %v, want the new name under the same date id", f["name"])
	}
	if f["status"] != "renamed" {
		t.Errorf("status = %v, want renamed — a folder renamed by hand to include places is done, not todo", f["status"])
	}
	// Thumbnails still resolve: the URL is keyed by date, and the
	// server follows the rename to the new path.
	status, ct, _ := getRaw(t, s, "/api/thumb/2026-11-27/a.jpg")
	if status != http.StatusOK {
		t.Fatalf("thumb after external rename: status = %d", status)
	}
	if ct != "image/jpeg" {
		t.Errorf("thumb content-type = %q, want image/jpeg", ct)
	}
}

// Folder status follows the name on disk across refreshes: bare
// date is todo, a name with places is done, in both directions —
// while an in-session skip of a bare folder survives a refresh.
func TestRefreshStatusFollowsFolderName(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	statusOf := func(id string) string {
		t.Helper()
		f, ok := folderNamesFromState(t, s)[id]
		if !ok {
			t.Fatalf("folder %s missing from state", id)
		}
		return f["status"].(string)
	}
	rename := func(from, to string) {
		t.Helper()
		if err := os.Rename(filepath.Join(root, from), filepath.Join(root, to)); err != nil {
			t.Fatal(err)
		}
		if status, _ := postJSON(t, s, "/api/refresh", `{}`); status != http.StatusOK {
			t.Fatalf("refresh status = %d", status)
		}
	}

	// Bare loads todo; renamed by hand to include places, done.
	if got := statusOf("2026-11-27"); got != "pending" {
		t.Errorf("bare folder status = %q, want pending", got)
	}
	rename("2026-11-27", "2026-11-27 - Hand Renamed")
	if got := statusOf("2026-11-27"); got != "renamed" {
		t.Errorf("hand-named folder status = %q, want renamed", got)
	}
	// Renamed back to a bare date by hand: todo again.
	rename("2026-11-27 - Hand Renamed", "2026-11-27")
	if got := statusOf("2026-11-27"); got != "pending" {
		t.Errorf("folder renamed back to bare status = %q, want pending", got)
	}
	// Skipping a bare folder in-session survives a refresh: still
	// skipped (and so still counted not-done), not reset.
	if status, _ := postJSON(t, s, "/api/folders/2026-11-28/skip", `{}`); status != http.StatusOK {
		t.Fatalf("skip status = %d", status)
	}
	if status, _ := postJSON(t, s, "/api/refresh", `{}`); status != http.StatusOK {
		t.Fatalf("refresh status = %d", status)
	}
	if got := statusOf("2026-11-28"); got != "skipped" {
		t.Errorf("skipped bare folder after refresh = %q, want skipped", got)
	}
	// Mixed set: one named (done), one skipped, one bare (todo) —
	// the counts the progress line and popup derive from.
	rename("2026-11-27", "2026-11-27 - Hand Renamed")
	counts := map[string]int{}
	for _, f := range folderNamesFromState(t, s) {
		counts[f["status"].(string)]++
	}
	if counts["renamed"] != 1 || counts["skipped"] != 1 || counts["pending"] != 1 {
		t.Errorf("mixed-set status counts = %v, want 1 renamed, 1 skipped, 1 pending", counts)
	}
}

func TestStateAutoRefreshesWithoutExplicitRefresh(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	if err := os.Rename(filepath.Join(root, "2026-11-27"), filepath.Join(root, "2026-11-27 - Hand Renamed")); err != nil {
		t.Fatal(err)
	}
	// No POST /api/refresh: reading the list re-scans on its own.
	folders := folderNamesFromState(t, s)
	if folders["2026-11-27"]["name"] != "2026-11-27 - Hand Renamed" {
		t.Errorf("folders = %v, want the hand rename visible from a plain state read", folders)
	}
}

func TestRefreshDropsDeletedAndAddsNewFolder(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	if err := os.RemoveAll(filepath.Join(root, "2026-11-28")); err != nil {
		t.Fatal(err)
	}
	if status, _ := postJSON(t, s, "/api/refresh", `{}`); status != http.StatusOK {
		t.Fatalf("refresh status = %d", status)
	}
	folders := folderNamesFromState(t, s)
	if _, ok := folders["2026-11-28"]; ok {
		t.Errorf("folders = %v, want the deleted folder dropped", folders)
	}
	if len(folders) != 2 {
		t.Errorf("folders = %d, want 2 after the delete", len(folders))
	}
	// A brand-new date folder appears after refresh.
	day := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	d := filepath.Join(root, "2026-11-30")
	if err := os.Mkdir(d, 0755); err != nil {
		t.Fatal(err)
	}
	testutil.WritePhoto(t, d, "a.jpg", 41.0082, 28.9784, day.Add(12*time.Hour))
	if status, _ := postJSON(t, s, "/api/refresh", `{}`); status != http.StatusOK {
		t.Fatalf("refresh status = %d", status)
	}
	folders = folderNamesFromState(t, s)
	if f, ok := folders["2026-11-30"]; !ok {
		t.Errorf("folders = %v, want the new folder listed", folders)
	} else if f["status"] != "pending" {
		t.Errorf("new folder status = %v, want pending", f["status"])
	}
}

func TestReopenRenamedFolder(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	if status, _ := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"place","placeIndex":0}`); status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	if status, _ := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":1,"mode":"place","placeIndex":1}`); status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	if status, body := postJSON(t, s, "/api/folders/2026-11-27/confirm", `{}`); status != http.StatusOK || body["newName"] != "2026-11-27 - Stub Restaurant, Stub Cafe" {
		t.Fatalf("confirm = %d %v", status, body)
	}
	callsAfterFirstRename := places.calls

	// Reopening reloads the clusters fresh and derives the starting
	// picks from the name it has now.
	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("reopen status = %d: %v", status, body)
	}
	if body["status"] != "renamed" {
		t.Errorf("status = %v, want renamed", body["status"])
	}
	if body["name"] != "2026-11-27 - Stub Restaurant, Stub Cafe" {
		t.Errorf("name = %v, want the current name", body["name"])
	}
	if got := body["proposedName"]; got != "2026-11-27 - Stub Restaurant, Stub Cafe" {
		t.Errorf("proposedName = %q, want the derived picks to reproduce the current name", got)
	}
	picks := body["picks"].([]any)
	if len(picks) != 2 {
		t.Fatalf("picks = %v, want 2", picks)
	}
	want := []map[string]string{
		{"mode": "place", "name": "Stub Restaurant"},
		{"mode": "place", "name": "Stub Cafe"},
	}
	for i, w := range want {
		p := picks[i].(map[string]any)
		if p["mode"] != w["mode"] || p["name"] != w["name"] {
			t.Errorf("pick %d = %v, want %v", i, p, w)
		}
	}
	if places.calls != callsAfterFirstRename+2 {
		t.Errorf("calls = %d, want %d — reopening re-searches Places fresh", places.calls, callsAfterFirstRename+2)
	}

	// Rename it again from the reopened view: it renames on disk
	// from the current name and stays reopenable afterwards.
	status, body = postJSON(t, s, "/api/folders/2026-11-27/confirm", `{"name":"2026-11-27 - Stub Restaurant, Stub"}`)
	if status != http.StatusOK || body["renamed"] != true || body["newName"] != "2026-11-27 - Stub Restaurant, Stub" {
		t.Fatalf("second confirm = %d %v", status, body)
	}
	if _, err := os.Stat(filepath.Join(root, "2026-11-27 - Stub Restaurant, Stub")); err != nil {
		t.Errorf("twice-renamed folder missing on disk: %v", err)
	}
	status, body = getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK || body["status"] != "renamed" || body["name"] != "2026-11-27 - Stub Restaurant, Stub" {
		t.Fatalf("reopen after second rename = %d %v", status, body)
	}
}

func TestReopenDerivesPicksFromFreeformName(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	// A hand rename to something freeform: the description maps to
	// the first cluster as a custom pick, and the full name is kept.
	if err := os.Rename(filepath.Join(root, "2026-11-27"), filepath.Join(root, "2026-11-27 - Trip to Istanbul")); err != nil {
		t.Fatal(err)
	}
	if status, _ := postJSON(t, s, "/api/refresh", `{}`); status != http.StatusOK {
		t.Fatalf("refresh status = %d", status)
	}
	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	if body["name"] != "2026-11-27 - Trip to Istanbul" {
		t.Errorf("name = %v, want the hand-edited name", body["name"])
	}
	picks := body["picks"].([]any)
	if len(picks) != 2 {
		t.Fatalf("picks = %v, want 2", picks)
	}
	p := picks[0].(map[string]any)
	if p["mode"] != "custom" || p["name"] != "Trip to Istanbul" {
		t.Errorf("pick 0 = %v, want a custom pick of the freeform name", p)
	}
	if picks[1].(map[string]any)["mode"] != "none" {
		t.Errorf("pick 1 = %v, want none — there is only one segment", picks[1])
	}
	if got := body["proposedName"]; got != "2026-11-27 - Trip to Istanbul" {
		t.Errorf("proposedName = %q, want the current name reproduced", got)
	}
}

func TestReopenKeepsExtraSegmentsInName(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	// More description segments than clusters: the extra ones have
	// no cluster to attach to, so they stay out of the picks — but
	// the full name must survive, never be truncated to the picks.
	if err := os.Rename(filepath.Join(root, "2026-11-27"), filepath.Join(root, "2026-11-27 - Alpha, Beta, Gamma, Delta")); err != nil {
		t.Fatal(err)
	}
	if status, _ := postJSON(t, s, "/api/refresh", `{}`); status != http.StatusOK {
		t.Fatalf("refresh status = %d", status)
	}
	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	if body["name"] != "2026-11-27 - Alpha, Beta, Gamma, Delta" {
		t.Errorf("name = %v, want the full name preserved", body["name"])
	}
	picks := body["picks"].([]any)
	if picks[0].(map[string]any)["name"] != "Alpha" || picks[1].(map[string]any)["name"] != "Beta" {
		t.Errorf("picks = %v, want the first two segments mapped positionally", picks)
	}
	// Confirming the exact current name is a no-op, not a rename
	// that would silently drop Gamma and Delta.
	status, body = postJSON(t, s, "/api/folders/2026-11-27/confirm", `{"name":"2026-11-27 - Alpha, Beta, Gamma, Delta"}`)
	if status != http.StatusOK || body["renamed"] != false {
		t.Fatalf("confirm current name = %d %v, want a no-op", status, body)
	}
	if _, err := os.Stat(filepath.Join(root, "2026-11-27 - Alpha, Beta, Gamma, Delta")); err != nil {
		t.Errorf("folder missing after no-op confirm: %v", err)
	}
}

func TestConfirmAfterExternalRename(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	if status, _ := postJSON(t, s, "/api/folders/2026-11-27/pick", `{"cluster":0,"mode":"place","placeIndex":0}`); status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	if status, body := postJSON(t, s, "/api/folders/2026-11-27/confirm", `{}`); status != http.StatusOK || body["newName"] != "2026-11-27 - Stub Restaurant" {
		t.Fatalf("confirm = %d %v", status, body)
	}
	// Rename it by hand again, then confirm a new name from the UI:
	// the rename must start from the name it has now, not the stale
	// one the page opened with.
	if err := os.Rename(filepath.Join(root, "2026-11-27 - Stub Restaurant"), filepath.Join(root, "2026-11-27 - Hand Edited")); err != nil {
		t.Fatal(err)
	}
	status, body := postJSON(t, s, "/api/folders/2026-11-27/confirm", `{"name":"2026-11-27 - Final Name"}`)
	if status != http.StatusOK || body["renamed"] != true || body["newName"] != "2026-11-27 - Final Name" {
		t.Fatalf("confirm after external rename = %d %v", status, body)
	}
	if _, err := os.Stat(filepath.Join(root, "2026-11-27 - Final Name")); err != nil {
		t.Errorf("final folder missing on disk: %v", err)
	}
}

// quotaFailingClient fails every search with a quota error, as the
// real API does when the Google-side daily quota is exhausted.
type quotaFailingClient struct{}

func (quotaFailingClient) SearchNearby(ctx context.Context, lat, lng, radiusM float64, maxResults int) ([]suggest.Place, error) {
	return nil, fmt.Errorf("places search nearby: %w (HTTP 429)", suggest.ErrQuotaExceeded)
}

func TestUsageEndpointShowsSeededCounts(t *testing.T) {
	root, _ := fixtureRoot(t)
	s := newTestServer(t, root, suggest.NewStubClient())
	usagePath := filepath.Join(t.TempDir(), "usage.json")
	s.usagePath = usagePath
	// Seed from a Console total, as Justin does for real (154 for
	// December 2026): the endpoint must show it, with the seed date
	// as the "counting since" date.
	if _, err := suggest.SeedUsage(usagePath, 154, time.Now()); err != nil {
		t.Fatalf("SeedUsage: %v", err)
	}
	status, body := getJSON(t, s, "/api/usage")
	if status != http.StatusOK {
		t.Fatalf("usage status = %d", status)
	}
	if body["month"] != float64(154) {
		t.Errorf("month = %v, want 154", body["month"])
	}
	if body["today"] != float64(0) {
		t.Errorf("today = %v, want 0 (seed covers the month, not today)", body["today"])
	}
	if body["freeTier"] != float64(5000) {
		t.Errorf("freeTier = %v, want 5000", body["freeTier"])
	}
	if body["counted"] != false {
		t.Errorf("counted = %v, want false (stub makes no real calls)", body["counted"])
	}
	if body["since"] != time.Now().Format("2006-01-02") {
		t.Errorf("since = %v, want today", body["since"])
	}
	if body["sinceDisplay"] != time.Now().Format("Jan 2, 2006") {
		t.Errorf("sinceDisplay = %v, want today rendered", body["sinceDisplay"])
	}
	if body["warning"] != false {
		t.Errorf("warning = %v, want false at 154/5000", body["warning"])
	}
}

func TestStateIncludesUsage(t *testing.T) {
	root, _ := fixtureRoot(t)
	s := newTestServer(t, root, suggest.NewStubClient())
	usagePath := filepath.Join(t.TempDir(), "usage.json")
	s.usagePath = usagePath
	if _, err := suggest.SeedUsage(usagePath, 154, time.Now()); err != nil {
		t.Fatalf("SeedUsage: %v", err)
	}
	status, body := getJSON(t, s, "/api/state")
	if status != http.StatusOK {
		t.Fatalf("state status = %d", status)
	}
	usage, ok := body["usage"].(map[string]any)
	if !ok {
		t.Fatalf("state has no usage object: %v", body)
	}
	if usage["month"] != float64(154) {
		t.Errorf("state usage month = %v, want 154", usage["month"])
	}
}

func TestUsageCountsSearchesThroughServer(t *testing.T) {
	root, _ := fixtureRoot(t)
	usagePath := filepath.Join(t.TempDir(), "usage.json")
	// The counting wrapper around the stub proves the server path
	// counts searches: production wraps the real client the same way.
	counted := suggest.CountingClient(suggest.NewStubClient(), usagePath)
	s := newTestServer(t, root, counted)
	s.usagePath = usagePath

	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	// Two clusters in the folder, one Places call each.
	usage := body["usage"].(map[string]any)
	if usage["month"] != float64(2) {
		t.Errorf("usage month after open = %v, want 2", usage["month"])
	}
	if usage["today"] != float64(2) {
		t.Errorf("usage today after open = %v, want 2", usage["today"])
	}
	if usage["counted"] != true {
		t.Errorf("counted = %v, want true (wrapped client counts)", usage["counted"])
	}
	// A re-search is another call, and the detail response carries
	// the bumped total live.
	status, body = postJSON(t, s, "/api/folders/2026-11-27/research", `{"cluster":0,"count":10}`)
	if status != http.StatusOK {
		t.Fatalf("research status = %d: %v", status, body)
	}
	usage = body["usage"].(map[string]any)
	if usage["month"] != float64(3) {
		t.Errorf("usage month after research = %v, want 3", usage["month"])
	}
	// The standalone endpoint agrees.
	_, body = getJSON(t, s, "/api/usage")
	if body["month"] != float64(3) {
		t.Errorf("usage endpoint month = %v, want 3", body["month"])
	}
}

func TestUsageWarningAtEightyPercent(t *testing.T) {
	root, _ := fixtureRoot(t)
	s := newTestServer(t, root, suggest.NewStubClient())
	usagePath := filepath.Join(t.TempDir(), "usage.json")
	s.usagePath = usagePath
	if _, err := suggest.SeedUsage(usagePath, 3999, time.Now()); err != nil {
		t.Fatalf("SeedUsage: %v", err)
	}
	_, body := getJSON(t, s, "/api/usage")
	if body["warning"] != false {
		t.Errorf("warning at 3999 = %v, want false", body["warning"])
	}
	if _, err := suggest.SeedUsage(usagePath, 4000, time.Now()); err != nil {
		t.Fatalf("SeedUsage: %v", err)
	}
	_, body = getJSON(t, s, "/api/usage")
	if body["warning"] != true {
		t.Errorf("warning at 4000 = %v, want true (80%% of 5000)", body["warning"])
	}
}

func TestQuotaErrorShowsFriendlyMessage(t *testing.T) {
	root, _ := fixtureRoot(t)
	s := newTestServer(t, root, quotaFailingClient{})
	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	clusters, ok := body["clusters"].([]any)
	if !ok || len(clusters) != 2 {
		t.Fatalf("clusters = %v, want 2", body["clusters"])
	}
	lookupErr, _ := clusters[0].(map[string]any)["lookupErr"].(string)
	if !strings.Contains(lookupErr, "Daily Places quota reached") {
		t.Errorf("lookupErr = %q, want the friendly quota message", lookupErr)
	}
	if strings.Contains(lookupErr, "429") || strings.Contains(lookupErr, "RESOURCE_EXHAUSTED") {
		t.Errorf("lookupErr = %q, want no raw API error in it", lookupErr)
	}
	// The folder still renders both clusters despite the failures.
	if _, ok := clusters[1].(map[string]any)["candidates"]; !ok {
		t.Errorf("second cluster has no candidates key: %v", clusters[1])
	}
}

// The app shell fits the viewport and the page itself never
// scrolls (Dec 11, 2026: the naming page scrolled as a whole, so
// the empty-state hint slid under the title bar, on top of the
// folder list's own scrollbar). These are CSS structure checks —
// real rendering is verified in the browser.
func TestShellScrollStructure(t *testing.T) {
	for name, css := range map[string][]byte{
		"style.css": styleCSS, "sort.css": sortCSS, "label.css": labelCSS,
	} {
		s := string(css)
		if !strings.Contains(s, ".app-layout { display: flex; align-items: stretch; max-width: 1440px; margin: 0 auto; height: 100vh; height: 100dvh; }") {
			t.Errorf("%s: app shell should be exactly viewport height", name)
		}
		if strings.Contains(s, "min-height: 100vh") {
			t.Errorf("%s: min-height shell lets the page scroll past the viewport", name)
		}
	}
	naming := string(styleCSS)
	// No sticky folder list under an assumed header height: the
	// list and the detail pane are the scroll regions.
	if strings.Contains(naming, "73px") {
		t.Error("style.css: stale 73px header assumption is back")
	}
	for _, want := range []string{
		".app-main { display: flex; flex-direction: column; overflow: hidden; }",
		"#layout { display: flex; align-items: stretch; flex: 1; min-height: 0;",
		"#detail { flex: 1; padding: 20px 24px 40px; min-width: 0; min-height: 0; max-width: 920px; overflow-y: auto; }",
	} {
		if !strings.Contains(naming, want) {
			t.Errorf("style.css: missing %q", want)
		}
	}
	if !strings.Contains(naming, "#folders {\n  width: 300px;\n  flex-shrink: 0;\n  min-height: 0;") {
		t.Error("style.css: folder list should be a min-height:0 scroll region")
	}
	// Sort/choose and label/visualize scroll their main column
	// inside the shell instead.
	for name, css := range map[string][]byte{"sort.css": sortCSS, "label.css": labelCSS} {
		if !strings.Contains(string(css), ".app-main { overflow-y: auto; }") {
			t.Errorf("%s: main column should be the scroll region", name)
		}
	}
}
