package webui

import (
	"net/http"
	"strings"
	"testing"
)

// The theme is one server-side value in the shared preferences
// file: toggling it through the app's endpoint re-themes the app
// pages and the mounted Album diff tool alike, server-rendered so
// the first paint is right.
func TestThemeSharedAcrossAppAndDiffTool(t *testing.T) {
	root := t.TempDir()
	s, _ := newPhotosyncTestServer(t, root)

	// Default dark: no data-theme stamp, toggle offers light.
	_, _, body := getPage(t, s, "/choose")
	if strings.Contains(body, `data-theme="light"`) {
		t.Fatal("dark default should not stamp data-theme=light")
	}
	if !strings.Contains(body, "☀ Light theme") {
		t.Fatal("toggle should offer the light theme by default")
	}

	// Toggle to light through the app endpoint.
	status, _ := postJSON(t, s, "/api/preferences", `{"theme":"light"}`)
	if status != http.StatusOK {
		t.Fatalf("POST /api/preferences status = %d", status)
	}

	// App page and mounted diff page both render light, toggle
	// offering dark.
	for _, path := range []string{"/choose", "/findmissing/"} {
		_, _, body := getPage(t, s, path)
		if !strings.Contains(body, `<html lang="en" data-theme="light">`) {
			t.Fatalf("%s not server-rendered light", path)
		}
		if !strings.Contains(body, "☾ Dark theme") {
			t.Fatalf("%s toggle should offer the dark theme", path)
		}
	}

	// Toggling back through the diff tool's own endpoint (the
	// mounted relative path) re-themes the app too — one value.
	status, _ = postJSON(t, s, "/findmissing/api/preferences", `{"theme":"dark"}`)
	if status != http.StatusOK {
		t.Fatalf("POST /findmissing/api/preferences status = %d", status)
	}
	_, _, body = getPage(t, s, "/choose")
	if strings.Contains(body, `data-theme="light"`) {
		t.Fatal("app page still light after diff-tool toggle to dark")
	}

	// GET reports the stored object with the theme defaulted in.
	status, prefs := getJSON(t, s, "/api/preferences")
	if status != http.StatusOK || prefs["theme"] != "dark" {
		t.Fatalf("GET /api/preferences = %d %v", status, prefs)
	}
}
