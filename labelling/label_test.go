package labelling

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jastribl/photosync/photos"
)

// stubAdder fails for the anchors in missing and succeeds for the
// rest, recording every call. The missing error is the exact API
// error the real call returns for a photo not in the album.
type stubAdder struct {
	missing map[string]bool
	calls   []string
}

func (s *stubAdder) AddTextEnrichmentToAlbum(albumID string, after *photos.MediaItem, text string) (*photos.AddEnrichmentResponse, error) {
	anchor := "<front>"
	if after != nil {
		anchor = after.Filename
	}
	s.calls = append(s.calls, fmt.Sprintf("%s after %s", text, anchor))
	if after != nil && s.missing[after.ID] {
		return nil, &photos.ErrorResponse{Status: "INVALID_ARGUMENT", Message: "Invalid media item ID."}
	}
	return &photos.AddEnrichmentResponse{}, nil
}

func testAnchor(id, filename string) *photos.MediaItem {
	return &photos.MediaItem{ID: id, Filename: filename}
}

func TestAddLabelWithFallback(t *testing.T) {
	adder := &stubAdder{missing: map[string]bool{"a": true}}
	knownMissing := map[string]bool{}
	var lines []string
	logf := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	placement := LabelPlacement{Text: "2026-11-20", Anchors: []*photos.MediaItem{testAnchor("a", "IMG_1.jpg"), testAnchor("b", "IMG_2.jpg")}}
	if err := AddLabelWithFallback(adder, "album-1", placement, knownMissing, logf); err != nil {
		t.Fatalf("a label with a working fallback should be added, got %v", err)
	}
	if len(adder.calls) != 2 || adder.calls[1] != "2026-11-20 after IMG_2.jpg" {
		t.Errorf("the fallback anchor should be tried second, got %v", adder.calls)
	}
	if !knownMissing["a"] {
		t.Error("the failed anchor should be recorded as missing")
	}
	if !strings.Contains(strings.Join(lines, "\n"), "fell back to anchor 'IMG_2.jpg'") {
		t.Errorf("the log should say it fell back, got %v", lines)
	}
}

func TestAddLabelWithFallbackAllMissing(t *testing.T) {
	adder := &stubAdder{missing: map[string]bool{"a": true, "b": true}}
	knownMissing := map[string]bool{}
	var lines []string
	logf := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	placement := LabelPlacement{Text: "2026-11-20", Anchors: []*photos.MediaItem{testAnchor("a", "IMG_1.jpg"), testAnchor("b", "IMG_2.jpg")}}
	if err := AddLabelWithFallback(adder, "album-1", placement, knownMissing, logf); err == nil {
		t.Error("a label with no working anchor should fail")
	}
	if !knownMissing["a"] || !knownMissing["b"] {
		t.Errorf("both failed anchors should be recorded as missing, got %v", knownMissing)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "Not in album: 'IMG_1.jpg' (anchor 1 of 2") {
		t.Errorf("the log should carry the per-miss lines, got %v", lines)
	}
}

func TestAddLabelWithFallbackFront(t *testing.T) {
	adder := &stubAdder{missing: map[string]bool{}}
	knownMissing := map[string]bool{}
	var lines []string
	logf := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	placement := LabelPlacement{Text: "2026-11-21", Anchors: nil}
	if err := AddLabelWithFallback(adder, "album-1", placement, knownMissing, logf); err != nil {
		t.Fatalf("a label with no anchors goes at the front, got %v", err)
	}
	if len(adder.calls) != 1 || adder.calls[0] != "2026-11-21 after <front>" {
		t.Errorf("the front placement should be one call with no anchor, got %v", adder.calls)
	}
}

// Anchor log lines carry the anchor's date so same-name anchors
// from different days are distinguishable.
func TestAddLabelLogIncludesAnchorDate(t *testing.T) {
	adder := &stubAdder{missing: map[string]bool{}}
	var lines []string
	logf := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	anchor := &photos.MediaItem{ID: "jul", Filename: "IMG_0267.HEIC", MediaMetadata: photos.MediaMetadata{CreationTime: "2026-07-13T17:00:00Z"}}
	placement := LabelPlacement{Text: "2026-02-01", Anchors: []*photos.MediaItem{anchor}}
	if err := AddLabelWithFallback(adder, "album-1", placement, map[string]bool{}, logf); err != nil {
		t.Fatal(err)
	}
	want := "Added label '2026-02-01' after 'IMG_0267.HEIC' (2026-07-13)"
	if len(lines) != 1 || lines[0] != want {
		t.Errorf("log = %v, want [%s]", lines, want)
	}
}
