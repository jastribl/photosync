package webui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLabelSelectionsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "label-selections.json")
	s := loadLabelSelections(path)
	if s.unchecked("/root", "album-1")["2026-11-20"] {
		t.Error("a fresh selection should have nothing unchecked")
	}
	s.setUnchecked("/root", "album-1", "2026-11-20", true)
	s.setUnchecked("/root", "album-1", "2026-11-21", true)
	s.setUnchecked("/root", "album-2", "2026-11-20", true)
	if err := s.save(path); err != nil {
		t.Fatal(err)
	}
	got := loadLabelSelections(path)
	if !got.unchecked("/root", "album-1")["2026-11-20"] || !got.unchecked("/root", "album-1")["2026-11-21"] {
		t.Errorf("album-1 should keep both unchecked folders, got %+v", got)
	}
	if got.unchecked("/root", "album-1")["2026-11-22"] {
		t.Error("a folder never unchecked should stay checked")
	}
	if !got.unchecked("/root", "album-2")["2026-11-20"] {
		t.Error("album-2's unchecked folder should be separate from album-1's")
	}
	if len(got.unchecked("/other-root", "album-1")) != 0 {
		t.Error("a different root should have nothing unchecked")
	}
}

func TestLabelSelectionsUncheckNewFolderChecked(t *testing.T) {
	// A folder added later is not in the file, so it starts checked —
	// the stored state only ever unchecks folders he unchecked.
	s := labelSelections{}
	s.setUnchecked("/root", "album-1", "2026-11-20", true)
	if s.unchecked("/root", "album-1")["2026-11-21"] {
		t.Error("a folder not in the file should start checked")
	}
}

func TestLabelSelectionsPrunesEmptyEntries(t *testing.T) {
	s := labelSelections{}
	s.setUnchecked("/root", "album-1", "2026-11-20", true)
	s.setUnchecked("/root", "album-1", "2026-11-20", false)
	if len(s.Roots) != 0 {
		t.Errorf("clearing the last unchecked box should drop the root, got %+v", s.Roots)
	}
}

func TestLabelSelectionsCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "label-selections.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := loadLabelSelections(path); len(got.Roots) != 0 {
		t.Errorf("a corrupt file should load as empty, got %+v", got)
	}
}
