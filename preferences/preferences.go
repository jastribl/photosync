// Package preferences is the one general website-preferences file
// shared by every page: the photosync app, the mounted Album diff
// tool, the standalone findmissing, and the backup tools. Justin's
// call (Dec 11, 2026): the theme is a single value, not saved per
// website/origin the way browser localStorage would, and the file
// is a general JSON object so future preferences slot in beside it.
//
// Today it holds two keys:
//
//	{"theme": "dark", "lastFolder": "/path/to/photos"}
//
// Unknown keys are preserved untouched on every write, so a future
// preference never loses an older one. A missing or corrupt file
// reads as no preferences (defaults apply — dark theme); the next
// write rewrites it cleanly. Writes merge into the existing object
// and land atomically (temp file + rename), like the other cache/
// state files.
package preferences

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
)

// DefaultPath is where the preferences live. It is a cache file,
// not a document — gitignored with the rest of cache/. Relative to
// the working directory, like the saved selections, so every tool
// run from the repo root shares the one file.
const DefaultPath = "cache/preferences.json"

// Theme values. Dark is the default when nothing is stored.
const (
	ThemeDark  = "dark"
	ThemeLight = "light"
)

// mu serializes read-merge-write within a process (the app and the
// mounted diff tool share one). Across processes the atomic rename
// keeps readers from ever seeing a torn file; last write wins.
var mu sync.Mutex

// Load reads the preferences object at path. A missing file is not
// an error — it just means no preferences stored yet. A file that
// exists but cannot be parsed returns an error; callers that only
// need a value fall back to defaults (see Theme), and Update
// rewrites it cleanly.
func Load(path string) (map[string]json.RawMessage, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]json.RawMessage{}, nil
		}
		return nil, err
	}
	prefs := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &prefs); err != nil {
		return nil, err
	}
	if prefs == nil { // a literal "null" file
		prefs = map[string]json.RawMessage{}
	}
	return prefs, nil
}

// Theme is the stored theme at path: ThemeLight only when the file
// says so, ThemeDark otherwise — missing, corrupt, or an unknown
// value all read as the dark default, never an error, so a page
// render can always ask.
func Theme(path string) string {
	prefs, err := Load(path)
	if err != nil {
		return ThemeDark
	}
	var theme string
	if raw, ok := prefs["theme"]; ok && json.Unmarshal(raw, &theme) == nil && theme == ThemeLight {
		return ThemeLight
	}
	return ThemeDark
}

// Update merges changes into the preferences at path and writes the
// result atomically, preserving every key it was not asked to
// change. A corrupt existing file is rewritten cleanly from just
// the changes (there is nothing readable to preserve).
func Update(path string, changes map[string]json.RawMessage) error {
	mu.Lock()
	defer mu.Unlock()
	prefs, err := Load(path)
	if err != nil {
		prefs = map[string]json.RawMessage{}
	}
	for k, v := range changes {
		prefs[k] = v
	}
	return write(path, prefs)
}

// SetTheme stores the theme, preserving any other preferences.
func SetTheme(path, theme string) error {
	if theme != ThemeDark && theme != ThemeLight {
		return fmt.Errorf("unknown theme %q", theme)
	}
	raw, err := json.Marshal(theme)
	if err != nil {
		return err
	}
	return Update(path, map[string]json.RawMessage{"theme": raw})
}

// LastFolder is the photosync app's remembered root folder, or ""
// when none is stored — missing, corrupt, or a non-string value
// all read as none, never an error.
func LastFolder(path string) string {
	prefs, err := Load(path)
	if err != nil {
		return ""
	}
	var folder string
	if raw, ok := prefs["lastFolder"]; ok && json.Unmarshal(raw, &folder) == nil {
		return folder
	}
	return ""
}

// SetLastFolder stores the remembered root folder, preserving any
// other preferences (the theme included).
func SetLastFolder(path, folder string) error {
	raw, err := json.Marshal(folder)
	if err != nil {
		return err
	}
	return Update(path, map[string]json.RawMessage{"lastFolder": raw})
}

func write(path string, prefs map[string]json.RawMessage) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".preferences-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

// Handler serves the preferences over HTTP for the pages: GET
// returns the stored object (with the theme defaulted in, so the
// page always sees one); POST merges a JSON object body into it
// and returns the result. The stored format stays a general
// preferences object either way. A theme value other than dark or
// light is refused.
func Handler(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, current(path))
		case http.MethodPost:
			var changes map[string]json.RawMessage
			body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
			if err != nil || json.Unmarshal(body, &changes) != nil || changes == nil {
				http.Error(w, "preferences must be a JSON object", http.StatusBadRequest)
				return
			}
			if raw, ok := changes["theme"]; ok {
				var theme string
				if json.Unmarshal(raw, &theme) != nil || (theme != ThemeDark && theme != ThemeLight) {
					http.Error(w, `theme must be "dark" or "light"`, http.StatusBadRequest)
					return
				}
			}
			if err := Update(path, changes); err != nil {
				http.Error(w, "could not save preferences: "+err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, current(path))
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

// current is the stored object with the theme defaulted in, for
// the GET/POST responses. A corrupt file reads as just the
// default theme.
func current(path string) map[string]json.RawMessage {
	prefs, err := Load(path)
	if err != nil {
		prefs = map[string]json.RawMessage{}
	}
	if _, ok := prefs["theme"]; !ok {
		raw, _ := json.Marshal(Theme(path))
		prefs["theme"] = raw
	}
	return prefs
}

func writeJSON(w http.ResponseWriter, prefs map[string]json.RawMessage) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(prefs)
}

// ToggleButton is the sidebar theme toggle, rendered with the
// stored theme already reflected in its label so it never flips
// after paint. theme.js wires the click (apply + POST).
func ToggleButton(theme string) string {
	if theme == ThemeLight {
		return `<div class="rail-theme"><button type="button" class="theme-toggle" data-theme-toggle aria-pressed="true" title="Switch to the dark theme">☾ Dark theme</button></div>`
	}
	return `<div class="rail-theme"><button type="button" class="theme-toggle" data-theme-toggle aria-pressed="false" title="Switch to the light theme">☀ Light theme</button></div>`
}

// InjectTheme stamps the stored theme onto a page's <html> tag so
// the first paint is already the right theme — no flash while a
// script catches up. Dark is the stylesheet default and needs no
// attribute; light adds data-theme="light", which the CSS keys
// off. Pages whose html tag does not match are returned unchanged.
func InjectTheme(page []byte, path string) []byte {
	if Theme(path) != ThemeLight {
		return page
	}
	return bytes.Replace(page, []byte(`<html lang="en">`), []byte(`<html lang="en" data-theme="light">`), 1)
}
