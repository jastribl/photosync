package webui

import (
	"math"
	"net/url"
	"strings"
	"testing"
)

func TestMapsEmbedURLs(t *testing.T) {
	cluster := clusterMapEmbedURL("test-key", 37.7749295, -122.4194155)
	parsed, err := url.Parse(cluster)
	if err != nil {
		t.Fatalf("cluster URL does not parse: %v", err)
	}
	if parsed.Scheme+"://"+parsed.Host+parsed.Path != "https://www.google.com/maps/embed/v1/place" {
		t.Errorf("cluster URL = %q, want embed place mode", cluster)
	}
	q := parsed.Query()
	if q.Get("key") != "test-key" || q.Get("q") != "37.774929,-122.419415" ||
		q.Get("center") != "37.774929,-122.419415" || q.Get("zoom") != "16" {
		t.Errorf("cluster query = %v", q)
	}

	cand := candidateMapEmbedURL("test-key", "ChIJ123", 37.7749295, -122.4194155)
	parsed, err = url.Parse(cand)
	if err != nil {
		t.Fatalf("candidate URL does not parse: %v", err)
	}
	if got := parsed.Query().Get("q"); got != "place_id:ChIJ123" {
		t.Errorf("candidate q = %q, want place_id pin", got)
	}
	if !strings.Contains(cand, "center=37.774929%2C-122.419415") {
		t.Errorf("candidate URL not centered on cluster: %q", cand)
	}
}

func TestMapsEmbedURLMissingKeyOrBadCoords(t *testing.T) {
	cases := []struct {
		name string
		got  string
	}{
		{"no key cluster", clusterMapEmbedURL("", 37.7, -122.4)},
		{"no key candidate", candidateMapEmbedURL("", "ChIJ123", 37.7, -122.4)},
		{"no place id", candidateMapEmbedURL("k", "", 37.7, -122.4)},
		{"zero coords", clusterMapEmbedURL("k", 0, 0)},
		{"lat out of range", clusterMapEmbedURL("k", 91, 0)},
		{"lng out of range", clusterMapEmbedURL("k", 0, 181)},
		{"NaN", clusterMapEmbedURL("k", math.NaN(), 0)},
		{"Inf center", candidateMapEmbedURL("k", "ChIJ123", math.Inf(1), 0)},
	}
	for _, tc := range cases {
		if tc.got != "" {
			t.Errorf("%s: got %q, want empty (no map rendered)", tc.name, tc.got)
		}
	}
}
