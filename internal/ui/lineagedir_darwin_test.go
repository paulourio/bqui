//go:build darwin

package ui

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/dag"
)

// A window opened after the user chose Left to Right (the default is
// top to bottom) lays lineage out left to right too.
func TestLineageDirNewWindow(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")

	onMain(t, func() { s.setLineageDir(dag.LeftToRight) })

	var w *Shell

	onMain(t, func() { w = s.NewWindow() })

	if w == nil || !w.Editor.WaitReady(20*time.Second) {
		t.Fatal("no second window")
	}

	onMain(t, func() {
		if w.LineageDir() != dag.LeftToRight {
			t.Errorf("the new window lays lineage out %v", w.LineageDir())
		}

		w.Close()
	})
}
