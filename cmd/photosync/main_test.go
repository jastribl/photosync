package main

import (
	"testing"
	"time"
)

func TestParseOptionsDefaults(t *testing.T) {
	opts, err := parseOptions(nil)
	if err != nil {
		t.Fatalf("parseOptions(nil): %v", err)
	}
	if opts.port != 8768 || opts.timeGap != 45*time.Minute || opts.distanceM != 100 || opts.radiusM != 200 {
		t.Errorf("defaults changed: %+v", opts)
	}
	// Terminal launches keep the auto-open convenience.
	if opts.noOpen {
		t.Error("noOpen defaults to true; want false so terminal launches still open the page")
	}
	if opts.rootDir != "" {
		t.Errorf("rootDir = %q, want empty", opts.rootDir)
	}
}

func TestParseOptionsNoOpen(t *testing.T) {
	// The menu bar launcher passes --no-open and opens the page
	// itself; both spellings must parse.
	for _, arg := range []string{"--no-open", "-no-open"} {
		opts, err := parseOptions([]string{"--port", "9000", arg, "/photos"})
		if err != nil {
			t.Fatalf("parseOptions(%q): %v", arg, err)
		}
		if !opts.noOpen {
			t.Errorf("parseOptions(%q): noOpen = false, want true", arg)
		}
		if opts.port != 9000 || opts.rootDir != "/photos" {
			t.Errorf("parseOptions(%q): %+v", arg, opts)
		}
	}
}

func TestParseOptionsRejects(t *testing.T) {
	if _, err := parseOptions([]string{"/a", "/b"}); err == nil {
		t.Error("two root dirs: want error")
	}
	if _, err := parseOptions([]string{"--bogus"}); err == nil {
		t.Error("unknown flag: want error")
	}
}
