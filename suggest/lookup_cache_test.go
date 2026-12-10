package suggest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakePlacesClient answers SearchNearby from a fixed list, counting
// calls, so the cache tests can prove when the API would (and would
// not) have been hit.
type fakePlacesClient struct {
	calls  int
	places []Place
}

func (f *fakePlacesClient) SearchNearby(ctx context.Context, lat, lng, radiusM float64, maxResults int) ([]Place, error) {
	f.calls++
	if maxResults > len(f.places) {
		maxResults = len(f.places)
	}
	out := make([]Place, maxResults)
	copy(out, f.places[:maxResults])
	return out, nil
}

func fakePlaces(n int) []Place {
	places := make([]Place, n)
	for i := range places {
		places[i] = Place{
			ID:          fmt.Sprintf("place-%d", i+1),
			Name:        fmt.Sprintf("Place %d", i+1),
			Address:     fmt.Sprintf("%d Fake Street", i+1),
			PrimaryType: "restaurant",
			Types:       []string{"restaurant"},
			Lat:         41.0082,
			Long:        28.9784,
		}
	}
	return places
}

func TestLookupCacheHitServesWithoutRecalling(t *testing.T) {
	inner := &fakePlacesClient{places: fakePlaces(20)}
	cached := CachingClient(inner, filepath.Join(t.TempDir(), "lookups.json"))
	ctx := context.Background()
	first, err := cached.SearchNearby(ctx, 41.0082, 28.9784, 200, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 5 || inner.calls != 1 {
		t.Fatalf("first call = %d places, %d inner calls, want 5 and 1", len(first), inner.calls)
	}
	// The same point again — and again with the float noise a
	// computed center carries (28.978399999999997) — serves from
	// the cache: no second call.
	second, err := cached.SearchNearby(ctx, 41.0082, 28.978399999999997, 200, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 5 || inner.calls != 1 {
		t.Errorf("second call = %d places, %d inner calls, want 5 and 1", len(second), inner.calls)
	}
	if first[0].ID != second[0].ID {
		t.Errorf("cached places differ from the fetched ones")
	}
}

func TestLookupCacheServesFewerFromLonger(t *testing.T) {
	inner := &fakePlacesClient{places: fakePlaces(20)}
	cached := CachingClient(inner, filepath.Join(t.TempDir(), "lookups.json"))
	ctx := context.Background()
	if _, err := cached.SearchNearby(ctx, 41.0082, 28.9784, 200, 10); err != nil {
		t.Fatal(err)
	}
	// A 5-result request is the first 5 of the cached 10: Nearby
	// Search is ranked by distance, so no fresh call is needed.
	five, err := cached.SearchNearby(ctx, 41.0082, 28.9784, 200, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(five) != 5 || inner.calls != 1 {
		t.Errorf("5-result request = %d places, %d inner calls, want 5 and 1", len(five), inner.calls)
	}
}

func TestLookupCacheRefetchesWhenShorter(t *testing.T) {
	inner := &fakePlacesClient{places: fakePlaces(20)}
	cached := CachingClient(inner, filepath.Join(t.TempDir(), "lookups.json"))
	ctx := context.Background()
	if _, err := cached.SearchNearby(ctx, 41.0082, 28.9784, 200, 5); err != nil {
		t.Fatal(err)
	}
	// The cached list only has 5, so asking for 10 fetches fresh —
	// and the fresh 10 then serves later 5-result requests too.
	ten, err := cached.SearchNearby(ctx, 41.0082, 28.9784, 200, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(ten) != 10 || inner.calls != 2 {
		t.Fatalf("10-result request = %d places, %d inner calls, want 10 and 2", len(ten), inner.calls)
	}
	if _, err := cached.SearchNearby(ctx, 41.0082, 28.9784, 200, 5); err != nil {
		t.Fatal(err)
	}
	if inner.calls != 2 {
		t.Errorf("inner calls = %d, want 2 — the 10-result fetch must keep serving 5-result requests", inner.calls)
	}
}

func TestLookupCachePersistsAcrossClients(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lookups.json")
	inner := &fakePlacesClient{places: fakePlaces(20)}
	ctx := context.Background()
	if _, err := CachingClient(inner, path).SearchNearby(ctx, 41.0082, 28.9784, 200, 5); err != nil {
		t.Fatal(err)
	}
	// A new client on the same file loads the entry from disk.
	second := &fakePlacesClient{places: fakePlaces(20)}
	if _, err := CachingClient(second, path).SearchNearby(ctx, 41.0082, 28.9784, 200, 5); err != nil {
		t.Fatal(err)
	}
	if second.calls != 0 {
		t.Errorf("second client made %d inner calls, want 0 — the lookup must persist on disk", second.calls)
	}
}

func TestLookupCacheExpiresAfterTTL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lookups.json")
	inner := &fakePlacesClient{places: fakePlaces(20)}
	ctx := context.Background()
	if _, err := CachingClient(inner, path).SearchNearby(ctx, 41.0082, 28.9784, 200, 5); err != nil {
		t.Fatal(err)
	}
	// Age the cached entry past the 5-day TTL by rewriting the file.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f lookupCacheFile
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	for k, e := range f.Entries {
		e.FetchedAt = time.Now().Add(-6 * 24 * time.Hour)
		f.Entries[k] = e
	}
	data, err = json.MarshalIndent(f, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	// A new client must fetch fresh, not serve the stale entry.
	second := &fakePlacesClient{places: fakePlaces(20)}
	if _, err := CachingClient(second, path).SearchNearby(ctx, 41.0082, 28.9784, 200, 5); err != nil {
		t.Fatal(err)
	}
	if second.calls != 1 {
		t.Errorf("stale lookup made %d inner calls, want 1", second.calls)
	}
	// And the refetch replaced the entry with a fresh timestamp.
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	for _, e := range f.Entries {
		if time.Since(e.FetchedAt) > time.Minute {
			t.Errorf("entry FetchedAt = %v, want a fresh timestamp after the refetch", e.FetchedAt)
		}
	}
}

func TestLookupCacheDifferentLocationMisses(t *testing.T) {
	inner := &fakePlacesClient{places: fakePlaces(20)}
	cached := CachingClient(inner, filepath.Join(t.TempDir(), "lookups.json"))
	ctx := context.Background()
	if _, err := cached.SearchNearby(ctx, 41.0082, 28.9784, 200, 5); err != nil {
		t.Fatal(err)
	}
	// A different point is a different search, even a metre away.
	if _, err := cached.SearchNearby(ctx, 41.0083, 28.9784, 200, 5); err != nil {
		t.Fatal(err)
	}
	if inner.calls != 2 {
		t.Errorf("inner calls = %d, want 2 — a different location must not hit the cache", inner.calls)
	}
}

func TestLookupCacheCorruptFileStartsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lookups.json")
	if err := os.WriteFile(path, []byte("{not json"), 0644); err != nil {
		t.Fatal(err)
	}
	inner := &fakePlacesClient{places: fakePlaces(20)}
	cached := CachingClient(inner, path)
	places, err := cached.SearchNearby(context.Background(), 41.0082, 28.9784, 200, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(places) != 5 || inner.calls != 1 {
		t.Errorf("corrupt cache: %d places, %d inner calls, want 5 and 1", len(places), inner.calls)
	}
}
