// Package matching pairs local files with picked Google Photos
// items when a filename is duplicated. Matching by lowercase
// filename alone misattributes duplicates: IMG_0267.HEIC in both a
// February and a July folder, with both copies picked, made both
// folders claim both copies. A name unique on both sides is the
// caller's fast path (match with no time check — edited-in-Google
// times and missing EXIF keep working); this package handles the
// duplicate case, disambiguating by capture time with a mutual
// clear-winner rule. Anything genuinely ambiguous is left
// unpaired for the caller to report, never guessed. Shared by
// labelling (folders claiming album copies) and sorting (loose
// files claiming picked copies).
package matching

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/bradfitz/latlong"

	"github.com/jastribl/photosync/metadata"
	"github.com/jastribl/photosync/photos"
)

// ExtractMetadata is metadata.Extract, indirected so tests can
// stub capture times without real EXIF files.
var ExtractMetadata = metadata.Extract

// Local is one local file that could claim a picked item. FolderPath
// is the containing folder (a date folder in labelling, the root in
// sorting); its name's date prefix is the date-only fallback signal
// when EXIF carries no usable timezone.
type Local struct {
	Name       string
	Path       string
	FolderPath string
}

// captureSignal is what is known about a local file's capture time
// for duplicate disambiguation: either an instant (EXIF offset, or
// EXIF wall clock in the GPS timezone) or a bare date (the folder's
// date, else the EXIF wall-clock date). ok is false when neither is
// known — that file can never win a duplicate pairing.
type captureSignal struct {
	instant  time.Time
	dateOnly bool
	ok       bool
}

// LocalCaptureSignal resolves a duplicate-named local file's
// capture time. EXIF is read only for duplicate-named files, so a
// year of uniquely-named photos costs no metadata reads.
//
// Timezone order: the EXIF offset when present (metadata.Extract's
// DateTime carries it as its location; no offset reads back as UTC
// wall clock), else the GPS position's timezone applied to the
// EXIF wall clock, else the folder date as a date-only signal
// (then the EXIF wall-clock date, also date-only).
func LocalCaptureSignal(l Local) captureSignal {
	md := ExtractMetadata(l.Path, l.Name)
	if md.HasDateTime && md.DateTime.Location() != time.UTC {
		return captureSignal{instant: md.DateTime, ok: true}
	}
	if md.HasDateTime && md.HasGPS {
		if loc, err := time.LoadLocation(latlong.LookupZoneName(md.Lat, md.Long)); err == nil {
			wall := md.DateTime
			return captureSignal{instant: time.Date(
				wall.Year(), wall.Month(), wall.Day(),
				wall.Hour(), wall.Minute(), wall.Second(), wall.Nanosecond(), loc,
			), ok: true}
		}
	}
	base := filepath.Base(strings.TrimSuffix(l.FolderPath, "/"))
	if len(base) >= 10 {
		if date, err := time.Parse("2006-01-02", base[:10]); err == nil {
			return captureSignal{instant: date.Add(12 * time.Hour), dateOnly: true, ok: true}
		}
	}
	if md.HasDateTime {
		wall := md.DateTime
		date := time.Date(wall.Year(), wall.Month(), wall.Day(), 12, 0, 0, 0, time.UTC)
		return captureSignal{instant: date, dateOnly: true, ok: true}
	}
	return captureSignal{}
}

// pairDiff is the capture-time distance between a local signal and
// a picked item, and whether the pair is close enough to be the
// same photo at all. An instant signal tolerates 48h (clock skew, a
// timezone edit in Google Photos); a date-only signal tolerates
// one day (the picked UTC date can sit a day either side of the
// folder's local date). Beyond that the copy was edited to a time
// matching nothing, or belongs to another folder — either way it
// must not be claimed. A picked item with no parseable
// CreationTime never pairs.
func pairDiff(signal captureSignal, item *photos.MediaItem) (diff time.Duration, eligible bool) {
	if !signal.ok {
		return 0, false
	}
	picked, err := time.Parse(time.RFC3339Nano, item.MediaMetadata.CreationTime)
	if err != nil {
		return 0, false
	}
	if signal.dateOnly {
		utc := picked.UTC()
		pickedDate := time.Date(utc.Year(), utc.Month(), utc.Day(), 12, 0, 0, 0, time.UTC)
		diff = pickedDate.Sub(signal.instant)
		if diff < 0 {
			diff = -diff
		}
		return diff, diff <= 24*time.Hour
	}
	diff = picked.Sub(signal.instant)
	if diff < 0 {
		diff = -diff
	}
	return diff, diff <= 48*time.Hour
}

// clearWinner reports whether best is a clear winner over
// secondBest: strictly nearer by a margin (6h), or an exact instant
// match (within 10 minutes — EXIF and Google agree to the second
// for an unedited photo, so same-day copies minutes apart still
// separate). A tie, or two copies nearly equidistant, is ambiguous
// and must not be guessed. secondBest is +inf (a huge duration)
// when there is no rival.
func clearWinner(best, secondBest time.Duration, dateOnly bool) bool {
	if !dateOnly && best <= 10*time.Minute {
		return secondBest > best
	}
	return secondBest-best > 6*time.Hour
}

const noRival = time.Duration(1<<62 - 1)

// AssignDuplicates pairs duplicate-named local files with picked
// copies by capture time. A pair is assigned only when it is a
// mutual clear winner: the picked copy is the local file's nearest
// eligible copy by a clear margin, and the local file is the picked
// copy's nearest eligible local by a clear margin. Assigned pairs
// leave the pool and the rest re-compete, so three copies can
// resolve in rounds. Whatever remains unpaired is ambiguous: the
// caller reports it and it counts for no folder.
//
// Capture signals are resolved here (EXIF read for these files
// only — callers invoke this only for duplicate names). Returns
// matched local index -> picked, plus unpaired local indices and
// unpaired picked copies.
func AssignDuplicates(locals []Local, picked []*photos.MediaItem) (matched map[int]*photos.MediaItem, unpairedLocals []int, unpairedPicked []*photos.MediaItem) {
	matched = map[int]*photos.MediaItem{}
	remainingLocals := make([]int, len(locals))
	remainingSignals := make([]captureSignal, len(locals))
	for i, l := range locals {
		remainingLocals[i] = i
		remainingSignals[i] = LocalCaptureSignal(l)
	}
	remainingPicked := append([]*photos.MediaItem(nil), picked...)

	// bestFor finds the nearest eligible partner in diffs (one per
	// candidate, eligible flags alongside) and whether it wins
	// clearly. dateOnly says whether the local side's signal is a
	// bare date, which disables the exact-match shortcut.
	bestFor := func(diffs []time.Duration, eligible []bool, dateOnly []bool) (best int, clear bool) {
		best = -1
		var bestDiff, secondDiff time.Duration
		secondDiff = noRival
		for i := range diffs {
			if !eligible[i] {
				continue
			}
			if best == -1 || diffs[i] < bestDiff {
				secondDiff = bestDiff
				if best == -1 {
					secondDiff = noRival
				}
				best, bestDiff = i, diffs[i]
			} else if diffs[i] < secondDiff {
				secondDiff = diffs[i]
			}
		}
		if best == -1 {
			return -1, false
		}
		return best, clearWinner(bestDiff, secondDiff, dateOnly[best])
	}

	for len(remainingLocals) > 0 && len(remainingPicked) > 0 {
		// diffs[local][picked], with eligibility and the local's
		// date-only flag per pair.
		diffs := make([][]time.Duration, len(remainingLocals))
		eligible := make([][]bool, len(remainingLocals))
		for li := range remainingLocals {
			diffs[li] = make([]time.Duration, len(remainingPicked))
			eligible[li] = make([]bool, len(remainingPicked))
			for pi, item := range remainingPicked {
				diffs[li][pi], eligible[li][pi] = pairDiff(remainingSignals[li], item)
			}
		}
		// Each local's clear best picked, and each picked copy's
		// clear best local. For the picked side the exact-match
		// shortcut depends on the rival locals' signals, so it is
		// judged per candidate local.
		localBest := make([]int, len(remainingLocals))
		for li := range remainingLocals {
			dateOnly := make([]bool, len(remainingPicked))
			for pi := range remainingPicked {
				dateOnly[pi] = remainingSignals[li].dateOnly
			}
			best, clear := bestFor(diffs[li], eligible[li], dateOnly)
			if clear {
				localBest[li] = best
			} else {
				localBest[li] = -1
			}
		}
		pickedBest := make([]int, len(remainingPicked))
		for pi := range remainingPicked {
			colDiffs := make([]time.Duration, len(remainingLocals))
			colEligible := make([]bool, len(remainingLocals))
			colDateOnly := make([]bool, len(remainingLocals))
			for li := range remainingLocals {
				colDiffs[li] = diffs[li][pi]
				colEligible[li] = eligible[li][pi]
				colDateOnly[li] = remainingSignals[li].dateOnly
			}
			best, clear := bestFor(colDiffs, colEligible, colDateOnly)
			if clear {
				pickedBest[pi] = best
			} else {
				pickedBest[pi] = -1
			}
		}
		// Mutual clear winners are disjoint (each side's best is
		// unique), so they can all be assigned this round.
		assigned := false
		usedLocals := map[int]bool{}
		usedPicked := map[int]bool{}
		for li, pi := range localBest {
			if pi >= 0 && pickedBest[pi] == li {
				matched[remainingLocals[li]] = remainingPicked[pi]
				usedLocals[li] = true
				usedPicked[pi] = true
				assigned = true
			}
		}
		if !assigned {
			break
		}
		var nextLocals []int
		var nextSignals []captureSignal
		for li := range remainingLocals {
			if !usedLocals[li] {
				nextLocals = append(nextLocals, remainingLocals[li])
				nextSignals = append(nextSignals, remainingSignals[li])
			}
		}
		var nextPicked []*photos.MediaItem
		for pi := range remainingPicked {
			if !usedPicked[pi] {
				nextPicked = append(nextPicked, remainingPicked[pi])
			}
		}
		remainingLocals, remainingSignals, remainingPicked = nextLocals, nextSignals, nextPicked
	}
	return matched, remainingLocals, remainingPicked
}
