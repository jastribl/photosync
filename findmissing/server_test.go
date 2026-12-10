package findmissing

import (
	"testing"

	"github.com/jastribl/photosync/photos"
)

func TestThumbURL(t *testing.T) {
	photo := &photos.MediaItem{
		BaseURL:  "https://example.com/photo",
		MimeType: "image/jpeg",
	}
	if got := thumbURL(photo); got != "https://example.com/photo=w400" {
		t.Errorf("photo thumb: got %q", got)
	}

	video := &photos.MediaItem{
		BaseURL:  "https://example.com/video",
		MimeType: "video/mp4",
	}
	if got := thumbURL(video); got != "" {
		t.Errorf("video should have no thumbnail, got %q", got)
	}

	noBase := &photos.MediaItem{MimeType: "image/jpeg"}
	if got := thumbURL(noBase); got != "" {
		t.Errorf("item with no base URL should have no thumbnail, got %q", got)
	}
}
