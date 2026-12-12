package webui

// Seeing the plan before applying it: a thumbnail proxy for picked
// photos, and a read-only visualization page that shows the album
// as it would look with the labels applied.
//
// The proxy exists because a Picker base URL needs an Authorization
// header to download, which a plain <img> cannot send (the same
// reason findmissing proxies its thumbnails). It serves the plan's
// anchor hover previews and the visualization grid. Base URLs live
// about 60 minutes, so a stale pick's thumbnails fail here with a
// 502 and the pages degrade to filename placeholders — the plan
// itself never depends on them.
//
// The visualization opens in a new tab from a plan ("View
// visualization"). The URL carries only the album ID plus the
// small browser-session bits (unchecked plan rows, edited label
// texts) as query parameters; the picked set and the computed plan
// stay in server memory, so nothing is cached to disk and the URL
// stays short. Photos render newest-first (the order placement
// assumes), with label banners at their planned positions: front
// labels at the top, the rest right after their anchor photo.
// Unchecked rows show as ghost banners, so he can see what he is
// leaving out; folders with no photos in the album have no banner.
// There are no run controls — applying labels stays on the
// labelling page.

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jastribl/photosync/photos"
)

// labelThumbSuffix builds the size suffix for a base URL: "=w400"
// for a photo (which also converts HEIC to JPEG), "=w400-h300-no"
// for a video thumbnail frame (the -no drops the play-button
// overlay). The width is clamped to [100, 1600].
func labelThumbSuffix(item *photos.MediaItem, widthParam string) string {
	width := 400
	if n, err := strconv.Atoi(widthParam); err == nil {
		width = min(max(n, 100), 1600)
	}
	if strings.HasPrefix(item.MimeType, "video/") {
		return fmt.Sprintf("=w%d-h%d-no", width, width*3/4)
	}
	return fmt.Sprintf("=w%d", width)
}

// handleLabelThumb serves one picked photo's thumbnail through the
// server, fetched from its base URL with the user's token. The
// item must be in the album's current pick — the endpoint is not a
// general fetch proxy.
func (s *Server) handleLabelThumb(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	s.label.mu.Lock()
	album, err := s.labelVisibleAlbumLocked(r.PathValue("id"))
	var item *photos.MediaItem
	if err == nil {
		for _, candidate := range album.items {
			if candidate.ID == r.PathValue("itemId") {
				item = candidate
				break
			}
		}
	}
	s.label.mu.Unlock()
	if err != nil || item == nil || item.BaseURL == "" {
		http.Error(w, "unknown thumbnail", http.StatusNotFound)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet,
		item.BaseURL+labelThumbSuffix(item, r.URL.Query().Get("w")), nil)
	if err != nil {
		http.Error(w, "could not build the thumbnail request", http.StatusInternalServerError)
		return
	}
	resp, err := s.photos.DoWithAuth(req)
	if err != nil {
		log.Printf("label thumb %s: fetch failed: %v", item.ID, err)
		http.Error(w, "could not fetch the thumbnail", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// Most likely an expired base URL (they live ~60 minutes).
		log.Printf("label thumb %s: upstream %d", item.ID, resp.StatusCode)
		http.Error(w, "could not fetch the thumbnail", http.StatusBadGateway)
		return
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if _, err := io.Copy(w, resp.Body); err != nil {
		log.Printf("label thumb %s: streaming failed: %v", item.ID, err)
	}
}

// visualizeBanner is one label banner in the grid: the exact text
// the run would write, or a ghost for a row unchecked in the plan.
type visualizeBanner struct {
	text     string
	disabled bool
}

// handleLabelVisualize renders the read-only visualization for one
// album's plan. Query parameters carry the page session's plan
// state: unchecked=<folderId>,<folderId> and texts=<JSON object of
// folderId -> edited text>. Both are optional; without them the
// membership defaults show.
func (s *Server) handleLabelVisualize(w http.ResponseWriter, r *http.Request) {
	if s.label == nil || s.photos == nil {
		http.Error(w, "labelling is not available on this server", http.StatusServiceUnavailable)
		return
	}
	unchecked := map[string]bool{}
	for _, folderID := range strings.Split(r.URL.Query().Get("unchecked"), ",") {
		if folderID != "" {
			unchecked[folderID] = true
		}
	}
	texts := map[string]string{}
	if raw := r.URL.Query().Get("texts"); raw != "" {
		_ = json.Unmarshal([]byte(raw), &texts) // a bad value just means no edits
	}

	s.label.mu.Lock()
	album, err := s.labelVisibleAlbumLocked(r.PathValue("id"))
	var title string
	var items []*photos.MediaItem
	var preview []labelPlanItem
	if err == nil {
		title = album.title
		items = append(items, album.items...)
		preview, _, _ = s.labelPlanLocked(album, nil, nil)
	}
	s.label.mu.Unlock()

	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n" +
		"<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n" +
		"<title>Visualization</title>\n<link rel=\"stylesheet\" href=\"/label.css\">\n</head>\n<body>\n" +
		"<div class=\"app-layout\">\n")
	b.WriteString(s.stepNav("label"))
	b.WriteString("\n<div class=\"app-main\">\n")
	if err != nil {
		fmt.Fprintf(&b, "<header><h1>Visualization</h1></header>\n<p class=\"hint\">That album is not in the labelling list (it may be hidden, or gone from the album list). Go back to the labelling tab and open the visualization from its plan.</p>\n")
	} else if len(items) == 0 {
		fmt.Fprintf(&b, "<header><h1>%s — visualization</h1></header>\n<p class=\"hint\">This album has no pick yet, so there is nothing to visualize. Pick its photos on the labelling page first.</p>\n",
			html.EscapeString(title))
	} else {
		// Banners by position: front labels first (plan order),
		// the rest keyed by their anchor photo's ID.
		var front []visualizeBanner
		afterAnchor := map[string][]visualizeBanner{}
		enabled, ghosts := 0, 0
		for _, item := range preview {
			if !item.Labelable {
				continue
			}
			text := item.Text
			if edited := strings.TrimSpace(texts[item.FolderID]); edited != "" {
				text = edited
			}
			banner := visualizeBanner{text: text, disabled: unchecked[item.FolderID]}
			if banner.disabled {
				ghosts++
			} else {
				enabled++
			}
			if item.Front {
				front = append(front, banner)
			} else {
				afterAnchor[item.AnchorID] = append(afterAnchor[item.AnchorID], banner)
			}
		}
		// Album order: newest first, matching the placement rules.
		sort.SliceStable(items, func(i, j int) bool {
			ti, ei := time.Parse(time.RFC3339, items[i].MediaMetadata.CreationTime)
			tj, ej := time.Parse(time.RFC3339, items[j].MediaMetadata.CreationTime)
			if ei == nil && ej == nil && !ti.Equal(tj) {
				return ti.After(tj)
			}
			if items[i].MediaMetadata.CreationTime != items[j].MediaMetadata.CreationTime {
				return items[i].MediaMetadata.CreationTime > items[j].MediaMetadata.CreationTime
			}
			return items[i].Filename < items[j].Filename
		})

		fmt.Fprintf(&b, "<header><h1>%s — visualization</h1></header>\n", html.EscapeString(title))
		fmt.Fprintf(&b, "<p class=\"hint visualize-note\">Read-only preview of the %d picked photos, newest first, with the %d label%s the run would add%s. Nothing is applied from here.</p>\n",
			len(items), enabled, plural(enabled), ghostNote(ghosts))
		b.WriteString("<div class=\"visualize-grid\">\n")
		for _, banner := range front {
			writeVisualizeBanner(&b, banner)
		}
		for _, item := range items {
			fmt.Fprintf(&b, "<figure class=\"visualize-photo\"><img loading=\"lazy\" src=\"/api/label/albums/%s/thumb/%s?w=400\" alt=\"%s\" onerror=\"this.parentElement.classList.add('thumb-missing')\"><figcaption>%s</figcaption></figure>\n",
				html.EscapeString(album.id), html.EscapeString(item.ID),
				html.EscapeString(item.Filename), html.EscapeString(item.Filename))
			for _, banner := range afterAnchor[item.ID] {
				writeVisualizeBanner(&b, banner)
			}
		}
		b.WriteString("</div>\n")
	}
	b.WriteString("</div>\n</div>\n</body>\n</html>\n")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(b.String()))
}

func writeVisualizeBanner(b *strings.Builder, banner visualizeBanner) {
	if banner.disabled {
		fmt.Fprintf(b, "<div class=\"visualize-banner visualize-ghost\"><span class=\"visualize-banner-text\">%s</span> <span class=\"visualize-ghost-note\">not enabled for this run</span></div>\n",
			html.EscapeString(banner.text))
		return
	}
	fmt.Fprintf(b, "<div class=\"visualize-banner\"><span class=\"visualize-banner-text\">%s</span></div>\n",
		html.EscapeString(banner.text))
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func ghostNote(ghosts int) string {
	if ghosts == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d more shown ghosted — not enabled for this run)", ghosts)
}
