package webui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
)

// DefaultLabelSelectionsPath is where the folder × album checkbox
// state lives: cache/label-selections.json, next to the other local
// caches. It is checkbox state, not data — if it is lost, the boxes
// just come back all checked and he re-chooses.
const DefaultLabelSelectionsPath = "cache/label-selections.json"

// labelSelections is the persisted folder × album state: for each
// root dir, for each album, the folder ids he unchecked, plus any
// label texts he edited for that album. Checked is the default, so
// only unchecked is stored — a folder added later (not in the file)
// starts checked, and a folder that disappeared is ignored. Edited
// label text is likewise stored only where it differs from the
// folder name, keyed by folder id (the date prefix), so renaming a
// folder's description does not lose its edit. Keyed by root dir
// and album ID, so the same folders and albums come back as he left
// them when he opens the labelling UI again for the same root.
type labelSelections struct {
	Roots map[string]map[string][]string          `json:"roots"`           // root -> album ID -> unchecked folder ids
	Texts map[string]map[string]map[string]string `json:"texts,omitempty"` // root -> album ID -> folder id -> edited label text
}

func (s *labelSelections) ensureMaps() {
	if s.Roots == nil {
		s.Roots = map[string]map[string][]string{}
	}
	if s.Texts == nil {
		s.Texts = map[string]map[string]map[string]string{}
	}
}

// loadLabelSelections reads the file. A missing, unreadable, or
// corrupt file returns an empty selection — the boxes just come back
// all checked, and the next change overwrites it. Checkbox state is
// re-derivable, so a bad file never blocks the UI.
func loadLabelSelections(path string) labelSelections {
	var s labelSelections
	data, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return labelSelections{}
	}
	s.ensureMaps()
	return s
}

// save writes the selections atomically (temp file + rename), so a
// crash mid-write cannot leave a half-written file.
func (s labelSelections) save(path string) error {
	s.ensureMaps()
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWriteFile(path, data, ".label-selections-*.tmp")
}

// atomicWriteFile writes data to path atomically: temp file in the
// same directory, then rename. On any failure the temp file is
// removed.
func atomicWriteFile(path string, data []byte, tmpPattern string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

// unchecked returns the folder ids unchecked for this root and album,
// as a set. An album with no entry has nothing unchecked: every
// folder starts checked.
func (s labelSelections) unchecked(root, albumID string) map[string]bool {
	out := map[string]bool{}
	for _, id := range s.Roots[root][albumID] {
		out[id] = true
	}
	return out
}

// setUnchecked records (or clears) one unchecked box. Clearing the
// last unchecked folder for an album drops that album's entry, and
// dropping the last album for a root drops the root, so the file does
// not accumulate stale entries for albums and folders that are gone.
func (s *labelSelections) setUnchecked(root, albumID, folderID string, unchecked bool) {
	s.ensureMaps()
	byAlbum := s.Roots[root]
	if byAlbum == nil {
		byAlbum = map[string][]string{}
		s.Roots[root] = byAlbum
	}
	ids := byAlbum[albumID]
	found := false
	for _, id := range ids {
		if id == folderID {
			found = true
			break
		}
	}
	if unchecked && !found {
		ids = append(ids, folderID)
		sort.Strings(ids)
		byAlbum[albumID] = ids
		return
	}
	if !unchecked && found {
		kept := ids[:0]
		for _, id := range ids {
			if id != folderID {
				kept = append(kept, id)
			}
		}
		if len(kept) == 0 {
			delete(byAlbum, albumID)
			if len(byAlbum) == 0 {
				delete(s.Roots, root)
			}
		} else {
			byAlbum[albumID] = kept
		}
	}
}

// labelText is the label text for one folder in one album: his
// edited text if he set one, else the folder name.
func (s *labelSelections) labelText(root, albumID, folderID, folderName string) string {
	if text := s.Texts[root][albumID][folderID]; text != "" {
		return text
	}
	return folderName
}

// setLabelText records an edited label text for one folder in one
// album. Empty text, or text equal to the folder name, clears the
// edit — the label goes back to the folder name, and nothing is
// stored for it. Empty maps are pruned so the file does not
// accumulate stale entries.
func (s *labelSelections) setLabelText(root, albumID, folderID, text, folderName string) {
	s.ensureMaps()
	if text == "" || text == folderName {
		if byAlbum := s.Texts[root]; byAlbum != nil {
			if byFolder := byAlbum[albumID]; byFolder != nil {
				delete(byFolder, folderID)
				if len(byFolder) == 0 {
					delete(byAlbum, albumID)
				}
			}
			if len(byAlbum) == 0 {
				delete(s.Texts, root)
			}
		}
		return
	}
	byAlbum := s.Texts[root]
	if byAlbum == nil {
		byAlbum = map[string]map[string]string{}
		s.Texts[root] = byAlbum
	}
	byFolder := byAlbum[albumID]
	if byFolder == nil {
		byFolder = map[string]string{}
		byAlbum[albumID] = byFolder
	}
	byFolder[folderID] = text
}
