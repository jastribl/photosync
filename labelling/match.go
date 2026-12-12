package labelling

import (
	"log"
	"os"
	"sort"
	"strings"

	"github.com/jastribl/photosync/matching"
	"github.com/jastribl/photosync/photos"
)

// Duplicate-filename matching. Matching picked items to local files
// by lowercase filename alone misattributes duplicates: IMG_0267.HEIC
// in both a February and a July folder, with both copies in the
// album, made both folders claim both copies, so both labels
// anchored after the oldest copy and the July label landed in the
// February section.
//
// The rule now: a name that is unique on both sides (one local file
// across all folders, one picked item) matches exactly as before,
// with no time check — a time edited in Google Photos, or a file
// with no EXIF, must keep working. A duplicate name (several local
// files across folders and/or several picked copies) is
// disambiguated by capture time (the shared matching package),
// and each picked copy is assigned to at most one local file. A
// pairing needs a clear winner; anything genuinely ambiguous counts for no
// folder's membership or anchoring and is reported on the folder
// (FolderInfo.AmbiguousDuplicates) instead of guessed.

// localFile is one local file that could claim a picked item: its
// folder (index into the dirs list), its name as on disk, and its
// full path for metadata reads. Several files with the same name
// inside one folder (subfolders) collapse to one localFile: they
// belong to the same folder either way, so they cannot
// misattribute across folders.
type localFile struct {
	folder int
	name   string
	path   string
}

// collectLocalFiles lists each folder's files by lowercase name,
// recursing into subfolders like files.GetAllFilenamesInDir (and,
// like it, a directory that cannot be read is fatal — silently
// dropping photos would mislabel the album).
func collectLocalFiles(dirs []string) []map[string]*localFile {
	perFolder := make([]map[string]*localFile, len(dirs))
	for i, dir := range dirs {
		byLower := map[string]*localFile{}
		queue := []string{dir}
		for len(queue) > 0 {
			next := queue[0]
			queue = queue[1:]
			entries, err := os.ReadDir(next)
			if err != nil {
				log.Fatalf("Error reading dir '%s': %s\n", next, err.Error())
			}
			for _, entry := range entries {
				if entry.IsDir() {
					queue = append(queue, next+entry.Name()+"/")
					continue
				}
				if entry.Name() == ".DS_Store" {
					continue
				}
				lower := strings.ToLower(entry.Name())
				if _, ok := byLower[lower]; !ok {
					byLower[lower] = &localFile{folder: i, name: entry.Name(), path: next + entry.Name()}
				}
			}
		}
		perFolder[i] = byLower
	}
	return perFolder
}

// matchPickedToFolders is FolderInfosForDirs' matching core: for
// every lowercase name present locally, decide which folder (if
// any) each picked copy belongs to. Returns per-folder matched
// items (unordered; the caller sorts oldest first) and per-folder
// ambiguous duplicate names for reporting.
func matchPickedToFolders(dirs []string, perFolder []map[string]*localFile, pickedByLower map[string][]*photos.MediaItem) (matchedByFolder [][]*photos.MediaItem, ambiguousByFolder [][]string) {
	matchedByFolder = make([][]*photos.MediaItem, len(dirs))
	ambiguousByFolder = make([][]string, len(dirs))

	// Group local files by lowercase name across all folders.
	localsByLower := map[string][]*localFile{}
	for _, byLower := range perFolder {
		for lower, l := range byLower {
			localsByLower[lower] = append(localsByLower[lower], l)
		}
	}
	// Deterministic name order so ambiguous reporting is stable.
	lowers := make([]string, 0, len(localsByLower))
	for lower := range localsByLower {
		lowers = append(lowers, lower)
	}
	sort.Strings(lowers)

	for _, lower := range lowers {
		locals := localsByLower[lower]
		sort.Slice(locals, func(i, j int) bool { return locals[i].folder < locals[j].folder })
		// Dedupe picked copies by media item ID: the same item
		// listed twice is one copy, not a duplicate.
		var picked []*photos.MediaItem
		seenID := map[string]bool{}
		for _, item := range pickedByLower[lower] {
			if item.ID != "" && seenID[item.ID] {
				continue
			}
			seenID[item.ID] = true
			picked = append(picked, item)
		}
		if len(picked) == 0 {
			continue
		}
		if len(locals) == 1 && len(picked) == 1 {
			// Unique on both sides: match as always, no time
			// check, no EXIF read.
			matchedByFolder[locals[0].folder] = append(matchedByFolder[locals[0].folder], picked[0])
			continue
		}
		// Duplicate name: disambiguate by capture time (shared
		// matching package; EXIF is read only for these files).
		mLocals := make([]matching.Local, len(locals))
		for i, l := range locals {
			mLocals[i] = matching.Local{Name: l.name, Path: l.path, FolderPath: dirs[l.folder]}
		}
		matched, unpairedLocals, unpairedPicked := matching.AssignDuplicates(mLocals, picked)
		for i, item := range matched {
			matchedByFolder[locals[i].folder] = append(matchedByFolder[locals[i].folder], item)
		}
		for _, i := range unpairedLocals {
			ambiguousByFolder[locals[i].folder] = append(ambiguousByFolder[locals[i].folder], locals[i].name)
		}
		// An unpaired picked copy is reported on the folder when
		// only one folder holds the name (the extra copy is that
		// folder's mystery). With several folders holding it, the
		// unpaired locals above already flag each folder that
		// could not claim a copy; attributing the copy to all of
		// them would inflate every count.
		if len(locals) == 1 {
			for _, item := range unpairedPicked {
				ambiguousByFolder[locals[0].folder] = append(ambiguousByFolder[locals[0].folder], item.Filename)
			}
		}
	}
	return matchedByFolder, ambiguousByFolder
}
