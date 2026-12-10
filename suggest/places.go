package suggest

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Place is one candidate venue near a cluster of photos, as returned by
// Google Places Nearby Search. The json tags are for the lookup cache
// file; the live API response is parsed into its own struct.
type Place struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Address     string   `json:"address"`
	PrimaryType string   `json:"primaryType"`
	Types       []string `json:"types"`
	Lat         float64  `json:"lat"`
	Long        float64  `json:"long"`
}

// PlacesClient is the one call suggestnames needs: the places near a
// point. The interface keeps the real API and the offline stub
// interchangeable, and lets tests drive the flow without a network.
// maxResults caps how many candidates come back; the first search
// uses DefaultMaxResults, while the web UI lets the user re-search a
// cluster with more when the place is not in the first few.
type PlacesClient interface {
	SearchNearby(ctx context.Context, lat, lng, radiusM float64, maxResults int) ([]Place, error)
}

// nearbySearchTypes is what a day's stops are: somewhere to eat, or
// somewhere worth visiting. They go in a single call, so one call per
// cluster covers every kind of stop.
var nearbySearchTypes = []string{
	"restaurant",
	"cafe",
	"tourist_attraction",
	"park",
	"museum",
	"hiking_area",
}

// proFieldMask is the Places (New) field mask for the Pro pricing tier:
// name, address, location, and types. Rating, opening hours, reviews,
// and photos would re-price the call to Enterprise, so they are not
// requested — the shortlist does not need them.
const proFieldMask = "places.id,places.displayName,places.formattedAddress,places.location,places.types,places.primaryType"

const (
	placesBaseURL  = "https://places.googleapis.com"
	searchEndpoint = "/v1/places:searchNearby"
)

// DefaultMaxResults is how many candidates a Nearby Search returns
// unless the caller asks for more. A search costs the same per call
// regardless of result count, so asking for more is free — it just
// returns a longer shortlist.
const DefaultMaxResults = 5

// ErrQuotaExceeded marks a Places error caused by the Google-side
// quota being exhausted (HTTP 429 / RESOURCE_EXHAUSTED). The daily
// quota resets at midnight Pacific, so the UI can say that instead of
// showing the raw error.
var ErrQuotaExceeded = errors.New("Places API quota exceeded — the daily quota resets at midnight Pacific")

// restClient talks to the Places API (New) over plain REST: one POST per
// call, API key in a header, no SDK and no new dependencies.
type restClient struct {
	apiKey     string
	httpClient *http.Client
	baseURL    string
}

// NewRESTClient returns a PlacesClient backed by the live Places API
// (New). apiKey is a Google Cloud API key with the Places API (New)
// enabled. Billing is not required for the free-tier calls this tool
// makes (verified live Nov 2026 without billing); it would only matter
// past the free caps.
//
// The transport forces HTTP/1.1: Go's HTTP/2 over the egress proxy on
// this dev machine hangs (verified Nov 2026 — the same call over
// HTTP/1.1 returns in under a second), and the Places API is
// HTTP/1.1-compatible, so this costs nothing anywhere.
func NewRESTClient(apiKey string) PlacesClient {
	return &restClient{
		apiKey: apiKey,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				Proxy:           http.ProxyFromEnvironment,
				TLSClientConfig: &tls.Config{NextProtos: []string{"http/1.1"}},
			},
		},
		baseURL: placesBaseURL,
	}
}

type nearbySearchRequest struct {
	IncludedTypes       []string `json:"includedTypes"`
	MaxResultCount      int      `json:"maxResultCount"`
	LocationRestriction struct {
		Circle struct {
			Center struct {
				Latitude  float64 `json:"latitude"`
				Longitude float64 `json:"longitude"`
			} `json:"center"`
			Radius float64 `json:"radius"`
		} `json:"circle"`
	} `json:"locationRestriction"`
	RankPreference string `json:"rankPreference"`
}

type nearbySearchResponse struct {
	Places []struct {
		ID          string `json:"id"`
		DisplayName struct {
			Text string `json:"text"`
		} `json:"displayName"`
		FormattedAddress string `json:"formattedAddress"`
		Location         struct {
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
		} `json:"location"`
		Types       []string `json:"types"`
		PrimaryType string   `json:"primaryType"`
	} `json:"places"`
}

func (c *restClient) SearchNearby(ctx context.Context, lat, lng, radiusM float64, maxResults int) ([]Place, error) {
	var req nearbySearchRequest
	req.IncludedTypes = nearbySearchTypes
	req.MaxResultCount = maxResults
	req.LocationRestriction.Circle.Center.Latitude = lat
	req.LocationRestriction.Circle.Center.Longitude = lng
	req.LocationRestriction.Circle.Radius = radiusM
	req.RankPreference = "DISTANCE"

	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+searchEndpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Goog-Api-Key", c.apiKey)
	httpReq.Header.Set("X-Goog-FieldMask", proFieldMask)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusTooManyRequests || strings.Contains(string(respBody), "RESOURCE_EXHAUSTED") {
			return nil, fmt.Errorf("places search nearby: %w (HTTP %d: %s)", ErrQuotaExceeded, resp.StatusCode, string(respBody))
		}
		return nil, fmt.Errorf("places search nearby: HTTP %d: %s", resp.StatusCode, string(respBody))
	}
	var parsed nearbySearchResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("places search nearby: cannot parse response: %w", err)
	}
	places := make([]Place, 0, len(parsed.Places))
	for _, p := range parsed.Places {
		places = append(places, Place{
			ID:          p.ID,
			Name:        p.DisplayName.Text,
			Address:     p.FormattedAddress,
			PrimaryType: p.PrimaryType,
			Types:       p.Types,
			Lat:         p.Location.Latitude,
			Long:        p.Location.Longitude,
		})
	}
	return places, nil
}

// countingClient wraps a PlacesClient and records every SearchNearby
// invocation in the usage tally at usagePath before delegating. It is
// how real calls get counted: main wraps the REST client with it, and
// never wraps the stub, so offline runs count nothing. The attempt is
// recorded before the call, so a call that later fails still counts —
// it still hit the API. A tally failure never breaks the search.
type countingClient struct {
	inner PlacesClient
	path  string
}

// CountingClient returns a PlacesClient that counts every SearchNearby
// invocation in the usage tally at usagePath.
func CountingClient(inner PlacesClient, usagePath string) PlacesClient {
	return &countingClient{inner: inner, path: usagePath}
}

func (c *countingClient) SearchNearby(ctx context.Context, lat, lng, radiusM float64, maxResults int) ([]Place, error) {
	_, _ = RecordUsage(c.path, time.Now())
	return c.inner.SearchNearby(ctx, lat, lng, radiusM, maxResults)
}

// IsStubClient reports whether the client is the offline stub (no real
// API calls, nothing to count). The web UI uses it to say the usage
// total is not being counted in --stub mode.
func IsStubClient(c PlacesClient) bool {
	_, ok := c.(*stubClient)
	return ok
}

// stubClient returns canned places near the requested point, with no
// network. It exists so the tool and its tests can run end to end
// offline (--stub); the places are fixed, only their positions move with
// the requested centroid. It honors maxResults up to the size of its
// canned list, so the web UI's "show more" control can be exercised
// offline too.
type stubClient struct{}

// NewStubClient returns a PlacesClient that answers every search with
// canned places near the requested point.
func NewStubClient() PlacesClient { return &stubClient{} }

// stubPlaces is the canned shortlist, nearest first. The first three
// keep their long-standing names; the rest are filler so a larger
// maxResults actually returns more.
var stubPlaces = []struct {
	name string
	kind string
}{
	{"Stub Restaurant", "restaurant"},
	{"Stub Cafe", "cafe"},
	{"Stub Park", "park"},
	{"Stub Bakery", "bakery"},
	{"Stub Museum", "museum"},
	{"Stub Trailhead", "hiking_area"},
	{"Stub Bar", "bar"},
	{"Stub Bookstore", "book_store"},
	{"Stub Viewpoint", "tourist_attraction"},
	{"Stub Market", "supermarket"},
	{"Stub Diner", "restaurant"},
	{"Stub Coffee House", "cafe"},
	{"Stub Garden", "park"},
	{"Stub Gallery", "art_gallery"},
	{"Stub Deli", "restaurant"},
	{"Stub Tea House", "cafe"},
	{"Stub Beach", "tourist_attraction"},
	{"Stub Library", "library"},
	{"Stub Pizzeria", "restaurant"},
	{"Stub Brewery", "bar"},
}

func (s *stubClient) SearchNearby(ctx context.Context, lat, lng, radiusM float64, maxResults int) ([]Place, error) {
	if maxResults < 0 {
		maxResults = 0
	}
	if maxResults > len(stubPlaces) {
		maxResults = len(stubPlaces)
	}
	places := make([]Place, 0, maxResults)
	for i := 0; i < maxResults; i++ {
		// Spread the filler around the centroid so distances differ.
		dLat := 0.0004 * float64((i%5)+1)
		dLng := 0.0011 * float64((i%3)+1)
		if i%2 == 1 {
			dLat = -dLat
		}
		places = append(places, Place{
			ID:          fmt.Sprintf("stub-%d", i+1),
			Name:        stubPlaces[i].name,
			Address:     fmt.Sprintf("%d Stub Street", i+1),
			PrimaryType: stubPlaces[i].kind,
			Types:       []string{stubPlaces[i].kind, "food"},
			Lat:         lat + dLat,
			Long:        lng + dLng,
		})
	}
	return places, nil
}
