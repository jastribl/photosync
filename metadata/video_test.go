package metadata

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// makeTestMOV generates a small H.264 .mov with creation_time and
// location metadata, the way an iPhone clip carries them. It skips
// the test when ffmpeg is not installed.
func makeTestMOV(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	path := filepath.Join(t.TempDir(), "clip.mov")
	cmd := exec.Command("ffmpeg", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=320x240:rate=10",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-metadata", "creation_time=2026-11-27T19:30:00Z",
		"-metadata", "location=+41.0082+028.9784/",
		"-y", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	return path
}

func TestExtractVideoMetadata(t *testing.T) {
	path := makeTestMOV(t)
	md := Extract(path, "clip.mov")
	if !md.IsVideo {
		t.Errorf("IsVideo = false, want true")
	}
	if md.VideoCodec != "h264" {
		t.Errorf("VideoCodec = %q, want h264", md.VideoCodec)
	}
	if md.Duration < 1500*time.Millisecond || md.Duration > 2500*time.Millisecond {
		t.Errorf("Duration = %v, want ~2s", md.Duration)
	}
	if !md.HasDateTime {
		t.Fatalf("HasDateTime = false, want the clip's creation time")
	}
	want := time.Date(2026, 11, 27, 19, 30, 0, 0, time.UTC)
	if !md.DateTime.Equal(want) {
		t.Errorf("DateTime = %v, want %v", md.DateTime, want)
	}
	if !md.HasGPS {
		t.Fatalf("HasGPS = false, want the clip's location")
	}
	if md.Lat != 41.0082 || md.Long != 28.9784 {
		t.Errorf("GPS = (%v, %v), want (41.0082, 28.9784)", md.Lat, md.Long)
	}
}

func TestExtractFakeMOVDegrades(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fake.mov")
	if err := os.WriteFile(path, []byte("not a video"), 0644); err != nil {
		t.Fatal(err)
	}
	md := Extract(path, "fake.mov")
	// Still a video by extension, but with no usable metadata: the
	// caller falls back to the file's modification time, as before.
	if !md.IsVideo {
		t.Errorf("IsVideo = false, want true for a .mov file")
	}
	if md.HasDateTime || md.HasGPS || md.VideoCodec != "" {
		t.Errorf("fake mov metadata = %+v, want no date, GPS, or codec", md)
	}
}

func TestParseISO6709(t *testing.T) {
	cases := []struct {
		in       string
		lat, lng float64
		ok       bool
	}{
		{"+41.0082+028.9784/", 41.0082, 28.9784, true},
		{"+41.0082-122.4194+15.000/", 41.0082, -122.4194, true},
		{"-33.8688+151.2093/", -33.8688, 151.2093, true},
		{"", 0, 0, false},
		{"nowhere", 0, 0, false},
	}
	for _, c := range cases {
		lat, lng, ok := parseISO6709(c.in)
		if ok != c.ok || lat != c.lat || lng != c.lng {
			t.Errorf("parseISO6709(%q) = (%v, %v, %v), want (%v, %v, %v)", c.in, lat, lng, ok, c.lat, c.lng, c.ok)
		}
	}
}
