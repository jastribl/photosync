package savedselections

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testSelection(id, name string) Selection {
	return Selection{ID: id, Name: name, Kind: KindRandom, SavedAt: time.Now()}
}

func TestStoreSharedVisibility(t *testing.T) {
	path := filepath.Join(t.TempDir(), "saved.json")
	store := NewStore(path)
	if _, _, err := store.Save(testSelection("1", "Batch"), ""); err != nil {
		t.Fatal(err)
	}
	// The same store instance is what every page reads: metas, get,
	// rename, and delete all see each other's changes immediately.
	metas, corrupt := store.Metas()
	if corrupt || len(metas) != 1 || metas[0].Name != "Batch" {
		t.Fatalf("metas = %v corrupt=%v", metas, corrupt)
	}
	if err := store.Rename("1", "Renamed"); err != nil {
		t.Fatal(err)
	}
	if sel, found := store.Get("1"); !found || sel.Name != "Renamed" {
		t.Errorf("get after rename = %v %v", sel, found)
	}
	// Duplicate save asks, overwrite keeps the ID.
	if _, dup, err := store.Save(testSelection("2", "Renamed"), ""); err != nil || dup == nil {
		t.Fatalf("duplicate save: dup=%v err=%v", dup, err)
	}
	saved, _, err := store.Save(testSelection("2", "Renamed"), DecisionOverwrite)
	if err != nil || saved.ID != "1" {
		t.Errorf("overwrite = %v %v, want ID kept", saved, err)
	}
	if err := store.Delete("1"); err != nil {
		t.Fatal(err)
	}
	if _, found := store.Get("1"); found {
		t.Error("deleted selection still present")
	}
	if err := store.Delete("1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete err = %v, want ErrNotFound", err)
	}
	// A second store over the same file (another process) loads the
	// written list from disk.
	other := NewStore(path)
	if metas, _ := other.Metas(); len(metas) != 0 {
		t.Errorf("other store metas = %v, want empty after delete", metas)
	}
}

func TestStoreCorruptRefusesWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "saved.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := NewStore(path)
	if metas, corrupt := store.Metas(); !corrupt || len(metas) != 0 {
		t.Fatalf("metas = %v corrupt=%v, want empty + corrupt", metas, corrupt)
	}
	if _, _, err := store.Save(testSelection("1", "Batch"), ""); !errors.Is(err, ErrCorrupt) {
		t.Errorf("save err = %v, want ErrCorrupt", err)
	}
	if err := store.Delete("1"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("delete err = %v, want ErrCorrupt", err)
	}
	if err := store.Rename("1", "X"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("rename err = %v, want ErrCorrupt", err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "{not json" {
		t.Error("corrupt file was overwritten")
	}
}

func TestStoreResetReloads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "saved.json")
	store := NewStore(path)
	if metas, _ := store.Metas(); len(metas) != 0 {
		t.Fatalf("metas = %v, want empty", metas)
	}
	// Another process writes the file; Reset picks it up.
	if err := Write(path, []Selection{testSelection("1", "External")}); err != nil {
		t.Fatal(err)
	}
	store.Reset()
	if metas, _ := store.Metas(); len(metas) != 1 || metas[0].Name != "External" {
		t.Errorf("metas after reset = %v, want the external write", metas)
	}
}
