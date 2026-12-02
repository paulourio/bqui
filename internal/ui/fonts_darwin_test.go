//go:build darwin

package ui

import (
	"strings"
	"testing"
)

// resolveFonts keeps a usable results family, keeps one whose digits vary
// with a warning, and drops a missing one with a warning; a missing editor
// family gets a warning only. Menlo, Bradley Hand and Skia are on every
// stock Mac (macOS 26 and 27).
func TestResolveFonts(t *testing.T) {
	onMain(t, func() {
		for _, c := range []struct {
			editor, results string
			want            string
			warn            []string // substrings, one per warning
		}{
			{"", "", "", nil},
			{"Menlo", "Menlo", "Menlo", nil},
			{"", "Skia", "Skia", nil}, // fixed digits through tnum
			{"", "Bradley Hand", "Bradley Hand", []string{"digits of varying widths"}},
			{"", "No Such Family 4f1c", "", []string{"results use the system font"}},
			{"No Such Family 4f1c", "", "", []string{"editor uses Fira Code"}},
		} {
			f := resolveFonts(c.editor, c.results)
			if f.results != c.want || len(f.warnings) != len(c.warn) {
				t.Errorf("resolveFonts(%q, %q) = %q, %q; want %q and %d warnings",
					c.editor, c.results, f.results, f.warnings, c.want, len(c.warn))

				continue
			}

			for i, w := range c.warn {
				if !strings.Contains(f.warnings[i], w) {
					t.Errorf("warning %q lacks %q", f.warnings[i], w)
				}
			}
		}
	})
}
