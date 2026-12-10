package suggest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// DefaultLookupCachePath is where cached Places lookups live, next to
// the usage tally. cache/ is gitignored, so the cache is local state,
// never committed.
const DefaultLookupCachePath = "cache/places-lookups.json"

// LookupCacheTTL is how long a cached lookup stays fresh: 5 days.
// Places change — a new restaurant opens, an old one closes — so a
// lookup is not kept forever, but a folder re-run days later still
// reuses the shortlist instead of paying for the same search again.
const LookupCacheTTL = 5 * 24 * time.Hour

// lookupEntry is one cached Nearby Search: the places it returned and
// when they were fetched, so the entry can expire.
type lookupEntry struct {
	Places    []Place   `json:"places"`
	FetchedAt time.Time `json:"fetchedAt"`
}

// lookupCacheFile is the on-disk shape: entries keyed by search point,
// so the file can be read — and, in a pinch, edited — by hand.
type lookupCacheFile struct {
	Entries map[string]lookupEntry `json:"entries"`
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
// in a file for LookupCacheTTL, keyed by the search point. A folder
// re-run — reopening it in the web UI, or running the CLI again —
// reuses the cached shortlist instead of paying for the same search.
// A cached entry with at least as many results as requested serves
// the first maxResults of them: Nearby Search is ranked by distance,
// so the first N of a longer cached list are the N a fresh search
// would return. A shorter cached list, or an entry older than the
// TTL, fetches fresh and replaces the entry. A missing or corrupt
// cache file starts empty; a save failure never breaks the search.
type cachingClient struct {
	inner   PlacesClient
	path    string
	mu      sync.Mutex
	loaded  bool
	entries map[string]lookupEntry
}

// CachingClient returns a PlacesClient that caches SearchNearby results
// at cachePath. Wrap the counting client with it — cache hits never
// reach the counter, because no API call happened — and never wrap
// the stub: offline runs have nothing to save.
func CachingClient(inner PlacesClient, cachePath string) PlacesClient {
	return &cachingClient{inner: inner, path: cachePath, entries: map[string]lookupEntry{}}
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
}

// saveLocked writes the entries atomically (temp file in the same
// directory, then rename, so a crash mid-write never leaves a
// half-written file) and drops expired entries on the way out, so
// the file does not grow with lookups that can never be served
// again. A save failure is returned, but the caller ignores it: a
// lost save just means the next run fetches again.
func (c *cachingClient) saveLocked() error {
	now := time.Now()
	kept := make(map[string]lookupEntry, len(c.entries))
	for k, e := range c.entries {
		if now.Sub(e.FetchedAt) < LookupCacheTTL {
			kept[k] = e
		}
	}
	c.entries = kept
	data, err := json.MarshalIndent(lookupCacheFile{Entries: c.entries}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".places-lookups-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, c.path)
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
