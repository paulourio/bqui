//go:build darwin

package ui

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestWorkbooksFilterReadsNothing types in the Workbooks tree's Filter:
// each keystroke narrows the last library read without reading the disk,
// and coming back to the front reads the library again.
func TestWorkbooksFilterReadsNothing(t *testing.T) {
	s, lib, qs := newLibraryShell(t, "SELECT 1", "SELECT 2")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	p := s.Workbooks

	var reads int

	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)
		reads = p.libraryReads

		for _, q := range []string{"u", "un", "untitled-2", "untitled-", ""} {
			p.SetFilter(q)
		}

		p.SetFilter(qs[1].Name)
	})

	onMain(t, func() {
		if got := p.libraryReads - reads; got != 0 {
			t.Errorf("typing in the Filter read the library %d times, want 0", got)
		}

		if got := p.Queries("wb"); !slices.Equal(got, []string{qs[1].Name}) {
			t.Errorf("filtered wb = %q, want [%s]", got, qs[1].Name)
		}
	})

	// A query written by another program shows after the next activation.
	if err := os.WriteFile(filepath.Join(lib.Root, "wb", "outside.sql"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	onMain(t, func() { p.SetFilter("") })
	onMain(t, func() {
		if slices.Contains(p.Queries("wb"), "outside") {
			t.Error("clearing the Filter read the library")
		}

		s.DidBecomeActive()
	})
	onMain(t, func() {}) // the rebuild runs on the next turn

	onMain(t, func() {
		if !slices.Contains(p.Queries("wb"), "outside") {
			t.Errorf("after activation wb = %q, want outside listed", p.Queries("wb"))
		}
	})
}
