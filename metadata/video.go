package metadata

import (
	"encoding/json"
	"errors"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// IsVideoFile reports whether name looks like a video file whose own
// metadata ffprobe can read: iPhone .mov files, plus .mp4.
func IsVideoFile(name string) bool {
	ext := strings.ToLower(fileExt(name))
	return ext == ".mov" || ext == ".mp4"
}

func fileExt(name string) string {
	if i := strings.LastIndex(name, "."); i >= 0 {
		return name[i:]
	}
	return ""
}

// extractVideoMetadata reads a video's own creation metadata with
// ffprobe: creation time, GPS location (ISO 6709, as iPhones write
// it), duration, and the video codec. ffprobe ships with ffmpeg; when
// it is absent, or the file is not a real video, this returns an
// empty Metadata and the caller falls back to the file's modification
// time, as before. It never logs: a folder full of videos must not
// spam the log when ffmpeg is missing.
func extractVideoMetadata(filePath string) Metadata {
	var empty Metadata
	if _, err := exec.LookPath("ffprobe"); err != nil {
		return empty
	}
	out, err := exec.Command("ffprobe",
		"-v", "quiet",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		filePath,
	).Output()
	if err != nil {
		return empty
	}
	var probe struct {
		Streams []struct {
			CodecType string            `json:"codec_type"`
			CodecName string            `json:"codec_name"`
			Tags      map[string]string `json:"tags"`
		} `json:"streams"`
		Format struct {
			Duration string            `json:"duration"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &probe); err != nil {
		return empty
	}
	md := Metadata{IsVideo: true}
	if d, err := strconv.ParseFloat(probe.Format.Duration, 64); err == nil && d > 0 {
		md.Duration = time.Duration(d * float64(time.Second))
	}
	for _, s := range probe.Streams {
		if s.CodecType == "video" {
			md.VideoCodec = s.CodecName
			break
		}
	}
	created := probe.Format.Tags["creation_time"]
	if created == "" {
		for _, s := range probe.Streams {
			if created = s.Tags["creation_time"]; created != "" {
				break
			}
		}
	}
	if dt, err := parseVideoTime(created); err == nil {
		md.DateTime, md.HasDateTime = dt, true
	}
	loc := probe.Format.Tags["location"]
	if loc == "" {
		loc = probe.Format.Tags["com.apple.quicktime.location.ISO6709"]
	}
	if lat, lng, ok := parseISO6709(loc); ok {
		md.Lat, md.Long, md.HasGPS = lat, lng, true
	}
	return md
}

// parseVideoTime parses the creation_time ffprobe reports, which is
// RFC 3339 with fractional seconds ("2026-11-27T19:30:00.000000Z").
func parseVideoTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, errors.New("empty time")
	}
	if dt, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return dt, nil
	}
	return time.Parse(time.RFC3339, s)
}

// iso6709Re matches an ISO 6709 location string as iPhones write it:
// "+41.0082+028.9784/" or "+41.0082-122.4194+15.000/". The trailing
// altitude and slash are ignored.
var iso6709Re = regexp.MustCompile(`^([+-]\d+(?:\.\d+)?)([+-]\d+(?:\.\d+)?)`)

func parseISO6709(s string) (lat, lng float64, ok bool) {
	m := iso6709Re.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, 0, false
	}
	lat, err1 := strconv.ParseFloat(m[1], 64)
	lng, err2 := strconv.ParseFloat(m[2], 64)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return lat, lng, true
}
