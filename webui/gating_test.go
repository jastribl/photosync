package webui

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jastribl/photosync/suggest"
)

func gateRoot(t *testing.T, dirs []string, files []string) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range dirs {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range files {
		if err := os.WriteFile(filepath.Join(root, file), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestStepGatingMatrixAndRedirects(t *testing.T) {
	// No folder: steps 2/3 redirect to folder choice, tabs disabled.
	s, _ := newPhotosyncTestServer(t, "")
	for _, path := range []string{"/name", "/label"} {
		status, location, _ := getPage(t, s, path)
		if status != http.StatusSeeOther || location != "/" {
			t.Errorf("no folder GET %s = %d %q, want 303 /", path, status, location)
		}
	}
	_, _, body := getPage(t, s, "/")
	if !strings.Contains(body, `class="step disabled" data-step="name" aria-disabled="true" title="Choose a folder first"`) ||
		!strings.Contains(body, `class="step disabled" data-step="label" aria-disabled="true" title="Choose a folder first"`) {
		t.Errorf("choice screen should render steps 2/3 disabled with reasons")
	}

	// Loose picture + bare folder: both steps gated to sort. An
	// orphan .AAE and a non-date directory do not add to the counts.
	root := gateRoot(t,
		[]string{"2026-11-20", "exports"},
		[]string{"loose.jpg", "ORPHAN.AAE", "notes.txt"})
	s, _ = newPhotosyncTestServer(t, root)
	gate := s.stepGate()
	if gate.Loose != 1 || gate.BareFolders != 1 || gate.NameEnabled || gate.LabelEnabled || gate.Earliest != "/sort" {
		t.Errorf("loose+bare gate = %+v, want loose 1, bare 1, both disabled, earliest /sort", gate)
	}
	for _, path := range []string{"/", "/name", "/label"} {
		status, location, _ := getPage(t, s, path)
		if status != http.StatusSeeOther || location != "/sort" {
			t.Errorf("loose GET %s = %d %q, want 303 /sort", path, status, location)
		}
	}
	_, _, body = getPage(t, s, "/sort")
	if !strings.Contains(body, `title="Sort the loose pictures first (1 loose)"`) {
		t.Errorf("sort page rail should explain the disabled steps")
	}

	// Sorted but a bare (empty) date folder remains: naming open,
	// labelling gated to naming. Non-date dirs and orphan .AAE
	// files do not block.
	root = gateRoot(t,
		[]string{"2026-11-20", "2026-11-21 - Souvla", "exports"},
		[]string{"ORPHAN.AAE"})
	s, _ = newPhotosyncTestServer(t, root)
	gate = s.stepGate()
	if gate.Loose != 0 || gate.BareFolders != 1 || !gate.NameEnabled || gate.LabelEnabled || gate.Earliest != "/name" {
		t.Errorf("bare gate = %+v, want name enabled, label disabled, earliest /name", gate)
	}
	if status, _, _ := getPage(t, s, "/name"); status != http.StatusOK {
		t.Errorf("bare GET /name = %d, want 200", status)
	}
	status, location, _ := getPage(t, s, "/label")
	if status != http.StatusSeeOther || location != "/name" {
		t.Errorf("bare GET /label = %d %q, want 303 /name", status, location)
	}
	status, location, _ = getPage(t, s, "/")
	if status != http.StatusSeeOther || location != "/name" {
		t.Errorf("bare landing = %d %q, want 303 /name", status, location)
	}
	_, _, body = getPage(t, s, "/name")
	if !strings.Contains(body, `<a class="step" data-step="sort" href="/sort">`) ||
		!strings.Contains(body, `class="step disabled" data-step="label" aria-disabled="true" title="Name every date folder first (1 still unnamed)"`) {
		t.Errorf("naming rail should link sort and disable label with its reason")
	}

	// Everything named: labelling open, landing goes there.
	root = gateRoot(t,
		[]string{"2026-11-20 - Souvla", "exports"},
		[]string{"ORPHAN.AAE"})
	s, _ = newPhotosyncTestServer(t, root)
	gate = s.stepGate()
	if !gate.NameEnabled || !gate.LabelEnabled || gate.Earliest != "/label" {
		t.Errorf("all-named gate = %+v, want both enabled, earliest /label", gate)
	}
	status, location, _ = getPage(t, s, "/")
	if status != http.StatusSeeOther || location != "/label" {
		t.Errorf("all-named landing = %d %q, want 303 /label", status, location)
	}
	if status, _, _ := getPage(t, s, "/label"); status != http.StatusOK {
		t.Errorf("all-named GET /label = %d, want 200", status)
	}

	// Re-gating: a loose picture reappearing disables both steps
	// again; removing it and adding a bare folder disables label.
	if err := os.WriteFile(filepath.Join(root, "again.jpg"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	status, location, _ = getPage(t, s, "/label")
	if status != http.StatusSeeOther || location != "/sort" {
		t.Errorf("re-gated loose GET /label = %d %q, want 303 /sort", status, location)
	}
	if err := os.Remove(filepath.Join(root, "again.jpg")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "2026-11-22"), 0755); err != nil {
		t.Fatal(err)
	}
	status, location, _ = getPage(t, s, "/label")
	if status != http.StatusSeeOther || location != "/name" {
		t.Errorf("re-gated bare GET /label = %d %q, want 303 /name", status, location)
	}
}

func TestBackupToolsNotGated(t *testing.T) {
	root := gateRoot(t, []string{"2026-11-20"}, []string{"loose.jpg"})
	backup := newTestServer(t, root, suggest.NewStubClient())
	status, _, body := getPage(t, backup, "/")
	if status != http.StatusOK {
		t.Fatalf("backup naming = %d, want 200 (not gated)", status)
	}
	if strings.Contains(body, "step disabled") {
		t.Errorf("backup rail should not disable steps")
	}
	if gate := backup.stepGate(); !gate.NameEnabled || !gate.LabelEnabled {
		t.Errorf("backup gate = %+v, want both enabled", gate)
	}
}
