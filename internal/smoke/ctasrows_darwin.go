//go:build darwin

package smoke

import (
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/ui"
)

// Queries of the ctas-rows flow: a standalone CTAS run from the editor, a
// script whose first statement is a CTAS, and one that drops its created
// table before it ends.
const (
	ctasEditorSQL  = "CREATE TEMP TABLE smoke_ctas AS SELECT order_id, total FROM orders LIMIT 7"
	ctasScriptSQL  = "CREATE TEMP TABLE smoke_ct AS SELECT order_id, total FROM orders LIMIT 4;\nSELECT 2 AS y LIMIT 2;\n"
	ctasDroppedSQL = "CREATE TEMP TABLE smoke_gone AS SELECT order_id FROM orders LIMIT 3;\nDROP TABLE smoke_gone;\nSELECT 3 AS z LIMIT 2;\n"
)

// ctasRowsResult captures a CTAS's created rows in Results.
type ctasRowsResult struct {
	precond

	Err string
	// Before* is what Results showed before Load Rows was clicked, and
	// how many times the created tables were read by then.
	EditorBefore, ScriptBefore ui.SummaryProbe
	EditorReads, ScriptReads   int
	Repicked                   int64 // the script CTAS's rows when picked again
	EditorRows                 int64
	EditorLine                 ui.SummaryProbe
	EditorBig                  bool // the centred summary shows (it should not)
	SortStatus, SortText       string
	SortUnedited, Sorted       bool
	ScriptRows                 int64
	ScriptLine                 ui.SummaryProbe
	DroppedSummary             ui.SummaryProbe
	DroppedGrid                bool
	DroppedRows                int64
	ScriptPicked, Dropped      int
}

// ctasRowsFlow: a CTAS shows its summary and Load Rows, reading
// nothing; Load Rows shows its created table's rows under a one-line
// summary, standalone and picked in a script (picked again, they show
// at once); a sort of them sorts the grid but leaves the query (a created
// table keeps no order); a created table dropped later in the script
// leaves the summary with the reason.
func ctasRowsFlow(s *ui.Shell) ctasRowsResult {
	var r ctasRowsResult

	orig, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open query"

		return r
	}

	q, err := s.Workspace.Library().CreateQuery(orig.Workbook, ctasEditorSQL)
	if err != nil {
		r.Err = err.Error()

		return r
	}

	defer onMain(func() { s.OpenLibraryQuery(orig.Path) })
	onMain(func() {
		s.OpenLibraryQuery(q.Path)
		s.SelectTab(ui.TabResults)
		s.SetSortEditsMode(app.SortEditsAlways)
	})

	reads := ctasReads()

	if runEditorWhole(s, ctasEditorSQL) == nil {
		r.Err = "the CTAS did not run"

		return r
	}

	r.wait("ctasRowsFlow: the summary offers Load Rows", func() bool { return s.Results.Summary().Load })
	time.Sleep(settleDelay) // a read would have started by now
	onMain(func() {
		r.EditorBefore, r.EditorReads = s.Results.Summary(), ctasReads()-reads
		s.Results.ClickSummary("Load Rows")
	})
	r.wait("ctasRowsFlow: n, _ := s.Results.LoadedRows(); return n == 7 && s.Results.SummaryLine().Visible", func() bool { n, _ := s.Results.LoadedRows(); return n == 7 && s.Results.SummaryLine().Visible })
	onMain(func() {
		r.EditorRows, _ = s.Results.LoadedRows()
		r.EditorLine, r.EditorBig = s.Results.SummaryLine(), s.Results.Summary().Visible
	})

	ctasSortRefusal(s, &r)
	ctasInScripts(s, &r)

	return r
}

// ctasSortRefusal sorts the CTAS's rows: the grid sorts, the query stays.
func ctasSortRefusal(s *ui.Shell, r *ctasRowsResult) {
	var before string

	id := -1

	onMain(func() {
		before = s.Workspace.Tab().SQL
		id = s.Results.ColumnIndex("total")
		s.Results.RunHeaderMenuItem(id, "Sort Descending")
	})
	r.Sorted = shownSort(s.Results, results.SortBy(id, true))
	r.wait("ctasSortRefusal: strings.HasPrefix(s.Message().Text, \"Query not changed\")", func() bool { return strings.HasPrefix(s.Message().Text, "Query not changed") })
	time.Sleep(settleDelay)
	onMain(func() {
		r.SortStatus, r.SortText = s.Message().Text, s.Workspace.Tab().SQL
		r.SortUnedited = r.SortText == before
	})
}

// ctasInScripts picks the CTAS of a script (its rows), then the CTAS of a
// script that dropped the table (the summary with the reason).
func ctasInScripts(s *ui.Shell, r *ctasRowsResult) {
	runQuery(s, ctasScriptSQL)
	r.wait("ctasInScripts: s.JobList().Picked() == 1", func() bool { return s.JobList().Picked() == 1 })

	reads := ctasReads()

	pickNode(s, 0)
	r.wait("ctasInScripts: statement 1 offers Load Rows", func() bool { return s.JobList().Picked() == 0 && s.Results.Summary().Load })
	time.Sleep(settleDelay)
	onMain(func() {
		r.ScriptBefore, r.ScriptReads = s.Results.Summary(), ctasReads()-reads
		s.Results.ClickSummary("Load Rows")
	})
	r.wait("ctasInScripts: n, _ := s.Results.LoadedRows(); return s.JobList().Picked() == 0 && n == 4", func() bool { n, _ := s.Results.LoadedRows(); return s.JobList().Picked() == 0 && n == 4 })
	onMain(func() {
		r.ScriptPicked = s.JobList().Picked()
		r.ScriptRows, _ = s.Results.LoadedRows()
		r.ScriptLine = s.Results.SummaryLine()
	})

	// Picked again, the statement shows its rows without another click.
	pickNode(s, 1)
	r.wait("ctasInScripts: s.JobList().Picked() == 1", func() bool { return s.JobList().Picked() == 1 })
	pickNode(s, 0)
	r.wait("ctasInScripts: statement 1 picked again shows 4 rows", func() bool { n, _ := s.Results.LoadedRows(); return s.JobList().Picked() == 0 && n == 4 })
	onMain(func() { r.Repicked, _ = s.Results.LoadedRows() })

	runQuery(s, ctasDroppedSQL)
	r.wait("ctasInScripts: s.JobList().Picked() == 2", func() bool { return s.JobList().Picked() == 2 })
	pickNode(s, 0)
	r.wait("ctasInScripts: the dropped CTAS offers Load Rows", func() bool { return s.JobList().Picked() == 0 && s.Results.Summary().Load })
	onMain(func() { s.Results.ClickSummary("Load Rows") })
	r.wait("ctasInScripts: s.JobList().Picked() == 0 && s.Results.Summary().Note != \"\"", func() bool { return s.JobList().Picked() == 0 && s.Results.Summary().Note != "" })
	onMain(func() {
		r.Dropped = s.JobList().Picked()
		r.DroppedSummary = s.Results.Summary()
		r.DroppedRows, _ = s.Results.LoadedRows()
		r.DroppedGrid = s.Results.SummaryLine().Visible
	})
}

// ctasReads counts the reads of tables fake CTAS statements created (-1
// without the fake backend).
func ctasReads() int {
	if Fake == nil {
		return -1
	}

	return Fake.CTASReads()
}

func ctasRowsChecks(rep *Report, r ctasRowsResult) {
	r.checkPreconditions(rep, "ctas-rows")

	rep.check("ctas-rows-on-demand", r.EditorBefore.Visible && r.EditorBefore.Load && r.EditorReads == 0 &&
		r.ScriptBefore.Visible && r.ScriptBefore.Load && r.ScriptReads == 0 && Fake != nil,
		"before Load Rows: standalone %+v, %d reads; script statement %+v, %d reads", r.EditorBefore, r.EditorReads, r.ScriptBefore, r.ScriptReads)
	rep.check("ctas-rows-repick", r.Repicked == 4, "the script CTAS picked again shows %d rows (want 4)", r.Repicked)

	rep.check("ctas-rows-standalone", r.Err == "" && r.EditorRows == 7 && r.EditorLine.Visible && !r.EditorBig &&
		r.EditorLine.Line == "Created temporary table" && r.EditorLine.Object == "smoke_ctas",
		"7 rows %d, summary line %+v, centred summary %v %s", r.EditorRows, r.EditorLine, r.EditorBig, r.Err)
	rep.check("ctas-rows-sort", r.Sorted && r.SortUnedited && r.SortStatus == "Query not changed: "+app.ReasonCreatedTable,
		"grid sorted %v, status %q, query unchanged %v (%q)", r.Sorted, r.SortStatus, r.SortUnedited, r.SortText)
	rep.check("ctas-rows-script", r.ScriptPicked == 0 && r.ScriptRows == 4 && r.ScriptLine.Visible,
		"statement 1 picked %d: %d rows, summary line %+v", r.ScriptPicked, r.ScriptRows, r.ScriptLine)
	rep.check("ctas-rows-dropped", r.Dropped == 0 && r.DroppedSummary.Visible && strings.Contains(r.DroppedSummary.Note, "gone") &&
		r.DroppedRows == 0 && !r.DroppedGrid,
		"a dropped created table: summary %+v, rows %d, summary line %v", r.DroppedSummary, r.DroppedRows, r.DroppedGrid)
}
