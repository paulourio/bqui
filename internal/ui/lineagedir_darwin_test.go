//go:build darwin

package ui

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/dag"
)

// A window opened after the user chose Top to Bottom lays lineage out
// top to bottom too.
func TestLineageDirNewWindow(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")

	onMain(t, func() { s.setLineageDir(dag.TopToBottom) })

	var w *Shell

	onMain(t, func() { w = s.NewWindow() })

	if w == nil || !w.Editor.WaitReady(20*time.Second) {
		t.Fatal("no second window")
	}

	onMain(t, func() {
		if w.LineageDir() != dag.TopToBottom {
			t.Errorf("the new window lays lineage out %v", w.LineageDir())
		}

		w.Close()
	})
}
