// Package webassets holds the shared frontend components of the
// photosync pages — one stylesheet (palette, buttons, saved
// selection list/dialog, spinner, quota header), the
// saved-selection JS helpers, and the quota-header component —
// embedded here and served by every server (app steps, mounted
// tools, standalone backups) so the pages stay visually
// consistent instead of each carrying a drifting copy.
package webassets

import (
	_ "embed"
	"net/http"
)

//go:embed shared.css
var SharedCSS []byte

//go:embed saved.js
var SavedJS []byte

//go:embed picker.js
var PickerJS []byte

//go:embed album-filter.js
var AlbumFilterJS []byte

//go:embed quotas-header.js
var QuotasHeaderJS []byte

//go:embed theme.js
var ThemeJS []byte

// ServeSharedCSS serves the shared stylesheet.
func ServeSharedCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Write(SharedCSS)
}

// ServeSavedJS serves the shared saved-selection helpers.
func ServeSavedJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(SavedJS)
}

// ServePickerJS serves the shared Picker behavior helpers.
func ServePickerJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(PickerJS)
}

// ServeAlbumFilterJS serves the shared album filter component.
func ServeAlbumFilterJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(AlbumFilterJS)
}

// ServeQuotasHeaderJS serves the shared quota-header component.
func ServeQuotasHeaderJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(QuotasHeaderJS)
}

// ServeThemeJS serves the shared theme toggle script.
func ServeThemeJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(ThemeJS)
}

// JSHandler returns a handler serving one embedded script.
func JSHandler(script []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(script)
	}
}

// CSSHandler returns a handler serving one embedded stylesheet.
func CSSHandler(sheet []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write(sheet)
	}
}
