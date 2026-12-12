package labelling

import (
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bradfitz/latlong"

	"github.com/jastribl/photosync/metadata"
	"github.com/jastribl/photosync/photos"
)

// Duplicate-filename matching. Matching picked items to local files
// by lowercase filename alone misattributes duplicates: IMG_0267.HEIC
// in both a February and a July folder, with both copies in the
// album, made both folders claim both copies, so both labels
// anchored after the oldest copy and the July label landed in the
// February section.
//
// The rule now: a name that is unique on both sides (one local file
// across all folders, one picked item) matches exactly as before,
// with no time check — a time edited in Google Photos, or a file
// with no EXIF, must keep working. A duplicate name (several local
// files across folders and/or several picked copies) is
// disambiguated by capture time, and each picked copy is assigned
// to at most one local file. A pairing needs a clear winner (see
// assignDuplicates); anything genuinely ambiguous counts for no
// folder's membership or anchoring and is reported on the folder
// (FolderInfo.AmbiguousDuplicates) instead of guessed.

// extractMetadata is metadata.Extract, indirected so tests can stub
// capture times without real EXIF files (the sorting package does
// the same).
var extractMetadata = metadata.Extract

// localFile is one local file that could claim a picked item: its
// folder (index into the dirs list), its name as on disk, and its
// full path for metadata reads. Several files with the same name
// inside one folder (subfolders) collapse to one localFile: they
// belong to the same folder either way, so they cannot
// misattribute across folders.
type localFile struct {
	folder int
	name   string
	path   string
}

// collectLocalFiles lists each folder's files by lowercase name,
// recursing into subfolders like files.GetAllFilenamesInDir (and,
// like it, a directory that cannot be read is fatal — silently
// dropping photos would mislabel the album).
func collectLocalFiles(dirs []string) []map[string]*localFile {
	perFolder := make([]map[string]*localFile, len(dirs))
	for i, dir := range dirs {
		byLower := map[string]*localFile{}
		queue := []string{dir}
		for len(queue) > 0 {
			next := queue[0]
			queue = queue[1:]
			entries, err := os.ReadDir(next)
			if err != nil {
				log.Fatalf("Error reading dir '%s': %s\n", next, err.Error())
			}
			for _, entry := range entries {
				if entry.IsDir() {
					queue = append(queue, next+entry.Name()+"/")
					continue
				}
				if entry.Name() == ".DS_Store" {
					continue
				}
				lower := strings.ToLower(entry.Name())
				if _, ok := byLower[lower]; !ok {
					byLower[lower] = &localFile{folder: i, name: entry.Name(), path: next + entry.Name()}
				}
			}
		}
		perFolder[i] = byLower
	}
	return perFolder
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

// localCaptureSignal resolves a duplicate-named local file's
// capture time. EXIF is read only for duplicate-named files, so a
// year of uniquely-named photos costs no metadata reads.
//
// Timezone order: the EXIF offset when present (metadata.Extract's
// DateTime carries it as its location; no offset reads back as UTC
// wall clock), else the GPS position's timezone applied to the
// EXIF wall clock, else the folder date as a date-only signal
// (then the EXIF wall-clock date, also date-only).
func localCaptureSignal(l *localFile, folderPath string) captureSignal {
	md := extractMetadata(l.path, l.name)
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
	base := filepath.Base(strings.TrimSuffix(folderPath, "/"))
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

// assignDuplicates pairs duplicate-named local files with picked
// copies by capture time. A pair is assigned only when it is a
// mutual clear winner: the picked copy is the local file's nearest
// eligible copy by a clear margin, and the local file is the picked
// copy's nearest eligible local by a clear margin. Assigned pairs
// leave the pool and the rest re-compete, so three copies can
// resolve in rounds. Whatever remains unpaired is ambiguous: the
// caller reports it and it counts for no folder.
//
// Returns matched local -> picked, plus the unpaired locals and
// picked copies.
func assignDuplicates(locals []*localFile, signals []captureSignal, picked []*photos.MediaItem) (matched map[*localFile]*photos.MediaItem, unpairedLocals []*localFile, unpairedPicked []*photos.MediaItem) {
	matched = map[*localFile]*photos.MediaItem{}
	remainingLocals := append([]*localFile(nil), locals...)
	remainingSignals := append([]captureSignal(nil), signals...)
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
		var nextLocals []*localFile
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

// matchPickedToFolders is FolderInfosForDirs' matching core: for
// every lowercase name present locally, decide which folder (if
// any) each picked copy belongs to. Returns per-folder matched
// items (unordered; the caller sorts oldest first) and per-folder
// ambiguous duplicate names for reporting.
func matchPickedToFolders(dirs []string, perFolder []map[string]*localFile, pickedByLower map[string][]*photos.MediaItem) (matchedByFolder [][]*photos.MediaItem, ambiguousByFolder [][]string) {
	matchedByFolder = make([][]*photos.MediaItem, len(dirs))
	ambiguousByFolder = make([][]string, len(dirs))

	// Group local files by lowercase name across all folders.
	localsByLower := map[string][]*localFile{}
	for _, byLower := range perFolder {
		for lower, l := range byLower {
			localsByLower[lower] = append(localsByLower[lower], l)
		}
	}
	// Deterministic name order so ambiguous reporting is stable.
	lowers := make([]string, 0, len(localsByLower))
	for lower := range localsByLower {
		lowers = append(lowers, lower)
	}
	sort.Strings(lowers)

	for _, lower := range lowers {
		locals := localsByLower[lower]
		sort.Slice(locals, func(i, j int) bool { return locals[i].folder < locals[j].folder })
		// Dedupe picked copies by media item ID: the same item
		// listed twice is one copy, not a duplicate.
		var picked []*photos.MediaItem
		seenID := map[string]bool{}
		for _, item := range pickedByLower[lower] {
			if seenID[item.ID] {
				continue
			}
			seenID[item.ID] = true
			picked = append(picked, item)
		}
		if len(picked) == 0 {
			continue
		}
		if len(locals) == 1 && len(picked) == 1 {
			// Unique on both sides: match as always, no time
			// check, no EXIF read.
			matchedByFolder[locals[0].folder] = append(matchedByFolder[locals[0].folder], picked[0])
			continue
		}
		// Duplicate name: disambiguate by capture time. EXIF is
		// read only here, for these files.
		signals := make([]captureSignal, len(locals))
		for i, l := range locals {
			signals[i] = localCaptureSignal(l, dirs[l.folder])
		}
		matched, unpairedLocals, unpairedPicked := assignDuplicates(locals, signals, picked)
		for l, item := range matched {
			matchedByFolder[l.folder] = append(matchedByFolder[l.folder], item)
		}
		for _, l := range unpairedLocals {
			ambiguousByFolder[l.folder] = append(ambiguousByFolder[l.folder], l.name)
		}
		// An unpaired picked copy is reported on the folder when
		// only one folder holds the name (the extra copy is that
		// folder's mystery). With several folders holding it, the
		// unpaired locals above already flag each folder that
		// could not claim a copy; attributing the copy to all of
		// them would inflate every count.
		if len(locals) == 1 {
			for _, item := range unpairedPicked {
				ambiguousByFolder[locals[0].folder] = append(ambiguousByFolder[locals[0].folder], item.Filename)
			}
		}
	}
	return matchedByFolder, ambiguousByFolder
}
