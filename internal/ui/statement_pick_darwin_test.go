//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

// Picking a script's statement shows that statement's SQL beside the
// graph, in the main window and in a Results window: the pick sets the
// plan through showJob, which keeps Exec Details, Exec Graph and the
// statement pane on the same job.
func TestStatementPaneFollowsPick(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	var script *app.Run

	onMain(t, func() {
		s.RunSQL(pickTestScript)
		script = s.Results.Current()
	})

	waitMain(t, "the end pick", func() bool { return s.JobList().Picked() == 3 && s.HeldRun() == script })
	waitMain(t, "statement 4's SQL", func() bool { return strings.Contains(s.Statement.SQL(), "LIMIT 7") })

	onMain(t, func() { s.JobList().Outline().Select(s.JobList().Item(1)) })

	waitMain(t, "statement 2's plan", func() bool {
		r := s.Results.Current()

		return r != script && r.Snapshot().State == app.RunDone && s.Plan.Rows() == 3
	})

	onMain(t, func() {
		sql := s.Statement.SQL()
		if !strings.Contains(sql, "SELECT 2 AS x") || strings.Contains(sql, "LIMIT 7") || strings.Contains(sql, "SELECT 1 AS x") {
			t.Errorf("statement 2 picked, the statement pane shows %q", sql)
		}
	})

	var w *ResultsWindow

	onMain(t, func() {
		w = s.openResultsWindowFor(script, TabResults)
		if w == nil {
			t.Fatal("no window for the script")
		}
	})

	waitMain(t, "the window's tree", func() bool { return len(w.JobList().Rows()) == 5 && w.pick.finalLoaded })

	onMain(t, func() {
		w.SelectTab(TabGraph)
		w.JobList().Outline().Select(w.JobList().Item(2))
	})

	waitMain(t, "statement 3 in the window", func() bool {
		r := w.Shown()

		return r != nil && r != script && r.Snapshot().State == app.RunDone && w.PlanRows() == 4
	})

	onMain(t, func() {
		sql := w.panes.Statement.SQL()
		if !strings.Contains(sql, "SELECT 3 AS x") || strings.Contains(sql, "SELECT 2 AS x") {
			t.Errorf("statement 3 picked in the window, its statement pane shows %q", sql)
		}

		if sql := s.Statement.SQL(); !strings.Contains(sql, "SELECT 2 AS x") {
			t.Errorf("the window's pick changed the main window's statement pane to %q", sql)
		}

		w.Close()
	})
}
