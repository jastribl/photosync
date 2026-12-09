package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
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

func TestFolderLoadIsLazyAndOnce(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	if places.calls != 0 {
		t.Fatalf("calls = %d before any folder opened, want 0", places.calls)
	}
	status, body := getJSON(t, s, "/api/folders/0")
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
	if _, _ = getJSON(t, s, "/api/folders/0"); places.calls != 2 {
		t.Errorf("calls = %d after reopen, want still 2", places.calls)
	}
}

func TestPickPlaceAndConfirmRenames(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)

	status, _ := postJSON(t, s, "/api/folders/0/pick", `{"cluster":0,"mode":"place","placeIndex":0}`)
	if status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	status, body := postJSON(t, s, "/api/folders/0/pick", `{"cluster":1,"mode":"place","placeIndex":1}`)
	if status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	if got := body["proposedName"]; got != "2026-11-27 - Stub Restaurant, Stub Cafe" {
		t.Fatalf("proposedName = %q, want the two picks in cluster order", got)
	}
	status, body = postJSON(t, s, "/api/folders/0/confirm", `{}`)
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
		status, body := postJSON(t, s, "/api/folders/0/pick", fmt.Sprintf(`{"cluster":0,"mode":"custom","name":%q}`, bad))
		if status != http.StatusBadRequest {
			t.Errorf("custom name %q: status = %d, want 400: %v", bad, status, body)
		}
	}
	status, body := postJSON(t, s, "/api/folders/0/pick", `{"cluster":0,"mode":"custom","name":"My Cafe"}`)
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
	status, body := postJSON(t, s, "/api/folders/0/pick", `{"cluster":0,"mode":"skip"}`)
	if status != http.StatusOK {
		t.Fatalf("skip pick status = %d", status)
	}
	if got := body["proposedName"]; got != "" {
		t.Errorf("proposedName = %q after skipping the only picked cluster, want empty", got)
	}
	status, body = postJSON(t, s, "/api/folders/0/confirm", `{}`)
	if status != http.StatusBadRequest {
		t.Errorf("confirm with no picks: status = %d, want 400", status)
	}
	status, _ = postJSON(t, s, "/api/folders/0/skip", `{}`)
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
	if status, _ := postJSON(t, s, "/api/folders/0/pick", `{"cluster":0,"mode":"place","placeIndex":0}`); status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	status, body := postJSON(t, s, "/api/folders/0/confirm", `{"name":"2026-11-27 - My Edited Place"}`)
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
	if status, _ := postJSON(t, s, "/api/folders/0/pick", `{"cluster":0,"mode":"place","placeIndex":0}`); status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	// Wrong date prefix.
	status, _ := postJSON(t, s, "/api/folders/0/confirm", `{"name":"2026-12-25 - Christmas"}`)
	if status != http.StatusBadRequest {
		t.Errorf("wrong-date edit: status = %d, want 400", status)
	}
	// No description at all.
	status, _ = postJSON(t, s, "/api/folders/0/confirm", `{"name":"2026-11-27"}`)
	if status != http.StatusBadRequest {
		t.Errorf("date-only edit: status = %d, want 400", status)
	}
	// Over-long edit: capped at 255 bytes, flagged as truncated.
	long := "2026-11-27 - " + strings.Repeat("a", 300)
	status, body := postJSON(t, s, "/api/folders/0/confirm", fmt.Sprintf(`{"name":%q}`, long))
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

func TestNoGPSFolder(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	status, body := getJSON(t, s, "/api/folders/2")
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

	req := httptest.NewRequest(http.MethodGet, "/api/thumb/0/a.jpg", nil)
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

	req = httptest.NewRequest(http.MethodGet, "/api/thumb/0/fake.heic", nil)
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
		"/api/thumb/0/..%2F..%2Fconfig.json",
		"/api/thumb/0/%2E%2E%2Fsecret.txt",
		"/api/thumb/0/nonexistent.jpg",
		"/api/thumb/99/a.jpg",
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
		req := httptest.NewRequest(http.MethodGet, "/api/thumb/0/a.jpg", nil)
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
	req := httptest.NewRequest(http.MethodGet, "/api/thumb/0/a.jpg?size=large", nil)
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

	status, body := getJSON(t, s, "/api/folders/0")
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
	status, ct, _ = getRaw(t, s, "/api/thumb/0/clip.mov")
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

	status, body := getJSON(t, s, "/api/folders/0")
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
	// The thumb degrades to a placeholder tile, not an error.
	status, ct, _ := getRaw(t, s, "/api/thumb/0/clip.mov")
	if status != http.StatusOK {
		t.Fatalf("thumb status = %d, want 200 with a placeholder", status)
	}
	if !strings.Contains(ct, "svg") {
		t.Errorf("thumb content-type = %q, want an SVG placeholder", ct)
	}
	status, _, _ = getRaw(t, s, "/api/video/0/clip.mov")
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
	status, _ := postJSON(t, s, "/api/folders/0/pick", `{"cluster":0,"mode":"place","placeIndex":0}`)
	if status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	// Edit the picked candidate in place: "Stub Restaurant" -> "Stub".
	status, body := postJSON(t, s, "/api/folders/0/pick", `{"cluster":0,"mode":"edited","place":"Stub Restaurant","name":"Stub"}`)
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
	status, body = postJSON(t, s, "/api/folders/0/confirm", `{}`)
	if status != http.StatusOK || body["newName"] != "2026-11-27 - Stub" {
		t.Fatalf("confirm = %d %v, want rename to the edited name", status, body)
	}
}

func TestPickEditedRejectsBadInput(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	if status, _ := postJSON(t, s, "/api/folders/0/pick", `{"cluster":0,"mode":"place","placeIndex":0}`); status != http.StatusOK {
		t.Fatalf("pick status = %d", status)
	}
	for _, bad := range []string{
		`{"cluster":0,"mode":"edited","place":"No Such Place","name":"Stub"}`,
		`{"cluster":0,"mode":"edited","place":"Stub Restaurant","name":""}`,
		`{"cluster":0,"mode":"edited","place":"Stub Restaurant","name":"y"}`,
	} {
		if status, body := postJSON(t, s, "/api/folders/0/pick", bad); status != http.StatusBadRequest {
			t.Errorf("edited pick %s: status = %d, want 400: %v", bad, status, body)
		}
	}
}

func TestResearchWithMoreResults(t *testing.T) {
	root, places := fixtureRoot(t)
	s := newTestServer(t, root, places)
	status, body := getJSON(t, s, "/api/folders/0")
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
	status, body = postJSON(t, s, "/api/folders/0/research", `{"cluster":0,"count":10}`)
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
		if status, _ := postJSON(t, s, "/api/folders/0/research", bad); status != http.StatusBadRequest {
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

	status, body := getJSON(t, s, "/api/folders/0")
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
