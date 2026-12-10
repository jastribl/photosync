package suggest

import "time"

// Config is everything the web UI needs: the root dir of date folders,
// the clustering and search knobs, and the Places client.
type Config struct {
	RootDir   string
	TimeGap   time.Duration
	DistanceM float64
	RadiusM   float64
	Places    PlacesClient
	// UsagePath is where the Places usage tally lives (see
	// DefaultUsagePath). Empty means DefaultUsagePath. The web UI
	// reads the tally from here for its usage display.
	UsagePath string
}
