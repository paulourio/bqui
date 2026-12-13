//go:build unix

package main

import (
	"path/filepath"
	"testing"

	"github.com/paulourio/bqui/internal/store"
)

// A launch's library spec: a path is kept as typed (a folder name's
// trailing space stays) with "~" and "~/x" read as the home folder; a
// library name is trimmed, so --library "Q4 Revenue " opens the library
// "Q4 Revenue". The forward's rules (resolveForwardTarget,
// instance.OpenCommand) hold too: a line break or tab in a path is kept,
// only a NUL is refused, and a name that becomes a path once trimmed is
// refused. Controls: "~name" stays a path as typed, a blank spec is the
// default library.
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
		{spec: "./Q4 Revenue ", want: "./Q4 Revenue "},
		{spec: "Q4 Revenue ", want: "Q4 Revenue"},
		{spec: " default ", want: "default"},
		{spec: "~alice/queries", want: "~alice/queries"},
		{spec: "  ", want: ""},
		{spec: "", want: ""},
		{spec: "/tmp/a\nb", want: "/tmp/a\nb"},
		{spec: "/tmp/a\tb", want: "/tmp/a\tb"},
		{spec: " ~", fails: true},
		{spec: " . ", fails: true},
		{spec: "lib\x00", fails: true},
	} {
		got, err := launchLibrarySpec(tc.spec)
		if (err != nil) != tc.fails || got != tc.want {
			t.Errorf("launchLibrarySpec(%q) = %q, %v; want %q, error %v", tc.spec, got, err, tc.want, tc.fails)
		}

		if !tc.fails && got != "" && !isLibraryPathSpec(got) {
			if err := store.ValidName(got); err != nil {
				t.Errorf("launchLibrarySpec(%q) = %q, a library name store refuses: %v", tc.spec, got, err)
			}
		}
	}
}
