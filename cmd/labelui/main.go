// Command labelui is the labelling UI: one local web app for a root
// dir of date folders, covering naming (/) then labelling (/label).
// On the labelling page, each album's photos are picked in the Picker
// (that pick is the album's known contents), the folder × album
// checkboxes choose which folders to label into each album, the plan
// is previewed, and the labels are applied — one addEnrichment call
// per label, with the same placement rules as the labelphotos CLI.
//
// Usage:
//
//	labelui [flags] <root dir>
//
// The root dir holds YYYY-MM-DD folders (as sortlocal produces them).
// The server listens on 127.0.0.1:8767 by default (8765 suggestnames,
// 8766 findmissing, 8767 labelui). It needs a Photos client (OAuth,
// from config/config.json + config/token.json) and a Places API key
// (for the naming page), so both are required at startup. See
// README.md for the flags and the Library API usage tally.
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

	port := flag.Int("port", 8767, "local port for the web UI; the URL is the same every run unless this changes")
	timeGap := flag.Duration("time-gap", 45*time.Minute, "photos more than this apart in time start a new cluster")
	distanceM := flag.Float64("distance-m", 100, "photos more than this far (meters) from the cluster center start a new cluster")
	radiusM := flag.Float64("radius-m", 200, "Places search radius in meters around each cluster")
	flag.Parse()

	args := flag.Args()
	if len(args) != 1 {
		fmt.Fprintf(os.Stderr, "usage: %s [flags] <root dir of date folders>\n", os.Args[0])
		flag.PrintDefaults()
		os.Exit(2)
	}

	// The Photos client, with the Library API usage tally attached:
	// every Library call this tool (or the CLI) makes counts against
	// today's 10,000/day, so the page's usage number is honest.
	// NewConfig log.Fatals if config/config.json is unreadable.
	photosClient, err := photos.NewClientForUser(config.NewConfig())
	if err != nil {
		log.Fatalf("cannot build a Photos client: %v", err)
	}
	photosClient.CountUsage(photos.DefaultUsagePath)

	// The naming page needs Places, so the key is required here too
	// (the same rule as suggestnames: no key, no server).
	key := resolveAPIKey()
	if key == "" {
		log.Fatal("no Places API key: put \"places-api-key\" in config/config.json")
	}
	placesClient := suggest.CachingClient(suggest.CountingClient(suggest.NewRESTClient(key), suggest.DefaultUsagePath), suggest.DefaultLookupCachePath)

	suggestCfg := suggest.Config{
		RootDir:   args[0],
		TimeGap:   *timeGap,
		DistanceM: *distanceM,
		RadiusM:   *radiusM,
		Places:    placesClient,
		UsagePath: suggest.DefaultUsagePath,
	}
	if err := webui.ServeLabel(suggestCfg, photosClient, *port); err != nil {
		log.Fatal(err)
	}
}

// resolveAPIKey reads the Places API key from the "places-api-key"
// field of config/config.json (the repo's gitignored config file, read
// from the current directory like the other tools do). That file is
// the only source: there is no flag or environment override. A failure
// to read or parse it is logged rather than swallowed.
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
