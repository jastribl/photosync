// Package sorting moves loose photo/video files in a root dir into
// YYYY-MM-DD date folders. It is the shared core behind the sortlocal
// CLI and the sort step of the end-to-end web app, so both sort the
// same way:
//
//   - WithPicker matches each file to a picked Google Photos item by
//     filename and dates the folder from the item's CreationTime,
//     converted to the timezone where the photo was taken (from the
//     file's GPS), with EXIF DateTime and then the UTC date as
//     fallbacks. This is sortlocal's original logic.
//   - ByDates needs no Picker: each file is dated from its own
//     metadata (metadata.Extract). A file with no readable date is
//     left where it is.
//   - PlanBoth/ApplyBoth is the combined sort: each file gets a
//     file date (its own metadata, as ByDates) and a Google date
//     (the picked item's CreationTime in the GPS timezone, as
//     WithPicker). The plan is computed before anything moves;
//     files whose dates agree sort on Apply, disagreements and
//     one-source files wait for a per-file choice.
//
// Moves are safe: a file is never overwritten (a name collision in the
// target folder leaves the file unsorted, with the reason reported),
// date folders are created as needed, and one file failing never
// aborts the rest — every candidate gets a Result. A matching Apple
// .AAE sidecar (same basename, extension matched case-insensitively)
// moves with its photo; if the target already has that sidecar name,
// the sidecar stays in the root and the Result says so. Orphan .AAE
// files are ignored and never count as loose pictures. When a named folder
// for the date already exists ("YYYY-MM-DD - places", as the naming
// step produces), sorted files go into it rather than a bare date
// folder beside it, so an already-named day is never split in two.
package sorting

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bradfitz/latlong"

	"github.com/jastribl/photosync/matching"
	"github.com/jastribl/photosync/metadata"
	"github.com/jastribl/photosync/photos"
)

// Result is the outcome for one candidate file: either it moved into
// Folder (the folder name under the root — the bare YYYY-MM-DD, or
// the existing named folder for that date), or it stayed unsorted
// for Reason.
type Result struct {
	Name   string `json:"name"`
	Moved  bool   `json:"moved"`
	Folder string `json:"folder,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Sidecars are .AAE files that moved with the photo.
	Sidecars []string `json:"sidecars,omitempty"`
	// SidecarReason says why a matching .AAE stayed in the root
	// (for example, the target folder already had that name), even
	// though the photo itself moved.
	SidecarReason string `json:"sidecarReason,omitempty"`
	// Source says which date a combined (both-dates) sort used:
	// "both" when the file and Google dates agreed, "file" or
	// "google" for the chosen side of a disagreement. Empty for
	// the single-source sorts.
	Source string `json:"source,omitempty"`
}

// mediaExts are the extensions that count as a picture/video for
// unsorted detection. Anything else at the top level of the root
// (.DS_Store, notes, sidecars) is ignored so junk never blocks the
// flow.
var mediaExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".heic": true, ".heif": true,
	".png": true, ".gif": true, ".webp": true, ".tif": true,
	".tiff": true, ".dng": true,
	".mov": true, ".mp4": true, ".m4v": true,
}

// IsMediaFile reports whether a filename counts as a picture/video
// for sorting purposes. Hidden files never count.
func IsMediaFile(name string) bool {
	if strings.HasPrefix(name, ".") {
		return false
	}
	return mediaExts[strings.ToLower(filepath.Ext(name))]
}

// UnsortedFiles lists the media files sitting at the top level of
// root — not inside date folders — in name order. Those are the
// pictures that have not been split into date folders yet.
func UnsortedFiles(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, entry := range entries {
		if entry.IsDir() || !IsMediaFile(entry.Name()) {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names, nil
}

// extractMetadata is metadata.Extract, indirected so tests can stub
// a file's GPS/date without crafting real EXIF.
var extractMetadata = metadata.Extract

// WithPicker sorts candidates (filenames at the top level of root)
// by matching them to picked media items by filename, exactly as
// sortlocal always has. A file with no match is left unsorted. A
// duplicate name (several picked copies, or several loose files
// differing only by case) is disambiguated by capture time via the
// shared matching package — the labelling rule: a clear winner
// sorts, anything ambiguous stays unsorted with its own reason
// rather than guessing. A name unique on both sides matches with
// no time check. logf receives sortlocal's log lines; pass nil to
// discard them.
func WithPicker(root string, candidates []string, items []*photos.MediaItem, logf func(format string, args ...any)) []Result {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	matchedItem, reason := matchCandidates(root, candidates, items)
	results := make([]Result, 0, len(candidates))
	for i, name := range candidates {
		switch {
		case reason[i] == "no match in the pick":
			logf("Unable to find Google Photos photo '%s', leaving untouched\n", name)
			results = append(results, Result{Name: name, Reason: reason[i]})
		case reason[i] != "":
			logf("Ambiguous duplicate matches for '%s', leaving untouched\n", name)
			results = append(results, Result{Name: name, Reason: reason[i]})
		default:
			date, ok := localDateForFile(filepath.Join(root, name), name, matchedItem[i].MediaMetadata.CreationTime, logf)
			if !ok {
				results = append(results, Result{Name: name, Reason: "no readable date"})
				continue
			}
			results = append(results, moveIntoDateFolder(root, name, date, logf))
		}
	}
	return results
}

// matchCandidates pairs each candidate with its picked item by
// filename, disambiguating duplicates by capture time. reason[i]
// is "no match in the pick" or "ambiguous duplicate matches in the
// pick" when candidate i has no usable item; matchedItem[i] is set
// otherwise. Shared by WithPicker and the combined PlanBoth so
// both match identically.
func matchCandidates(root string, candidates []string, items []*photos.MediaItem) ([]*photos.MediaItem, []string) {
	byFilename := photos.MediaItemsToLowercaseFilenameMap(items)
	// Group candidates by lowercase name so duplicates (picked
	// copies and/or case-variant loose files) pair up together.
	groups := map[string][]int{}
	var order []string
	for i, name := range candidates {
		lower := strings.ToLower(name)
		if _, ok := groups[lower]; !ok {
			order = append(order, lower)
		}
		groups[lower] = append(groups[lower], i)
	}
	matchedItem := make([]*photos.MediaItem, len(candidates))
	reason := make([]string, len(candidates))
	for _, lower := range order {
		idxs := groups[lower]
		// Dedupe picked copies by media item ID: the same item
		// listed twice is one copy, not a duplicate.
		var picked []*photos.MediaItem
		seenID := map[string]bool{}
		for _, item := range byFilename[lower] {
			if item.ID != "" && seenID[item.ID] {
				continue
			}
			seenID[item.ID] = true
			picked = append(picked, item)
		}
		if len(picked) == 0 {
			for _, i := range idxs {
				reason[i] = "no match in the pick"
			}
			continue
		}
		if len(idxs) == 1 && len(picked) == 1 {
			matchedItem[idxs[0]] = picked[0]
			continue
		}
		locals := make([]matching.Local, len(idxs))
		for j, i := range idxs {
			locals[j] = matching.Local{
				Name:       candidates[i],
				Path:       filepath.Join(root, candidates[i]),
				FolderPath: root,
			}
		}
		matched, unpaired, _ := matching.AssignDuplicates(locals, picked)
		for j, item := range matched {
			matchedItem[idxs[j]] = item
		}
		for _, j := range unpaired {
			reason[idxs[j]] = "ambiguous duplicate matches in the pick"
		}
	}
	return matchedItem, reason
}

// BothEntry is one file in a combined (both-dates) sort plan: the
// date from the file's own metadata and the date from its picked
// Google Photos item, either possibly empty, and how they compare.
// Status is "agree" (both present, equal — sorts on Apply with no
// choice), "conflict" (both present, different), "file-only" or
// "google-only" (one source has no date), or "unsortable" (neither
// does; Reason says why). Note explains a one-source entry ("not
// in the pick", ambiguous duplicates, no Google date).
type BothEntry struct {
	Name       string `json:"name"`
	FileDate   string `json:"fileDate,omitempty"`
	GoogleDate string `json:"googleDate,omitempty"`
	Status     string `json:"status"`
	Note       string `json:"note,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// PlanBoth computes the combined sort plan for candidates against
// a pick, moving nothing. The file date is ByDates' metadata date;
// the Google date is the matched item's CreationTime converted to
// the timezone of the file's GPS position (the UTC date without
// GPS — unlike WithPicker it never falls back to the EXIF date, so
// the two candidates stay independent and a disagreement is real).
// Matching (including duplicate disambiguation) is WithPicker's.
func PlanBoth(root string, candidates []string, items []*photos.MediaItem) []BothEntry {
	matchedItem, reason := matchCandidates(root, candidates, items)
	entries := make([]BothEntry, 0, len(candidates))
	for i, name := range candidates {
		md := extractMetadata(filepath.Join(root, name), name)
		entry := BothEntry{Name: name}
		if md.HasDateTime {
			entry.FileDate = md.DateTime.Format("2006-01-02")
		}
		if matchedItem[i] != nil {
			entry.GoogleDate = googleDateForFile(md, matchedItem[i].MediaMetadata.CreationTime)
		}
		switch {
		case entry.FileDate != "" && entry.GoogleDate != "" && entry.FileDate == entry.GoogleDate:
			entry.Status = "agree"
		case entry.FileDate != "" && entry.GoogleDate != "":
			entry.Status = "conflict"
		case entry.FileDate != "":
			entry.Status = "file-only"
			switch {
			case reason[i] == "no match in the pick":
				entry.Note = "not in the pick"
			case reason[i] != "":
				entry.Note = reason[i]
			default:
				entry.Note = "no Google date"
			}
		case entry.GoogleDate != "":
			entry.Status = "google-only"
			entry.Note = "no file date"
		default:
			entry.Status = "unsortable"
			if reason[i] == "no match in the pick" {
				entry.Reason = "not in the pick and no readable file date"
			} else if reason[i] != "" {
				entry.Reason = reason[i] + " and no readable file date"
			} else {
				entry.Reason = "no readable date"
			}
		}
		entries = append(entries, entry)
	}
	return entries
}

// googleDateForFile converts a picked item's CreationTime (UTC) to
// the date in the timezone of the file's GPS position; without GPS
// (or an unloadable timezone) it is the UTC date. "" when there is
// no usable CreationTime.
func googleDateForFile(md metadata.Metadata, creationTime string) string {
	if len(creationTime) < 10 {
		return ""
	}
	utcDate := creationTime[:10]
	if !md.HasGPS {
		return utcDate
	}
	location, err := time.LoadLocation(latlong.LookupZoneName(md.Lat, md.Long))
	if err != nil {
		return utcDate
	}
	t, err := time.Parse(time.RFC3339, creationTime)
	if err != nil {
		return utcDate
	}
	return t.In(location).Format("2006-01-02")
}

// ApplyBoth executes a PlanBoth plan. choices maps a filename to
// "file", "google", or "skip" for conflict and one-source entries;
// a missing choice defaults to Google for conflicts (edited times
// are usually intentional) and to the present source for
// one-source entries. Agreed entries always sort; skipped and
// unsortable entries stay loose with a reason. Moves are the
// shared safe kind: named-folder targeting, never overwrite,
// .AAE sidecars follow, one failure never aborts the rest.
func ApplyBoth(root string, entries []BothEntry, choices map[string]string) []Result {
	results := make([]Result, 0, len(entries))
	for _, entry := range entries {
		if entry.Status == "unsortable" {
			results = append(results, Result{Name: entry.Name, Reason: entry.Reason})
			continue
		}
		choice := choices[entry.Name]
		if entry.Status == "agree" {
			choice = "both"
		} else if choice == "" {
			if entry.Status == "file-only" {
				choice = "file"
			} else {
				choice = "google"
			}
		}
		var date string
		switch choice {
		case "both":
			date = entry.FileDate
		case "file":
			date = entry.FileDate
		case "google":
			date = entry.GoogleDate
		case "skip":
			results = append(results, Result{Name: entry.Name, Reason: "skipped — left loose"})
			continue
		default:
			results = append(results, Result{Name: entry.Name, Reason: fmt.Sprintf("unknown choice %q", choice)})
			continue
		}
		if date == "" {
			results = append(results, Result{Name: entry.Name, Reason: "no " + choice + " date"})
			continue
		}
		result := moveIntoDateFolder(root, entry.Name, date, nil)
		result.Source = choice
		results = append(results, result)
	}
	return results
}

// ByDates sorts candidates (filenames at the top level of root) from
// each file's own metadata date, with no Picker involved. A file
// whose date cannot be read is left unsorted.
func ByDates(root string, candidates []string) []Result {
	results := make([]Result, 0, len(candidates))
	for _, name := range candidates {
		md := extractMetadata(filepath.Join(root, name), name)
		if !md.HasDateTime {
			results = append(results, Result{Name: name, Reason: "no readable date"})
			continue
		}
		results = append(results, moveIntoDateFolder(root, name, md.DateTime.Format("2006-01-02"), nil))
	}
	return results
}

// targetFolderForDate resolves which folder under root a file dated
// date should move into. If exactly one named folder for the date
// exists ("YYYY-MM-DD - places", as the naming step produces), that
// is the target: sorting more photos of an already-named day must
// not split them into a bare date folder beside it — even when a
// bare date folder also exists, new sorts go to the named one (its
// existing contents are left alone either way). With no named
// folder the target is the bare date folder. With several named
// folders for the date there is no safe guess, so reason is set and
// the file is left unsorted for manual handling.
func targetFolderForDate(root, date string) (folder, reason string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", fmt.Sprintf("could not check for a named folder for %s: %v", date, err)
	}
	prefix := date + " - "
	var named []string
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), prefix) {
			named = append(named, entry.Name())
		}
	}
	switch len(named) {
	case 0:
		return date, ""
	case 1:
		return named[0], ""
	default:
		sort.Strings(named)
		return "", fmt.Sprintf("multiple named folders for %s (%s)", date, strings.Join(named, ", "))
	}
}

// moveIntoDateFolder moves root/name into the folder for date under
// root (see targetFolderForDate), creating the bare date folder if
// needed. It never overwrites: if a file with that name already
// sits in the folder, the candidate stays put.
func moveIntoDateFolder(root, name, date string, logf func(format string, args ...any)) Result {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	folder, reason := targetFolderForDate(root, date)
	if reason != "" {
		return Result{Name: name, Reason: reason}
	}
	folderPath := filepath.Join(root, folder)
	if _, err := os.Stat(folderPath); os.IsNotExist(err) {
		if err := os.Mkdir(folderPath, 0777); err != nil {
			return Result{Name: name, Reason: fmt.Sprintf("could not create folder %s: %v", folder, err)}
		}
		logf("Created folder: %s\n", folderPath+string(filepath.Separator))
	}
	dest := filepath.Join(folderPath, name)
	if _, err := os.Lstat(dest); err == nil {
		return Result{Name: name, Reason: fmt.Sprintf("a file named %s already exists in %s", name, folder)}
	}
	if err := os.Rename(filepath.Join(root, name), dest); err != nil {
		return Result{Name: name, Reason: fmt.Sprintf("could not move: %v", err)}
	}
	logf("Moved '%s' into folder '%s'\n", name, folderPath+string(filepath.Separator))
	result := Result{Name: name, Moved: true, Folder: folder}
	moveSidecars(root, folderPath, folder, name, &result, logf)
	return result
}

// moveSidecars moves matching .AAE sidecars for a just-moved photo
// into the same folder. Apple writes the extension uppercase, but the
// match is case-insensitive on both basename and extension. It never
// overwrites: a sidecar whose name already exists in the target stays
// in the root, with the reason on the Result and in the log. Orphan
// sidecars (no photo being sorted) never reach here.
func moveSidecars(root, folderPath, folder, photoName string, result *Result, logf func(format string, args ...any)) {
	entries, err := os.ReadDir(root)
	if err != nil {
		result.SidecarReason = fmt.Sprintf("could not check for an .AAE sidecar for %s: %v", photoName, err)
		logf("Warning: %s\n", result.SidecarReason)
		return
	}
	photoBase := strings.TrimSuffix(photoName, filepath.Ext(photoName))
	var reasons []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		sidecar := entry.Name()
		if !strings.EqualFold(filepath.Ext(sidecar), ".aae") {
			continue
		}
		sidecarBase := strings.TrimSuffix(sidecar, filepath.Ext(sidecar))
		if !strings.EqualFold(sidecarBase, photoBase) {
			continue
		}
		dest := filepath.Join(folderPath, sidecar)
		if _, err := os.Lstat(dest); err == nil {
			reason := fmt.Sprintf("%s already exists in %s; sidecar left in the root", sidecar, folder)
			reasons = append(reasons, reason)
			logf("Warning: %s\n", reason)
			continue
		}
		if err := os.Rename(filepath.Join(root, sidecar), dest); err != nil {
			reason := fmt.Sprintf("could not move sidecar %s: %v; sidecar left in the root", sidecar, err)
			reasons = append(reasons, reason)
			logf("Warning: %s\n", reason)
			continue
		}
		result.Sidecars = append(result.Sidecars, sidecar)
		logf("Moved sidecar '%s' into folder '%s'\n", sidecar, folderPath+string(filepath.Separator))
	}
	sort.Strings(result.Sidecars)
	result.SidecarReason = strings.Join(reasons, "; ")
}

// localDateForFile is sortlocal's date logic: the picked item's
// CreationTime (UTC) converted to the timezone of the file's GPS
// position; without GPS, the file's EXIF DateTime; without either,
// the UTC date. ok is false only when there is no usable date at
// all (no CreationTime and no EXIF date).
func localDateForFile(filePath, filename, creationTime string, logf func(format string, args ...any)) (string, bool) {
	utcDate := ""
	if len(creationTime) >= 10 {
		utcDate = creationTime[:10]
	}

	md := extractMetadata(filePath, filename)

	if md.HasGPS && creationTime != "" {
		timezoneName := latlong.LookupZoneName(md.Lat, md.Long)
		location, err := time.LoadLocation(timezoneName)
		if err != nil {
			logf("Warning: could not load timezone '%s' for '%s': %s\n", timezoneName, filename, err)
			return utcDate, utcDate != ""
		}
		t, err := time.Parse(time.RFC3339, creationTime)
		if err != nil {
			logf("Warning: could not parse creation time for '%s': %s\n", filename, err)
			return utcDate, utcDate != ""
		}
		localDate := t.In(location).Format("2006-01-02")
		logf("Resolved '%s' to timezone '%s', local date: %s\n", filename, timezoneName, localDate)
		return localDate, true
	}

	if md.HasDateTime {
		logf("Warning: no GPS data for '%s', using EXIF DateTime\n", filename)
		return md.DateTime.Format("2006-01-02"), true
	}

	if utcDate == "" {
		return "", false
	}
	logf("Warning: no GPS or EXIF DateTime for '%s', using UTC date (may be incorrect)\n", filename)
	return utcDate, true
}
