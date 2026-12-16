package suggest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Reverse geocoding fallback for the naming step (Dec 14, 2026,
// Justin approved): Nearby Search returns nothing useful at
// trailheads, viewpoints, and rural stops — exactly where a
// locality name ("Mission District, San Francisco", "Marin
// County, California") is the right folder name anyway. One
// Geocoding API reverse lookup per cluster center provides a
// sanity label ("near Neighborhood, City") under every stop and,
// when the candidate list is empty or weak, a pickable area
// candidate. Essentials SKU: 10,000 free calls/month, tallied in
// cache/geocoding-usage.json like the other quotas.
//
// Failure is silent by design: if the Geocoding API is not
// enabled on the key's project (REQUEST_DENIED), naming works
// exactly as before, with no label and no fallback candidate.

const (
	// MonthlyGeocodingFreeTierCalls is the Geocoding API
	// Essentials free tier: 10,000 calls/month, then $5/1,000.
	MonthlyGeocodingFreeTierCalls = 10000
	DefaultGeocodingUsagePath     = "cache/geocoding-usage.json"
	// MonthlyMapsJSFreeTierLoads is the Maps JavaScript API
	// Essentials free tier (map loads/month) for the naming
	// step's multi-pin cluster maps.
	MonthlyMapsJSFreeTierLoads = 10000
	DefaultMapsJSUsagePath     = "cache/maps-js-usage.json"
	geocodingBaseURL           = "https://maps.googleapis.com"
	geocodeEndpoint            = "/maps/api/geocode/json"
)

// ErrGeocodingUnavailable marks a reverse lookup refused because
// the Geocoding API is not enabled for the key/project or the key
// restrictions exclude it. Callers treat it as "feature off", not
// as an error to show.
var ErrGeocodingUnavailable = errors.New("geocoding API not enabled for this key")

// GeocodeResult is the locality a cluster center falls in.
// Name is the pickable candidate name; Label is the sanity line
// shown under the stop ("near ..."). JSON tags are for the
// lookup cache file.
type GeocodeResult struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

// Geocoder is the one reverse lookup the naming step needs.
type Geocoder interface {
	ReverseGeocode(ctx context.Context, lat, lng float64) (*GeocodeResult, error)
}

type restGeocoder struct {
	apiKey     string
	httpClient *http.Client
	baseURL    string
}

// NewRESTGeocoder returns a Geocoder backed by the live Geocoding
// API, using the same key (and HTTP/1.1 transport) as Places.
func NewRESTGeocoder(apiKey string) Geocoder {
	return &restGeocoder{apiKey: apiKey, httpClient: mapsHTTPClient(), baseURL: geocodingBaseURL}
}

type geocodeResponse struct {
	Status       string `json:"status"`
	ErrorMessage string `json:"error_message"`
	Results      []struct {
		AddressComponents []struct {
			LongName string   `json:"long_name"`
			Types    []string `json:"types"`
		} `json:"address_components"`
	} `json:"results"`
}

func (g *restGeocoder) ReverseGeocode(ctx context.Context, lat, lng float64) (*GeocodeResult, error) {
	params := url.Values{}
	params.Set("latlng", fmt.Sprintf("%.6f,%.6f", lat, lng))
	params.Set("key", g.apiKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		g.baseURL+geocodeEndpoint+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := g.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("reverse geocode: HTTP %d: %s", resp.StatusCode, string(body))
	}
	var parsed geocodeResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("reverse geocode: cannot parse response: %w", err)
	}
	switch parsed.Status {
	case "OK":
		return geocodeResultFromComponents(parsed), nil
	case "ZERO_RESULTS":
		return nil, nil
	case "REQUEST_DENIED":
		return nil, fmt.Errorf("%w: %s", ErrGeocodingUnavailable, parsed.ErrorMessage)
	case "OVER_QUERY_LIMIT", "OVER_DAILY_LIMIT":
		return nil, fmt.Errorf("reverse geocode: %w (%s)", ErrQuotaExceeded, parsed.ErrorMessage)
	default:
		return nil, fmt.Errorf("reverse geocode: status %s: %s", parsed.Status, parsed.ErrorMessage)
	}
}

// geocodeResultFromComponents derives the candidate name and
// sanity label from the address components across all results
// (the first result is usually a street address; the locality
// components ride along in it and in the broader results).
// Preference: "Neighborhood, City", then "City", then
// "County, State", then state/country. Nil when nothing usable
// came back (open ocean, no components).
func geocodeResultFromComponents(resp geocodeResponse) *GeocodeResult {
	comp := map[string]string{}
	for _, result := range resp.Results {
		for _, c := range result.AddressComponents {
			for _, typ := range c.Types {
				if _, seen := comp[typ]; !seen && strings.TrimSpace(c.LongName) != "" {
					comp[typ] = c.LongName
				}
			}
		}
	}
	hood := firstNonEmpty(comp["neighborhood"], comp["sublocality_level_1"], comp["sublocality"])
	city := firstNonEmpty(comp["locality"], comp["postal_town"])
	county := comp["administrative_area_level_2"]
	state := comp["administrative_area_level_1"]
	country := comp["country"]

	var name, label string
	switch {
	case hood != "" && city != "" && hood != city:
		name = hood + ", " + city
		label = "near " + name
	case city != "":
		name = city
		label = "near " + joinNonEmpty(", ", city, state, country)
	case county != "" && state != "":
		name = county + ", " + state
		label = "near " + name
	case county != "":
		name = county
		label = "near " + joinNonEmpty(", ", county, country)
	case state != "":
		name = state
		label = "near " + joinNonEmpty(", ", state, country)
	case country != "":
		name = country
		label = "near " + country
	default:
		return nil
	}
	return &GeocodeResult{Name: name, Label: label}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func joinNonEmpty(sep string, values ...string) string {
	kept := []string{}
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			kept = append(kept, v)
		}
	}
	return strings.Join(kept, sep)
}

// countingGeocoder records every real reverse lookup in the
// geocoding tally before delegating, like countingClient does
// for Places. Wrap it inside the cache so hits count nothing.
type countingGeocoder struct {
	inner Geocoder
	path  string
}

// CountingGeocoder returns a Geocoder that counts every
// ReverseGeocode invocation in the tally at usagePath.
func CountingGeocoder(inner Geocoder, usagePath string) Geocoder {
	return &countingGeocoder{inner: inner, path: usagePath}
}

func (c *countingGeocoder) ReverseGeocode(ctx context.Context, lat, lng float64) (*GeocodeResult, error) {
	_, _ = RecordUsage(c.path, time.Now())
	return c.inner.ReverseGeocode(ctx, lat, lng)
}
