package webui

// Seeing the plan before applying it: a thumbnail proxy for picked
// photos, and a read-only visualization (a modal on the labelling
// page) that shows the album as it would look with the labels
// applied.
//
// The proxy exists because a Picker base URL needs an Authorization
// header to download, which a plain <img> cannot send (the same
// reason albumdiff proxies its thumbnails). It serves the plan's
// anchor hover previews and the visualization grid. Base URLs live
// about 60 minutes, so a stale pick's thumbnails fail here with a
// 502 and the pages degrade to filename placeholders — the plan
// itself never depends on them.
//
// The visualization opens as a modal from a plan ("View
// visualization"); the old new-tab page is retired. The page posts
// the small browser-session bits (unchecked plan rows, edited label
// texts) in-page and gets the entry sequence back as JSON; the
// picked set and computed plan stay in server memory, so nothing is
// cached to disk. Photos render newest-first (the order placement
// assumes), with label banners at their planned positions: front
// labels at the top, the rest right after their anchor photo.
// Unchecked rows show as ghost banners, so he can see what he is
// leaving out; folders with no photos in the album have no banner.
// Each entry carries whether it falls in the labelled range — the
// photos in folders planned to label plus everything between the
// first and last labelled folders — so the modal can filter to that
// range (the default) or show the whole album. There are no run
// controls — applying labels stays on the labelling page.

import (
	"encoding/json"
	"fmt"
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
		for _, candidate := range album.Items {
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

// visualizeEntry is one cell of the modal grid: a photo or a label
// banner, in display order. InRange marks the labelled range (see
// the package comment); Labelled marks a photo in a folder planned
// to label.
type visualizeEntry struct {
	Type       string `json:"type"` // "photo" or "banner"
	ItemID     string `json:"itemId,omitempty"`
	Filename   string `json:"filename,omitempty"`
	FolderID   string `json:"folderId,omitempty"`
	FolderName string `json:"folderName,omitempty"`
	Text       string `json:"text,omitempty"`
	Ghost      bool   `json:"ghost,omitempty"`
	Labelled   bool   `json:"labelled,omitempty"`
	InRange    bool   `json:"inRange"`
}

type visualizeView struct {
	Title           string           `json:"title"`
	Entries         []visualizeEntry `json:"entries"`
	PhotoCount      int              `json:"photoCount"`
	RangePhotoCount int              `json:"rangePhotoCount"`
	Enabled         int              `json:"enabled"`
	Ghosts          int              `json:"ghosts"`
	RangeAvailable  bool             `json:"rangeAvailable"`
}

type visualizeBanner struct {
	entry       visualizeEntry
	folderIndex int
}

// handleLabelVisualization returns the visualization entries for
// one album's plan as JSON for the modal. The request body carries
// the page session's plan state: texts (folderId -> edited text)
// and unchecked (folder ids), the same shape as the run request.
func (s *Server) handleLabelVisualization(w http.ResponseWriter, r *http.Request) {
	if !s.requireLabel(w) {
		return
	}
	var req struct {
		Texts     map[string]string `json:"texts"`
		Unchecked []string          `json:"unchecked"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	unchecked := map[string]bool{}
	for _, folderID := range req.Unchecked {
		unchecked[folderID] = true
	}

	s.label.mu.Lock()
	album, err := s.labelVisibleAlbumLocked(r.PathValue("id"))
	var view visualizeView
	if err == nil {
		view = s.visualizeViewLocked(album, req.Texts, unchecked)
	}
	s.label.mu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "that album is not in the labelling list (it may be hidden, or gone from the album list)"})
		return
	}
	if view.PhotoCount == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "this album has no pick yet, so there is nothing to visualize — pick its photos first"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "view": view})
}

func (s *Server) visualizeViewLocked(album *labelAlbumState, texts map[string]string, unchecked map[string]bool) visualizeView {
	preview, _, _, _, folders, infos := s.labelPlanDataLocked(album, nil, nil)
	items := append([]*photos.MediaItem{}, album.Items...)

	// Folder membership by item ID. A duplicate filename can match
	// several folders; the photo counts as labelled if any enabled
	// folder contains it.
	folderIndexesByItem := map[string][]int{}
	for i, info := range infos {
		if i >= len(folders) {
			break
		}
		for _, item := range info.MediaItems {
			folderIndexesByItem[item.ID] = append(folderIndexesByItem[item.ID], i)
		}
	}
	enabledFolder := map[int]bool{}
	minEnabled, maxEnabled := -1, -1
	for i, item := range preview {
		if item.Labelable && !unchecked[item.FolderID] {
			enabledFolder[i] = true
			if minEnabled < 0 {
				minEnabled = i
			}
			maxEnabled = i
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

	// The labelled range in photo order: first to last photo in an
	// enabled folder, inclusive — so photos from folders not being
	// labelled between them are shown too.
	first, last := -1, -1
	labelled := make([]bool, len(items))
	for idx, item := range items {
		for _, folderIndex := range folderIndexesByItem[item.ID] {
			if enabledFolder[folderIndex] {
				labelled[idx] = true
				break
			}
		}
		if labelled[idx] {
			if first < 0 {
				first = idx
			}
			last = idx
		}
	}
	rangeAvailable := first >= 0

	// Banners by position: front labels first (plan order), the
	// rest keyed by their anchor photo's ID.
	var front []visualizeBanner
	afterAnchor := map[string][]visualizeBanner{}
	enabled, ghosts := 0, 0
	for i, item := range preview {
		if !item.Labelable {
			continue
		}
		text := item.Text
		if edited := strings.TrimSpace(texts[item.FolderID]); edited != "" {
			text = edited
		}
		ghost := unchecked[item.FolderID]
		if ghost {
			ghosts++
		} else {
			enabled++
		}
		inRange := false
		if !ghost {
			// An enabled banner always shows in range mode, even
			// when its anchor photo sits just outside the range.
			inRange = rangeAvailable
		} else if rangeAvailable && i >= minEnabled && i <= maxEnabled {
			inRange = true
		}
		banner := visualizeBanner{
			entry: visualizeEntry{
				Type: "banner", FolderID: item.FolderID, FolderName: item.Text,
				Text: text, Ghost: ghost, InRange: inRange,
			},
			folderIndex: i,
		}
		if item.Front {
			front = append(front, banner)
		} else {
			afterAnchor[item.AnchorID] = append(afterAnchor[item.AnchorID], banner)
		}
	}

	view := visualizeView{
		Title: album.title, PhotoCount: len(items),
		Enabled: enabled, Ghosts: ghosts, RangeAvailable: rangeAvailable,
		Entries: []visualizeEntry{},
	}
	for _, banner := range front {
		view.Entries = append(view.Entries, banner.entry)
	}
	for idx, item := range items {
		entry := visualizeEntry{
			Type: "photo", ItemID: item.ID, Filename: item.Filename,
			Labelled: labelled[idx],
			InRange:  rangeAvailable && idx >= first && idx <= last,
		}
		if indexes := folderIndexesByItem[item.ID]; len(indexes) > 0 && indexes[0] < len(folders) {
			entry.FolderID = folders[indexes[0]].id
			entry.FolderName = folders[indexes[0]].name
		}
		if entry.InRange {
			view.RangePhotoCount++
		}
		view.Entries = append(view.Entries, entry)
		for _, banner := range afterAnchor[item.ID] {
			view.Entries = append(view.Entries, banner.entry)
		}
	}
	return view
}
