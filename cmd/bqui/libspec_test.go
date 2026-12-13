package main

import (
	"path/filepath"
	"testing"
)

// A launch reads its library spec as a forwarded path does: "~" alone and
// "~/x" are the home folder, a trailing space belongs to the folder name,
// and a control character is refused. Controls: "~name", a plain library
// name and a blank spec stay as they are.
func TestLaunchLibrarySpec(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	for _, tc := range []struct {
		spec, want string
		fails      bool
	}{
		{spec: "~", want: home},
		{spec: "~/Q4 Revenue ", want: filepath.Join(home, "Q4 Revenue ")},
		{spec: "/tmp/Q4 Revenue ", want: "/tmp/Q4 Revenue "},
		{spec: "Q4 Revenue ", want: "Q4 Revenue "},
		{spec: "~alice/queries", want: "~alice/queries"},
		{spec: "default", want: "default"},
		{spec: "  ", want: ""},
		{spec: "", want: ""},
		{spec: "/tmp/a\nb", fails: true},
		{spec: "lib\x00", fails: true},
	} {
		got, err := launchLibrarySpec(tc.spec)
		if (err != nil) != tc.fails || got != tc.want {
			t.Errorf("launchLibrarySpec(%q) = %q, %v; want %q, error %v", tc.spec, got, err, tc.want, tc.fails)
		}
	}
}
