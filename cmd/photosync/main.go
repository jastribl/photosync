// Command photosync is the end-to-end app: one local web app that
// walks a folder of pictures through sort -> name -> album diff
// -> label.
//
//   - Sort (/sort): loose pictures at the top level of the folder
//     are split into YYYY-MM-DD date folders, either with a Picker
//     pick (sortlocal's logic) or by each file's own date.
//     Leftovers stay listed for manual sorting + Refresh, and never
//     block moving on.
//   - Name (/name): the suggestnames flow proposes a name for each
//     date folder from the places near that day's photos.
//   - Album diff (/findmissing/): which pictures are missing from
//     an album, to add by hand before labelling. A helper step,
//     never gated.
//   - Label (/label): folder names go into albums as labels, the
//     plan built from each album's Picker pick.
//
// The folder argument is optional: without one, the app starts on a
// folder-choice screen (the server opens the native macOS dialog
// itself, since the browser cannot hand over a path; pasting a path
// works too), and the last-used folder is remembered and offered.
// Adding photos to albums stays manual, in Google Photos, between
// naming and labelling — the Library API cannot add phone-uploaded
// photos to an album.
//
// The older single-step tools (sortlocal, suggestnames, labelui,
// labelphotos, findmissing, createalbum, createalbumui) remain as
// manual backups. The create-album tool is also hosted in this
// app as a side tool (/createalbum/).
//
// Usage:
//
//	photosync [flags] [root dir]
//
// The server listens on 127.0.0.1:8768 by default (8765
// suggestnames, 8766 findmissing, 8767 labelui, 8768 photosync,
// 8769 createalbumui), so
// it can run alongside the backup tools. It needs a Photos client
// (OAuth, from config/config.json + config/token.json) and a Places
// API key (for the naming step), so both are required at startup.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/jastribl/photosync/config"
	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/suggest"
	"github.com/jastribl/photosync/webui"
)

func main() {
	log.SetOutput(os.Stdout)
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	port := flag.Int("port", 8768, "local port for the web UI; the URL is the same every run unless this changes")
	timeGap := flag.Duration("time-gap", 45*time.Minute, "photos more than this apart in time start a new cluster")
	distanceM := flag.Float64("distance-m", 100, "photos more than this far (meters) from the cluster center start a new cluster")
	radiusM := flag.Float64("radius-m", 200, "Places search radius in meters around each cluster")
	flag.Parse()

	args := flag.Args()
	if len(args) > 1 {
		fmt.Fprintf(os.Stderr, "usage: %s [flags] [root dir]\n", os.Args[0])
		flag.PrintDefaults()
		os.Exit(2)
	}
	rootDir := ""
	if len(args) == 1 {
		rootDir = args[0]
	}

	// The Photos client, with the Library API usage tally attached:
	// every Library call counts against today's 10,000/day, so the
	// labelling page's usage number is honest across tools.
	// NewConfig log.Fatals if config/config.json is unreadable.
	photosClient, err := photos.NewClientForUser(config.NewConfig())
	if err != nil {
		log.Fatalf("cannot build a Photos client: %v", err)
	}
	photosClient.CountUsage(photos.DefaultUsagePath)

	// The naming step needs Places, so the key is required here too
	// (the same rule as suggestnames and labelui: no key, no
	// server).
	key := resolveAPIKey()
	if key == "" {
		log.Fatal("no Places API key: put \"places-api-key\" in config/config.json")
	}
	placesClient := suggest.CachingClient(suggest.CountingClient(suggest.NewRESTClient(key), suggest.DefaultUsagePath), suggest.DefaultLookupCachePath)

	suggestCfg := suggest.Config{
		RootDir:   rootDir,
		TimeGap:   *timeGap,
		DistanceM: *distanceM,
		RadiusM:   *radiusM,
		Places:    placesClient,
		UsagePath: suggest.DefaultUsagePath,
	}
	if err := webui.ServePhotosync(suggestCfg, photosClient, *port); err != nil {
		log.Fatal(err)
	}
}

// resolveAPIKey reads the Places API key from the "places-api-key"
// field of config/config.json (the repo's gitignored config file, read
// from the current directory like the other tools do). That file is
// the only source: there is no flag or environment override. A failure
// to read or parse it is logged rather than swallowed. (Same helper
// as suggestnames/labelui.)
func resolveAPIKey() string {
	cwd, _ := os.Getwd()
	data, err := os.ReadFile("config/config.json")
	if err != nil {
		log.Printf("could not read config/config.json from %s: %v", cwd, err)
		return ""
	}
	var cfg struct {
		PlacesAPIKey string `json:"places-api-key"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		log.Printf("config/config.json is not valid JSON: %v", err)
		return ""
	}
	if cfg.PlacesAPIKey == "" {
		log.Printf("config/config.json has no \"places-api-key\" value set")
	}
	return cfg.PlacesAPIKey
}
