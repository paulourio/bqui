//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// viewResultsScript has a statement without rows (a plain CREATE TABLE),
// a CTAS (its summary, rows on demand) and a query.
const viewResultsScript = "CREATE TEMP TABLE plain_v (x INT64);\n" +
	"CREATE TEMP TABLE ctas_v AS SELECT order_id FROM orders LIMIT 3;\n" +
	"SELECT order_id FROM orders LIMIT 2;\n"

// View Results on a statement without rows puts the focus on its
// statement summary, and so it does on a CTAS whose rows are not loaded;
// once Load Rows showed them, in the grid of its created rows.
func TestViewResultsFocus(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	var script *app.Run

	onMain(t, func() {
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.RunSQL(viewResultsScript)
		script = s.Results.Current()
	})

	waitMain(t, "the end pick", func() bool { return s.HeldRun() == script && s.JobList().Picked() == 2 })

	view := func(stmt int, what, want string, shown func() bool) {
		onMain(t, func() { s.JobList().Outline().Select(s.JobList().Item(-1)) })
		waitMain(t, "the listing", func() bool { return s.Listing().Shown() })
		onMain(t, func() { s.viewStatementResults(stmt) })
		waitMain(t, what, shown)

		onMain(t, func() {
			fr := objc.Msg(s.Window, "firstResponder")
			cls := ""
			if fr != objc.Nil {
				cls = objc.GoString(objc.Msg(objc.Msg(fr, "className"), "description"))
			}

			if got := s.Results.Focused(s.Window); got != want {
				t.Errorf("%s: focus %q (first responder %s), want %q", what, got, cls, want)
			}
		})
	}

	view(0, "statement 1's summary", "summary", func() bool { return s.Results.Summary().Visible })
	view(1, "statement 2's summary", "summary", func() bool {
		return s.JobList().Picked() == 1 && s.Results.Summary().Load
	})
	onMain(t, func() { s.Results.ClickSummary(summaryLoadTitle) })
	waitMain(t, "statement 2's created rows", func() bool { n, _ := s.Results.LoadedRows(); return n == 3 })
	view(1, "statement 2's created rows", "grid", func() bool {
		n, _ := s.Results.LoadedRows()

		return s.JobList().Picked() == 1 && n == 3 && s.Results.SummaryLine().Visible
	})
}
