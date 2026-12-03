//go:build darwin

package ui

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestSaveAsReachesOtherWindows saves the query of one window under a new
// name in the library: another window on the same library lists the new
// file without a Refresh or an activation.
func TestSaveAsReachesOtherWindows(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	var w *Shell

	onMain(t, func() { w = s.NewWindow() })

	if w == nil {
		t.Fatal("no second window")
	}

	defer onMain(t, func() { objc.Msg(w.Window, "close") })

	onMain(t, func() { w.SelectSidebar(SidebarWorkbooks) })

	path := filepath.Join(lib.Root, "wb", "saved as.sql")

	onMain(t, func() {
		if !s.SaveQueryTo(path) {
			t.Error("Save As failed")
		}
	})
	onMain(t, func() {}) // the other window rebuilds on the next turn

	onMain(t, func() {
		if got := w.Workbooks.Queries("wb"); !slices.Contains(got, "saved as") {
			t.Errorf("the other window lists %q, want \"saved as\" among them", got)
		}
	})
}
