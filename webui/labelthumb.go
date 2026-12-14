package webui

// The anchor thumbnail proxy: a Picker base URL needs an
// Authorization header to download, which a plain <img> cannot
// send (the same reason albumdiff proxies its thumbnails), so the
// plan's anchor hover previews fetch through here. Base URLs live
// about 60 minutes, so a stale pick's thumbnails fail with a 502
// and the page degrades to filename placeholders — the plan itself
// never depends on them.

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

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
