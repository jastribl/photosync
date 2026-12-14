package webui

import (
	"context"
	"net/http"
	"testing"

	"github.com/jastribl/photosync/suggest"
)

type fakeGeocoder struct {
	result *suggest.GeocodeResult
	err    error
}

func (f fakeGeocoder) ReverseGeocode(ctx context.Context, lat, lng float64) (*suggest.GeocodeResult, error) {
	return f.result, f.err
}

type fixedPlaces struct{ places []suggest.Place }

func (f fixedPlaces) SearchNearby(ctx context.Context, lat, lng, radiusM float64, maxResults int) ([]suggest.Place, error) {
	return f.places, nil
}

func geocodeTestServer(t *testing.T, places suggest.PlacesClient, geocoder suggest.Geocoder) *Server {
	t.Helper()
	root, _ := fixtureRoot(t)
	s := newTestServer(t, root, places)
	s.cfg.Geocoder = geocoder
	return s
}

func firstCluster(t *testing.T, s *Server) map[string]any {
	t.Helper()
	status, body := getJSON(t, s, "/api/folders/2026-11-27")
	if status != http.StatusOK {
		t.Fatalf("folder status = %d: %v", status, body)
	}
	return body["clusters"].([]any)[0].(map[string]any)
}

var missionResult = &suggest.GeocodeResult{
	Name:  "Mission District, San Francisco",
	Label: "near Mission District, San Francisco",
}

// Empty candidate list: the locality becomes a pickable area
// candidate and the sanity label rides along.
func TestGeocodeFallbackWhenNoCandidates(t *testing.T) {
	s := geocodeTestServer(t, fixedPlaces{}, fakeGeocoder{result: missionResult})
	cluster := firstCluster(t, s)
	if cluster["nearLabel"] != missionResult.Label {
		t.Errorf("nearLabel = %v, want %q", cluster["nearLabel"], missionResult.Label)
	}
	candidates := cluster["candidates"].([]any)
	if len(candidates) != 1 {
		t.Fatalf("candidates = %v, want just the area fallback", candidates)
	}
	area := candidates[0].(map[string]any)
	if area["name"] != missionResult.Name || area["isArea"] != true || area["type"] != "area" {
		t.Errorf("area candidate = %v", area)
	}
}

// Weak list (nearest beyond 150 m): fallback appended after the
// real candidates. Strong list: label only, no fallback.
func TestGeocodeFallbackWeakVsStrong(t *testing.T) {
	// Fixture cluster center is 41.0082, 28.9784; ~0.0016 deg lat
	// is ~178 m away (weak), ~0.0004 deg is ~44 m (strong).
	weak := fixedPlaces{places: []suggest.Place{
		{ID: "far", Name: "Far Place", PrimaryType: "cafe", Lat: 41.0098, Long: 28.9784},
	}}
	s := geocodeTestServer(t, weak, fakeGeocoder{result: missionResult})
	candidates := firstCluster(t, s)["candidates"].([]any)
	if len(candidates) != 2 || candidates[1].(map[string]any)["isArea"] != true {
		t.Errorf("weak candidates = %v, want real + area fallback", candidates)
	}

	strong := fixedPlaces{places: []suggest.Place{
		{ID: "near", Name: "Near Place", PrimaryType: "cafe", Lat: 41.0086, Long: 28.9784},
	}}
	s = geocodeTestServer(t, strong, fakeGeocoder{result: missionResult})
	cluster := firstCluster(t, s)
	candidates = cluster["candidates"].([]any)
	if len(candidates) != 1 || candidates[0].(map[string]any)["name"] != "Near Place" {
		t.Errorf("strong candidates = %v, want no fallback", candidates)
	}
	if cluster["nearLabel"] != missionResult.Label {
		t.Errorf("strong nearLabel = %v, want sanity label still shown", cluster["nearLabel"])
	}
}

// Geocoding unavailable (API not enabled): naming exactly as
// before — no label, no fallback, no lookup error.
func TestGeocodeUnavailableIsSilent(t *testing.T) {
	s := geocodeTestServer(t, fixedPlaces{}, fakeGeocoder{err: suggest.ErrGeocodingUnavailable})
	cluster := firstCluster(t, s)
	if _, ok := cluster["nearLabel"]; ok {
		t.Errorf("nearLabel present despite unavailable geocoding: %v", cluster)
	}
	if len(cluster["candidates"].([]any)) != 0 {
		t.Errorf("candidates = %v, want none", cluster["candidates"])
	}
	if _, ok := cluster["lookupErr"]; ok {
		t.Errorf("lookupErr present: %v", cluster["lookupErr"])
	}
}
