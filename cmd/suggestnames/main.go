// Command suggestnames proposes names for sortlocal's date folders from
// the places near where each day's photos were taken, and renames the
// folders with the confirmed picks.
//
// Usage:
//
//	go run cmd/suggestnames/main.go [flags] <root dir>
//
// The root dir holds YYYY-MM-DD folders (as sortlocal produces them).
// Folders already named "YYYY-MM-DD - <description>" are handled the
// same way: the date prefix is the day, and the description part is
// replaced by the new picks.
//
// For each folder, photos are grouped into clusters (photos near each
// other in space and time are one stop — one restaurant, one sight),
// and one Google Places Nearby Search is made per cluster. You pick
// from a shortlist per cluster; the proposed name is
// "YYYY-MM-DD - <picked names joined with ', '>".
//
// A proposed name is capped at 255 bytes (the macOS APFS limit for a
// single path component): trailing places are dropped until it fits,
// and a single over-long place is truncated at a UTF-8 rune boundary,
// so the rename can never fail on length.
//
// The Places API needs an API key: pass --api-key, set
// GOOGLE_PLACES_API_KEY, or put "places-api-key" in config/config.json
// (see config/example-config.json). --stub answers with canned places
// and no network, for offline testing. --dry-run prints suggestions and
// proposed names without renaming (it still calls Places unless
// --stub). --yes picks the nearest candidate per cluster and renames
// without prompting. --web starts a local web page instead of
// prompting in the terminal: it shows each cluster's photos next to
// the candidate places, and the rename is confirmed from the page
// (see webui). --dry-run and --yes do not apply with --web. --web
// listens on 127.0.0.1:8765 by default (--port to change it), so the
// URL is the same every run and can be bookmarked.
//
// Every real Nearby Search is counted in cache/places-usage.json
// (gitignored), keyed by month and day, and the page header (or, for
// the CLI, the closing line) shows the month's total against the
// 5,000-call free tier. --seed-usage N sets this month's count to N
// and exits — use it once to start from the total read out of the
// Cloud Console, instead of from zero.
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

	apiKey := flag.String("api-key", "", "Google Places API key (or set GOOGLE_PLACES_API_KEY)")
	stub := flag.Bool("stub", false, "use canned places with no network calls")
	dryRun := flag.Bool("dry-run", false, "print suggestions and proposed names without renaming")
	autoYes := flag.Bool("yes", false, "pick the nearest candidate per cluster and rename without prompting")
	web := flag.Bool("web", false, "open a local web page to pick places visually instead of prompting in the terminal")
	port := flag.Int("port", 8765, "local port for the web UI (with --web); the URL is the same every run unless this changes")
	seedUsage := flag.Int("seed-usage", -1, "set this month's Places API call count to N and exit (start from your Cloud Console total)")
	timeGap := flag.Duration("time-gap", 45*time.Minute, "photos more than this apart in time start a new cluster")
	distanceM := flag.Float64("distance-m", 100, "photos more than this far (meters) from the cluster center start a new cluster")
	radiusM := flag.Float64("radius-m", 200, "Places search radius in meters around each cluster")
	flag.Parse()

	// Seeding needs no root dir and no API key: set the count and stop.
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
		key := resolveAPIKey(*apiKey)
		if key == "" {
			log.Fatal("no Places API key: pass --api-key, set GOOGLE_PLACES_API_KEY, or put \"places-api-key\" in config/config.json (or use --stub for offline testing)")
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
		DryRun:    *dryRun,
		AutoYes:   *autoYes,
		Places:    client,
		UsagePath: suggest.DefaultUsagePath,
	}
	if *web {
		// The web UI is always interactive: --dry-run and --yes do
		// not apply to it, and the rename happens from the page.
		if err := webui.Serve(cfg, *port); err != nil {
			log.Fatal(err)
		}
		return
	}
	if _, err := suggest.Run(cfg, os.Stdin, os.Stdout); err != nil {
		log.Fatal(err)
	}
	usage := suggest.LoadUsage(cfg.UsagePath)
	fmt.Printf("Places API usage this month: %d / %d\n", usage.MonthCount(time.Now()), suggest.MonthlyFreeTierCalls)
}

// resolveAPIKey finds the Places API key in priority order: the
// --api-key flag, then GOOGLE_PLACES_API_KEY, then the "places-api-key"
// field of config/config.json (the repo's gitignored config file, read
// from the current directory like the other tools do). When the config
// file is the source being tried, a failure to read or parse it is
// logged rather than swallowed: the bare "no Places API key" error
// gives no clue which of "wrong directory", "wrong file", or "broken
// JSON" is the cause, and that cost a debugging round on 2026-12-08.
func resolveAPIKey(flagKey string) string {
	if flagKey != "" {
		return flagKey
	}
	if key := os.Getenv("GOOGLE_PLACES_API_KEY"); key != "" {
		return key
	}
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
