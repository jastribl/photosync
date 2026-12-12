package webui

// Step gating for the end-to-end app (Justin's rule, Dec 11, 2026):
// step 2 (Name) stays disabled until a folder is chosen and no loose
// pictures remain in the root; step 4 (Label) stays disabled until
// that is true and every date folder has a name — no bare
// YYYY-MM-DD folders, empty or no-GPS ones included, because he
// always assigns names no matter what. Step 1 (Sort), step 3
// (Album diff, a helper), and folder choice are always available.
// The gate is computed from disk on every read, so loose pictures
// reappearing re-disable steps 2/4 and a bare folder reappearing
// re-disables step 4. Non-date directories in the root are ignored:
// naming only operates on date folders, so they never block
// labelling. Loose .AAE sidecars do not count as loose pictures
// (sorting.IsMediaFile), so a root with only orphan sidecars left
// is sorted for gating purposes.
//
// Enforcement is server-side, not just greyed tabs: direct
// navigation to /name or /label while gated redirects to the
// earliest incomplete step (Earliest). Landing is separate
// (Justin's rule, Dec 12, 2026: "only move to step 2 once we pick
// a folder"): picking a folder, and the landing page "/", go to
// Sort while loose pictures remain and otherwise to Name — even
// when every folder is already named. Landing never auto-jumps to
// Album diff or Label; those are reached by their tabs and the
// continue links. The backup tools (suggestnames/labelui) are not
// gated.

import (
	"fmt"
	"os"

	"github.com/jastribl/photosync/sorting"
	"github.com/jastribl/photosync/suggest"
)

// stepGateView is the gate as pages and state endpoints see it.
type stepGateView struct {
	EndToEnd     bool   `json:"endToEnd"`
	RootChosen   bool   `json:"rootChosen"`
	Loose        int    `json:"loose"`
	BareFolders  int    `json:"bareFolders"`
	NameEnabled  bool   `json:"nameEnabled"`
	LabelEnabled bool   `json:"labelEnabled"`
	NameReason   string `json:"nameReason,omitempty"`
	LabelReason  string `json:"labelReason,omitempty"`
	// Earliest is the earliest incomplete step's path, where gated
	// direct navigation bounces to: "/" (choose a folder), "/sort"
	// (loose pictures), or "/name" (bare folders, or everything
	// done — nothing is incomplete then, and no bounce happens).
	Earliest string `json:"earliest"`
	// Landing is where picking a folder and the landing page "/"
	// go: "/" (no folder yet), "/sort" (loose pictures remain), or
	// "/name" (sorted, whether or not naming is already done).
	// Never Album diff or Label — see the package comment above.
	Landing string `json:"landing"`
}

// stepGate computes the current gate from the root on disk.
func (s *Server) stepGate() stepGateView {
	return s.stepGateForRoot(s.currentRoot())
}

// stepGateForRoot is stepGate for a caller that already holds s.mu
// (the naming state handlers), so it must not lock it again.
func (s *Server) stepGateForRoot(root string) stepGateView {
	if !s.endToEnd {
		return stepGateView{RootChosen: true, NameEnabled: true, LabelEnabled: true, Earliest: "/label", Landing: "/label"}
	}
	gate := stepGateView{EndToEnd: true, Earliest: "/", Landing: "/"}
	if root == "" {
		gate.NameReason = "Choose a folder first"
		gate.LabelReason = "Choose a folder first"
		return gate
	}
	gate.RootChosen = true
	entries, err := os.ReadDir(root)
	if err != nil {
		gate.NameReason = fmt.Sprintf("Could not read the folder: %v", err)
		gate.LabelReason = gate.NameReason
		gate.Earliest = "/sort"
		gate.Landing = "/sort"
		return gate
	}
	for _, entry := range entries {
		if entry.IsDir() {
			if _, ok := suggest.ParseFolderDate(entry.Name()); ok && folderDescription(entry.Name()) == "" {
				gate.BareFolders++
			}
			continue
		}
		if sorting.IsMediaFile(entry.Name()) {
			gate.Loose++
		}
	}
	gate.NameEnabled = gate.Loose == 0
	gate.LabelEnabled = gate.Loose == 0 && gate.BareFolders == 0
	switch {
	case gate.Loose > 0:
		gate.NameReason = fmt.Sprintf("Sort the loose pictures first (%d loose)", gate.Loose)
		gate.LabelReason = gate.NameReason
		gate.Earliest = "/sort"
		gate.Landing = "/sort"
	case gate.BareFolders > 0:
		gate.LabelReason = fmt.Sprintf("Name every date folder first (%d still unnamed)", gate.BareFolders)
		gate.Earliest = "/name"
		gate.Landing = "/name"
	default:
		// Everything sorted and named: nothing is incomplete, and
		// landing still goes to Name (step 2) rather than jumping
		// ahead to Album diff or Label.
		gate.Earliest = "/name"
		gate.Landing = "/name"
	}
	return gate
}
