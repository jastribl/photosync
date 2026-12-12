// Command sortlocal sorts local photos into YYYY-MM-DD date folders:
// it opens a Picker session, matches the local files to the picked
// photos by filename, and moves each match into its date folder. The
// sorting itself lives in the sorting package, shared with the sort
// step of the end-to-end web app (cmd/photosync) — this CLI is the
// manual backup for that step.
package main

import (
	"log"
	"os"
	"strings"

	utils "github.com/jastribl/photosync/cmd"
	"github.com/jastribl/photosync/config"
	"github.com/jastribl/photosync/files"
	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/sorting"
)

const savedSessionCacheFile = "cache/savedSessionIDForSorting.txt"

func main() {
	// Setup logging
	log.SetOutput(os.Stdout)
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	// Setup configs
	cfg := config.NewConfig()

	// Get a new Photos Client
	client, err := photos.NewClientForUser(cfg)
	if err != nil {
		log.Fatal(err)
	}

	args := os.Args[1:]
	rootPicturesDir := strings.TrimRight(args[0], "/") + "/"

	allLocalFilenames := files.GetAllFilenamesInDir(rootPicturesDir)

	pickerSessionID, err := utils.GetPickerSessionID(client, savedSessionCacheFile)
	if err != nil {
		log.Fatal(err)
	}

	log.Printf("About to fetch media items from session %s", pickerSessionID)
	mediaItems, err := client.GetAllMediaItemsForSessionID(pickerSessionID)
	if err != nil {
		log.Fatal(err)
	}

	results := sorting.WithPicker(strings.TrimRight(rootPicturesDir, "/"), allLocalFilenames, mediaItems, log.Printf)
	for _, result := range results {
		// The no-match and multiple-match cases already logged
		// their line inside WithPicker; report the rest (a name
		// collision, a failed move) here instead of dying on the
		// first one, as this CLI used to.
		if !result.Moved && result.Reason != "no match in the pick" && result.Reason != "ambiguous duplicate matches in the pick" {
			log.Printf("Leaving '%s' untouched: %s\n", result.Name, result.Reason)
		}
	}
}
