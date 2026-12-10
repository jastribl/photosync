package photos

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"time"
)

type RequestAlbum struct {
	Title string `json:"title"`
}

type AlbumCreateRequest struct {
	Album RequestAlbum `json:"album"`
}

func (m *Client) CreateAlbum(title string) (*Album, error) {
	createRequest := AlbumCreateRequest{
		Album: RequestAlbum{
			Title: title,
		},
	}
	response := &Album{}
	err := m.postJson(
		"https://photoslibrary.googleapis.com/v1/albums",
		createRequest,
		response,
	)
	if err != nil {
		return nil, err
	}
	return response, nil
}

func (m *Client) getAlbums(pageToken string) (*Albums, error) {
	pageTokenPart := ""
	if pageToken != "" {
		pageTokenPart = fmt.Sprintf("&pageToken=%s", pageToken)
	}
	resp, err := m.httpClient.Get(fmt.Sprintf(
		"https://photoslibrary.googleapis.com/v1/albums?pageSize=50%s",
		pageTokenPart,
	))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	d := &Albums{}
	err = json.NewDecoder(resp.Body).Decode(d)

	return d, err
}

func (m *Client) GetAllAlbums() ([]*Album, error) {
	var allAlbums []*Album
	lastPageToken := ""
	for {
		albums, err := m.getAlbums(lastPageToken)
		if err != nil {
			return nil, err
		}
		allAlbums = append(allAlbums, albums.Albums...)
		lastPageToken = albums.NextPageToken
		if lastPageToken == "" {
			break
		}
	}

	return allAlbums, nil
}

func (m *Client) GetAlbumWithTitle(title string) (*Album, error) {
	albums, err := m.GetAllAlbums()
	if err != nil {
		return nil, err
	}

	for _, album := range albums {
		if album.Title == title {
			return album, nil
		}
	}

	return nil, nil
}

type AlbumPosition struct {
	Position                 string `json:"position,omitempty"`
	RelativeEnrichmentItemId string `json:"relativeEnrichmentItemId,omitempty"`
	RelativeMediaItemId      string `json:"relativeMediaItemId,omitempty"`
}

type LatLng struct {
	Latitude  float64 `json:"latitude,omitempty"`
	Longitude float64 `json:"longitude,omitempty"`
}

type Location struct {
	Latlng       *LatLng `json:"latlng,omitempty"`
	LocationName string  `json:"locationName,omitempty"`
}

type LocationEnrichment struct {
	Location *Location `json:"location,omitempty"`
}

type MapEnrichment struct {
	Destination *Location `json:"destination,omitempty"`
	Origin      *Location `json:"origin,omitempty"`
}

type TextEnrichment struct {
	Text string `json:"text,omitempty"`
}

type NewEnrichmentItem struct {
	LocationEnrichment *LocationEnrichment `json:"locationEnrichment,omitempty"`
	MapEnrichment      *MapEnrichment      `json:"mapEnrichment,omitempty"`
	TextEnrichment     *TextEnrichment     `json:"textEnrichment,omitempty"`
}

type AddEnrichmentToAlbumRequest struct {
	AlbumPosition     *AlbumPosition     `json:"albumPosition,omitempty"`
	NewEnrichmentItem *NewEnrichmentItem `json:"newEnrichmentItem,omitempty"`
}

// sleep is time.Sleep, as a variable so tests can stub it.
var sleep = time.Sleep

// photosAPIBase is the Photos Library API root. A variable (not a
// constant) so tests can point it at a local server.
var photosAPIBase = "https://photoslibrary.googleapis.com"

// maxRateLimitRetries is how many times a rate-limited (per-minute)
// call is retried before giving up: 5 retries at ~30s is about two
// and a half minutes of waiting, after which the run should stop and
// the user should wait a few minutes and re-run.
const maxRateLimitRetries = 5

// maxServerRetries is how many times a transient server or transport
// failure is retried before giving up.
const maxServerRetries = 5

// rateLimitDelay is the wait before retrying a rate-limited call:
// Google requires a minimum 30s delay after a 429, so 30s plus up to
// 5s of jitter, so retries do not all land at once.
func rateLimitDelay() time.Duration {
	return 30*time.Second + time.Duration(rand.Intn(6))*time.Second
}

// fastBackoff is the wait before retrying a transient server failure:
// 1s, 2s, 4s, then 8s. attempt is 1-based.
func fastBackoff(attempt int) time.Duration {
	d := time.Duration(1<<uint(attempt-1)) * time.Second
	if d > 8*time.Second {
		d = 8 * time.Second
	}
	return d
}

func (m *Client) AddTextEnrichmentToAlbum(
	albumID string,
	afterMediaItem *MediaItem,
	labelText string,
) (*AddEnrichmentResponse, error) {
	var position string
	if afterMediaItem == nil {
		position = "FIRST_IN_ALBUM"
	} else {
		position = "AFTER_MEDIA_ITEM"
	}

	// Retries are classified, not blind: a per-minute rate limit waits
	// 30-35s (Google requires at least 30s after a 429) and retries a
	// few times; a per-day quota fails immediately, since retrying
	// cannot help until the daily reset; a transient server failure
	// retries fast. Anything else — including the anchor-missing 400
	// the caller handles — is returned at once, unretried.
	rateLimitAttempts := 0
	serverAttempts := 0
	for {
		request := AddEnrichmentToAlbumRequest{
			NewEnrichmentItem: &NewEnrichmentItem{
				TextEnrichment: &TextEnrichment{
					Text: labelText,
				},
			},
			AlbumPosition: &AlbumPosition{
				Position: position,
			},
		}
		if afterMediaItem != nil {
			request.AlbumPosition.RelativeMediaItemId = afterMediaItem.ID
		}
		response := &AddEnrichmentResponse{}
		err := m.postJson(
			fmt.Sprintf("%s/v1/albums/%s:addEnrichment", photosAPIBase, albumID),
			request,
			response,
		)
		if err != nil {
			// Not an API error (network failure, unreadable
			// response): transient, so retry fast, capped.
			serverAttempts++
			if serverAttempts > maxServerRetries {
				return nil, fmt.Errorf("Photos API request failed after %d attempts: %w", maxServerRetries, err)
			}
			delay := fastBackoff(serverAttempts)
			log.Printf("Photos API request failed (%v) — retrying in %s (attempt %d/%d)...", err, delay, serverAttempts, maxServerRetries)
			sleep(delay)
			continue
		}
		if response.Error == nil {
			return response, nil
		}
		apiErr := response.Error
		switch ClassifyAPIError(apiErr) {
		case KindDailyQuota:
			return nil, fmt.Errorf("daily Photos Library API quota reached (10,000 requests/day) — try again tomorrow: %w", apiErr)
		case KindRateLimit:
			rateLimitAttempts++
			if rateLimitAttempts > maxRateLimitRetries {
				return nil, fmt.Errorf("still rate-limited by the Photos API after %d attempts — wait a few minutes and re-run: %w", maxRateLimitRetries, apiErr)
			}
			delay := rateLimitDelay()
			log.Printf("Photos API rate limit reached (%s) — waiting %s before retry (attempt %d/%d)...", apiErr.QuotaDescription(), delay, rateLimitAttempts, maxRateLimitRetries)
			sleep(delay)
			continue
		case KindServerError:
			serverAttempts++
			if serverAttempts > maxServerRetries {
				return nil, fmt.Errorf("Photos API kept returning server errors: %w", apiErr)
			}
			delay := fastBackoff(serverAttempts)
			log.Printf("Photos API server error (%s) — retrying in %s (attempt %d/%d)...", apiErr.Status, delay, serverAttempts, maxServerRetries)
			sleep(delay)
			continue
		default:
			// A missing media item is handled by the caller: labelphotos tries
			// the next folder's photo as a fallback anchor, and leaves the
			// label out if no anchor works. Return the API error itself so
			// the caller can tell a missing anchor apart from any other
			// failure (see IsInvalidMediaItemID).
			return nil, apiErr
		}
	}
}

// IsInvalidMediaItemID reports whether err is the API error returned when
// the anchor media item is not in the album. Verified live Nov 25, 2026:
// addEnrichment against a valid media item ID that is not in the album
// returns HTTP 400 with status INVALID_ARGUMENT and message
// "Invalid media item ID.". Any other error is inconclusive and must not
// be treated as proof the photo is missing.
func IsInvalidMediaItemID(err error) bool {
	var apiErr *ErrorResponse
	if !errors.As(err, &apiErr) || apiErr == nil {
		return false
	}
	return apiErr.Status == "INVALID_ARGUMENT" && apiErr.Message == "Invalid media item ID."
}

type EnrichmentItem struct {
	ID string `json:"id"`
}

type ErrorDetails struct {
	Type       string            `json:"type"`
	AtType     string            `json:"@type"`
	Metadata   map[string]string `json:"metadata"`
	Reason     string            `json:"reason"`
	Violations []QuotaViolation  `json:"violations,omitempty"`
}

type ErrorResponse struct {
	Code    int            `json:"code"`
	Details []ErrorDetails `json:"details"`
	Message string         `json:"message"`
	Status  string         `json:"status"`
}

func (e *ErrorResponse) Error() string {
	return fmt.Sprintf("%s - %s", e.Message, e.Status)
}

type AddEnrichmentResponse struct {
	EnrichmentItem *EnrichmentItem `json:"enrichmentItem"`
	Error          *ErrorResponse  `json:"error"`
}
