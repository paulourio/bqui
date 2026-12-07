//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

// TestStatementFollowsQuerySwitch: opening a query that never ran clears
// the graph, and the statement pane with it; going back to the query that
// ran shows its statement again (review P1-1).
func TestStatementFollowsQuerySwitch(t *testing.T) {
	s, a, b := newPanesShell(t, &app.FakeBackend{})

	openOnMain(t, s, a)

	var runA *app.Run

	onMain(t, func() {
		s.RunSQL("SELECT order_id FROM orders LIMIT 100")
		runA = s.Results.Current()
	})
	waitDone(t, runA)

	var sqlA string

	onMain(t, func() { sqlA = s.Statement.SQL() })

	if sqlA == "" {
		t.Fatal("A's run shows no statement")
	}

	openOnMain(t, s, b)
	onMain(t, func() {
		if s.Graph.Plan() != nil || s.Statement.SQL() != "" || s.Statement.Mapped() {
			t.Errorf("B (never run): graph plan %v, statement %d bytes, mapped %v; want all empty",
				s.Graph.Plan() != nil, len(s.Statement.SQL()), s.Statement.Mapped())
		}
	})

	openOnMain(t, s, a)
	onMain(t, func() {
		if s.Graph.Plan() == nil || s.Statement.SQL() != sqlA {
			t.Errorf("back on A: graph plan %v, statement %d bytes; want A's (%d bytes)",
				s.Graph.Plan() != nil, len(s.Statement.SQL()), len(sqlA))
		}
	})
}

// TestResultsWindowStatement: a Results window's Exec Graph tab shows the
// run's statement beside its graph, mapped (decision 6, review P1-2).
func TestResultsWindowStatement(t *testing.T) {
	s, _ := newCopyShell(t)

	runShown(t, s, "SELECT order_id FROM orders LIMIT 7")

	w := openCopy(t, s, TabGraph)

	onMain(t, func() { w.SelectTab(TabGraph) })

	if !pumpUntil(t, func() bool { return w.panes.Statement.Mapped() }) {
		t.Fatal("the Results window's statement was never mapped")
	}

	onMain(t, func() {
		if w.panes.Graph.Plan() == nil || w.panes.Statement.SQL() == "" {
			t.Errorf("results window: graph plan %v, statement %d bytes", w.panes.Graph.Plan() != nil, len(w.panes.Statement.SQL()))
		}
	})
}
