package guest

import "testing"

func TestProfileMatch(t *testing.T) {
	profile := Profile{
		Canonical: "@openbsd",
		Aliases:   []string{"openbsd", "OpenBSD:7.9"},
	}
	tests := []struct {
		image string
		want  bool
	}{
		{"@openbsd", true},
		{" @OPENBSD ", true},
		{"openbsd", true},
		{"openbsd:7.9", true},
		{"freebsd", false},
		{"", false},
	}
	for _, tc := range tests {
		if got := profile.Match(tc.image); got != tc.want {
			t.Fatalf("Profile.Match(%q) = %v, want %v", tc.image, got, tc.want)
		}
	}
}
