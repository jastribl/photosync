package labelling

import (
	"github.com/jastribl/photosync/photos"
)

// EnrichmentAdder is the one Photos call the labeller needs: add a
// text enrichment to an album, after a photo or at the front (a nil
// anchor). The real *photos.Client satisfies it; tests and the web UI
// pass a stub.
type EnrichmentAdder interface {
	AddTextEnrichmentToAlbum(albumID string, afterMediaItem *photos.MediaItem, labelText string) (*photos.AddEnrichmentResponse, error)
}

// AddLabelWithFallback tries each anchor candidate in order. A label
// with no anchors is placed at the front of the album — that is its
// real placement (the last folder has no later folder to anchor
// after), not a fallback. A label with anchors that all fail is not
// added at all: putting it at the front would attach a day's label to
// the wrong place, so the error is reported and the caller moves on
// to the next label.
//
// Every anchor that fails with the not-in-album error is recorded in
// knownMissing: that failure proves the photo is not in the album, and
// the caller uses it to skip later labels whose whole folder is proven
// missing. Any other error is inconclusive and records nothing.
//
// logf receives the run's log lines — the same lines the CLI used to
// write to the terminal ("Added label ...", "Not in album: ...") — so
// a caller can show them in a page instead. Pass log.Printf for the
// CLI. With a per-album Picker the anchors are already known to be in
// the album, so the fallback is a safety net for an incomplete pick
// rather than the main path, but the lines still say what happened.
func AddLabelWithFallback(adder EnrichmentAdder, albumID string, placement LabelPlacement, knownMissing map[string]bool, logf func(format string, args ...any)) error {
	if len(placement.Anchors) == 0 {
		_, err := adder.AddTextEnrichmentToAlbum(albumID, nil, placement.Text)
		if err != nil {
			return err
		}
		logf("Added label '%s' at the beginning of the album", placement.Text)
		return nil
	}
	var lastErr error
	for i, anchor := range placement.Anchors {
		_, err := adder.AddTextEnrichmentToAlbum(albumID, anchor, placement.Text)
		if err == nil {
			if i > 0 {
				logf("Label '%s' fell back to anchor '%s'%s", placement.Text, anchor.Filename, anchorDateSuffix(anchor))
			} else {
				logf("Added label '%s' after '%s'%s", placement.Text, anchor.Filename, anchorDateSuffix(anchor))
			}
			return nil
		}
		if photos.IsInvalidMediaItemID(err) {
			logf("Not in album: '%s'%s (anchor %d of %d for label '%s')", anchor.Filename, anchorDateSuffix(anchor), i+1, len(placement.Anchors), placement.Text)
			knownMissing[anchor.ID] = true
		}
		lastErr = err
	}
	return lastErr
}

// AnchorDate is an anchor photo's capture date (YYYY-MM-DD, from
// its CreationTime), or "" when unknown. Log lines and the UI show
// it beside the filename so same-name anchors — duplicate
// filenames from different days — are distinguishable:
// "Added label '...' after 'IMG_0267.HEIC' (2026-07-13)".
func AnchorDate(item *photos.MediaItem) string {
	if item == nil || len(item.MediaMetadata.CreationTime) < 10 {
		return ""
	}
	return item.MediaMetadata.CreationTime[:10]
}

func anchorDateSuffix(item *photos.MediaItem) string {
	if date := AnchorDate(item); date != "" {
		return " (" + date + ")"
	}
	return ""
}
