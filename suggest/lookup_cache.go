package suggest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

const DefaultLookupCachePath = "cache/places-lookups.json"

// LookupCacheTTL is how long a cached lookup stays fresh: 5 days.
// Places change — a new restaurant opens, an old one closes — so a
// lookup is not kept forever, but a folder re-run days later still
// reuses the shortlist instead of paying for the same search again.
const LookupCacheTTL = 5 * 24 * time.Hour

// GeocodeCacheTTL is how long a cached reverse-geocode result
// stays fresh: 30 days, the maximum Google's terms allow caching
// geocoding results. Localities barely change, so the full
// allowance is worth taking — a re-run weeks later still costs
// no call.
const GeocodeCacheTTL = 30 * 24 * time.Hour

type lookupEntry struct {
	Places    []Place   `json:"places"`
	FetchedAt time.Time `json:"fetchedAt"`
}

type geocodeEntry struct {
	// Result is nil for a cached ZERO_RESULTS (open ocean): the
	// absence is worth remembering too, for the same TTL.
	Result    *GeocodeResult `json:"result,omitempty"`
	FetchedAt time.Time      `json:"fetchedAt"`
}

type lookupCacheFile struct {
	Entries  map[string]lookupEntry  `json:"entries"`
	Geocodes map[string]geocodeEntry `json:"geocodes,omitempty"`
}

// lookupKey identifies a search: the cluster center rounded to 6
// decimals (about 11 cm — far closer than two stops can ever be, since
// clustering keeps them at least 100 m apart) and the search radius.
// Rounding also absorbs the float noise in a computed center, so the
// same photos key the same entry on every run.
func lookupKey(lat, lng, radiusM float64) string {
	return fmt.Sprintf("%.6f,%.6f,%.0f", lat, lng, radiusM)
}

// cachingClient wraps a PlacesClient and remembers SearchNearby results
// in a file for LookupCacheTTL, keyed by the search point. A cached
// entry with at least as many results as requested serves its first
// maxResults of them: Nearby Search is ranked by distance, so the
// first N of a longer cached list are the N a fresh search would
// return.
type cachingClient struct {
	inner    PlacesClient
	geocoder Geocoder
	path     string
	mu       sync.Mutex
	loaded   bool
	entries  map[string]lookupEntry
	geocodes map[string]geocodeEntry
}

// CachingClient returns a PlacesClient that caches SearchNearby results
// at cachePath. Wrap the counting client with it — cache hits never
// reach the counter, because no API call happened — and never wrap
// the stub: offline runs have nothing to save.
func CachingClient(inner PlacesClient, cachePath string) PlacesClient {
	places, _ := CachingClients(inner, nil, cachePath)
	return places
}

// CachingClients returns Places and Geocoder clients sharing one
// cache file and one in-process instance, so neither overwrites
// the other's entries on save. Either inner may be nil when that
// side is unused. Wrap the counting clients with these — cache
// hits never reach the counters, because no API call happened.
func CachingClients(places PlacesClient, geocoder Geocoder, cachePath string) (PlacesClient, Geocoder) {
	c := &cachingClient{
		inner: places, geocoder: geocoder, path: cachePath,
		entries: map[string]lookupEntry{}, geocodes: map[string]geocodeEntry{},
	}
	return c, c
}

func (c *cachingClient) loadLocked() {
	if c.loaded {
		return
	}
	c.loaded = true
	data, err := os.ReadFile(c.path)
	if err != nil {
		return
	}
	var f lookupCacheFile
	if err := json.Unmarshal(data, &f); err != nil {
		return
	}
	if f.Entries != nil {
		c.entries = f.Entries
	}
	if f.Geocodes != nil {
		c.geocodes = f.Geocodes
	}
}

// saveLocked writes the entries atomically (see atomicWrite) and
// drops expired entries on the way out, so the file does not grow
// with lookups that can never be served again.
func (c *cachingClient) saveLocked() error {
	now := time.Now()
	kept := make(map[string]lookupEntry, len(c.entries))
	for k, e := range c.entries {
		if now.Sub(e.FetchedAt) < LookupCacheTTL {
			kept[k] = e
		}
	}
	c.entries = kept
	keptGeocodes := make(map[string]geocodeEntry, len(c.geocodes))
	for k, e := range c.geocodes {
		if now.Sub(e.FetchedAt) < GeocodeCacheTTL {
			keptGeocodes[k] = e
		}
	}
	c.geocodes = keptGeocodes
	data, err := json.MarshalIndent(lookupCacheFile{Entries: c.entries, Geocodes: c.geocodes}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWrite(c.path, data, ".places-lookups-*.tmp")
}

func (c *cachingClient) SearchNearby(ctx context.Context, lat, lng, radiusM float64, maxResults int) ([]Place, error) {
	key := lookupKey(lat, lng, radiusM)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	now := time.Now()
	entry, ok := c.entries[key]
	fresh := ok && now.Sub(entry.FetchedAt) < LookupCacheTTL
	if fresh && len(entry.Places) >= maxResults {
		// Copy: the caller must not be able to mutate the
		// cached list through the returned slice.
		out := make([]Place, maxResults)
		copy(out, entry.Places[:maxResults])
		return out, nil
	}
	places, err := c.inner.SearchNearby(ctx, lat, lng, radiusM, maxResults)
	if err != nil {
		return nil, err
	}
	// Replace an expired entry whatever the new list's length; a
	// fresh entry only when the new list is longer, so a 20-result
	// fetch keeps serving later 5- and 10-result requests.
	if !fresh || len(places) > len(entry.Places) {
		c.entries[key] = lookupEntry{Places: places, FetchedAt: now}
		_ = c.saveLocked()
	}
	return places, nil
}

// ReverseGeocode serves a fresh cached locality for the point
// when one exists, else calls the inner geocoder and caches the
// result (including a nil ZERO_RESULTS) for GeocodeCacheTTL.
// Errors are never cached: an API-not-enabled refusal must not
// stick for 30 days after the user enables it.
func (c *cachingClient) ReverseGeocode(ctx context.Context, lat, lng float64) (*GeocodeResult, error) {
	if c.geocoder == nil {
		return nil, ErrGeocodingUnavailable
	}
	key := lookupKey(lat, lng, 0)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	now := time.Now()
	if entry, ok := c.geocodes[key]; ok && now.Sub(entry.FetchedAt) < GeocodeCacheTTL {
		return entry.Result, nil
	}
	result, err := c.geocoder.ReverseGeocode(ctx, lat, lng)
	if err != nil {
		return nil, err
	}
	c.geocodes[key] = geocodeEntry{Result: result, FetchedAt: now}
	_ = c.saveLocked()
	return result, nil
}
