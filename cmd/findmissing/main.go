// Command findmissing finds which of a set of pictures are missing
// from an album. It is a local web app: it opens two Picker sessions
// in turn — first the album, then the pictures to compare — and shows
// the diff (the pictures in your pick that are not in the album) in
// the browser.
//
// Usage:
//
//	findmissing [--port N]
//
// The album pick is how the app learns what is in the album: in the
// Picker, search for the album title (or open it under Collections)
// and select all its photos. The Library API cannot list an album's
// contents for user photos, so the Picker is the only way to see them.
// Picking an album and the pictures in one session would mix them into
// a single flat list, which is why this uses two sessions.
package main

import (
	"flag"
	"log"
	"os"

	"github.com/jastribl/photosync/config"
	"github.com/jastribl/photosync/findmissing"
	"github.com/jastribl/photosync/photos"
)

func main() {
	log.SetOutput(os.Stdout)
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	port := flag.Int("port", findmissing.DefaultPort, "local port for the web UI; the URL is the same every run unless this changes")
	flag.Parse()

	cfg := config.NewConfig()
	client, err := photos.NewClientForUser(cfg)
	if err != nil {
		log.Fatal(err)
	}

	if err := findmissing.Serve(client, *port); err != nil {
		log.Fatal(err)
	}
}
