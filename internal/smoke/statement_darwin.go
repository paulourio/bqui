//go:build darwin

package smoke

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// Statements the statement-summary flow runs on the fake.
const (
	stmtTable = app.FakeProject + ".analytics.orders_2026"
	stmtCTAS  = "CREATE OR REPLACE TABLE `" + stmtTable + "` AS SELECT event_id FROM `" + app.FakeProject + ".analytics.events`"
	// stmtCTASRows is how many rows the fake's created table holds (its
	// SELECT has no LIMIT).
	stmtCTASRows = 12
	stmtInsert   = "INSERT INTO `" + stmtTable + "` SELECT event_id FROM `" + app.FakeProject + ".analytics.events`"
	stmtMerge    = "MERGE `" + stmtTable + "` t USING `" + app.FakeProject + ".analytics.events` s ON FALSE WHEN NOT MATCHED THEN INSERT ROW"
	stmtDrop     = "DROP TABLE `" + stmtTable + "`"
	// stmtSkip finds stmtTable in place: it creates nothing.
	stmtSkip   = "CREATE TABLE IF NOT EXISTS `" + stmtTable + "` AS SELECT event_id FROM `" + app.FakeProject + ".analytics.events`"
	stmtSelect = "SELECT event_id FROM `" + app.FakeProject + ".analytics.events` LIMIT 5"
	stmtFuture = "SELECT event_id FROM `" + app.FakeProject + ".analytics.events` LIMIT 3 -- fake-statement: FUTURE_KIND"
)

// stmtView is what the Results pane shows for one run.
type stmtView struct {
	Summary  ui.SummaryProbe
	Line     ui.SummaryProbe // the summary line above a CTAS's rows
	Status   string
	Rows     int64
	GridShow bool
	Export   bool // the Export as button shows
	Window   bool // the results menu offers Open in New Window
}

func (v stmtView) String() string {
	return fmt.Sprintf("summary %+v, line %+v, status %q, rows %d, grid %v, export %v, window %v",
		v.Summary, v.Line, v.Status, v.Rows, v.GridShow, v.Export, v.Window)
}

// statementResult captures the statement-summary flow.
type statementResult struct {
	Err string

	AbsentBefore bool // orders_2026 not in the loaded analytics listing
	// Before* is the CTAS before Load Rows: Results, the JSON and Chart
	// notes, and how many times created tables were read by then.
	Before                  stmtView
	BeforeJSON, BeforeChart string
	BeforeReads             int
	CTAS                    stmtView
	JSONNote                string
	JSONRows                int64 // the JSON tab's lines for the CTAS's rows
	ChartBuilt              bool  // the Chart tab charted the CTAS's rows
	JSONWindow              bool  // the JSON menus offer Open in New Window
	ChartMessage            string
	JobOp                   string
	JobTarget               string
	Parked                  stmtView
	ParkedSame              bool // the parked run came back
	Reopened                stmtView
	Revealed                bool // Show in Explorer selected orders_2026
	Previewed               bool // the inspector shows orders_2026's rows on its Preview tab
	Repreviewed             bool // after a CREATE OR REPLACE, Preview starts a new preview run
	PreviewRows             int64
	AfterPreview            stmtView
	Insert                  stmtView
	Merge                   stmtView
	MergeRows               string // Job info's Rows inserted for the MERGE
	Select                  stmtView
	Future                  stmtView
	Drop                    stmtView
	Skip                    stmtView
	Shot                    string
}

// stmtShow reads what Results shows (main thread).
func stmtShow(s *ui.Shell) stmtView {
	v := stmtView{Summary: s.Results.Summary(), Line: s.Results.SummaryLine(), Status: s.Results.StatusText()}
	v.Rows, _ = s.Results.LoadedRows()
	v.GridShow = !objc.Send[bool](s.Results.Table.Scroll, "isHidden")
	_, v.Export = s.Results.ExportButton()

	for _, it := range s.Results.MenuItems(0, "") {
		v.Window = v.Window || it.Title == "Open in New Window"
	}

	return v
}

// stmtRun runs sql in Results and reads what it shows; ok is false when
// no run started.
func stmtRun(s *ui.Shell, sql string) (stmtView, bool) {
	if waitRun(s, func() { s.RunSQL(sql) }) == nil {
		return stmtView{}, false
	}

	var v stmtView

	onMain(func() { v = stmtShow(s) })

	return v, true
}

// statementFlow runs DDL and DML on the fake and checks the summaries that
// replace the grid, their buttons, Job info, parking, reopening, and the
// SELECT and unknown-type controls. It ends on a 5,000-row SELECT.
func statementFlow(s *ui.Shell, dir string) statementResult {
	var (
		r      statementResult
		failed = func(format string, args ...any) statementResult {
			r.Err = fmt.Sprintf(format, args...)

			return r
		}
	)

	pathA, pathB, absent, err := stmtSetup(s)
	if err != "" {
		return failed("%s", err)
	}

	r.AbsentBefore = absent

	reads := ctasReads()
	ctas := waitRun(s, func() { s.RunSQL(stmtCTAS) })
	if ctas == nil {
		return failed("the CTAS did not start")
	}

	loaded := r.loadRows(s, reads)
	if loaded == nil {
		return failed("Load Rows did not show the created table's rows")
	}

	r.observeCTAS(s, dir)

	// Park the run on query B and come back.
	onMain(func() {
		s.OpenLibraryQuery(pathB)
		s.OpenLibraryQuery(pathA)
		r.ParkedSame = s.Results.Current() == loaded
		r.Parked = stmtShow(s)
	})

	job := ctas.Snapshot().Job
	if job == nil {
		return failed("the CTAS has no job")
	}

	reopened := waitRun(s, func() { s.ShowRun(s.Runner.OpenJob(*job)) })
	if reopened == nil {
		return failed("the CTAS job did not reopen")
	}

	onMain(func() {
		r.Reopened = stmtShow(s)
		s.Results.ClickSummary("Show in Explorer")
	})

	r.Revealed = waitMain(loadTimeout, func() bool {
		info, ok := s.Explorer.Model.Info(s.Explorer.Outline.Selected())
		return ok && info.Dataset == "analytics" && info.Name == "orders_2026"
	})

	r.statementPreview(s)

	var ok bool
	if r.Skip, ok = stmtRun(s, stmtSkip); !ok {
		return failed("the CREATE TABLE IF NOT EXISTS did not start")
	}

	if r.Insert, ok = stmtRun(s, stmtInsert); !ok {
		return failed("the INSERT did not start")
	}

	if r.Merge, ok = stmtRun(s, stmtMerge); !ok {
		return failed("the MERGE did not start")
	}

	waitMain(loadTimeout, func() bool { _, ok := s.Job.Value("Rows updated"); return ok })
	onMain(func() { r.MergeRows, _ = s.Job.Value("Rows inserted") })

	r.Select, _ = stmtRun(s, stmtSelect)
	r.Future, _ = stmtRun(s, stmtFuture)
	r.Drop, _ = stmtRun(s, stmtDrop)

	if waitRun(s, func() { s.RunSQL(replacedSQL) }) == nil {
		return failed("the closing SELECT did not start")
	}

	return r
}

// stmtSetup loads the analytics listing (so Show in Explorer has to
// reload it to find the new table), notes that orders_2026 is absent,
// and opens query A of a new workbook with a query B beside it.
func stmtSetup(s *ui.Shell) (pathA, pathB string, absent bool, err string) {
	onMain(func() { s.RevealObject(app.FakeProject + ".analytics.events") })

	if !waitMain(loadTimeout, func() bool {
		id, ok := s.Explorer.Model.Find(app.FakeProject, "analytics", "")
		return ok && s.Explorer.Model.Loaded(id)
	}) {
		return "", "", false, "the analytics dataset did not load"
	}

	onMain(func() {
		_, found := s.Explorer.Model.Find(app.FakeProject, "analytics", "orders_2026")
		absent = !found

		s.NewWorkbook()

		a, ok := s.Workspace.CurrentQuery()
		if !ok {
			return
		}

		s.NewQueryIn(a.Workbook)

		b, _ := s.Workspace.CurrentQuery()
		pathA, pathB = a.Path, b.Path
		s.OpenLibraryQuery(pathA)
	})

	if pathA == "" || pathB == "" || pathA == pathB {
		return "", "", false, fmt.Sprintf("could not make two queries (%q, %q)", pathA, pathB)
	}

	return pathA, pathB, absent, ""
}

// loadRows reads the finished CTAS before Load Rows (its summary, the
// JSON and Chart notes, no table read), clicks Load Rows and waits for
// the created table's rows; it returns the run that shows them (nil:
// they did not show).
func (r *statementResult) loadRows(s *ui.Shell, reads int) *app.Run {
	waitMain(loadTimeout, func() bool { return s.Results.Summary().Load })
	time.Sleep(settleDelay) // a read would have started by now

	onMain(func() {
		r.BeforeReads = ctasReads() - reads
		r.Before = stmtShow(s)
		r.BeforeJSON = s.JSON.Note()
		r.BeforeChart, _ = s.Chart.Message()
		s.Results.ClickSummary("Load Rows")
	})

	if !waitMain(loadTimeout, func() bool { n, _ := s.Results.LoadedRows(); return n == stmtCTASRows }) {
		return nil
	}

	var cur *app.Run

	onMain(func() { cur = s.Results.Current() })

	return cur
}

// observeCTAS reads the CTAS once its rows show: Results, the JSON and
// Chart tabs, a screenshot, and Job info once it loads.
func (r *statementResult) observeCTAS(s *ui.Shell, dir string) {
	onMain(func() {
		r.CTAS = stmtShow(s)
		r.JSONNote = s.JSON.Note()

		for _, row := range []int{0, -1} {
			for _, it := range s.JSON.MenuItems(row) {
				r.JSONWindow = r.JSONWindow || it.Title == "Open in New Window"
			}
		}

		r.ChartMessage, _ = s.Chart.Message()
	})

	// JSON and Chart show the created table's rows.
	waitMain(loadTimeout, func() bool { return s.JSON.Rows() == stmtCTASRows })
	onMain(func() {
		r.JSONRows = s.JSON.Rows()
		s.SelectTab(ui.TabChart)
	})
	r.ChartBuilt = waitMain(loadTimeout, func() bool { c, _ := s.Chart.Built(); return c != nil })
	onMain(func() { s.SelectTab(ui.TabResults) })

	// The WindowServer shows the last frame drawn: let the summary reach
	// the screen first.
	time.Sleep(settleDelay)
	onMain(func() {
		objc.Msg(s.Window, "displayIfNeeded")

		r.Shot = "statement-summary.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}
	})

	waitMain(loadTimeout, func() bool { _, ok := s.Job.Value("DDL target"); return ok })
	onMain(func() {
		r.JobOp, _ = s.Job.Value("DDL operation")
		r.JobTarget, _ = s.Job.Value("DDL target")
	})
}

// statementPreview runs the CTAS again and clicks Preview: the inspector
// shows the table's rows on its Preview tab, and the summary stays. Then
// it replaces the table and clicks Preview again: a new preview run
// starts, rather than the old one staying up.
func (r *statementResult) statementPreview(s *ui.Shell) {
	var first *app.Run

	for i := range 2 {
		if _, ok := stmtRun(s, stmtCTAS); !ok {
			return
		}

		onMain(func() { s.Results.ClickSummary("Preview") })

		shown := waitMain(loadTimeout, func() bool {
			cur, pane := s.Inspector.Current(), s.Inspector.PreviewPane()
			run := pane.Current()

			if cur.Name != "orders_2026" || s.Inspector.Segment() != 2 /* Preview */ || run == nil || run == first {
				return false
			}

			snap, _ := pane.Snapshot()
			r.PreviewRows, _ = pane.LoadedRows()

			return snap.State == app.RunDone && r.PreviewRows > 0
		})

		if i == 0 {
			r.Previewed = shown
			onMain(func() { first = s.Inspector.PreviewPane().Current() })
		} else {
			r.Repreviewed = shown
		}
	}

	onMain(func() { r.AfterPreview = stmtShow(s) })
}

// stmtCTASOK reports whether v shows a CTAS's created rows under its
// summary line (user decision 2026-12-06).
func stmtCTASOK(v stmtView, line, object string) bool {
	return !v.Summary.Visible && v.Line.Visible && v.Line.Line == line && v.Line.Object == object &&
		v.Line.Preview && v.Line.Reveal && v.GridShow && v.Rows == stmtCTASRows && v.Window &&
		strings.HasPrefix(v.Status, "✓ CREATE TABLE ·")
}

// stmtSummaryOK reports whether v shows a summary instead of a grid.
func stmtSummaryOK(v stmtView, line, object string, buttons bool) bool {
	return v.Summary.Visible && v.Summary.Line == line && v.Summary.Object == object &&
		v.Summary.Preview == buttons && v.Summary.Reveal == buttons && !v.GridShow && v.Rows == 0 && !v.Export && !v.Window
}

// stmtGridOK reports whether v shows rows rows and no summary.
func stmtGridOK(v stmtView, rows int64) bool {
	return !v.Summary.Visible && v.GridShow && v.Rows == rows && v.Window &&
		strings.HasPrefix(v.Status, fmt.Sprintf("✓ %d rows", rows))
}

func statementChecks(rep *Report, r statementResult) {
	if r.Err != "" {
		rep.check("statement-summary", false, "%s", r.Err)

		return
	}

	if r.Shot != "" && !strings.HasPrefix(r.Shot, "✕") {
		rep.Screenshots = append(rep.Screenshots, r.Shot)
	}

	rep.check("statement-summary-on-demand", r.Before.Summary.Visible && r.Before.Summary.Load && r.Before.Summary.Line == "Created table" &&
		!r.Before.GridShow && r.Before.Rows == 0 && r.BeforeReads == 0 && strings.HasPrefix(r.Before.Status, "✓ CREATE TABLE ·") &&
		strings.Contains(r.BeforeJSON, "Load Rows") && strings.Contains(r.BeforeChart, "Load Rows"),
		"before Load Rows: %s; %d created-table reads; JSON %q; Chart %q", r.Before, r.BeforeReads, r.BeforeJSON, r.BeforeChart)
	rep.check("statement-summary-ctas", stmtCTASOK(r.CTAS, "Created table", stmtTable),
		"%s (shot %s)", r.CTAS, r.Shot)
	rep.check("statement-summary-tabs",
		r.JSONWindow && r.JSONRows == stmtCTASRows && r.ChartBuilt,
		"a CTAS's created rows: JSON window %v, %d JSON lines (want %d, note %q); charted %v (%q)",
		r.JSONWindow, r.JSONRows, stmtCTASRows, r.JSONNote, r.ChartBuilt, r.ChartMessage)
	rep.check("statement-summary-job-info", r.JobOp == "Created" && r.JobTarget == stmtTable,
		"DDL operation %q, DDL target %q", r.JobOp, r.JobTarget)
	rep.check("statement-summary-parked", r.ParkedSame && stmtCTASOK(r.Parked, "Created table", stmtTable),
		"same run %v; %s", r.ParkedSame, r.Parked)
	rep.check("statement-summary-reopen", stmtCTASOK(r.Reopened, "Created table", stmtTable),
		"%s", r.Reopened)
	rep.check("statement-summary-reveal", r.AbsentBefore && r.Revealed,
		"absent before %v; selected after the click %v", r.AbsentBefore, r.Revealed)
	rep.check("statement-summary-preview", r.Previewed && r.Repreviewed && r.AfterPreview.Summary.Visible && r.AfterPreview.Summary.Load,
		"inspector preview %v, new preview after a replace %v (%d rows); summary after it %+v",
		r.Previewed, r.Repreviewed, r.PreviewRows, r.AfterPreview.Summary)
	rep.check("statement-summary-skip", stmtSummaryOK(r.Skip, "Table already exists: nothing was created", stmtTable, true) &&
		!r.Skip.Summary.Load && strings.HasPrefix(r.Skip.Status, "✓ CREATE TABLE ·"),
		"CREATE TABLE IF NOT EXISTS on an existing table: %s", r.Skip)
	rep.check("statement-summary-dml",
		stmtSummaryOK(r.Insert, "1,204 rows inserted", "", false) && strings.HasPrefix(r.Insert.Status, "✓ 1,204 rows inserted ·") &&
			stmtSummaryOK(r.Merge, "1,204 rows inserted · 3 updated · 0 deleted", "", false) &&
			strings.HasPrefix(r.Merge.Status, "✓ 1,204 rows inserted · 3 updated · 0 deleted ·") && r.MergeRows == "1,204",
		"INSERT %s; MERGE %s; Job info rows inserted %q", r.Insert, r.Merge, r.MergeRows)
	rep.check("statement-summary-select", stmtGridOK(r.Select, 5), "%s", r.Select)
	rep.check("statement-summary-unknown", stmtGridOK(r.Future, 3), "%s", r.Future)
	rep.check("statement-summary-drop", stmtSummaryOK(r.Drop, "Dropped table", stmtTable, false), "%s", r.Drop)
}
