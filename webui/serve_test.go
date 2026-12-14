package webui

import "testing"

// The menu bar launcher opens the page itself after its health
// check, so a server it spawned (--no-open) must not open it too
// — that produced two tabs on Start. Terminal launches (no flag)
// keep the auto-open on macOS.
func TestShouldOpenBrowser(t *testing.T) {
	cases := []struct {
		goos   string
		noOpen bool
		want   bool
	}{
		{"darwin", false, true},
		{"darwin", true, false},
		{"linux", false, false},
		{"linux", true, false},
	}
	for _, c := range cases {
		if got := shouldOpenBrowser(c.goos, c.noOpen); got != c.want {
			t.Errorf("shouldOpenBrowser(%q, %v) = %v, want %v", c.goos, c.noOpen, got, c.want)
		}
	}
}
