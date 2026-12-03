//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/results"
)

// TestResultsWindowSorts: a server sort in the main window shows its job's
// grid there but leaves the run a copy shares, which keeps its rows in the
// server's order; the copy sorts locally on its own, with no server tier
// and no query edit, and its sort leaves the main window's order alone.
func TestResultsWindowSorts(t *testing.T) {
	s, _, _ := newSortShell(t)
	p := s.Results

	t.Cleanup(func() { onMain(t, func() { s.closeResultsWindows() }) })

	var (
		base *app.Run
		w    *ResultsWindow
		id   int
	)

	onMain(t, func() {
		base, id = p.Current(), p.ColumnIndex("order_id")
		w = s.OpenResultsWindow(TabResults)
	})

	if w == nil {
		t.Fatal("no copy of the query's run")
	}

	cp := w.Results()

	if !waitSorted(t, func() bool { return cp.grid != nil && cp.lines > 0 }) {
		t.Fatal("the copy never showed rows")
	}

	onMain(t, func() {
		// A copy has no server tier and edits no query.
		if cp.Server != nil || cp.OnSortEdit != nil || cp.OnServerOrder != nil {
			t.Errorf("the copy sorts through the editor window: server %v, edit %v, server order %v",
				cp.Server != nil, cp.OnSortEdit != nil, cp.OnServerOrder != nil)
		}

		cp.sortLimits = testLocal

		// The copy over the local limit: no server tier (control: the
		// main pane offers it for the same column).
		if tier := cp.tierFor(cp.cols[id]); tier.Kind != app.TierNone || tier.Reason != app.ReasonNoTable {
			t.Errorf("the copy's tier %+v, want none with %q", tier, app.ReasonNoTable)
		}

		if tier := p.tierFor(p.cols[id]); tier.Kind != app.TierServer && tier.Kind != app.TierProbe {
			t.Errorf("the main pane's tier %+v, want the server's (control)", tier)
		}

		p.requestSort(results.SortBy(id, true))
	})

	if !waitSorted(t, func() bool { k, w := p.SortState(); return k == results.SortBy(id, true) && !w && p.sort.base != nil }) {
		t.Fatalf("the server sort never showed: %s", sortDebug(t, p))
	}

	onMain(t, func() {
		if got := firstID(p, id); got != "60000" {
			t.Errorf("main first order_id %q, want 60000 (sorted)", got)
		}

		if w.Run() != base || cp.Current() != base || base.Owners() != 2 {
			t.Errorf("the copy lost its run (shows base %v, owners %d)", cp.Current() == base, base.Owners())
		}

		if cp.grid != base.Snapshot().Grid {
			t.Error("the copy does not show its run's own grid")
		}

		if got := firstID(cp, id); got != "1" {
			t.Errorf("copy first order_id %q, want 1 (the server's order)", got)
		}

		if key, _ := cp.SortState(); key.On {
			t.Errorf("the copy shows a sort %+v", key)
		}

		cp.sortLimits = results.SortLimits{} // back to the default: sorts locally
		cp.requestSort(results.SortBy(id, true))
	})

	if !waitSorted(t, func() bool { k, w := cp.SortState(); return k == results.SortBy(id, true) && !w }) {
		t.Fatalf("the copy's local sort never showed: %s", sortDebug(t, cp))
	}

	onMain(t, func() {
		if cp.sort.job != nil {
			t.Error("the copy started a sort job")
		}

		if got := firstID(cp, id); got != "60000" {
			t.Errorf("copy first order_id %q after its ▼", got)
		}

		if key, _ := p.SortState(); key != results.SortBy(id, true) || firstID(p, id) != "60000" {
			t.Errorf("the copy's sort moved the main window's: %+v first %q", key, firstID(p, id))
		}

		if p.grid == base.Snapshot().Grid {
			t.Error("the main window no longer shows its sort job's grid")
		}

		// The main window moves on: its sort job and its run go, the
		// copy's run stays.
		s.RunSQL("SELECT order_id FROM orders LIMIT 7")
	})

	waitSorted(t, func() bool { return p.Current() != base })

	if n := base.Owners(); n != 1 {
		t.Errorf("owners of the copy's run after the main window moved on = %d, want 1", n)
	}

	if rel, err := base.Hold(); err != nil {
		t.Errorf("the copy's run after the main window moved on: %v", err)
	} else {
		rel()
	}

	onMain(t, func() {
		if got := firstID(cp, id); got != "60000" {
			t.Errorf("copy first order_id %q after the main window moved on", got)
		}
	})
}

// TestResultsWindowOpensServerSorted: a copy opened while the main window
// shows a server sort copies the query's run, in the server's order, not
// the sort job; the main window keeps its sort.
func TestResultsWindowOpensServerSorted(t *testing.T) {
	s, _, _ := newSortShell(t)
	p := s.Results

	t.Cleanup(func() { onMain(t, func() { s.closeResultsWindows() }) })

	var (
		base *app.Run
		id   int
	)

	onMain(t, func() {
		base, id = p.Current(), p.ColumnIndex("order_id")
		p.requestSort(results.SortBy(id, true))
	})

	if !waitSorted(t, func() bool { k, w := p.SortState(); return k == results.SortBy(id, true) && !w && p.sort.base != nil }) {
		t.Fatalf("the server sort never showed: %s", sortDebug(t, p))
	}

	var w *ResultsWindow

	onMain(t, func() { w = s.OpenResultsWindow(TabResults) })

	if w == nil {
		t.Fatal("no copy of the query's run")
	}

	cp := w.Results()

	if !waitSorted(t, func() bool { return cp.grid != nil && cp.lines > 0 }) {
		t.Fatal("the copy never showed rows")
	}

	onMain(t, func() {
		if w.Run() != base || cp.Current() != base {
			t.Errorf("the copy does not share the query's run (shares the sort job: %v)", w.Run() == p.sort.job)
		}

		if cp.grid != base.Snapshot().Grid {
			t.Error("the copy does not show the query's grid")
		}

		if got := firstID(cp, id); got != "1" {
			t.Errorf("copy first order_id %q, want 1 (the server's order)", got)
		}

		if cp.sort.key.On || cp.sort.want.On || cp.sort.job != nil {
			t.Errorf("the copy opened sorted: %+v, job %v", cp.sort.key, cp.sort.job != nil)
		}

		// Control: the main window keeps its server sort.
		if key, _ := p.SortState(); key != results.SortBy(id, true) {
			t.Errorf("the main window's sort %+v", key)
		}

		if got := firstID(p, id); got != "60000" {
			t.Errorf("main first order_id %q, want 60000", got)
		}
	})
}
