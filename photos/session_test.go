package photos

import "testing"

func TestAutocloseURI(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"https://photos.google.com/picker/abc", "https://photos.google.com/picker/abc/autoclose"},
		{"https://photos.google.com/picker/abc/", "https://photos.google.com/picker/abc/autoclose"},
		{"https://photos.google.com/picker/abc/autoclose", "https://photos.google.com/picker/abc/autoclose"},
	} {
		if got := AutocloseURI(tc.in); got != tc.want {
			t.Errorf("AutocloseURI(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
