package webassets

import (
	"fmt"
	"html"
	"strings"

	"github.com/jastribl/photosync/preferences"
)

// RailStep is one numbered step in the sidebar.
type RailStep struct {
	ID    string // "sort" / "name" / "diff" / "label"
	Label string // "1 · Sort" …
	Href  string
	// Disabled renders the step greyed with its reason as the
	// tooltip (the app's step gating); backup/standalone rails
	// never disable.
	Disabled       bool
	DisabledReason string
}

// Rail is the one sidebar every page carries (Dec 13, 2026,
// Justin: "the sidebar should be the same on all pages"): folder
// block, the four steps, Manage Albums with the low-stock badge,
// theme toggle — identical structure, links, and
// ordering everywhere; the only per-page difference is Current,
// which item is marked. Hrefs differ only where a standalone
// tool must link back into the app (absolute app URLs) or a
// backup tool serves a step itself (local path). Folder is ""
// where the server has no folder (standalone tools, app before
// a folder is chosen); ChangeFolderHref is "" where the folder
// cannot be changed from this server (backup tools' fixed root).
type Rail struct {
	Current          string // step ID, "managealbums", or ""
	Folder           string
	ChangeFolderHref string
	Steps            []RailStep
	ManageAlbumsHref string
	// StockLow/StockReady/StockTotal render the ⚠ badge beside
	// Manage Albums when the pre-created album stock is low.
	// Unknown stock is StockLow false — never a false warning.
	// The shared header JS keeps the badge live from the state
	// poll after first paint.
	StockLow   bool
	StockReady int
	StockTotal int
	Theme      string
}

// StockBadgeHTML is the low-stock badge markup, shared by the
// server render here; quotas-header.js builds the same element
// live. Keep the two in sync.
func StockBadgeHTML(href string, ready, total int) string {
	return fmt.Sprintf(`<a class="rail-stock-warning" href="%s" title="Only %d of %d pre-created albums left — create more">⚠ %d/%d</a>`,
		html.EscapeString(href), ready, total, ready, total)
}

func (r Rail) HTML() string {
	var b strings.Builder
	b.WriteString(`<div class="rail">`)
	if r.Folder != "" {
		fmt.Fprintf(&b, `<div class="rail-folder"><div class="rail-folder-label">Folder</div><div class="rail-root" title="%s">%s</div>`,
			html.EscapeString(r.Folder), html.EscapeString(r.Folder))
		if r.ChangeFolderHref != "" {
			fmt.Fprintf(&b, `<a class="rail-change" href="%s">Change folder</a>`, html.EscapeString(r.ChangeFolderHref))
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`<nav class="step-nav" aria-label="Steps">`)
	for _, step := range r.Steps {
		switch {
		case step.ID == r.Current:
			fmt.Fprintf(&b, `<span class="step current" data-step="%s" aria-current="step">%s</span>`, step.ID, step.Label)
		case step.Disabled:
			fmt.Fprintf(&b, `<span class="step disabled" data-step="%s" aria-disabled="true" title="%s">%s</span>`, step.ID, html.EscapeString(step.DisabledReason), step.Label)
		default:
			fmt.Fprintf(&b, `<a class="step" data-step="%s" href="%s">%s</a>`, step.ID, html.EscapeString(step.Href), step.Label)
		}
	}
	b.WriteString(`</nav>`)
	// Manage Albums is a side tool, not a step: same-tab
	// navigation (Dec 13, 2026, Justin — cmd-click for a new
	// tab), works regardless of folder/step state. On its own
	// page it is the current item instead of a link — the badge
	// shows there too (it was suppressed on Manage Albums
	// itself, exactly where Justin went looking for it at 4 of
	// 6). API quotas is not in the rail: it lives in the pinned
	// title/quota header on every page.
	b.WriteString(`<div class="rail-tools"><div class="rail-tool-row">`)
	if r.Current == "managealbums" {
		b.WriteString(`<span class="rail-diff current" aria-current="page">Manage Albums</span>`)
	} else {
		fmt.Fprintf(&b, `<a class="rail-diff" href="%s">Manage Albums</a>`, html.EscapeString(r.ManageAlbumsHref))
	}
	if r.StockLow {
		b.WriteString(StockBadgeHTML(r.ManageAlbumsHref, r.StockReady, r.StockTotal))
	}
	// Quit stops the server from the page (POST /api/shutdown,
	// wired in quotas-header.js, which every page loads) — the
	// close path for the Mac launchers, and handy from a
	// terminal launch too.
	b.WriteString(`</div><button type="button" class="rail-quit" data-photosync-quit title="Stop the Photosync server">Quit Photosync</button></div>`)
	b.WriteString(preferences.ToggleButton(r.Theme))
	b.WriteString(`</div>`)
	return b.String()
}
