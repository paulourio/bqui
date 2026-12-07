//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

// A results window of a script has its own job tree: its pick does not
// move the main window's, the statement's updates reach it through its
// share, and closing it leaves no owner from it on either run.
func TestResultsWindowPick(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	var script *app.Run

	onMain(t, func() {
		s.RunSQL(pickTestScript)
		script = s.Results.Current()
	})

	waitMain(t, "the end pick", func() bool { return s.JobList().Picked() == 3 && s.HeldRun() == script })

	var w *ResultsWindow

	onMain(t, func() {
		w = s.openResultsWindowFor(script, TabResults)
		if w == nil {
			t.Fatal("no window for the script")
		}
	})

	// The window's own listing, final: no listing lands after the pick.
	waitMain(t, "the window's tree", func() bool { return len(w.JobList().Rows()) == 5 && w.pick.finalLoaded })

	var child *app.Run

	onMain(t, func() {
		if p := w.JobList().Picked(); p != -1 {
			t.Errorf("window starts on %d, want the script", p)
		}

		w.SelectTab(TabPlan)
		w.JobList().Outline().Select(w.JobList().Item(1))
	})

	waitMain(t, "statement 2 in the window", func() bool {
		child = w.Shown()

		return child != nil && child != script && child.Snapshot().State == app.RunDone && w.PlanRows() == 3
	})

	onMain(t, func() {
		if s.JobList().Picked() != 3 {
			t.Errorf("the main window's pick moved to %d", s.JobList().Picked())
		}

		w.Close()
	})

	waitMain(t, "the child let go", func() bool { return child.Owners() == 0 })

	onMain(t, func() {
		// The main window still holds the script; the window's share is gone.
		if n := script.Owners(); n != 1 {
			t.Errorf("script run has %d owners after the window closed, want 1", n)
		}
	})
}
