// Command createalbumui maintains the stock of pre-created empty
// albums (NewScriptAlbum1 … NewScriptAlbum10) in a local web UI:
// it shows which of the ten slots are present and which are
// missing, and one button creates exactly the missing ones,
// auto-hiding them in the shared album cache so they stay out of
// labelling until one is renamed for use.
//
// Usage:
//
//	createalbumui [--port N]
//
// The same tool is hosted inside the photosync app at
// /createalbum/ ("Create album tool ↗" in the left rail); this
// standalone binary is the manual backup, like findmissing. The
// createalbum CLI remains for one-off albums with any title.
package main

import (
	"flag"
	"log"
	"os"

	"github.com/jastribl/photosync/config"
	"github.com/jastribl/photosync/createalbumui"
	"github.com/jastribl/photosync/photos"
)

func main() {
	log.SetOutput(os.Stdout)
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	port := flag.Int("port", createalbumui.DefaultPort, "local port for the web UI; the URL is the same every run unless this changes")
	flag.Parse()

	cfg := config.NewConfig()
	client, err := photos.NewClientForUser(cfg)
	if err != nil {
		log.Fatal(err)
	}
	// Listing and creating albums are Library API calls; count
	// them in the shared daily tally like the app does.
	client.CountUsage(photos.DefaultUsagePath)

	if err := createalbumui.Serve(client, *port); err != nil {
		log.Fatal(err)
	}
}
