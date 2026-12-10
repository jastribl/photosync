// Command suggestnames proposes names for sortlocal's date folders from
// the places near where each day's photos were taken, and renames the
// folders with the confirmed picks. It is a local web app: it serves a
// page in the browser where each cluster's photos sit next to the
// candidate places, and the rename is confirmed from the page.
//
// Usage:
//
//	suggestnames [flags] <root dir>
//
// The root dir holds YYYY-MM-DD folders (as sortlocal produces them).
// See README.md for the flags, the Places key, and the usage tally.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/jastribl/photosync/suggest"
	"github.com/jastribl/photosync/webui"
)

func main() {
	log.SetOutput(os.Stdout)
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	stub := flag.Bool("stub", false, "use canned places with no network calls")
	port := flag.Int("port", 8765, "local port for the web UI; the URL is the same every run unless this changes")
	seedUsage := flag.Int("seed-usage", -1, "set this month's Places API call count to N and exit (start from your Cloud Console total)")
	timeGap := flag.Duration("time-gap", 45*time.Minute, "photos more than this apart in time start a new cluster")
	distanceM := flag.Float64("distance-m", 100, "photos more than this far (meters) from the cluster center start a new cluster")
	radiusM := flag.Float64("radius-m", 200, "Places search radius in meters around each cluster")
	flag.Parse()

	if *seedUsage != -1 {
		usage, err := suggest.SeedUsage(suggest.DefaultUsagePath, *seedUsage, time.Now())
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Places API usage for %s set to %d calls", time.Now().Format("2006-01"), usage.MonthCount(time.Now()))
		if since := usage.SinceDisplay(); since != "" {
			fmt.Printf(" (counting since %s)", since)
		}
		fmt.Println()
		return
	}

	args := flag.Args()
	if len(args) != 1 {
		fmt.Fprintf(os.Stderr, "usage: %s [flags] <root dir of date folders>\n", os.Args[0])
		flag.PrintDefaults()
		os.Exit(2)
	}

	var client suggest.PlacesClient
	if *stub {
		client = suggest.NewStubClient()
	} else {
		key := resolveAPIKey()
		if key == "" {
			log.Fatal("no Places API key: put \"places-api-key\" in config/config.json (or use --stub for offline testing)")
		}
		// The real client counts every Nearby Search in the usage
		// tally and caches lookups for 5 days; the stub is never
		// wrapped, so offline runs count nothing and cache nothing.
		// The cache wraps the counter, so a cache hit never reaches
		// it — no API call happened.
		client = suggest.CachingClient(suggest.CountingClient(suggest.NewRESTClient(key), suggest.DefaultUsagePath), suggest.DefaultLookupCachePath)
	}

	cfg := suggest.Config{
		RootDir:   args[0],
		TimeGap:   *timeGap,
		DistanceM: *distanceM,
		RadiusM:   *radiusM,
		Places:    client,
		UsagePath: suggest.DefaultUsagePath,
	}
	if err := webui.Serve(cfg, *port); err != nil {
		log.Fatal(err)
	}
}

// resolveAPIKey reads the Places API key from the "places-api-key"
// field of config/config.json (the repo's gitignored config file, read
// from the current directory like the other tools do). That file is
// the only source: there is no flag or environment override. A failure
// to read or parse it is logged rather than swallowed: the bare "no
// Places API key" error gives no clue which of "wrong directory",
// "wrong file", or "broken JSON" is the cause, and that cost a
// debugging round on 2026-12-08.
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
