package suggest

import "time"

type Config struct {
	RootDir   string
	TimeGap   time.Duration
	DistanceM float64
	RadiusM   float64
	Places    PlacesClient
	// MapsAPIKey is the Google Maps API key used for the naming
	// step's multi-pin cluster maps (Maps JavaScript API). It
	// is the same key as Places in the app. Empty hides the
	// maps; naming works without it.
	MapsAPIKey string
	// MapsJSUsagePath is the Maps JavaScript API map-load tally
	// file. Empty means DefaultMapsJSUsagePath.
	MapsJSUsagePath string
	// Geocoder reverse-geocodes cluster centers for the sanity
	// label and area fallback candidate. Nil disables both;
	// naming works without it.
	Geocoder Geocoder
	// GeocodingUsagePath is the reverse-geocoding tally file.
	// Empty means DefaultGeocodingUsagePath.
	GeocodingUsagePath string
	// UsagePath is where the Places usage tally lives (see
	// DefaultUsagePath). Empty means DefaultUsagePath. The web UI
	// reads the tally from here for its usage display.
	UsagePath string
}
