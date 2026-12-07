//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

// A results window's job actions still answer once the editor window that
// opened it has closed: Copy as JSON reports in the window, Go to
// Statement says why it cannot, and Open in New Window lets its run go
// when no window is left to show it.
func TestResultsWindowOutlivesOpener(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	var script *app.Run

	onMain(t, func() {
		s.RunSQL(pickTestScript)
		script = s.Results.Current()
	})

	waitMain(t, "the end pick", func() bool { return s.HeldRun() == script && s.JobList().Picked() == 3 })

	var w *ResultsWindow

	onMain(t, func() {
		if w = s.openResultsWindowFor(script, TabResults); w == nil {
			t.Fatal("no window for the script")
		}
	})

	waitMain(t, "the window's tree", func() bool { return len(w.JobList().Rows()) == 5 })

	var (
		ref = w.pick.script.Statements[2].Ref
		st  = w.pick.script.Statements[2]
		run *app.Run
	)

	onMain(t, func() {
		s.Close()
		w.copyJSON(ref)
		w.goToStatement(st, "SELECT 1", 0)

		if got := w.Notice(); got != noEditorForStatement {
			t.Errorf("Go to Statement after the opener closed: %q", got)
		}
	})

	waitMain(t, "Copy as JSON's notice", func() bool { return strings.HasPrefix(w.Notice(), "Copied "+ref.JobID) })

	// No editor window is left to show it: the run is let go.
	onMain(t, func() { run = w.app.openJobWindow(w.shell.Runner, ref, w.shell) })
	waitMain(t, "the statement's run let go", func() bool { return run.Owners() == 0 })

	onMain(t, func() { w.Close() })
}
