package webui

import (
	"fmt"
	"math"
	"net/url"
)

// Maps Embed cluster preview (Dec 14, 2026, Justin approved):
// each naming stop shows a small embedded Google Map so the spot
// can be verified visually instead of trusting distance numbers.
// The Embed API's place mode is the fit: a pin at the cluster
// center by default, and hovering a candidate swaps the pin to
// that place (place_id query) centered on the cluster — view mode
// has no pin, search mode would run its own search and show
// places Photosync did not suggest. Embed loads are unlimited
// free, so there is no quota tally for them.
//
// The API key rides in the iframe URL, so it is visible in the
// page source. That is inherent to the Embed API; the setup docs
// recommend restricting the key (HTTP referrer 127.0.0.1 /
// localhost plus an API restriction list) so a leaked key is
// useless elsewhere. With no key configured the URLs are empty
// and the page renders no map at all. If the Maps Embed API is
// not enabled on the key's project, Google renders its own
// "API not activated" message inside the frame — the layout
// holds either way, and the README setup steps cover enabling it.

const mapsEmbedZoom = 16

func validCoord(lat, lng float64) bool {
	return !math.IsNaN(lat) && !math.IsNaN(lng) &&
		!math.IsInf(lat, 0) && !math.IsInf(lng, 0) &&
		lat >= -90 && lat <= 90 && lng >= -180 && lng <= 180 &&
		!(lat == 0 && lng == 0)
}

func mapsEmbedURL(key, query string, centerLat, centerLng float64) string {
	if key == "" || query == "" || !validCoord(centerLat, centerLng) {
		return ""
	}
	params := url.Values{}
	params.Set("key", key)
	params.Set("q", query)
	params.Set("center", fmt.Sprintf("%.6f,%.6f", centerLat, centerLng))
	params.Set("zoom", fmt.Sprint(mapsEmbedZoom))
	return "https://www.google.com/maps/embed/v1/place?" + params.Encode()
}

// clusterMapEmbedURL pins the stop's center.
func clusterMapEmbedURL(key string, lat, lng float64) string {
	if !validCoord(lat, lng) {
		return ""
	}
	return mapsEmbedURL(key, fmt.Sprintf("%.6f,%.6f", lat, lng), lat, lng)
}

// candidateMapEmbedURL pins the candidate place, centered on the
// cluster so the pin's offset from the photos stays visible.
func candidateMapEmbedURL(key, placeID string, centerLat, centerLng float64) string {
	if placeID == "" {
		return ""
	}
	return mapsEmbedURL(key, "place_id:"+placeID, centerLat, centerLng)
}
