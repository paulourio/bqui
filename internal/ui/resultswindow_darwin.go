//go:build darwin

package ui

import (
	"fmt"
	"slices"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// MaxResultsWindows is how many results windows bqui keeps open at once,
// apart from the editor windows' MaxWindows.
const MaxResultsWindows = 8

var atMaxResultsWindows = fmt.Sprintf("bqui keeps at most %d results windows open. Close one to open another.", MaxResultsWindows)

// notFinishedYet is the refusal for a run that has not finished
// successfully (app.CanOpenResultsWindow).
const notFinishedYet = "Open in New Window works once the query has finished with results."

const (
	resultsWindowWidth  = 1000
	resultsWindowHeight = 640
	resultsWindowMinW   = 640
	resultsWindowMinH   = 400
	resultsContentMin   = 400
	drawerMin           = 260
	drawerMax           = 600
	resultsHeaderInset  = 10.0
	resultsNoticeFor    = 8 * time.Second
	drawerPlaceholder   = "Double-click a row to inspect it."
)

// resultsTabCount is how many bottom tabs a results window has: all but
// History.
const resultsTabCount = TabHistory

// ResultsWindow shows a copy of one run's results: its own Results, JSON,
// Chart, Execution details, Execution graph and Job info tabs, and a row
// drawer. It shares the run (app.Run.Share), follows it on its own, and
// is never restored.
type ResultsWindow struct {
	app    *App
	Window objc.ID
	split  objc.ID // content | drawer (SplitInspector item)
	panes  runPanes
	drawer *rowDrawer
	tabs   *appkit.Segmented
	deck   *tabDeck // the tabs' panes, by tab, one shown
	run    *app.Run
	// shell is the window that opened this one: its runner opens the
	// picked statements, its job cache serves them (scripts).
	shell *Shell
	// pick is the window's own job tree and pick (D4 A).
	pick *jobPick
	// chartRun is the run the chart shows; focusChild a statement whose
	// grid takes the focus once it shows (View Results).
	chartRun, focusChild *app.Run

	headLabel, headValue, copyBtn, notice objc.ID

	closed      bool
	zoom        int // ZoomResults level, this window only
	wheel       app.ZoomWheel
	themeColors []objc.ID
	jobShown    string // job whose Job info is loaded ("" none)
	noticeGen   int
	chartPicks  *chartdata.Picks // initial chart picks, hydrated when TabChart shows
	chartShown  bool
	vim         *vimController
}

// ResultsWindows lists the open results windows (smoke checks).
func (a *App) ResultsWindows() []*ResultsWindow { return slices.Clone(a.results) }

// resultsWindowFor is the results window showing r, if any.
func (a *App) resultsWindowFor(r *app.Run) *ResultsWindow {
	for _, w := range a.results {
		if w.run == r {
			return w
		}
	}

	return nil
}

// keyResultsWindow is the results window that is the key window, if any.
func (a *App) keyResultsWindow() *ResultsWindow {
	key := a.frontWindow("keyWindow")
	if key == objc.Nil {
		return nil
	}

	for _, w := range a.results {
		if w.Window == key {
			return w
		}
	}

	return nil
}

// OpenResultsWindow opens a copy of the shown run's results in a new
// window on tab (TabResults or TabJSON). A run that already has one
// brings that window to the front instead. A run that has not finished
// successfully, MaxResultsWindows, or results already gone are refused:
// the status bar says why and it returns nil.
func (s *Shell) OpenResultsWindow(tab int) *ResultsWindow {
	return s.openResultsWindowFor(s.Results.Current(), tab)
}

// openResultsWindowFor is OpenResultsWindow for run r (the job tree's
// Open in New Window gives a run it does not show).
func (s *Shell) openResultsWindowFor(r *app.Run, tab int) *ResultsWindow {
	if r == nil {
		return nil
	}

	if w := s.resultsWindowFor(r); w != nil {
		w.SelectTab(tab)
		objc.Msg(w.Window, "makeKeyAndOrderFront:", objc.Nil)

		return w
	}

	if !app.CanOpenResultsWindow(r.Snapshot()) {
		s.status(notFinishedYet)

		return nil
	}

	if len(s.results) >= MaxResultsWindows {
		s.status(atMaxResultsWindows)

		return nil
	}

	w := &ResultsWindow{app: s.App, run: r, shell: s, zoom: s.zoom.Level(app.ZoomResults)}

	// The window is built before any update can arrive: updates post to
	// the main thread, which is busy here.
	release, err := r.Share(w.main, w.onRunUpdate)
	if err != nil {
		s.fail("Open in New Window", err)

		return nil
	}

	snap := r.Snapshot()
	initialTab := initialResultsTab(tab, snap)
	w.chartPicks = chartPicksFor(s.Chart, r)
	w.build(app.ResultsWindowTitle(s.resultsName(snap), snap.Started, time.Now()), initialTab)

	w.panes.Results.SetFormatting(s.columnFormatter)
	w.panes.Results.LoadRows = w.loadCreatedRows
	w.panes.Results.SetPricing(s.usage.Pricing())
	w.panes.Job.SetPricing(s.usage.Pricing())
	w.panes.Results.ShowShared(r, release)
	w.panes.Results.CopyStyles(s.Results)
	w.panes.Results.SetJSONColumns(s.Results.jsonCols)
	w.drawer.rows.SetJSONColumns(s.Inspector.JSONColumns())
	w.follow(r)
	w.pick.followOnScript(r) // a window starts on the script (D4 A)

	w.applyTheme()
	w.SelectTab(initialTab)

	next := objc.Send[appkit.Point](s.Window, "cascadeTopLeftFromPoint:", appkit.Point{})
	objc.Send[appkit.Point](w.Window, "cascadeTopLeftFromPoint:", next)

	s.results = append(s.results, w)
	objc.Msg(w.Window, "makeKeyAndOrderFront:", objc.Nil)

	return w
}

// resultsName names run snap's query for a results window's title: the
// open query's name when the run came from it, else the run's title.
func (s *Shell) resultsName(snap app.RunSnapshot) string {
	file, ok := s.runFiles[snap.ID]
	if !ok {
		file = s.resultsFileOf(snap.ID)
	}

	if file != "" && file == s.Workspace.FileID() {
		_, name := s.Workspace.Heading()

		return name
	}

	return snap.Title
}

// chartPicksFor is the main chart's picks when it shows r (nil: the
// automatic choice).
func chartPicksFor(c *ChartPane, r *app.Run) *chartdata.Picks {
	if c == nil || c.run != r || c.picks == nil {
		return nil
	}

	return c.picks
}

// initialResultsTab picks the initial tab before the panes are added so
// inactive panes start hidden and never trigger 0x0 Auto Layout conflicts.
func initialResultsTab(tab int, snap app.RunSnapshot) int {
	c := app.ControlsFor(app.ControlInputs{Run: &snap})

	switch tab {
	case TabPlan, TabGraph:
		if !c.JobPlan {
			return TabResults
		}
	case TabJob:
		if !c.JobInfo {
			return TabResults
		}
	default:
		if tab < 0 || tab >= resultsTabCount {
			return TabResults
		}
	}

	return tab
}

// build makes the window and its views.
func (w *ResultsWindow) build(title string, initialTab int) {
	w.drawer = newRowDrawer(rowInspectorOptions{
		Post: w.main, Notify: w.notify, NotifyError: w.notifyError,
		Colors: func() map[results.JSONKind]objc.ID { return w.panes.JSON.colors },
	})
	// Chart picks live in the window only (no store, no editor query);
	// the palette is the app's. Copy as Image works here as in an editor
	// window; its messages show in the header.
	w.panes = newRunPanes(runPanesOptions{
		Post: w.main, Notify: w.notify, NotifyError: w.notifyError, Fail: w.fail, Rows: w.drawer, Jobs: w.app.opts.Jobs,
		Chart: chartHost{post: w.main, app: w.app, notify: w.notify, notifyError: w.notifyError},
		Listing: &listingHost{
			pick:        func(i int) { w.pick.pickStatement(i) },
			viewResults: w.viewStatementResults,
			menu:        func(i int) []appkit.MenuItem { return w.pick.statementMenu(i) },
			goTo:        func(st app.Statement) { w.pick.goTo(st) },
		},
	})
	w.panes.Results.Inspect = func(f []results.Field, row []any, i int64, path string) { w.drawer.ShowRow(f, row, i, path) }
	w.panes.Results.OnZoomScroll = w.zoomScroll
	w.panes.JSON.OnZoomScroll = w.zoomScroll

	w.split = appkit.SplitViewController(true, "", []appkit.SplitItem{
		{Kind: appkit.SplitContent, Controller: appkit.ViewController(w.content(initialTab)), MinThickness: resultsContentMin},
		{
			Kind: appkit.SplitInspector, Controller: appkit.ViewController(w.drawer.view),
			MinThickness: drawerMin, MaxThickness: drawerMax, Collapsed: true,
		},
	})
	w.drawer.split = w.split

	w.Window = appkit.NewPlainWindow(title, appkit.MakeRect(0, 0, resultsWindowWidth, resultsWindowHeight))
	objc.Msg(w.Window, "setRestorable:", false)
	appkit.SetKeyEquivalentHandler(w.Window, w.handleKey)
	appkit.SetWindowCloseHandlers(w.Window, appkit.WindowCloseHandlers{WillClose: w.Close})
	w.vim = newStandaloneVimController(w.Window, resultsVimHost{w})
	w.vim.setLeader(w.app.vimCfg.Leader)
	w.vim.setEnabled(w.app.vimCfg.Navigation, w.app.vimCfg.HintChars)
	objc.Msg(objc.Msg(w.split, "view"), "setFrame:", appkit.MakeRect(0, 0, resultsWindowWidth, resultsWindowHeight))
	objc.Msg(w.Window, "setContentViewController:", w.split)
	objc.Msg(w.Window, "setContentSize:", appkit.Size{Width: resultsWindowWidth, Height: resultsWindowHeight})
	appkit.SetContentMinSize(w.Window, resultsWindowMinW, resultsWindowMinH)
	appkit.SetIdentifier(objc.Msg(w.Window, "contentView"), "results-window")
}

// content is the header over the tabs and their panes.
func (w *ResultsWindow) content(initialTab int) objc.ID {
	w.headLabel = appkit.SecondaryLabel("Job ID")
	w.headValue = appkit.Label("", 0)
	objc.Msg(w.headValue, "setSelectable:", true)
	objc.Msg(w.headValue, "setLineBreakMode:", lineBreakTruncatingTail)
	appkit.SetCompressionResistance(w.headValue, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	w.copyBtn = appkit.IconButton(copyIcon, copyIDTip, w.ClickCopy)
	w.notice = appkit.SecondaryLabel("")
	objc.Msg(w.notice, "setLineBreakMode:", lineBreakTruncatingTail)
	appkit.SetCompressionResistance(w.notice, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

	spacer := appkit.NewView()
	appkit.SetHuggingPriority(spacer, 0, 1)

	header := appkit.HStack(8, w.headLabel, w.headValue, w.copyBtn, spacer, w.notice)

	w.tabs = appkit.NewSegmented(bottomTabLabels[:resultsTabCount], w.SelectTab)
	objc.Msg(w.tabs.View, "setControlSize:", controlSizeSmall)
	w.tabs.SetFont(bottomTabFontSize)
	w.tabs.FitWidths(bottomTabPadding, bottomTabMinWidth)
	w.tabs.Select(initialTab)
	appkit.UseAutoLayout(w.tabs.View)

	tabs := w.panes.Script.Tabs() // Results … Graph, each with the statement listing

	panes := appkit.NewView()
	w.deck = newTabDeck(panes, []objc.ID{tabs[spResults], tabs[spJSON], tabs[spChart], tabs[spPlan], tabs[spGraph], w.panes.Job.View}, initialTab)

	v := appkit.NewView()
	for _, c := range []objc.ID{header, w.tabs.View, panes} {
		appkit.UseAutoLayout(c)
		objc.Msg(v, "addSubview:", c)
	}

	w.pick = newJobPick(w, w.shell.scripts) // its views join the tree at once
	w.pick.formatter = w.panes.Job.fmt
	jobs := w.pick.list.View
	objc.Msg(v, "addSubview:", jobs)

	lead, trail := appkit.Anchor(v, "leadingAnchor"), appkit.Anchor(v, "trailingAnchor")
	appkit.Activate(
		appkit.Equal(appkit.Anchor(header, "topAnchor"), appkit.Anchor(v, "topAnchor"), resultsHeaderInset),
		appkit.Equal(appkit.Anchor(header, "leadingAnchor"), lead, resultsHeaderInset),
		appkit.Equal(appkit.Anchor(header, "trailingAnchor"), trail, -resultsHeaderInset),
		appkit.Equal(appkit.Anchor(w.tabs.View, "topAnchor"), appkit.Anchor(header, "bottomAnchor"), 8),
		appkit.LessOrEqual(appkit.Anchor(w.tabs.View, "trailingAnchor"), trail, -resultsHeaderInset),
		appkit.Equal(appkit.Anchor(panes, "topAnchor"), appkit.Anchor(w.tabs.View, "bottomAnchor"), 4),
		appkit.Equal(appkit.Anchor(panes, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(panes, "bottomAnchor"), appkit.Anchor(v, "bottomAnchor"), 0),
	)
	// The tree beside the tabs, as in the main window: unfolded from the
	// tab bar's top, folded beside the panes only.
	appkit.Activate(w.pick.list.placeBeside(appkit.Anchor(w.tabs.View, "topAnchor"), appkit.Anchor(v, "bottomAnchor"),
		lead, w.tabs.View, panes, resultsHeaderInset)...)

	return v
}

// main runs fn on the main thread unless the window has closed by then.
func (w *ResultsWindow) main(fn func()) {
	objc.Main(func() { // the guard
		if !w.closed {
			fn()
		}
	})
}

// fail shows an error in the window's own header, which stands in for
// the main window's banner: the main window may be showing other results.
func (w *ResultsWindow) fail(what string, err error) {
	w.notify("✕ " + app.ExplainFailure(what, err).Summary())
}

// notifyError shows an error message in the window's header.
func (w *ResultsWindow) notifyError(msg string) {
	w.notify("✕ " + msg)
}

// notify shows an app message in the header for a few seconds: a
// results window has no status bar.
func (w *ResultsWindow) notify(msg string) {
	if w.closed {
		return
	}

	w.noticeGen++
	gen := w.noticeGen
	appkit.SetString(w.notice, msg)

	time.AfterFunc(resultsNoticeFor, func() {
		w.main(func() {
			if gen == w.noticeGen {
				appkit.SetString(w.notice, "")
			}
		})
	})
}

// onRunUpdate follows the shared run, or the picked statement's (the
// shares' watcher).
func (w *ResultsWindow) onRunUpdate(r *app.Run) {
	if r != w.run && r != w.pick.child {
		return
	}

	w.follow(r)
	w.pick.update(r, r == w.panes.Results.Current())

	if r == w.focusChild && r == w.panes.Results.Current() && w.panes.Results.FocusGrid(w.Window) {
		w.focusChild = nil
	}
}

// detachShown takes the shown run out of Results with the window's share
// of it (the job tree holds the script's run while a statement shows).
func (w *ResultsWindow) detachShown() *parked {
	r, release := w.panes.Results.Detach()
	if r == nil {
		return nil
	}

	return &parked{run: r, release: release}
}

// showHeld gives Results the script's run back, with the window's share.
func (w *ResultsWindow) showHeld(p *parked) {
	w.panes.Results.ShowShared(p.run, p.release)
	w.follow(p.run)
}

// openChild is a run of a statement's job, which the window owns through
// a share: the opener's runner makes it, the window follows it.
func (w *ResultsWindow) openChild(ref bq.JobRef) (*app.Run, func()) {
	r := w.shell.Runner.OpenJob(ref)

	release, err := r.Share(w.main, w.onRunUpdate)
	r.Release() // the window's share keeps it

	if err != nil {
		w.fail("Open statement", err)

		return r, nil
	}

	return r, release
}

func (w *ResultsWindow) showChild(r *app.Run, release func()) {
	w.panes.Results.ShowShared(r, release)
	w.follow(r)
}

// loadCreatedRows is Load Rows in the window: a run of the opener's
// runner reads the rows of the table r's CTAS created and shows instead
// of r, through the window's share of it. It takes r's place as the
// picked statement, or as the window's run.
func (w *ResultsWindow) loadCreatedRows(r *app.Run) {
	if r == nil || r != w.panes.Results.Current() || !app.CanLoadRows(r.Snapshot()) {
		return
	}

	next := w.shell.Runner.LoadCreatedRows(r)

	release, err := next.Share(w.main, w.onRunUpdate)
	next.Release() // the window's share keeps it

	if err != nil {
		w.fail("Load Rows", err)

		return
	}

	switch r {
	case w.pick.child:
		w.pick.child = next
	case w.run:
		w.run = next
	}

	w.panes.Results.ShowShared(next, release)
	w.follow(next)
}

func (w *ResultsWindow) showListing(parent *bigquery.Job, sc app.Script, state string, d stageDetails, v listingView) {
	w.panes.Script.show(parent, sc, state, w.shell.usage.Pricing(), d, v)
	w.syncTabs(app.RunSnapshot{})
}

func (w *ResultsWindow) hideListing() { w.panes.Script.hide() }

// showPast shows a past run's job; a window's tree lists no past runs,
// so it is never asked to.
func (w *ResultsWindow) showPast(r *app.Run, release func(), _ string, _ bool) {
	w.showChild(r, release)
}

// showGroupInfo shows a picked group's summary in the window's Job info.
func (w *ResultsWindow) showGroupInfo(sections []app.Section) {
	w.jobShown = "-group"
	w.panes.Job.ShowSections(sections)
}

// goToStatement moves the opener's editor to a statement.
// The window that opened this one has closed: no editor holds its query.
func (w *ResultsWindow) goToStatement(st app.Statement, sql string, run int) {
	if w.shell.closed {
		w.notify(noEditorForStatement)

		return
	}

	w.shell.goToStatement(st, sql, run)
}

// noEditorForStatement is a results window's answer to Go to Statement
// once the editor window that ran the script has closed.
const noEditorForStatement = "The editor window that ran this script is closed."

// revealStatement does nothing: the opener's editor follows its own job tree.
func (*ResultsWindow) revealStatement(*app.Statement, string, int) {}

// tintStatement does nothing: the opener's editor tints the statements
// its own job tree picks.
func (*ResultsWindow) tintStatement(*app.Statement, string, int) {}

// focusLineage does nothing: a results window has no lineage.
func (*ResultsWindow) focusLineage(*app.Statement, string, int) {}

// openWindow and copyJSON act through the window that opened this one.
// The opener may have closed: the App's live window opens it then.
func (w *ResultsWindow) openWindow(r *app.Run, ref bq.JobRef) {
	if r == nil {
		w.app.openJobWindow(w.shell.Runner, ref, w.shell)

		return
	}

	if s := w.app.liveShell(w.shell); s != nil {
		s.openResultsWindowFor(r, TabResults)
	}
}

// copyJSON reports in the window's own header.
func (w *ResultsWindow) copyJSON(ref bq.JobRef) {
	copyJobJSON(w.shell.scripts, ref, w.notify, func(err error) { w.fail(copyJobJSONTitle, err) })
}

// viewStatementResults is a listing row's View Results in the window.
func (w *ResultsWindow) viewStatementResults(stmt int) {
	w.pick.pickStatement(stmt)
	w.SelectTab(TabResults)
	w.focusChild = w.pick.child
}

// Summary is what the window's statement summary shows (smoke checks).
func (w *ResultsWindow) Summary() SummaryProbe { return w.panes.Results.Summary() }

// SummaryLine is the summary line above a CTAS's rows in the window
// (smoke checks).
func (w *ResultsWindow) SummaryLine() SummaryProbe { return w.panes.Results.SummaryLine() }

// JobList is the window's job tree (smoke checks).
func (w *ResultsWindow) JobList() *JobList { return w.pick.list }

// Shown is the run the window's Results shows (smoke checks).
func (w *ResultsWindow) Shown() *app.Run { return w.panes.Results.Current() }

// PlanRows is how many rows Exec Details lists (smoke checks).
func (w *ResultsWindow) PlanRows() int64 { return w.panes.Plan.Rows() }

// follow routes an update of the run to the Results pane, the header, the
// tabs, and only the currently selected tab; unselected tabs hydrate lazily
// when selected.
func (w *ResultsWindow) follow(r *app.Run) {
	w.panes.Results.Update(r)

	if r != w.panes.Results.Current() {
		return
	}

	snap := r.Snapshot()
	w.syncHeader(snap)
	w.syncTabs(snap)
	w.hydrateTab(w.tabs.Selected(), snap)
}

// hydrateTab updates tab i with snap when tab i is shown.
func (w *ResultsWindow) hydrateTab(i int, snap app.RunSnapshot) {
	switch i {
	case TabJSON:
		w.panes.JSON.Update(snap)
	case TabChart:
		r := w.panes.Results.Current()
		if r == nil {
			return
		}

		switch {
		case !w.chartShown:
			w.chartShown, w.chartRun = true, r
			w.panes.Chart.ShowPicked(r, w.chartPicks)
		case r != w.chartRun: // a picked statement, or the script again
			w.chartRun = r
			w.panes.Chart.ShowPicked(r, nil)
		default:
			w.panes.Chart.Update(r)
		}
	case TabPlan, TabGraph:
		w.panes.showJob(snap.JobDetails)
	case TabJob:
		w.loadJob(snap)
	}
}

func (w *ResultsWindow) syncHeader(snap app.RunSnapshot) {
	h := app.ResultsHeaderOf(snap)
	appkit.SetString(w.headLabel, h.Label)
	appkit.SetString(w.headValue, h.Value)
	appkit.SetIconEnabled(w.copyBtn, h.CanCopy)
}

// controls are the window's command states for its run.
func (w *ResultsWindow) controls() app.Controls {
	in := app.ControlInputs{}
	if snap, ok := w.panes.Results.Snapshot(); ok {
		in.Run = &snap
	}

	return app.ControlsFor(in)
}

func (w *ResultsWindow) syncTabs(app.RunSnapshot) {
	for _, i := range []int{TabPlan, TabGraph, TabJob} {
		w.tabs.SetEnabled(i, w.tabEnabled(i))
	}

	if !w.tabEnabled(w.tabs.Selected()) {
		w.SelectTab(TabResults)
	}
}

func (w *ResultsWindow) tabEnabled(i int) bool {
	c := w.controls()

	switch i {
	case TabPlan, TabGraph:
		return c.JobPlan
	case TabJob:
		return c.JobInfo
	}

	return i >= 0 && i < resultsTabCount
}

// SelectTab switches the window's tab; a disabled job tab shows Results.
func (w *ResultsWindow) SelectTab(i int) {
	if !w.tabEnabled(i) {
		i = TabResults
	}

	w.tabs.Select(i)

	w.deck.show(i)
	w.pick.list.fitSuperview() // the tab shown sets the tree's bound (see Shell.SelectTab)

	if snap, ok := w.panes.Results.Snapshot(); ok {
		w.hydrateTab(i, snap)
	}

	w.panes.Chart.SetVisible(i == TabChart)

	if i == TabGraph && w.panes.Statement != nil {
		objc.Msg(w.deck.views[i], "layoutSubtreeIfNeeded")
		w.panes.Statement.Revealed()
	}

	if i == TabResults || i == TabJSON {
		w.drawer.SyncRowForm(i == TabJSON)
	}
}

// loadJob loads Job info once the run has ended, the first time the tab
// shows it: opening a copy makes no network call.
func (w *ResultsWindow) loadJob(snap app.RunSnapshot) {
	if snap.State != app.RunDone && snap.State != app.RunFailed && snap.State != app.RunCancelled {
		return
	}

	if snap.Job == nil {
		if w.jobShown != "-" {
			w.jobShown = "-"
			w.panes.Job.Clear("This run has no BigQuery job (previews read tables directly).")
		}

		return
	}

	if w.jobShown != snap.Job.JobID {
		w.jobShown = snap.Job.JobID
		w.panes.Job.ShowJob(*snap.Job)
	}
}

// ClickCopy copies the header's job ID (or table, or query ID).
func (w *ResultsWindow) ClickCopy() {
	if snap, ok := w.panes.Results.Snapshot(); ok {
		if h := app.ResultsHeaderOf(snap); h.CanCopy {
			appkit.CopyToPasteboard(h.Value)
		}
	}
}

// Close releases the window's share of the run (the last owner frees its
// spill file) and its views. From windowWillClose:.
func (w *ResultsWindow) Close() {
	if w.closed {
		return
	}

	w.closed = true
	w.vim.close()
	w.run, w.chartRun, w.focusChild = nil, nil, nil
	w.pick.drop(nil)
	w.drawer.rows.Close()
	w.panes.closePanes()

	for _, c := range w.themeColors {
		objc.Release(c)
	}

	w.themeColors = nil

	a := w.app
	if i := slices.Index(a.results, w); i >= 0 {
		a.results = slices.Delete(a.results, i, i+1)
	}

	win := w.Window
	objc.Main(func() { // app-wide: after the window
		appkit.DetachContent(win)
		objc.Release(win)
	})
}

// closeResultsWindows closes every results window (the last editor window
// is closing: the app quits once no window is left).
func (a *App) closeResultsWindows() {
	for _, w := range slices.Clone(a.results) {
		objc.Msg(w.Window, "performClose:", objc.Nil)
	}
}

// Theme and zoom.

func (w *ResultsWindow) color(hex string) objc.ID {
	id := colorOf(hex)
	if id != objc.Nil {
		w.themeColors = append(w.themeColors, id)
	}

	return id
}

// restyle resolves the theme colors for the current appearance.
func (w *ResultsWindow) restyle() {
	a := w.app
	if a.Theme == nil || w.closed {
		return
	}

	for _, c := range w.themeColors {
		objc.Release(c)
	}

	w.themeColors = w.themeColors[:0]

	p := a.Theme.Palette(a.Dark())
	w.panes.applyPalette(p, w.color, sqlColors(p, w.color))
	w.drawer.rows.Recolor()
}

// applyTheme applies the theme's grid size at the window's zoom and its
// colors.
func (w *ResultsWindow) applyTheme() {
	w.applyZoom()
	w.drawer.rows.setFontFamily(w.app.fonts.results)
	w.restyle()
}

func (w *ResultsWindow) zoomBase() float64 {
	if w.app.Theme == nil {
		return 0
	}

	return w.app.Theme.Fonts.Grid(appkit.UIFontSize())
}

func (w *ResultsWindow) applyZoom() {
	if size := app.ZoomedSize(w.zoomBase(), w.zoom); size > 0 {
		w.panes.setGridFont(w.app.fonts.results, size)
	}
}

func (w *ResultsWindow) setZoom(level int) {
	if level != w.zoom {
		w.zoom = level
		w.applyZoom()
	}
}

func (w *ResultsWindow) stepZoom(dir int) {
	if base := w.zoomBase(); base > 0 {
		w.setZoom(app.StepZoom(base, w.zoom, dir))
	}
}

func (w *ResultsWindow) zoomScroll(dy float64) {
	steps := w.wheel.Scroll(dy)

	for ; steps > 0; steps-- {
		w.stepZoom(1)
	}

	for ; steps < 0; steps++ {
		w.stepZoom(-1)
	}
}

// zoomEnabled reports whether a zoom step in dir (0: Actual Size) would
// change the window's grids.
func (w *ResultsWindow) zoomEnabled(dir int) bool {
	if dir == 0 {
		return w.zoom != 0
	}

	base := w.zoomBase()

	return app.ZoomedSize(base, app.StepZoom(base, w.zoom, dir)) != app.ZoomedSize(base, w.zoom)
}

// Commands.

// runCommand runs a RoleResults command on the window.
func (w *ResultsWindow) runCommand(id string) {
	switch id {
	case "bqui.zoomIn":
		w.stepZoom(1)
	case "bqui.zoomOut":
		w.stepZoom(-1)
	case "bqui.actualSize":
		w.setZoom(0)
	case "bqui.vimHints":
		w.ShowVimHints()
	}
}

// ShowVimHints opens or toggles Hint Mode in this results window.
func (w *ResultsWindow) ShowVimHints() {
	if w != nil && !w.closed && w.vim != nil && w.app.vimCfg.Navigation && windowCanShowHints(w.Window) {
		w.vim.showHints()
	}
}

// commandEnabled validates a RoleResults command for the window.
func (w *ResultsWindow) commandEnabled(id string) bool {
	switch id {
	case "bqui.zoomIn":
		return w.zoomEnabled(1)
	case "bqui.zoomOut":
		return w.zoomEnabled(-1)
	case "bqui.actualSize":
		return w.zoomEnabled(0)
	case "bqui.vimHints":
		return w.app.vimCfg.Navigation && windowCanShowHints(w.Window)
	}

	return false
}

// handleKey runs the window's own commands (zoom). App commands go on to
// the menus; editor-window commands are consumed with a beep, so they
// never reach the editor window's menu items. Other keys (⌘C, ⌘W) are
// AppKit's.
func (w *ResultsWindow) handleKey(ev appkit.KeyEvent) bool {
	cands := app.KeyCandidates(ev.Chars, ev.Unshifted, app.ModsFromFlags(ev.Flags))
	if len(cands) == 0 || !cands[0].Dispatchable() {
		return false
	}

	_, ctx := focusContext(w.Window)
	if fr := objc.Msg(w.Window, "firstResponder"); fr == w.panes.Results.Table.View {
		ctx |= app.CtxResults
	}

	cmd, editor, ok := w.app.keys.keymap.Lookup(cands, ctx)
	if !ok || editor {
		return false
	}

	switch app.ResultsWindowRole(cmd) {
	case app.RoleApp:
		return false
	case app.RoleResults:
		if !ev.Repeat {
			if w.commandEnabled(cmd) {
				w.runCommand(cmd)
			} else {
				appkit.Beep()
			}
		}
	case app.RoleNone, app.RoleInspector:
		if !ev.Repeat {
			appkit.Beep()
		}
	}

	return true
}

// Smoke checks.

// Results is the window's Results pane (smoke checks).
func (w *ResultsWindow) Results() *ResultsPane { return w.panes.Results }

// JSON is the window's JSON pane (smoke checks).
func (w *ResultsWindow) JSON() *JSONPane { return w.panes.JSON }

// Chart is the window's Chart pane (smoke checks).
func (w *ResultsWindow) Chart() *ChartPane { return w.panes.Chart }

// Graph is the window's Execution graph pane (smoke checks).
func (w *ResultsWindow) Graph() *GraphPane { return w.panes.Graph }

// GraphTabRestored reports whether the Exec Graph tab has had a width and
// placed its panes (smoke checks).
func (w *ResultsWindow) GraphTabRestored() bool { return w.panes.GraphTab.Restored() }

// StatementWidth is the Exec Graph statement pane's width (smoke checks).
func (w *ResultsWindow) StatementWidth() float64 { return w.panes.GraphTab.StatementWidth() }

// StatementFolded reports whether the Exec Graph statement pane is folded
// (smoke checks).
func (w *ResultsWindow) StatementFolded() bool { return w.panes.GraphTab.Folded() }

// SetStatementWidth moves the Exec Graph statement pane's divider (smoke
// checks).
func (w *ResultsWindow) SetStatementWidth(width float64) {
	w.panes.GraphTab.SetStatementWidth(width)
}

// Statement is the window's Exec Graph statement pane (smoke checks).
func (w *ResultsWindow) Statement() *StatementPane { return w.panes.Statement }

// Run is the run the window shows (smoke checks).
func (w *ResultsWindow) Run() *app.Run { return w.run }

// CopyButton is the header's copy button (smoke checks).
func (w *ResultsWindow) CopyButton() objc.ID { return w.copyBtn }

// Title is the window title (smoke checks).
func (w *ResultsWindow) Title() string { return objc.GoString(objc.Msg(w.Window, "title")) }

// Header is what the header shows (smoke checks).
func (w *ResultsWindow) Header() app.ResultsHeader {
	return app.ResultsHeader{
		Label: appkit.StringValue(w.headLabel), Value: appkit.StringValue(w.headValue),
		CanCopy: objc.Send[bool](w.copyBtn, "isEnabled"),
	}
}

// TabLabels are the tabs' labels (smoke checks).
func (w *ResultsWindow) TabLabels() []string {
	out := make([]string, w.tabs.SegmentCount())
	for i := range out {
		out[i] = w.tabs.SegmentLabel(i)
	}

	return out
}

// TabEnabled reports whether tab i can be chosen (smoke checks).
func (w *ResultsWindow) TabEnabled(i int) bool { return w.tabs.Enabled(i) }

// Selected is the selected tab (smoke checks).
func (w *ResultsWindow) Selected() int { return w.tabs.Selected() }

// DrawerOpen reports whether the row drawer shows (smoke checks).
func (w *ResultsWindow) DrawerOpen() bool { return w.drawer.open() }

// DrawerTitle is the drawer's title (smoke checks).
func (w *ResultsWindow) DrawerTitle() string { return appkit.StringValue(w.drawer.title) }

// DrawerShowsJSON reports whether the drawer shows its row as JSON
// (smoke checks).
func (w *ResultsWindow) DrawerShowsJSON() bool { return w.drawer.rows.ShowsJSON() }

// ZoomLevel is the window's grid zoom level (smoke checks).
func (w *ResultsWindow) ZoomLevel() int { return w.zoom }

// Notice is the header's message (smoke checks).
func (w *ResultsWindow) Notice() string { return appkit.StringValue(w.notice) }

// Closed reports whether the window was closed (smoke checks).
func (w *ResultsWindow) Closed() bool { return w.closed }

// HandleKey offers a key to the window as its key handler (smoke checks).
func (w *ResultsWindow) HandleKey(ev appkit.KeyEvent) bool { return w.handleKey(ev) }

// rowDrawer is a secondary window's row inspector: the row a double-click
// or a JSON selection opened, with a title and a copy button. It never
// uses the main window's inspector.
type rowDrawer struct {
	split                  objc.ID
	view                   objc.ID
	title, subtitle, place objc.ID
	copyBtn                objc.ID
	rows                   *rowInspector
}

var _ rowSink = (*rowDrawer)(nil)

func newRowDrawer(o rowInspectorOptions) *rowDrawer {
	d := &rowDrawer{}
	d.rows = newRowInspector(o)

	d.title = appkit.WrappingLabel("Row", 0)
	objc.Msg(d.title, "setFont:", objc.Msg(objc.Cls("NSFont"), "boldSystemFontOfSize:", appkit.UISize(inspectorTitleSize)))
	d.subtitle = appkit.WrappingLabel("", 0)
	objc.Msg(d.subtitle, "setTextColor:", objc.Msg(objc.Cls("NSColor"), "secondaryLabelColor"))
	d.copyBtn = appkit.IconButton(copyIcon, copyRowTip, d.rows.Copy)
	d.place = appkit.SecondaryLabel(drawerPlaceholder)
	appkit.SetHuggingPriority(d.title, 0, hugLowest)

	d.view = appkit.NewView()
	body := appkit.NewView()

	for _, v := range []objc.ID{d.title, d.copyBtn, d.subtitle, body} {
		appkit.UseAutoLayout(v)
		objc.Msg(d.view, "addSubview:", v)
	}

	appkit.AddFilling(body, d.rows.View(), 0)
	appkit.AddCenteredWrapping(body, d.place, inspectorCenteredInset)

	lead, trail := appkit.Anchor(d.view, "leadingAnchor"), appkit.Anchor(d.view, "trailingAnchor")
	appkit.Activate(
		appkit.Equal(appkit.Anchor(d.title, "topAnchor"), appkit.Anchor(d.view, "topAnchor"), inspectorInset),
		appkit.Equal(appkit.Anchor(d.title, "leadingAnchor"), lead, inspectorInset),
		appkit.Equal(appkit.Anchor(d.title, "trailingAnchor"), appkit.Anchor(d.copyBtn, "leadingAnchor"), -copyGap),
		appkit.Equal(appkit.Anchor(d.copyBtn, "firstBaselineAnchor"), appkit.Anchor(d.title, "firstBaselineAnchor"), 0),
		appkit.Equal(appkit.Anchor(d.copyBtn, "trailingAnchor"), trail, -inspectorInset),
		appkit.Equal(appkit.Anchor(d.subtitle, "topAnchor"), appkit.Anchor(d.title, "bottomAnchor"), subtitleGap),
		appkit.Equal(appkit.Anchor(d.subtitle, "leadingAnchor"), lead, inspectorInset),
		appkit.Equal(appkit.Anchor(d.subtitle, "trailingAnchor"), trail, -inspectorInset),
		appkit.Equal(appkit.Anchor(body, "topAnchor"), appkit.Anchor(d.subtitle, "bottomAnchor"), 8),
		appkit.Equal(appkit.Anchor(body, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(body, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(body, "bottomAnchor"), appkit.Anchor(d.view, "bottomAnchor"), 0),
	)

	d.heading()

	return d
}

// heading shows the shown row's title, or the placeholder.
func (d *rowDrawer) heading() {
	title, subtitle := d.rows.Heading()
	has := d.rows.HasRow()

	if !has {
		title = "No row"
	}

	appkit.SetString(d.title, title)
	appkit.SetString(d.subtitle, subtitle)
	appkit.SetHidden(d.copyBtn, !has)
	appkit.SetHidden(d.place, has)
	appkit.SetHidden(d.rows.View(), !has)

	if has {
		appkit.SetIconTip(d.copyBtn, copyIcon, d.rows.CopyTip())
	}
}

func (d *rowDrawer) addVimTargets(c *targetCollector, viewport bool) {
	if c.full() || d == nil || !d.open() {
		return
	}

	if viewport {
		if d.rows != nil {
			c.addOutlineTargets(d.rows.values)
		}

		return
	}

	c.addButton(d.copyBtn)
}

// item is the drawer's split view item.
func (d *rowDrawer) item() objc.ID {
	if d.split == objc.Nil {
		return objc.Nil
	}

	items := objc.ArrayItems(objc.Msg(d.split, "splitViewItems"))
	if len(items) < 2 {
		return objc.Nil
	}

	return items[1]
}

func (d *rowDrawer) open() bool {
	it := d.item()

	return it != objc.Nil && !objc.Send[bool](it, "isCollapsed")
}

// reveal uncollapses the drawer: the window inspects a row.
func (d *rowDrawer) reveal() {
	if it := d.item(); it != objc.Nil && objc.Send[bool](it, "isCollapsed") {
		objc.Msg(it, "setCollapsed:", false)
	}
}

func (d *rowDrawer) collapse() {
	if it := d.item(); it != objc.Nil && !objc.Send[bool](it, "isCollapsed") {
		objc.Msg(it, "setCollapsed:", true)
	}
}

// ShowRow implements rowSink: a row as a value tree.
func (d *rowDrawer) ShowRow(fields []results.Field, row []any, index int64, focus string) {
	d.rows.ShowTree(fields, row, index, focus)
	d.heading()
	d.reveal()
}

// ShowRowJSON implements rowSink: a row as indented JSON.
func (d *rowDrawer) ShowRowJSON(fields []results.Field, row []any, index int64) {
	d.rows.ShowJSON(fields, row, index)
	d.heading()
	d.reveal()
}

// SyncRowForm implements rowSink: the shown row follows the tab between
// JSON and Results, without opening a closed drawer.
func (d *rowDrawer) SyncRowForm(asJSON bool) {
	r := d.rows.Shown()
	if r == nil || r.asJSON == asJSON {
		return
	}

	if asJSON {
		d.rows.ShowJSON(r.fields, r.row, r.index)
		d.rows.Shown().focus = r.focus
	} else {
		d.rows.ShowTree(r.fields, r.row, r.index, r.focus)
	}

	d.heading()
}

// ForgetRow implements rowSink.
func (d *rowDrawer) ForgetRow() { d.rows.Forget() }

// ShowsResultRow implements rowSink.
func (d *rowDrawer) ShowsResultRow(index int64) bool { return d.rows.ShowsResultRow(index) }

// JSONColumns implements rowSink.
func (d *rowDrawer) JSONColumns() int { return d.rows.JSONColumns() }
