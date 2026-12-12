package preferences

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tempPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "cache", "preferences.json")
}

func TestThemeDefaultsDark(t *testing.T) {
	path := tempPath(t)
	if got := Theme(path); got != ThemeDark {
		t.Fatalf("missing file: Theme = %q, want dark", got)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Theme(path); got != ThemeDark {
		t.Fatalf("corrupt file: Theme = %q, want dark", got)
	}
	if err := os.WriteFile(path, []byte(`{"theme":"sepia"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Theme(path); got != ThemeDark {
		t.Fatalf("unknown theme: Theme = %q, want dark", got)
	}
}

func TestSetThemeRoundTripPreservesUnknownKeys(t *testing.T) {
	path := tempPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// A future preference already in the file must survive a
	// theme write untouched.
	if err := os.WriteFile(path, []byte(`{"futurePref":{"nested":[1,2]},"theme":"dark"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetTheme(path, ThemeLight); err != nil {
		t.Fatal(err)
	}
	if got := Theme(path); got != ThemeLight {
		t.Fatalf("after SetTheme(light): Theme = %q", got)
	}
	prefs, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	var future struct {
		Nested []int `json:"nested"`
	}
	if err := json.Unmarshal(prefs["futurePref"], &future); err != nil || len(future.Nested) != 2 || future.Nested[0] != 1 || future.Nested[1] != 2 {
		t.Fatalf("unknown key not preserved: %s", prefs["futurePref"])
	}
	if err := SetTheme(path, "sepia"); err == nil {
		t.Fatal("SetTheme(sepia) should fail")
	}
}

func TestUpdateRewritesCorruptFileCleanly(t *testing.T) {
	path := tempPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetTheme(path, ThemeLight); err != nil {
		t.Fatal(err)
	}
	if got := Theme(path); got != ThemeLight {
		t.Fatalf("after rewriting corrupt file: Theme = %q", got)
	}
}

func TestHandlerGetPost(t *testing.T) {
	path := tempPath(t)
	h := Handler(path)

	// GET with nothing stored defaults the theme in.
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/api/preferences", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d", rec.Code)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if string(got["theme"]) != `"dark"` {
		t.Fatalf("GET theme = %s, want dark default", got["theme"])
	}

	// POST merges, preserving keys it was not asked to change.
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/api/preferences", strings.NewReader(`{"futurePref":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST futurePref status = %d: %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/api/preferences", strings.NewReader(`{"theme":"light"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST theme status = %d: %s", rec.Code, rec.Body)
	}
	if Theme(path) != ThemeLight {
		t.Fatal("theme not stored by POST")
	}
	prefs, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(prefs["futurePref"]) != "true" {
		t.Fatalf("futurePref lost across theme POST: %s", prefs["futurePref"])
	}

	// A bad theme is refused and stores nothing.
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/api/preferences", strings.NewReader(`{"theme":"sepia"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST bad theme status = %d, want 400", rec.Code)
	}
	if Theme(path) != ThemeLight {
		t.Fatal("bad theme POST changed the stored theme")
	}
}

func TestInjectTheme(t *testing.T) {
	path := tempPath(t)
	page := []byte("<!DOCTYPE html>\n<html lang=\"en\">\n<head></head>")
	if got := InjectTheme(page, path); string(got) != string(page) {
		t.Fatalf("dark default should not stamp the page: %s", got)
	}
	if err := SetTheme(path, ThemeLight); err != nil {
		t.Fatal(err)
	}
	got := string(InjectTheme(page, path))
	if !strings.Contains(got, `<html lang="en" data-theme="light">`) {
		t.Fatalf("light theme not stamped: %s", got)
	}
}

// Theme and lastFolder share the one preferences object: writing
// either preserves the other.
func TestThemeAndLastFolderPreserveEachOther(t *testing.T) {
	path := tempPath(t)
	if got := LastFolder(path); got != "" {
		t.Fatalf("missing file: LastFolder = %q, want empty", got)
	}
	if err := SetLastFolder(path, "/photos/2026"); err != nil {
		t.Fatal(err)
	}
	if err := SetTheme(path, ThemeLight); err != nil {
		t.Fatal(err)
	}
	if got := LastFolder(path); got != "/photos/2026" {
		t.Errorf("after SetTheme: LastFolder = %q, want /photos/2026 preserved", got)
	}
	if err := SetLastFolder(path, "/photos/2027"); err != nil {
		t.Fatal(err)
	}
	if got := Theme(path); got != ThemeLight {
		t.Errorf("after SetLastFolder: Theme = %q, want light preserved", got)
	}
	if got := LastFolder(path); got != "/photos/2027" {
		t.Errorf("LastFolder = %q, want /photos/2027", got)
	}
	// Corrupt and non-string values read as no folder, not an error.
	if err := os.WriteFile(path, []byte(`{"lastFolder":42}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := LastFolder(path); got != "" {
		t.Errorf("non-string lastFolder: LastFolder = %q, want empty", got)
	}
}
