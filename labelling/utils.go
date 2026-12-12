package labelling

import (
	"log"
	"os"
	"sort"

	"github.com/jastribl/photosync/photos"
)

type FolderInfo struct {
	Path          string
	NumMediaItems int
	LastMediaItem *photos.MediaItem
	// MediaItems is the folder's picked photos, oldest first, so
	// MediaItems[0] is LastMediaItem. BuildLabelPlan uses this list as
	// the folder's anchor candidates, oldest first.
	MediaItems []*photos.MediaItem
	// AmbiguousDuplicates counts this folder's duplicate-named
	// photos that could not be matched to a picked copy
	// unambiguously (see match.go): they count for no folder's
	// membership or anchoring, and callers report them — a plan-row
	// note in the UI, a log line in the CLI. AmbiguousNames lists
	// the filenames for that report.
	AmbiguousDuplicates int
	AmbiguousNames      []string
}

func GetTopLevelFolderInfo(
	rootDir string,
	client *photos.Client,
	allMediaItems []*photos.MediaItem,
) []*FolderInfo {
	// Find all top level files and assert they are all topLevelDirs
	topLevelDirs, err := os.ReadDir(rootDir)
	if err != nil {
		log.Fatal(err)
	}
	dirs := []string{}
	for _, topLevelDir := range topLevelDirs {
		if topLevelDir.Name() == ".DS_Store" {
			continue
		}
		if !topLevelDir.IsDir() {
			log.Fatalf("Found non-dir in top level of given root dir - must be  dir: %s", topLevelDir.Name())
		}
		dirs = append(dirs, rootDir+topLevelDir.Name()+"/")
	}
	return FolderInfosForDirs(dirs, allMediaItems)
}

// FolderInfosForDirs is GetTopLevelFolderInfo's core: per-folder info
// for the given folder dirs (full paths, each ending in "/"),
// matching the picked items to local files by lowercase filename.
// The CLI lists the root's top-level dirs and calls this; the web UI
// calls it with the date folders it already lists, so a stray
// non-directory file at the top level cannot kill the server the way
// the CLI's log.Fatal would.
//
// A folder's picked photos come back oldest first, so MediaItems[0]
// is the folder's oldest photo — the one a label anchors after, and
// the one BuildLabelPlan uses as the folder's anchor candidates.
//
// Duplicate filenames are disambiguated by capture time (match.go):
// a name unique on both sides matches with no time check, exactly
// as before; a duplicate name pairs each local file with the picked
// copy whose capture time clearly matches, each picked copy going
// to at most one folder, and anything ambiguous counts for no
// folder and is reported in AmbiguousDuplicates/AmbiguousNames.
func FolderInfosForDirs(dirs []string, allMediaItems []*photos.MediaItem) []*FolderInfo {
	sort.Slice(allMediaItems, func(i, j int) bool {
		return allMediaItems[i].MediaMetadata.CreationTime > allMediaItems[j].MediaMetadata.CreationTime
	})

	lowercaseFilenameToAlbumMediaMap := photos.MediaItemsToLowercaseFilenameMap(allMediaItems)

	// Index of each picked item in the CreationTime-descending list, so
	// a folder's items can be ordered oldest first (highest index first).
	indexByID := map[string]int{}
	for i, item := range allMediaItems {
		indexByID[item.ID] = i
	}

	perFolder := collectLocalFiles(dirs)
	matchedByFolder, ambiguousByFolder := matchPickedToFolders(dirs, perFolder, lowercaseFilenameToAlbumMediaMap)

	listOfFolderInfo := []*FolderInfo{}
	for i, fullPathWithRoot := range dirs {
		folderItems := matchedByFolder[i]
		sort.Slice(folderItems, func(a, b int) bool {
			return indexByID[folderItems[a].ID] > indexByID[folderItems[b].ID]
		})

		folderInfo := &FolderInfo{
			Path:                fullPathWithRoot,
			NumMediaItems:       len(folderItems),
			MediaItems:          folderItems,
			AmbiguousDuplicates: len(ambiguousByFolder[i]),
			AmbiguousNames:      ambiguousByFolder[i],
		}
		if len(folderItems) > 0 {
			folderInfo.LastMediaItem = folderItems[0]
		}
		listOfFolderInfo = append(listOfFolderInfo, folderInfo)
	}

	return listOfFolderInfo
}
