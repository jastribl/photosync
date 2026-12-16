package suggest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func geocodeServer(t *testing.T, body string) *restGeocoder {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("latlng") == "" || r.URL.Query().Get("key") != "test-key" {
			t.Errorf("request query = %v, want latlng + key", r.URL.Query())
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &restGeocoder{apiKey: "test-key", httpClient: srv.Client(), baseURL: srv.URL}
}

func TestReverseGeocodeNeighborhoodCity(t *testing.T) {
	g := geocodeServer(t, `{"status":"OK","results":[
		{"address_components":[
			{"long_name":"123","types":["street_number"]},
			{"long_name":"Mission District","types":["neighborhood","political"]},
			{"long_name":"San Francisco","types":["locality","political"]},
			{"long_name":"California","types":["administrative_area_level_1","political"]},
			{"long_name":"United States","types":["country","political"]}
		]}]}`)
	result, err := g.ReverseGeocode(context.Background(), 37.7599, -122.4148)
	if err != nil {
		t.Fatal(err)
	}
	if result.Name != "Mission District, San Francisco" || result.Label != "near Mission District, San Francisco" {
		t.Errorf("result = %+v", result)
	}
}

func TestReverseGeocodeCountyFallback(t *testing.T) {
	g := geocodeServer(t, `{"status":"OK","results":[
		{"address_components":[
			{"long_name":"Marin County","types":["administrative_area_level_2","political"]},
			{"long_name":"California","types":["administrative_area_level_1","political"]},
			{"long_name":"United States","types":["country","political"]}
		]}]}`)
	result, err := g.ReverseGeocode(context.Background(), 37.9, -122.6)
	if err != nil {
		t.Fatal(err)
	}
	if result.Name != "Marin County, California" {
		t.Errorf("name = %q, want county, state", result.Name)
	}
}

func TestReverseGeocodeCityOnlyLabelCarriesContext(t *testing.T) {
	g := geocodeServer(t, `{"status":"OK","results":[
		{"address_components":[
			{"long_name":"Istanbul","types":["locality","political"]},
			{"long_name":"Türkiye","types":["country","political"]}
		]}]}`)
	result, err := g.ReverseGeocode(context.Background(), 41.0082, 28.9784)
	if err != nil {
		t.Fatal(err)
	}
	if result.Name != "Istanbul" || result.Label != "near Istanbul, Türkiye" {
		t.Errorf("result = %+v", result)
	}
}

func TestReverseGeocodeZeroResultsAndDenied(t *testing.T) {
	g := geocodeServer(t, `{"status":"ZERO_RESULTS","results":[]}`)
	result, err := g.ReverseGeocode(context.Background(), 0.5, -150)
	if err != nil || result != nil {
		t.Errorf("zero results = %v, %v; want nil, nil", result, err)
	}

	g = geocodeServer(t, `{"status":"REQUEST_DENIED","error_message":"This API project is not authorized to use this API."}`)
	_, err = g.ReverseGeocode(context.Background(), 37.7, -122.4)
	if !errors.Is(err, ErrGeocodingUnavailable) {
		t.Errorf("denied err = %v, want ErrGeocodingUnavailable", err)
	}
}

type fakeGeocoder struct {
	calls  int
	result *GeocodeResult
	err    error
}

func (f *fakeGeocoder) ReverseGeocode(ctx context.Context, lat, lng float64) (*GeocodeResult, error) {
	f.calls++
	return f.result, f.err
}

func TestGeocodeCacheHitAndErrorNotCached(t *testing.T) {
	path := filepath.Join(t.TempDir(), "places-lookups.json")
	inner := &fakeGeocoder{result: &GeocodeResult{Name: "Mission District, San Francisco", Label: "near Mission District, San Francisco"}}
	_, cached := CachingClients(nil, inner, path)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		result, err := cached.ReverseGeocode(ctx, 37.7599, -122.4148)
		if err != nil || result.Name != inner.result.Name {
			t.Fatalf("call %d = %v, %v", i, result, err)
		}
	}
	if inner.calls != 1 {
		t.Errorf("inner calls = %d, want 1 (second from cache)", inner.calls)
	}
	// A fresh instance over the same file serves from disk.
	_, cached2 := CachingClients(nil, inner, path)
	if _, err := cached2.ReverseGeocode(ctx, 37.7599, -122.4148); err != nil {
		t.Fatal(err)
	}
	if inner.calls != 1 {
		t.Errorf("inner calls after reload = %d, want 1", inner.calls)
	}

	// Errors are not cached: enabling the API later must work
	// without waiting out the TTL.
	denied := &fakeGeocoder{err: ErrGeocodingUnavailable}
	_, cachedDenied := CachingClients(nil, denied, filepath.Join(t.TempDir(), "lookups.json"))
	for i := 0; i < 2; i++ {
		if _, err := cachedDenied.ReverseGeocode(ctx, 1, 2); !errors.Is(err, ErrGeocodingUnavailable) {
			t.Fatalf("denied call %d err = %v", i, err)
		}
	}
	if denied.calls != 2 {
		t.Errorf("denied inner calls = %d, want 2 (errors never cached)", denied.calls)
	}
}

func TestCountingGeocoderTallies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "geocoding-usage.json")
	inner := &fakeGeocoder{result: &GeocodeResult{Name: "X", Label: "near X"}}
	counted := CountingGeocoder(inner, path)
	if _, err := counted.ReverseGeocode(context.Background(), 1, 2); err != nil {
		t.Fatal(err)
	}
	if got := LoadUsage(path).MonthCount(time.Now()); got != 1 {
		t.Errorf("tally = %d, want 1", got)
	}
}
