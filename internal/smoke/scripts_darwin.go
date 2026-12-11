//go:build darwin

package smoke

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// scriptDoc is two blank lines, three CREATE TEMP TABLE statements and a
// final query, each three lines: in the run's SQL the statements start
// at 1:1, 4:1, 7:1 and 10:1, in the document on lines 3, 6, 9 and 12.
// The fake gives statement i 2+i plan stages and (i+1) MiB processed; the
// last returns 7 rows.
const scriptDoc = "\n\n" +
	"CREATE TEMP TABLE smoke_a AS\nSELECT 1 AS x\nFROM t;\n" +
	"CREATE TEMP TABLE smoke_b AS\nSELECT 2 AS x\nFROM t;\n" +
	"CREATE TEMP TABLE smoke_c AS\nSELECT 3 AS x\nFROM t;\n" +
	"WITH w AS (SELECT 1 AS x)\nSELECT x FROM w\nLIMIT 7;\n"

// scriptCTASRows is how many rows the fake's CTAS statements create (no
// LIMIT: app's fakeCTASRows).
const scriptCTASRows = 12

// scriptJobsResult captures the job tree of a script run.
type scriptJobsResult struct {
	precond

	// A plain run, the tree folded by hand first.
	StartFolded, PlainFolded bool
	StartWidth               float64
	PlainRows                []string

	// The script run.
	Unfolded      bool
	Labels        []string
	Symbols       []string
	EndPicked     int
	EndKind       string
	EndRows       int64
	TabBefore     int
	TabAfter      int
	ScriptRunHeld bool

	// The plain run as a past run of the query, beside the script.
	PlainJob                  string
	PastLabel, PastTrail      string
	PastSymbol                string
	PastBesideScript          bool
	PastPickKind, PastPickJob string
	PastBackSame              bool
	TrailCol, TrailNeed       float64
	TrailEnd, TrailClip       float64

	// Picks.
	Pick2Job, Pick2JSON    string
	Pick2JSONRows          int64 // statement 2 is a CTAS: its created rows as JSON, after Load Rows
	Pick2Plan              int64
	Pick2Graph             int
	DDLSummary             ui.SummaryProbe
	Rows4                  int64
	Pick3Plan              int64
	Pick2Owners            int
	BackSame, BackHeldNone bool

	// Fold, divider drag, park, History.
	FoldedWidth, UnfoldedWidth          float64
	UnfoldBound                         float64 // the tree's bound when unfolded (JobList.MaxWidth)
	NewWindowFolded                     bool
	DragHit                             bool
	DragBefore, DragAfter               float64
	DragBound                           float64 // the tree's bound before the drag
	DragSidebarBefore, DragSidebarAfter float64
	DragSplits                          [4][]float64 // windowSplits: before, after the drag, refolded, dragged back
	DragDurBefore, DragDurAfter         float64
	DragJobBefore, DragJobAfter         float64
	DragFoldedHidden                    bool
	DragReopenedWidth                   float64
	DragRestoredWidth                   float64
	ParkPicked                          int
	ParkSame                            bool
	HistoryRows                         int
	HistoryPicked                       int
	HistoryShows                        string // the job Results shows after the pick

	// A held run: the pick stays where the user put it.
	RunningRows      int
	RunningSymbols   []string
	RunningOpenOff   bool   // Open in New Window off on the running statement
	RunningOpenTip   string // and why
	RunningPicked    int
	AfterReleaseRows int
	AfterPicked      int
	CancelledSymbols []string

	// The statement listing (Script picked).
	TabsEnabled                bool
	Listing                    bool
	PlanRows, GraphRows        int
	ResultsRows                int
	Pos, Bytes                 []string
	Summary, PlanHint          string
	GraphHint                  string
	JSONLines                  int
	ChartNote                  string
	Cost                       string
	TablePicked                int
	TablePlan                  int64
	ViewDDLPicked, ViewDDLTab  int
	ViewDDLFocus               string
	ViewRowsPicked, ViewRowTab int
	ViewRowsFocus              string
	FailedSymbols              []string
	Stages                     []string

	// The context menu.
	MenuTitles      []string
	WindowJob       string
	RootWindowRun   bool
	CopiedID        string
	CopyStatus      string
	ListingMenuSame bool

	// The script's Results window.
	WindowRows, WindowStart int
	WindowPlan              int64
	MainPickKept            bool

	// Lineage follows the pick.
	LineagePicked, LineageBack int
	LineageDimmed, DimmedBack  bool
	// A script whose DECLARE and SET have no box: statements map by
	// position, not by count.
	DeclareCTAS, DeclareSelect, DeclareNone int
	DeclareMismatch                         string
	DeclareDimmed                           bool // dimmed with no box picked (must not be)
	// Two statements on one line: the boxes the picks select.
	SameLineCTAS, SameLineSelect int

	// Go to a statement in the editor.
	GoTo, GoToAfterEdit [2]int
	GoToStatus          string
	GoToMenu            bool
	Line3               int  // the document line statement 3 starts on
	Edited              bool // the edit reached the open query

	// The picked statement's tint.
	Tint, TintBack [2]int

	// Workbooks status icons.
	StatusRunning, StatusOther, StatusDone, StatusFailed, StatusOpened string

	// Open in New Window without rows: a CTAS statement's summary, the
	// tree of a script that ends in DDL.
	CTASWindowLine   string
	DDLScriptRows    int
	DDLScriptListing bool

	Err string
}

// treeLabels and treeSymbols read the job tree (main thread).
func treeLabels(s *ui.Shell) []string {
	var out []string
	for _, r := range s.JobList().Rows() {
		out = append(out, r.Label)
	}

	return out
}

func treeSymbols(s *ui.Shell) []string {
	var out []string
	for i := range s.JobList().Rows() {
		out = append(out, s.JobList().Symbol(i))
	}

	return out
}

// runNodeLabel reports a run node's label: when it started, today or
// yesterday.
func runNodeLabel(label string) bool {
	return strings.HasPrefix(label, "Today ") || strings.HasPrefix(label, "Yesterday ")
}

// pickNode selects node stmt (-1: the root) as a click does.
func pickNode(s *ui.Shell, stmt int) {
	onMain(func() { s.JobList().Outline().Select(s.JobList().Item(stmt)) })
}

// shownJob is the job of the run Results shows ("" none).
func shownJob(s *ui.Shell) string {
	if r := s.Results.Current(); r != nil {
		if j := r.Snapshot().Job; j != nil {
			return j.JobID
		}
	}

	return ""
}

// shownDone reports Results showing a finished run of job id.
func shownDone(s *ui.Shell, id string) bool {
	r := s.Results.Current()

	return r != nil && shownJob(s) == id && r.Snapshot().State == app.RunDone
}

// scriptJobsFlow runs a script and drives its job tree.
func scriptJobsFlow(s *ui.Shell) scriptJobsResult {
	var r scriptJobsResult

	orig, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open query"

		return r
	}

	lib := s.Workspace.Library()

	q, err := lib.CreateQuery(orig.Workbook, scriptDoc)
	if err != nil {
		r.Err = err.Error()

		return r
	}

	other, err := lib.CreateQuery(orig.Workbook, "SELECT 2;\n")
	if err != nil {
		r.Err = err.Error()

		return r
	}

	defer onMain(func() { s.OpenLibraryQuery(orig.Path) })

	onMain(func() {
		s.OpenLibraryQuery(q.Path)
		objc.Msg(s.JobList().FoldButton(), "performClick:", objc.Nil)
	})

	// A single statement leaves the tree folded; unfolded, it is one job.
	waitRun(s, func() { s.RunSQL("SELECT 1") })
	r.wait("scriptJobsFlow: len(s.JobList().Rows()) == 1", func() bool { return len(s.JobList().Rows()) == 1 })
	onMain(func() {
		r.PlainJob = shownJob(s)
		r.PlainFolded = s.JobList().Folded()
		objc.Msg(s.JobList().UnfoldButton(), "performClick:", objc.Nil)
		r.PlainRows = treeLabels(s)
		objc.Msg(s.JobList().FoldButton(), "performClick:", objc.Nil)
	})

	// The script unfolds it and picks its last statement when it ends;
	// the tab the user chose meanwhile stays.
	var run *app.Run

	onMain(func() {
		s.RunSQL(scriptDoc)
		run = s.Results.Current()
		s.SelectTab(ui.TabJSON)
		r.TabBefore = s.SelectedTab()
	})

	if run == nil {
		r.Err = "the script did not start"

		return r
	}

	select {
	case <-run.Done():
	case <-time.After(loadTimeout):
	}

	if run.Snapshot().Job == nil {
		r.Err = "the script did not run"

		return r
	}

	job := run.Snapshot().Job.JobID
	// The statements' jobs as the listing gives them, never made from
	// the script's own job ID (read on the main thread, in waitMain).
	child := s.StatementJob

	r.wait("scriptJobsFlow: s.JobList().Picked() == 3 && shownDone(s, child(3))", func() bool { return s.JobList().Picked() == 3 && shownDone(s, child(3)) })
	onMain(func() {
		r.Unfolded = !s.JobList().Folded()
		r.Labels, r.Symbols = treeLabels(s), treeSymbols(s)
		r.EndPicked, r.EndKind = s.JobList().Picked(), s.Results.Current().Snapshot().Kind
		r.EndRows, _ = s.Results.LoadedRows()
		r.TabAfter = s.SelectedTab()
		r.ScriptRunHeld = s.HeldRun() == run
	})

	scriptPastRun(s, run, &r)

	// Statement 2: every tab shows its job.
	pickNode(s, 1)
	r.wait("scriptJobsFlow: shownDone(s, child(1)) && s.Plan.Rows() == 3", func() bool { return shownDone(s, child(1)) && s.Plan.Rows() == 3 })
	r.wait("scriptJobsFlow: v, _ := s.Job.Value(\"Job ID\"); return strings.HasSuffix(v, \"_1\")", func() bool { v, _ := s.Job.Value("Job ID"); return strings.HasSuffix(v, "_1") })

	var pick2 *app.Run

	r.wait("statement 2 offers Load Rows", func() bool { return s.Results.Summary().Load })
	onMain(func() {
		r.Pick2Plan, r.Pick2Graph = s.Plan.Rows(), s.Graph.Nodes()
		r.Pick2Job, _ = s.Job.Value("Job ID")
		r.Pick2JSON = s.JSON.Note()
		s.Results.ClickSummary("Load Rows")
	})
	r.wait("statement 2's created rows as JSON", func() bool { return s.JSON.Rows() == scriptCTASRows })
	onMain(func() {
		pick2 = s.Results.Current()
		r.Pick2JSONRows = s.JSON.Rows()
	})

	// Statement 1 (CTAS): its statement summary and Load Rows, no grid.
	pickNode(s, 0)
	r.wait("scriptJobsFlow: shownDone(s, child(0)) && s.Results.Summary().Visible", func() bool { return shownDone(s, child(0)) && s.Results.Summary().Visible })
	onMain(func() { r.DDLSummary = s.Results.Summary() })

	// Statement 4: its 7 rows.
	pickNode(s, 3)
	r.wait("scriptJobsFlow: n, _ := s.Results.LoadedRows(); return shownDone(s, child(3)) && n == 7", func() bool { n, _ := s.Results.LoadedRows(); return shownDone(s, child(3)) && n == 7 })
	onMain(func() { r.Rows4, _ = s.Results.LoadedRows() })

	// Statement 3 after 2: its own plan; statement 2's run is let go.
	pickNode(s, 2)
	r.wait("scriptJobsFlow: shownDone(s, child(2)) && s.Plan.Rows() == 4", func() bool { return shownDone(s, child(2)) && s.Plan.Rows() == 4 })
	r.wait("scriptJobsFlow: pick2.Owners() == 0", func() bool { return pick2.Owners() == 0 })
	onMain(func() { r.Pick3Plan, r.Pick2Owners = s.Plan.Rows(), pick2.Owners() })

	// The script again: the same run as before the first pick.
	pickNode(s, -1)
	r.wait("scriptJobsFlow: s.Results.Current() == run", func() bool { return s.Results.Current() == run })
	onMain(func() { r.BackSame, r.BackHeldNone = s.Results.Current() == run, s.HeldRun() == nil })
	scriptListing(s, &r)
	scriptLineage(s, &r)
	scriptGoTo(s, &r)
	scriptTint(s, &r)
	scriptMenu(s, run, &r)

	// Fold and unfold; a new window starts folded.
	onMain(func() {
		objc.Msg(s.JobList().FoldButton(), "performClick:", objc.Nil)
		r.FoldedWidth = s.JobList().Width()
		objc.Msg(s.JobList().UnfoldButton(), "performClick:", objc.Nil)
		r.UnfoldedWidth, r.UnfoldBound = s.JobList().Width(), s.JobList().MaxWidth()
	})

	// A window starts with the tree folded: a new one, as earlier flows
	// ran scripts in this one.
	if w := openWindow(s); w != nil {
		onMain(func() { r.StartFolded, r.StartWidth = w.JobList().Folded(), w.JobList().Width() })
		closeWindow(w)
	}

	r.NewWindowFolded = r.StartFolded && r.StartWidth == 28

	scriptDividerDrag(s, &r)

	// A statement picked, another query and back: the script, on Script.
	pickNode(s, 0)
	r.wait("scriptJobsFlow: shownDone(s, child(0))", func() bool { return shownDone(s, child(0)) })
	onMain(func() { s.OpenLibraryQuery(other.Path) })
	onMain(func() { s.OpenLibraryQuery(q.Path) })
	r.wait("scriptJobsFlow: s.Results.Current() == run && len(s.JobList().Rows()) == 5", func() bool { return s.Results.Current() == run && len(s.JobList().Rows()) == 5 })
	onMain(func() { r.ParkPicked, r.ParkSame = s.JobList().Picked(), s.Results.Current() == run })

	scriptHistory(s, job, &r)
	scriptHeld(s, &r)
	scriptFailed(s, &r)
	scriptLineageDeclare(s, orig.Workbook, &r)
	scriptRowless(s, &r)
	scriptStatus(s, q.Path, other.Path, &r)

	// The windows this flow closed release their targets on later turns:
	// let that finish before the next flow counts them.
	settleTargets()

	return r
}

const nsLeftMouseUp = 2

// pastRootOf is the job tree's past root of job jobID (zero: not
// listed; main thread).
func pastRootOf(s *ui.Shell, jobID string) app.JobListRow {
	for _, row := range s.JobList().PastRows() {
		if row.Stmt < 0 && row.Group < 0 && strings.HasPrefix(row.ToolTip, jobID) {
			return row
		}
	}

	return app.JobListRow{}
}

// scriptPastRun checks the flow's plain run as a past run of the query
// beside the script run: its node, a pick of it and back to the script,
// and the tree's trailing column shown in full.
func scriptPastRun(s *ui.Shell, run *app.Run, r *scriptJobsResult) {
	if r.PlainJob == "" {
		return
	}

	r.wait("scriptPastRun: the plain run listed as a past run", func() bool { return pastRootOf(s, r.PlainJob).Past != 0 })

	var past int64

	onMain(func() {
		l := s.JobList()
		root := pastRootOf(s, r.PlainJob)
		past = root.Past
		r.PastLabel, r.PastTrail, r.PastSymbol = root.Label, ui.TrailText(root), l.PastSymbol(past)
		r.PastBesideScript = len(l.Rows()) == 5 && len(l.PastRows()) == 1

		layoutWindow(s.Window)
		o := l.Outline()
		r.TrailCol, r.TrailNeed = o.ColumnWidth("dur"), o.ContentWidths()["dur"]
		col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String("dur"))
		rect := objc.Send[appkit.Rect](o.View, "rectOfColumn:", col)
		r.TrailEnd = rect.Origin.X + rect.Size.Width
		r.TrailClip = appkit.ViewBounds(objc.Msg(o.Scroll, "contentView")).Size.Width

		o.Select(l.PastItem(past, -1))
	})

	r.wait("scriptPastRun: the plain run's job shown", func() bool {
		cur := s.Results.Current()

		return cur != nil && shownJob(s) == r.PlainJob && cur.Snapshot().Kind == app.RunKindJob
	})
	onMain(func() { r.PastPickKind, r.PastPickJob = s.Results.Current().Snapshot().Kind, shownJob(s) })

	pickNode(s, -1)
	r.wait("scriptPastRun: the script back", func() bool { return s.Results.Current() == run })
	onMain(func() { r.PastBackSame = s.Results.Current() == run && s.HeldRun() == nil })
}

// scriptDividerDrag drags the job tree's trailing divider 60 pt via real
// mouse events after script-fold recorded the unfolded width, verifies
// that the tree widens up to its bound while the window's sidebar and
// inspector stay unchanged, verifies that folding hides the divider and
// unfolding preserves the dragged width, and drags the divider back.
func scriptDividerDrag(s *ui.Shell, r *scriptJobsResult) {
	onMain(func() {
		layoutWindow(s.Window)

		div := s.JobList().Divider()
		r.DragBefore, r.DragBound = s.JobList().Width(), s.JobList().MaxWidth()
		r.DragSidebarBefore, _, _ = s.SidebarWidth()
		r.DragSplits[0] = windowSplits(s)
		r.DragDurBefore = s.JobList().Outline().ColumnWidth("dur")
		r.DragJobBefore = s.JobList().Outline().ColumnWidth("job")

		divB := appkit.ViewBounds(div)
		mid := objc.Point{X: divB.Size.Width / 2, Y: divB.Size.Height / 2}
		if cv := objc.Msg(s.Window, "contentView"); cv != objc.Nil {
			pt := objc.Send[objc.Point](div, "convertPoint:toView:", mid, objc.Msg(cv, "superview"))
			r.DragHit = objc.Msg(cv, "hitTest:", pt) == div
		}

		dragJobDividerBy(s.Window, div, 60.0)
		layoutWindow(s.Window)

		r.DragAfter = s.JobList().Width()
		r.DragSidebarAfter, _, _ = s.SidebarWidth()
		r.DragSplits[1] = windowSplits(s)
		r.DragDurAfter = s.JobList().Outline().ColumnWidth("dur")
		r.DragJobAfter = s.JobList().Outline().ColumnWidth("job")

		objc.Msg(s.JobList().FoldButton(), "performClick:", objc.Nil)
		layoutWindow(s.Window)
		r.DragFoldedHidden = !appkit.IsVisible(div)

		objc.Msg(s.JobList().UnfoldButton(), "performClick:", objc.Nil)
		layoutWindow(s.Window)
		r.DragReopenedWidth = s.JobList().Width()
		r.DragSplits[2] = windowSplits(s)

		dragJobDividerBy(s.Window, div, r.DragBefore-r.DragAfter)
		layoutWindow(s.Window)
		r.DragRestoredWidth = s.JobList().Width()
		r.DragSplits[3] = windowSplits(s)
	})
}

// windowSplits lists the widths of the main window's sidebar, content and
// inspector, to the half point.
func windowSplits(s *ui.Shell) []float64 {
	var out []float64

	for _, v := range objc.ArrayItems(objc.Msg(objc.Msg(s.Split, "splitView"), "arrangedSubviews")) {
		out = append(out, math.Round(appkit.ViewBounds(v).Size.Width*2)/2)
	}

	return out
}

// dragSplitsKept reports whether the drag, the fold and unfold and the
// drag back left the window's splits as they were.
func (r scriptJobsResult) dragSplitsKept() bool {
	for _, sp := range r.DragSplits[1:] {
		if len(r.DragSplits[0]) == 0 || !slices.Equal(sp, r.DragSplits[0]) {
			return false
		}
	}

	return true
}

func dragJobDividerBy(win, div objc.ID, dx float64) {
	b := appkit.ViewBounds(div)
	c := objc.Point{X: b.Size.Width / 2, Y: b.Size.Height / 2}
	start := objc.Send[objc.Point](div, "convertPoint:toView:", c, objc.Nil)
	end := objc.Point{X: start.X + dx, Y: start.Y}
	wn := objc.Send[int64](win, "windowNumber")

	ev := func(kind uint64, pt objc.Point) objc.ID {
		return objc.Msg(objc.Cls("NSEvent"),
			"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
			kind, pt, uint64(0), float64(0), wn, objc.Nil, int64(0), int64(1), float32(1))
	}

	objc.Msg(div, "mouseDown:", ev(nsLeftMouseDown, start))
	objc.Msg(div, "mouseDragged:", ev(nsLeftMouseDragged, end))
	objc.Msg(div, "mouseUp:", ev(nsLeftMouseUp, end))
}

// scriptHistory opens the script's job from History (Show Results): it
// gets its own tree and picks its last statement.
func scriptHistory(s *ui.Shell, job string, r *scriptJobsResult) {
	prevScope := ui.HistoryScopeRuns

	onMain(func() {
		prevScope = s.History.Scope()
		s.SelectTab(ui.TabHistory)
		s.History.SetScope(ui.HistoryScopeMine)
	})

	defer onMain(func() { s.History.SetScope(prevScope) })

	found := -1

	r.wait("scriptHistory wait 1", func() bool {
		found = slices.IndexFunc(s.History.Rows(), func(j app.JobRow) bool { return j.Ref.JobID == job })

		return found >= 0
	})

	if found < 0 {
		r.Err = "History never listed " + job

		return
	}

	onMain(func() { runMenuItem(s.History.Menu(found), "Show Results") })
	r.wait("scriptHistory wait 2", func() bool {
		return len(s.JobList().Rows()) == 5 && s.Results.Current().Snapshot().Kind == app.RunKindJob
	})

	// Like a run that just ended, it picks its last statement.
	r.wait("scriptHistory: s.JobList().Picked() == 3 && strings.HasSuffix(shownJob(s), \"_3\")", func() bool { return s.JobList().Picked() == 3 && strings.HasSuffix(shownJob(s), "_3") })
	onMain(func() {
		r.HistoryRows, r.HistoryPicked, r.HistoryShows = len(s.JobList().Rows()), s.JobList().Picked(), shownJob(s)
	})
}

// scriptHeld runs the script held after its first step: its first
// statement lists running, a pick during the run stays, and Stop cancels
// the statement in progress and the script.
func scriptHeld(s *ui.Shell, r *scriptJobsResult) {
	if Fake == nil {
		r.Err = "no fake backend"

		return
	}

	hold := make(chan struct{})
	Fake.ProgressHold = hold

	defer func() { Fake.ProgressHold = nil }()

	var run *app.Run

	onMain(func() {
		s.SelectTab(ui.TabResults)
		s.RunSQL(scriptDoc)
		run = s.Results.Current()
	})
	r.wait("scriptHeld: len(s.JobList().Rows()) == 2", func() bool { return len(s.JobList().Rows()) == 2 })
	onMain(func() {
		r.RunningRows, r.RunningSymbols = len(s.JobList().Rows()), treeSymbols(s)

		for _, it := range s.JobList().Menu(0) {
			if it.Title == "Open in New Window" && it.Enabled != nil {
				r.RunningOpenOff, r.RunningOpenTip = !it.Enabled(), it.ToolTip
			}
		}
	})

	pickNode(s, 0)
	r.wait("scriptHeld: s.JobList().Picked() == 0 && s.HeldRun() == run", func() bool { return s.JobList().Picked() == 0 && s.HeldRun() == run })
	close(hold)

	select {
	case <-run.Done():
	case <-time.After(loadTimeout):
	}

	r.wait("scriptHeld: len(s.JobList().Rows()) == 5", func() bool { return len(s.JobList().Rows()) == 5 })
	time.Sleep(300 * time.Millisecond) // an end pick would land by now
	onMain(func() { r.AfterReleaseRows, r.AfterPicked = len(s.JobList().Rows()), s.JobList().Picked() })

	// Stop during the hold.
	Fake.ProgressHold = make(chan struct{})

	onMain(func() {
		s.RunSQL(scriptDoc)
		run = s.Results.Current()
	})
	r.wait("scriptHeld: len(s.JobList().Rows()) == 2", func() bool { return len(s.JobList().Rows()) == 2 })
	onMain(s.Stop)
	r.wait("scriptHeld wait 1", func() bool {
		sy := treeSymbols(s)

		return run.Snapshot().State == app.RunCancelled && len(sy) == 2 && sy[1] == "slash.circle"
	})
	onMain(func() { r.CancelledSymbols = treeSymbols(s) })
}

// scriptListing reads the statement listing with the script picked, picks
// a statement from it and uses View Results.
func scriptListing(s *ui.Shell, r *scriptJobsResult) {
	l := s.Listing()

	r.wait("scriptListing: l.Shown() && l.Plan.Rows() == 4", func() bool { return l.Shown() && l.Plan.Rows() == 4 })
	onMain(func() {
		r.TabsEnabled = s.TabSegmentEnabled(ui.TabPlan) && s.TabSegmentEnabled(ui.TabGraph)
		r.Listing = l.Shown()
		r.PlanRows, r.GraphRows, r.ResultsRows = l.Plan.Rows(), l.Graph.Rows(), l.Results.Rows()

		for i := range 4 {
			r.Pos = append(r.Pos, l.Plan.CellText(i, "pos").Text)
			r.Bytes = append(r.Bytes, l.Plan.CellText(i, "bytes").Text)
		}

		r.Summary, r.PlanHint, r.GraphHint = l.Plan.Summary(), l.Plan.Hint(), l.Graph.Hint()
		r.JSONLines, r.ChartNote = l.JSONLines(), l.ChartNote()
		r.Cost = l.Results.CellText(0, "cost").Text
	})

	// The stage counts fill in from the statements' jobs.
	stages := func() []string {
		var out []string
		for i := range 4 {
			out = append(out, l.Plan.CellText(i, "stages").Text)
		}

		return out
	}

	r.wait("scriptListing: slices.Equal(stages(), []string{\"2\", \"3\", \"4\", \"5\"})", func() bool { return slices.Equal(stages(), []string{"2", "3", "4", "5"}) })
	onMain(func() {
		r.Stages = stages()

		// A row of the Exec Details listing picks its statement.
		s.SelectTab(ui.TabPlan)
		l.Plan.Outline.Select(l.Plan.Item(2))
	})
	r.wait("scriptListing: s.JobList().Picked() == 2 && s.Plan.Rows() == 4", func() bool { return s.JobList().Picked() == 2 && s.Plan.Rows() == 4 })
	onMain(func() { r.TablePicked, r.TablePlan = s.JobList().Picked(), s.Plan.Rows() })

	// View Results on a CTAS statement: the grid of its created rows
	// takes the focus; on the query: its grid.
	pickNode(s, -1)
	r.wait("scriptListing: l.Shown()", func() bool { return l.Shown() })
	onMain(func() { s.SelectTab(ui.TabPlan); l.Plan.ClickViewResults(1) })
	r.wait("scriptListing: s.Results.Focused(s.Window) == \"grid\"", func() bool { return s.Results.Focused(s.Window) == "grid" })
	onMain(func() {
		r.ViewDDLPicked, r.ViewDDLTab, r.ViewDDLFocus = s.JobList().Picked(), s.SelectedTab(), s.Results.Focused(s.Window)
	})

	pickNode(s, -1)
	r.wait("scriptListing: l.Shown()", func() bool { return l.Shown() })
	onMain(func() { s.SelectTab(ui.TabGraph); l.Graph.ClickViewResults(3) })
	r.wait("scriptListing: s.Results.Focused(s.Window) == \"grid\"", func() bool { return s.Results.Focused(s.Window) == "grid" })
	onMain(func() {
		r.ViewRowsPicked, r.ViewRowTab, r.ViewRowsFocus = s.JobList().Picked(), s.SelectedTab(), s.Results.Focused(s.Window)
	})

	pickNode(s, -1)
	r.wait("scriptListing: l.Shown()", func() bool { return l.Shown() })
}

// scriptMenu opens statement 4 and the script in new windows and copies
// statement 3's job as JSON, through the tree's context menu.
func scriptMenu(s *ui.Shell, run *app.Run, r *scriptJobsResult) {
	before := 0

	onMain(func() {
		before = len(s.ResultsWindows())
		r.MenuTitles = menuTitles(s.JobList().Menu(3))
		r.ListingMenuSame = slices.Equal(menuTitles(s.Listing().Results.Menu(3)), r.MenuTitles)
		runMenuItem(s.JobList().Menu(3), "Open in New Window")
	})

	var w *ui.ResultsWindow

	r.wait("scriptMenu wait 1", func() bool {
		ws := s.ResultsWindows()
		if len(ws) > before {
			w = ws[len(ws)-1]
		}

		return w != nil
	})

	if w != nil {
		onMain(func() {
			if j := w.Run().Snapshot().Job; j != nil {
				r.WindowJob = j.JobID
			}

			objc.Msg(w.Window, "performClose:", objc.Nil)
		})
	}

	onMain(func() {
		before = len(s.ResultsWindows())
		runMenuItem(s.JobList().Menu(-1), "Open in New Window")
	})
	r.wait("scriptMenu: len(s.ResultsWindows()) > before", func() bool { return len(s.ResultsWindows()) > before })
	w = nil

	onMain(func() {
		ws := s.ResultsWindows()
		if len(ws) > before {
			w = ws[len(ws)-1]
			r.RootWindowRun = w.Run() == run
		}
	})

	if w != nil {
		scriptWindow(s, w, r)
	}

	onMain(func() {
		appkit.CopyToPasteboard("")
		runMenuItem(s.JobList().Menu(2), "Copy as JSON")
	})
	r.wait("scriptMenu: strings.HasPrefix(s.Message().Text, \"Copied \")", func() bool { return strings.HasPrefix(s.Message().Text, "Copied ") })
	onMain(func() {
		var j struct {
			JobReference struct {
				JobID string `json:"jobId"`
			} `json:"jobReference"`
		}

		if err := json.Unmarshal([]byte(appkit.PasteboardString()), &j); err == nil {
			r.CopiedID = j.JobReference.JobID
		}

		r.CopyStatus = s.Message().Text
	})
}

// scriptWindow picks statement 2 in the script's Results window: its own
// tree, its own Exec Details; the main window's pick stays.
func scriptWindow(s *ui.Shell, w *ui.ResultsWindow, r *scriptJobsResult) {
	mainPick := -2

	r.wait("scriptWindow: len(w.JobList().Rows()) == 5", func() bool { return len(w.JobList().Rows()) == 5 })
	onMain(func() {
		r.WindowRows, r.WindowStart = len(w.JobList().Rows()), w.JobList().Picked()
		mainPick = s.JobList().Picked()
		w.SelectTab(ui.TabPlan)
		w.JobList().Outline().Select(w.JobList().Item(1))
	})
	r.wait("scriptWindow: w.Shown() != w.Run() && w.PlanRows() == 3", func() bool { return w.Shown() != w.Run() && w.PlanRows() == 3 })
	onMain(func() {
		r.WindowPlan, r.MainPickKept = w.PlanRows(), s.JobList().Picked() == mainPick
		objc.Msg(w.Window, "performClose:", objc.Nil)
	})
}

// scriptLineage picks statement 3 with the Lineage tab shown: its box is
// selected; picking the script clears it.
func scriptLineage(s *ui.Shell, r *scriptJobsResult) {
	r.LineagePicked, r.LineageBack = -1, -1

	if s.Lineage() == nil {
		return
	}

	onMain(func() { s.SelectTab(ui.TabLineage) })
	r.wait("scriptLineage: s.Lineage().Scene() != nil", func() bool { return s.Lineage().Scene() != nil })

	pickNode(s, 2)
	r.wait("scriptLineage: s.Lineage().SelectedStatement() == 3", func() bool { return s.Lineage().SelectedStatement() == 3 })
	onMain(func() { r.LineagePicked, r.LineageDimmed = s.Lineage().SelectedStatement(), s.Lineage().Dimmed() })

	pickNode(s, -1)
	r.wait("scriptLineage: s.Lineage().SelectedStatement() == 0", func() bool { return s.Lineage().SelectedStatement() == 0 })
	onMain(func() { r.LineageBack, r.DimmedBack = s.Lineage().SelectedStatement(), s.Lineage().Dimmed() })
}

// scriptGoTo clicks statement 3's line:col button: the editor goes to
// the line it starts on in the document; once the text no longer holds
// the script, it stays and the status bar says why.
func scriptGoTo(s *ui.Shell, r *scriptJobsResult) {
	l := s.Listing()
	click := func() {
		onMain(func() {
			if b := l.Plan.CellText(2, "pos").Buttons; len(b) == 1 {
				b[0].Run()
			}
		})
	}

	var doc string

	onMain(func() {
		s.SelectTab(ui.TabPlan)
		r.GoToMenu = slices.Contains(menuTitles(s.JobList().Menu(2)), "Go to Statement in Editor")
		doc = s.Workspace.Tab().SQL
		r.Line3 = strings.Count(doc[:max(strings.Index(doc, "CREATE TEMP TABLE smoke_c"), 0)], "\n") + 1
	})
	click()
	r.wait("scriptGoTo: line, _ := s.Editor.LastGoTo(); return line == r.Line3", func() bool { line, _ := s.Editor.LastGoTo(); return line == r.Line3 })
	onMain(func() { r.GoTo[0], r.GoTo[1] = s.Editor.LastGoTo() })

	edited := strings.Replace(doc, "smoke_c", "smoke_z", 1)
	onMain(func() { s.Editor.ReplaceText(s.Workspace.DocKey(), edited) })
	r.Edited = waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == edited })
	onMain(func() { s.Editor.GoTo(1, 1) })
	click()
	r.wait("scriptGoTo: s.Message().Text == \"The open query does not contain this script\"", func() bool { return s.Message().Text == "The open query does not contain this script" })
	onMain(func() {
		r.GoToAfterEdit[0], r.GoToAfterEdit[1] = s.Editor.LastGoTo()
		r.GoToStatus = s.Message().Text
		s.Editor.ReplaceText(s.Workspace.DocKey(), doc)
	})
	r.wait("scriptGoTo: s.Workspace.Tab().SQL == doc", func() bool { return s.Workspace.Tab().SQL == doc })
}

// scriptTint picks statement 3: its three lines are tinted; the script
// again clears the tint.
func scriptTint(s *ui.Shell, r *scriptJobsResult) {
	pickNode(s, 2)
	r.wait("scriptTint: line, _ := s.Editor.LastStatementTint(); return line == r.Line3", func() bool { line, _ := s.Editor.LastStatementTint(); return line == r.Line3 })
	onMain(func() { r.Tint[0], r.Tint[1] = s.Editor.LastStatementTint() })

	pickNode(s, -1)
	r.wait("scriptTint: line, _ := s.Editor.LastStatementTint(); return line == 0", func() bool { line, _ := s.Editor.LastStatementTint(); return line == 0 })
	onMain(func() { r.TintBack[0], r.TintBack[1] = s.Editor.LastStatementTint() })
}

// scriptStatus runs query a held while query b is open: a's sidebar row
// shows it running, here and in a second window, then done; a failing
// run shows failed until a is opened.
func scriptStatus(s *ui.Shell, a, b string, r *scriptJobsResult) {
	if Fake == nil {
		return
	}

	hold := make(chan struct{})
	Fake.ProgressHold = hold

	defer func() { Fake.ProgressHold = nil }()

	var run *app.Run

	onMain(func() {
		s.SelectSidebar(ui.SidebarWorkbooks)
		s.OpenLibraryQuery(a)
		s.RunSQL(scriptDoc)
		run = s.Results.Current()
		s.OpenLibraryQuery(b)
	})
	r.wait("scriptStatus: s.SidebarQuerySymbol(a) == \"circle.dotted\"", func() bool { return s.SidebarQuerySymbol(a) == "circle.dotted" })
	onMain(func() { r.StatusRunning = s.SidebarQuerySymbol(a) })

	if o := openWindow(s); o != nil {
		onMain(func() {
			o.SelectSidebar(ui.SidebarWorkbooks)
			o.Workbooks.Reload()
		})
		r.wait("scriptStatus: o.SidebarQuerySymbol(a) == \"circle.dotted\"", func() bool { return o.SidebarQuerySymbol(a) == "circle.dotted" })
		onMain(func() { r.StatusOther = o.SidebarQuerySymbol(a) })
		closeWindow(o)
	}

	close(hold)
	Fake.ProgressHold = nil

	select {
	case <-run.Done():
	case <-time.After(loadTimeout):
	}

	r.wait("scriptStatus: s.SidebarQuerySymbol(a) == \"checkmark.circle\"", func() bool { return s.SidebarQuerySymbol(a) == "checkmark.circle" })
	onMain(func() {
		r.StatusDone = s.SidebarQuerySymbol(a)
		s.OpenLibraryQuery(a)
		s.RunSQL("SELEC 1")
		run = s.Results.Current()
		s.OpenLibraryQuery(b)
	})

	select {
	case <-run.Done():
	case <-time.After(loadTimeout):
	}

	r.wait("scriptStatus: s.SidebarQuerySymbol(a) == \"xmark.octagon\"", func() bool { return s.SidebarQuerySymbol(a) == "xmark.octagon" })
	onMain(func() {
		r.StatusFailed = s.SidebarQuerySymbol(a)
		s.OpenLibraryQuery(a)
	})
	r.wait("scriptStatus: s.SidebarQuerySymbol(a) == \"doc.text\"", func() bool { return s.SidebarQuerySymbol(a) == "doc.text" })
	onMain(func() { r.StatusOpened = s.SidebarQuerySymbol(a) })
}

// settleTargets waits, at most loadTimeout, until the live target count
// stays put over half a second.
func settleTargets() {
	last := -1

	for end := time.Now().Add(loadTimeout); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		n := 0
		onMain(func() { n = objc.TargetCount() })

		if n == last {
			return
		}

		last = n
	}
}

// declareDoc's DECLARE and SET have no lineage box: its CTAS is box 2
// and its query box 4, while the fake runs every statement as a job.
const declareDoc = "DECLARE n INT64 DEFAULT 3;\nCREATE TEMP TABLE smoke_d AS SELECT 1 AS x;\nSET n = 4;\nSELECT x FROM smoke_d LIMIT 3;\n"

// scriptLineageDeclare picks each statement of declareDoc with the Lineage
// tab shown: the CTAS and the query select their own boxes; the DECLARE
// selects none and the lineage says the query does not match.
func scriptLineageDeclare(s *ui.Shell, workbook string, r *scriptJobsResult) {
	r.DeclareCTAS, r.DeclareSelect, r.DeclareNone = -1, -1, -1

	if s.Lineage() == nil {
		return
	}

	q, err := s.Workspace.Library().CreateQuery(workbook, declareDoc)
	if err != nil {
		r.Err = err.Error()

		return
	}

	onMain(func() { s.OpenLibraryQuery(q.Path) })

	if run := waitRun(s, func() { s.RunSQL(declareDoc) }); run == nil {
		r.Err = "the DECLARE script did not run"

		return
	}

	r.wait("scriptLineageDeclare: len(s.JobList().Rows()) == 5", func() bool { return len(s.JobList().Rows()) == 5 })
	onMain(func() { s.SelectTab(ui.TabLineage) })
	r.wait("scriptLineageDeclare: s.Lineage().Scene() != nil", func() bool { return s.Lineage().Scene() != nil })

	pick := func(stmt, want int) int {
		pickNode(s, stmt)
		r.wait("scriptLineageDeclare: s.Lineage().SelectedStatement() == want", func() bool { return s.Lineage().SelectedStatement() == want })

		got := -1
		onMain(func() { got = s.Lineage().SelectedStatement() })

		return got
	}

	r.DeclareCTAS = pick(1, 2)
	r.DeclareSelect = pick(3, 4)
	r.DeclareNone = pick(0, 0)
	r.wait("scriptLineageDeclare: s.Lineage().Mismatch() != \"\"", func() bool { return s.Lineage().Mismatch() != "" })
	onMain(func() { r.DeclareMismatch, r.DeclareDimmed = s.Lineage().Mismatch(), s.Lineage().Dimmed() })
	pickNode(s, -1)

	pickNode(s, -1)

	// Two statements on one line (the fake splits them there too): the
	// box at the statement's column.
	r.SameLineCTAS, r.SameLineSelect = -1, -1

	one, err := s.Workspace.Library().CreateQuery(workbook, sameLineDoc)
	if err != nil {
		r.Err = err.Error()

		return
	}

	onMain(func() { s.OpenLibraryQuery(one.Path) })

	if run := waitRun(s, func() { s.RunSQL(sameLineDoc) }); run == nil {
		r.Err = "the one-line script did not run"

		return
	}

	r.wait("one-line script: its two statements listed and the last picked", func() bool {
		return len(s.JobList().Rows()) == 3 && s.JobList().Picked() == 1
	})
	onMain(func() { s.SelectTab(ui.TabLineage) }) // each query keeps its own tab
	r.wait("one-line script: its lineage", func() bool { return s.Lineage().Scene() != nil && s.Lineage().SelectedStatement() != 0 })

	r.SameLineSelect = pick(1, 2)
	r.SameLineCTAS = pick(0, 1)
	pickNode(s, -1)
}

// sameLineDoc is a script of two statements on one line.
const sameLineDoc = "CREATE TEMP TABLE sl_a AS SELECT 1 AS x; SELECT x FROM sl_a LIMIT 1;\n"

// ddlLastDoc is a script whose last statement returns no rows.
const ddlLastDoc = "SELECT 1 AS x LIMIT 2;\nCREATE TEMP TABLE smoke_e AS SELECT 2 AS y;\n"

// scriptRowless opens windows of jobs without rows: a CTAS statement
// shows its summary; a script that ends in DDL its own tree and listing.
func scriptRowless(s *ui.Shell, r *scriptJobsResult) {
	run := waitRun(s, func() { s.RunSQL(ddlLastDoc) })
	if run == nil {
		r.Err = "the DDL script did not run"

		return
	}

	r.wait("scriptRowless: len(s.JobList().Rows()) == 3 && s.JobList().Picked() == 1", func() bool { return len(s.JobList().Rows()) == 3 && s.JobList().Picked() == 1 })

	open := func(stmt int) *ui.ResultsWindow {
		before := 0

		onMain(func() {
			before = len(s.ResultsWindows())
			runMenuItem(s.JobList().Menu(stmt), "Open in New Window")
		})

		var w *ui.ResultsWindow

		r.wait("scriptRowless wait 1", func() bool {
			if ws := s.ResultsWindows(); len(ws) > before {
				w = ws[len(ws)-1]
			}

			return w != nil
		})

		return w
	}

	if w := open(1); w != nil {
		r.wait("scriptRowless: w.Summary().Visible", func() bool { return w.Summary().Visible })
		onMain(func() {
			r.CTASWindowLine = w.Summary().Line + " " + w.Summary().Object
			objc.Msg(w.Window, "performClose:", objc.Nil)
		})
	}

	if w := open(-1); w != nil {
		r.wait("scriptRowless: len(w.JobList().Rows()) == 3", func() bool { return len(w.JobList().Rows()) == 3 })
		onMain(func() {
			r.DDLScriptRows, r.DDLScriptListing = len(w.JobList().Rows()), w.JobList().Picked() == -1
			objc.Msg(w.Window, "performClose:", objc.Nil)
		})
	}
}

// scriptFailed runs the script with a syntax error in its third
// statement: the script stops there.
func scriptFailed(s *ui.Shell, r *scriptJobsResult) {
	waitRun(s, func() { s.RunSQL(strings.Replace(scriptDoc, "SELECT 3", "SELEC 3", 1)) })
	r.wait("scriptFailed: len(s.JobList().Rows()) == 4", func() bool { return len(s.JobList().Rows()) == 4 })
	onMain(func() { r.FailedSymbols = treeSymbols(s) })
}

func scriptJobsChecks(rep *Report, r scriptJobsResult) {
	r.checkPreconditions(rep, "script-jobs")

	rep.check("script-folded-start", r.Err == "" && r.StartFolded && r.StartWidth == 28 && r.PlainFolded &&
		len(r.PlainRows) == 1 && strings.HasPrefix(r.PlainRows[0], "Query"),
		"folded %v (%v pt), after SELECT 1 folded %v, unfolded rows %q %s", r.StartFolded, r.StartWidth, r.PlainFolded, r.PlainRows, r.Err)
	// The root is labelled by its start ("Yesterday" for a run across
	// midnight).
	rep.check("script-list", r.Unfolded && len(r.Labels) == 5 && runNodeLabel(r.Labels[0]) &&
		r.Labels[1] == "1  CREATE TEMP smoke_a" && strings.HasPrefix(r.Labels[4], "4  WITH w AS") &&
		slices.Equal(r.Symbols, []string{"checkmark.circle", "checkmark.circle", "checkmark.circle", "checkmark.circle", "checkmark.circle"}),
		"unfolded %v, labels %q, symbols %q", r.Unfolded, r.Labels, r.Symbols)
	rep.check("script-past-runs", runNodeLabel(r.PastLabel) && r.PastSymbol == "checkmark.circle" && r.PastTrail != "" && r.PastBesideScript,
		"plain job %q: label %q, symbol %q, trailing %q, beside the script %v", r.PlainJob, r.PastLabel, r.PastSymbol, r.PastTrail, r.PastBesideScript)
	rep.check("script-past-pick", r.PastPickKind == app.RunKindJob && r.PastPickJob == r.PlainJob && r.PastBackSame,
		"past pick: a %s run of %q (want a job run of %q), the script back %v", r.PastPickKind, r.PastPickJob, r.PlainJob, r.PastBackSame)
	rep.check("job-tree-trail", r.TrailCol >= r.TrailNeed && r.TrailEnd <= r.TrailClip+0.5,
		"trailing column %.1f pt (its values need %.1f), ends at %.1f of the clip view's %.1f", r.TrailCol, r.TrailNeed, r.TrailEnd, r.TrailClip)
	rep.check("script-pick-last", r.EndPicked == 3 && r.EndKind == app.RunKindJob && r.EndRows == 7 &&
		r.TabBefore == r.TabAfter && r.ScriptRunHeld,
		"picked %d (%s run, %d rows), tab %d → %d, script held %v", r.EndPicked, r.EndKind, r.EndRows, r.TabBefore, r.TabAfter, r.ScriptRunHeld)
	rep.check("script-pick", r.Pick2Plan == 3 && r.Pick2Graph == 3 && strings.HasSuffix(r.Pick2Job, "_1") &&
		strings.Contains(r.Pick2JSON, "Load Rows") && r.Pick2JSONRows == scriptCTASRows,
		"statement 2: %d plan rows, %d graph nodes, Job ID %q, %d JSON lines (want %d, note %q)",
		r.Pick2Plan, r.Pick2Graph, r.Pick2Job, r.Pick2JSONRows, scriptCTASRows, r.Pick2JSON)
	rep.check("script-pick-ddl", r.DDLSummary.Visible && r.DDLSummary.Load && strings.Contains(r.DDLSummary.Line, "Created"),
		"statement 1 summary %+v", r.DDLSummary)
	rep.check("script-pick-rows", r.Rows4 == 7, "statement 4: %d rows", r.Rows4)
	rep.check("script-pick-step", r.Pick3Plan == 4 && r.Pick2Owners == 0,
		"statement 3: %d plan rows; statement 2's run has %d owners", r.Pick3Plan, r.Pick2Owners)
	rep.check("script-back", r.BackSame && r.BackHeldNone, "Script picked: same run %v, nothing held %v", r.BackSame, r.BackHeldNone)
	// The tree unfolds at its 220 pt default, or at its bound where the
	// tabs beside it need more of the pane (JobList.MaxWidth), and a drag
	// stops at that bound too.
	rep.check("script-fold", r.FoldedWidth == 28 && r.UnfoldedWidth == min(220, r.UnfoldBound) && r.NewWindowFolded,
		"folded %v pt, unfolded %v pt (bound %v), a new window folded %v", r.FoldedWidth, r.UnfoldedWidth, r.UnfoldBound, r.NewWindowFolded)
	rep.check("script-job-divider", r.DragHit && r.DragBefore == r.UnfoldedWidth &&
		r.DragAfter == min(r.DragBefore+60, r.DragBound) && r.DragAfter > r.DragBefore &&
		r.DragSidebarAfter-r.DragSidebarBefore > -0.5 && r.DragSidebarAfter-r.DragSidebarBefore < 0.5 && r.dragSplitsKept() &&
		r.DragDurBefore == r.DragDurAfter && r.DragJobAfter > r.DragJobBefore &&
		r.DragFoldedHidden && r.DragReopenedWidth == r.DragAfter && r.DragRestoredWidth == r.DragBefore,
		"hit %v, width %v → %v (bound %v, reopened %v, restored %v), sidebar %v → %v, window splits %v, dur %v → %v, job %v → %v, folded hidden %v",
		r.DragHit, r.DragBefore, r.DragAfter, r.DragBound, r.DragReopenedWidth, r.DragRestoredWidth,
		r.DragSidebarBefore, r.DragSidebarAfter, r.DragSplits, r.DragDurBefore, r.DragDurAfter,
		r.DragJobBefore, r.DragJobAfter, r.DragFoldedHidden)
	rep.check("script-park", r.ParkPicked == -1 && r.ParkSame, "back on the query: picked %d, script run %v", r.ParkPicked, r.ParkSame)
	rep.check("script-history", r.HistoryRows == 5 && r.HistoryPicked == 3 && strings.HasSuffix(r.HistoryShows, "_3"),
		"Show Results of the script job: %d tree rows, picked %d, Results shows %q", r.HistoryRows, r.HistoryPicked, r.HistoryShows)
	rep.check("script-running", r.RunningRows == 2 && slices.Equal(r.RunningSymbols, []string{"circle.dotted", "circle.dotted"}) &&
		r.AfterReleaseRows == 5 && r.AfterPicked == 0,
		"held: %d rows %q; after release %d rows, picked %d (want 0)", r.RunningRows, r.RunningSymbols, r.AfterReleaseRows, r.AfterPicked)
	rep.check("script-cancelled", slices.Equal(r.CancelledSymbols, []string{"slash.circle", "slash.circle"}),
		"after Stop: %q", r.CancelledSymbols)
	scriptListingChecks(rep, r)
}

// scriptListingChecks are the checks of the listing and what follows it.
func scriptListingChecks(rep *Report, r scriptJobsResult) {
	rep.check("script-tabs-enabled", r.TabsEnabled, "Exec Details and Exec Graph enabled %v", r.TabsEnabled)
	rep.check("script-table", r.Listing && r.PlanRows == 4 && slices.Equal(r.Pos, []string{"1:1", "4:1", "7:1", "10:1"}) &&
		slices.Equal(r.Bytes, []string{"1.00 MiB", "2.00 MiB", "3.00 MiB", "4.00 MiB"}) &&
		strings.Contains(r.Summary, "4 statements") && strings.Contains(r.Summary, "Succeeded") && strings.HasPrefix(r.PlanHint, "A script has no plan"),
		"listing %v, %d rows, pos %q, bytes %q, summary %q, hint %q", r.Listing, r.PlanRows, r.Pos, r.Bytes, r.Summary, r.PlanHint)
	rep.check("script-graph-table", r.GraphRows == 4 && strings.HasSuffix(r.GraphHint, "see its graph."),
		"Exec Graph: %d rows, hint %q", r.GraphRows, r.GraphHint)
	rep.check("script-listing", r.ResultsRows == 4 && r.JSONLines == 4 && r.ChartNote == "Pick a statement to chart its results." &&
		strings.Contains(r.Cost, "$"),
		"Results %d rows, JSON %d lines, Chart %q, cost %q", r.ResultsRows, r.JSONLines, r.ChartNote, r.Cost)
	rep.check("script-table-pick", r.TablePicked == 2 && r.TablePlan == 4,
		"listing row 3: picked %d, %d plan rows", r.TablePicked, r.TablePlan)
	rep.check("script-view-results", r.ViewDDLPicked == 1 && r.ViewDDLTab == ui.TabResults && r.ViewDDLFocus == "grid" &&
		r.ViewRowsPicked == 3 && r.ViewRowTab == ui.TabResults && r.ViewRowsFocus == "grid",
		"row 2: picked %d tab %d focus %q; row 4: picked %d tab %d focus %q",
		r.ViewDDLPicked, r.ViewDDLTab, r.ViewDDLFocus, r.ViewRowsPicked, r.ViewRowTab, r.ViewRowsFocus)
	rep.check("script-failed", len(r.FailedSymbols) == 4 && r.FailedSymbols[3] == "xmark.octagon" && r.FailedSymbols[0] == "xmark.octagon",
		"SELEC in statement 3: %q", r.FailedSymbols)
	rep.check("script-stages", slices.Equal(r.Stages, []string{"2", "3", "4", "5"}), "stage cells %q", r.Stages)
	rep.check("script-open-window", len(r.MenuTitles) >= 2 && slices.Equal(r.MenuTitles[:2], []string{"Open in New Window", "Copy as JSON"}) && r.ListingMenuSame &&
		strings.HasSuffix(r.WindowJob, "_3") && r.RootWindowRun,
		"menu %q (listing same %v); statement 4's window shows %q; the root's window shows the script run %v",
		r.MenuTitles, r.ListingMenuSame, r.WindowJob, r.RootWindowRun)
	rep.check("script-copy-json", strings.HasSuffix(r.CopiedID, "_2") && strings.Contains(r.CopyStatus, " as JSON (") && strings.Contains(r.CopyStatus, "B)"),
		"copied job %q, status %q", r.CopiedID, r.CopyStatus)
	rep.check("script-window", r.WindowRows == 5 && r.WindowStart == -1 && r.WindowPlan == 3 && r.MainPickKept,
		"window tree %d rows on %d; statement 2 there: %d plan rows; main pick kept %v", r.WindowRows, r.WindowStart, r.WindowPlan, r.MainPickKept)
	rep.check("script-lineage", r.LineagePicked == 3 && r.LineageBack == 0 && r.LineageDimmed && !r.DimmedBack,
		"statement 3 picked: lineage box %d selected, dimmed %v; the script picked: %d, dimmed %v",
		r.LineagePicked, r.LineageDimmed, r.LineageBack, r.DimmedBack)
	rep.check("script-goto", r.GoTo == [2]int{r.Line3, 1} && r.Line3 > 0 && r.GoToAfterEdit == [2]int{1, 1} &&
		r.GoToStatus == "The open query does not contain this script" && r.GoToMenu,
		"statement 3 → %v; after an edit (applied %v) → %v, status %q; menu item %v", r.GoTo, r.Edited, r.GoToAfterEdit, r.GoToStatus, r.GoToMenu)
	rep.check("script-tint", r.Tint == [2]int{r.Line3, r.Line3 + 2} && r.TintBack == [2]int{},
		"statement 3 tints lines %v; the script picked: %v", r.Tint, r.TintBack)
	rep.check("workbooks-status", r.StatusRunning == "circle.dotted" && r.StatusOther == "circle.dotted" &&
		r.StatusDone == "checkmark.circle" && r.StatusFailed == "xmark.octagon" && r.StatusOpened == "doc.text",
		"running %q (second window %q), done %q, failed %q, opened %q",
		r.StatusRunning, r.StatusOther, r.StatusDone, r.StatusFailed, r.StatusOpened)
	rep.check("script-lineage-same-line", r.SameLineSelect == 2 && r.SameLineCTAS == 1,
		"one line, two statements: the SELECT selects box %d (want 2), the CTAS box %d (want 1)", r.SameLineSelect, r.SameLineCTAS)
	rep.check("script-lineage-position", r.DeclareCTAS == 2 && r.DeclareSelect == 4 && r.DeclareNone == 0 &&
		r.DeclareMismatch == "The open query no longer matches this run." && !r.DeclareDimmed,
		"DECLARE script: CTAS → box %d (want 2), SELECT → box %d (want 4), DECLARE → %d with %q",
		r.DeclareCTAS, r.DeclareSelect, r.DeclareNone, r.DeclareMismatch)
	rep.check("script-open-running", r.RunningOpenOff && r.RunningOpenTip == "The statement is still running",
		"Open in New Window on a running statement: off %v, tip %q", r.RunningOpenOff, r.RunningOpenTip)
	rep.check("script-window-rowless", strings.HasPrefix(r.CTASWindowLine, "Created temporary table") &&
		r.DDLScriptRows == 3 && r.DDLScriptListing,
		"CTAS statement's window: %q; window of a script ending in DDL: %d tree rows, on the script %v",
		r.CTASWindowLine, r.DDLScriptRows, r.DDLScriptListing)
}
