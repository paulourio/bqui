//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

// A results window of a CTAS offers Load Rows as the main window does:
// before it the summary shows and JSON says the rows are not loaded;
// after it the window shows the created rows, and closing the window
// leaves no owner from it on either run.
func TestResultsWindowLoadRows(t *testing.T) {
	s, _ := newCopyShell(t)

	ctas := runShown(t, s, "CREATE OR REPLACE TABLE `bqui-demo.analytics.window_2026` AS SELECT order_id FROM orders LIMIT 6")

	var w *ResultsWindow

	onMain(t, func() { w = s.openResultsWindowFor(ctas, TabResults) })

	if w == nil {
		t.Fatal("no window for the CTAS")
	}

	onMain(t, func() {
		if sum := w.Summary(); !sum.Visible || !sum.Load {
			t.Errorf("before Load Rows: summary %+v", sum)
		}

		w.SelectTab(TabJSON) // tabs other than the selected one hydrate when selected

		if note := w.panes.JSON.Note(); note != jsonNotLoaded {
			t.Errorf("JSON note before Load Rows = %q", note)
		}

		w.SelectTab(TabResults)

		if !w.panes.Results.ClickSummary(summaryLoadTitle) {
			t.Fatal("Load Rows not clickable in the window")
		}
	})

	waitMain(t, "the created rows in the window", func() bool {
		n, _ := w.panes.Results.LoadedRows()

		return n == 6 && w.SummaryLine().Visible
	})

	var loaded *app.Run

	onMain(t, func() {
		loaded = w.Shown()

		if loaded == ctas || w.run != loaded {
			t.Errorf("the window shows the CTAS run %v; its run is the loaded one %v", loaded == ctas, w.run == loaded)
		}

		if n, _ := s.Results.LoadedRows(); n != 0 || !s.Results.Summary().Load {
			t.Errorf("the main window changed: %d rows, summary %+v", n, s.Results.Summary())
		}

		w.Close()
	})

	waitMain(t, "the window's shares released", func() bool { return loaded.Owners() == 0 && ctas.Owners() == 1 })
}
