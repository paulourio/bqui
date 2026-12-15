//go:build darwin

package ui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/sqlorder"
)

const (
	colMinWidth         = 48.0
	colMaxWidth         = 360.0
	colPadding          = 18.0
	statusInset         = 10.0
	tickInterval        = 200 * time.Millisecond
	colPrefix           = "c"
	statusFontSize      = 11.0
	defaultGridFontSize = 12.0
)

// ResultsPane shows the current run: a status line over the result grid.
type ResultsPane struct {
	View  objc.ID
	Table *appkit.Table

	// Inspect receives a double-clicked row and the clicked value's path.
	Inspect func(fields []results.Field, row []any, index int64, path string)
	// ExportMenu builds the Export submenu for the context menu.
	ExportMenu func() appkit.MenuItem
	// RowMenu gives the context menu's first items for a right-click on
	// table line row (nil: none), such as the Partitions tab's Query
	// Partitions.
	RowMenu func(row int) []appkit.MenuItem
	// OpenInExcel opens the results in Excel, as an Excel Table when
	// formatted (nil: no Open in Excel entries).
	OpenInExcel func(formatted bool)
	// Explain explains a failed run for the banner (nil: app.Explain).
	Explain func(app.RunSnapshot) app.Problem
	// Banner explains failures (red box under the status line).
	Banner   *appkit.Banner
	bannerID int // ID of the run whose failure the banner showed (0: none)
	noteID   int // ID of the run whose note the banner showed (0: none)
	// NullColor and NumberColor come from the theme (nil = system colors).
	NullColor, NumberColor objc.ID
	// OnZoomScroll receives a ⌘-scroll over the grid in points (positive
	// zooms in).
	OnZoomScroll func(dy float64)
	// Notify shows an informational app message (nil: dropped);
	// NotifyError shows an error message such as a refused copy or failed
	// style load (nil: falls back to Notify).
	Notify      func(string)
	NotifyError func(string)
	// Fail shows an error: what failed and why (nil: Notify with both).
	Fail func(what string, err error)
	// ExportAs gives the title and action of the Export as button at the
	// end of the status line (nil: no button, as in the preview pane).
	ExportAs func() (title string, run func())
	// Server sorts results too large to sort on this Mac (nil: no server
	// tier, as in the preview pane).
	Server ServerSorter
	// Deriver adds derived columns over a finished job's result table (nil:
	// disabled, as in preview panes and detached results windows).
	Deriver ColumnDeriver
	// OnSortEdit is told of each ▲ or ▼ sort that goes ahead, with
	// whether a sort job runs it, so the Shell can write the order into
	// the query (nil: none).
	OnSortEdit func(col results.Column, desc, onServer bool)
	// OnDeriveEdit rewrites the editor query for a newly added derived column.
	OnDeriveEdit func(spec sqlorder.ExtendSpec)
	// OnDerivePromote notifies the Shell when a derived job becomes the shown run.
	OnDerivePromote func(prevID int, r *app.Run)
	// OnInferOrderBy reads the editor run's latest SQL for ORDER BY inference.
	OnInferOrderBy func() string
	// OnDeriveState notifies the Shell when a derived-column operation starts or ends.
	OnDeriveState func()
	// OpenWindow opens the results in a new window (nil: no menu item, as
	// in the preview pane and a results window).
	OpenWindow func()
	// OnServerOrder is told when the results go back to the server's
	// order (nil: none).
	OnServerOrder func()
	// PreviewObject and ShowInExplorer act on the object a statement
	// summary names (nil: that button stays hidden, as in the preview
	// pane and a results window).
	PreviewObject, ShowInExplorer func(app.ObjectInfo)
	// LoadRows reads the shown CTAS's created table (Load Rows); nil
	// leaves the button hidden, as in a results window.
	LoadRows func(*app.Run)
	// onStyles is told when the column styles shown change (nil: none);
	// the chart beside the grid follows their number formats and titles.
	onStyles func()
	// prompt asks for a column's new name (nil: appkit.Prompt; tests
	// answer it).
	prompt func(message, info, value string) (string, bool)

	status, empty objc.ID
	// waiting is the run's status, centered, while it has no rows yet;
	// the status line over the grid is hidden meanwhile.
	waiting objc.ID
	// onStatus receives each status the pane shows, with the run's
	// state, so the JSON view shows the same text (nil: none). Text is
	// "" when the pane shows no run.
	onStatus func(text string, st app.RunState)

	// summary replaces the grid for a statement without rows
	// (results_summary_darwin.go).
	summary *summaryView
	// summaryLine is the summary as one line above a CTAS's rows.
	summaryLine *summaryView

	// pastRun offers the open query's last recorded run under the empty
	// text (SetPastRun); pastOpen shows its results.
	pastRun  objc.ID
	pastOpen func()

	src     *gridSource
	run     *app.Run
	release func() // gives up the pane's ownership of run (nil: none)
	snap    app.RunSnapshot
	// grid is the grid on screen: run's, or a server sort's while it
	// shows (sort.base then holds run's).
	grid    *results.Grid
	cols    []results.Column
	gutterW float64 // the gutter width last applied
	lines   int64
	// fontSize and fontFamily are the cell font the gutter was sized for.
	fontSize   float64
	fontFamily string

	post     func(func()) // the window's main-thread dispatch (Shell.main)
	jsonCols int          // Copy Row as Indented JSON's layout width ([ui.results] json_width)
	pricing  app.Pricing  // slot-time price and currency for finished job status ([ui.usage])
	ticking  bool
	asking   bool // a FetchMore is queued
	problem  bool // the banner shows an app error (ShowProblem), not the run's

	// Column presentation (results_columns_darwin.go): the formats and
	// alignment of the shown results' columns, and their background
	// colour scales (results_background_darwin.go).
	style  columnStyles
	scales columnScales
	// sort is the shown order of the rows (results_sort_darwin.go), and
	// confirmSort answers a server sort's cost question instead of the
	// alert (smoke checks; nil: the alert).
	sort        resultSort
	confirmSort func(billed int64) bool
	// derive is the active Add Column to Right popover, dry-run, or job.
	derive        resultDerive
	confirmDerive func(billed int64) bool
	noPopoverAnim bool
	// sortLimits bound the sort on this Mac (zero: results.DefaultSortLimits;
	// tests lower them to reach the server tier with fewer rows).
	sortLimits results.SortLimits
	// sample says when a Copy All or export holds only the loaded rows
	// (sample_darwin.go).
	sample *sampleNote
	// exportButton is the Export as <format>… titled icon button (see
	// ExportAs), and exportTitle its title.
	exportButton objc.ID
	exportTitle  string
	// exportTitleW is the button's width with its title; exportCompact
	// and statusCut are the forms fitStatusLine chose (glyph alone,
	// one-line status).
	exportTitleW  float64
	exportCompact bool
	statusCut     bool
}

// newResultsPane builds a results pane whose deferred work goes through
// post (Shell.main).
func newResultsPane(post func(func())) *ResultsPane {
	p := &ResultsPane{post: post, jsonCols: results.DefaultColumns}
	p.src = &gridSource{p: p}

	p.Table = appkit.NewTable(p.src, appkit.TableOptions{
		CopyAction: func() { p.copySelected(app.CopyTSV, -1) }, Menu: p.menu, OnDoubleClick: p.inspectLine,
		HeaderMenu: p.headerMenu, OnHeaderClick: p.sortClicked,
		// A click selects a cell; the row numbers select whole lines.
		CellSelection: true, RowHeader: gutterID,
		// Columns fit the header and the first lines as they arrive.
		AutoFit: true, Fit: appkit.FitLimits{Pad: colPadding, Min: colMinWidth, Max: colMaxWidth},
		OnCommandScroll: func(dy float64, precise bool) {
			if p.OnZoomScroll != nil {
				p.OnZoomScroll(wheelPoints(dy, precise))
			}
		},
	})
	p.fontSize = p.Table.FontSize()
	p.status = appkit.WrappingLabel("", statusFontSize)
	objc.Msg(p.status, "setTextColor:", objc.Msg(objc.Cls("NSColor"), "secondaryLabelColor"))

	// The Export as button hugs its title at the end of the status line;
	// the status wraps in what is left, except where fitStatusLine makes
	// the line narrow.
	p.exportButton = appkit.TitledIconButton(exportIcon, "", p.clickExport)
	appkit.SetHuggingPriority(p.exportButton, appkit.OrientHorizontal, appkit.PriorityRequired)
	appkit.SetCompressionResistance(p.exportButton, appkit.OrientHorizontal, appkit.PriorityRequired)
	appkit.SetHidden(p.exportButton, true)
	p.empty = appkit.SecondaryLabel(runPlaceholder("⌘↩"))

	p.Banner = appkit.NewScrollableBanner()
	p.sample = newSampleNote(0)

	preview := func(t app.StatementTarget) {
		if f := p.PreviewObject; f != nil {
			f(t.Info)
		}
	}
	reveal := func(t app.StatementTarget) {
		if f := p.ShowInExplorer; f != nil {
			f(t.Info)
		}
	}
	p.summaryLine = newSummaryView(preview, reveal, nil, true)

	// Status line, a CTAS's summary line, sample note and error banner
	// (hidden unless they apply), grid. The stack drops hidden views from
	// the layout.
	top := appkit.VStack(6, statusInset, appkit.HStack(8, p.status, p.exportButton), p.summaryLine.View, p.sample.View, p.Banner.View)
	p.View = appkit.NewView()
	appkit.OnFrameChange(p.View, p.fitStatusLine)

	for _, v := range []objc.ID{top, p.Table.Scroll} {
		appkit.UseAutoLayout(v)
		objc.Msg(p.View, "addSubview:", v)
	}

	appkit.AddCenteredWrapping(p.View, p.empty, 16)

	p.summary = newSummaryView(preview, reveal, func() {
		if f, r := p.LoadRows, p.run; f != nil && r != nil {
			f(r)
		}
	}, false)
	p.summary.place(p.View, top)
	p.waiting = appkit.SecondaryLabel("")
	appkit.AddCenteredWrapping(p.View, p.waiting, 16)
	appkit.SetHidden(p.waiting, true)

	p.pastRun = appkit.LinkButton(func() {
		if open := p.pastOpen; open != nil {
			open()
		}
	})
	appkit.UseAutoLayout(p.pastRun)
	objc.Msg(p.View, "addSubview:", p.pastRun)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(p.pastRun, "centerXAnchor"), appkit.Anchor(p.View, "centerXAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.pastRun, "topAnchor"), appkit.Anchor(p.empty, "bottomAnchor"), 6),
	)
	appkit.SetHidden(p.pastRun, true)

	lead, trail := appkit.Anchor(p.View, "leadingAnchor"), appkit.Anchor(p.View, "trailingAnchor")
	appkit.Activate(
		appkit.Equal(appkit.Anchor(top, "topAnchor"), appkit.Anchor(p.View, "topAnchor"), 6),
		appkit.Equal(appkit.Anchor(top, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(top, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(p.Table.Scroll, "topAnchor"), appkit.Anchor(top, "bottomAnchor"), 6),
		appkit.Equal(appkit.Anchor(p.Table.Scroll, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(p.Table.Scroll, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(p.Table.Scroll, "bottomAnchor"), appkit.Anchor(p.View, "bottomAnchor"), 0),
	)

	appkit.SetHidden(p.Table.Scroll, true)

	return p
}

// Show switches to a new run the pane's window started: the pane takes
// over the run's creator ownership (app.Run.Release gives it up). The
// previous run is released; its last owner closes it off the main thread.
func (p *ResultsPane) Show(r *app.Run) { p.show(r, r.Release) }

// ShowShared switches to a run another window started, through a share
// of it (app.Run.Share); release gives the share up.
// When the pane already shows r, it already owns it: the extra share is
// given up at once, so the run's owners can still reach zero.
func (p *ResultsPane) ShowShared(r *app.Run, release func()) {
	if p.run == r && release != nil {
		release()
		release = nil
	}

	p.show(r, release)
}

// dropRun gives up the shown run's ownership. It never blocks.
func (p *ResultsPane) dropRun() {
	if rel := p.release; rel != nil {
		p.release = nil
		rel()
	}
}

func (p *ResultsPane) show(r *app.Run, release func()) {
	if p.run != r {
		p.dropRun()
		p.release = release
	}

	p.run, p.grid, p.cols, p.lines, p.fontSize, p.problem = r, nil, nil, 0, p.Table.FontSize(), false
	p.SetPastRun("", nil)
	p.dropDerive()
	p.dropSort()
	p.src.forget()
	p.Table.SetColumns(nil)
	p.Table.Reload()
	appkit.SetHidden(p.Table.Scroll, true)
	appkit.SetHidden(p.empty, true)
	p.Banner.Hide()
	p.sample.Set("")
	p.Update(r)
}

// ShowProblem shows an explained app error (not the run's): the banner
// with details and what to do, over the status line, until the next run
// or ClearProblem.
func (p *ResultsPane) ShowProblem(pr app.Problem) {
	p.problem = true

	// The banner says it all; the status line keeps the text for checks.
	appkit.SetString(p.status, "✕ "+pr.Title)
	appkit.SetHidden(p.status, true)
	appkit.SetHidden(p.waiting, true)
	appkit.SetHidden(p.empty, true)
	appkit.SetHidden(p.pastRun, true)
	p.Banner.ShowStyled(pr.Title, pr.Detail, pr.Hint, pr.Warning)
	p.syncSummary()
}

// RefreshFailure explains run id's failure again in the banner it already
// shows (the error moved in the editor). An app error shown over it, or
// another run, is left alone.
func (p *ResultsPane) RefreshFailure(id int) {
	if p.problem || p.run == nil || p.snap.ID != id || p.bannerID != id || p.snap.State != app.RunFailed {
		return
	}

	pr := app.Explain(p.snap.Err)
	if p.Explain != nil {
		pr = p.Explain(p.snap)
	}

	p.Banner.ShowStyled(pr.Title, pr.Detail, pr.Hint, pr.Warning)
}

// ClearProblem hides an app error ShowProblem left up and shows the run's
// status again, with the run's own failure banner or note if it had one.
func (p *ResultsPane) ClearProblem() {
	if !p.problem {
		return
	}

	p.problem = false
	p.Banner.Hide()
	p.syncSummary()

	if p.run != nil {
		p.bannerID, p.noteID = 0, 0 // let the run show its own banner again
		p.setStatus()
		p.showNote()

		return
	}

	p.showStatus("", 0)
	appkit.SetHidden(p.empty, false)
	appkit.SetHidden(p.pastRun, p.pastOpen == nil)
}

// Reset releases and forgets the current run (the pane shows its empty
// text). The run stops once no other owner keeps it.
func (p *ResultsPane) Reset() {
	if _, release := p.Detach(); release != nil {
		release()
	}
}

// Detach empties the pane like Reset but hands over its run instead of
// releasing it: it returns the run (nil if none) and the pane's ownership
// of it (release; nil if none), which the caller now holds and must give
// up, or hand back by showing the run again (Show takes the creator's
// ownership: query panes hand a parked run back that way).
func (p *ResultsPane) Detach() (*app.Run, func()) {
	old, release := p.run, p.release
	p.release = nil

	// The snapshot holds the grid, its caches and the first page: drop it
	// so the pane does not keep the last run alive.
	p.run, p.snap, p.grid, p.cols, p.lines, p.problem = nil, app.RunSnapshot{}, nil, nil, 0, false
	p.dropDerive()
	p.dropSort()
	p.src.forget()
	p.Table.SetColumns(nil)
	p.Table.Reload()
	appkit.SetHidden(p.Table.Scroll, true)
	p.Banner.Hide()
	p.sample.Set("")
	p.SyncExportButton()
	p.syncSummary()
	p.showStatus("", 0)
	appkit.SetHidden(p.empty, false)

	return old, release
}

// SetPastRun offers a recorded run under the empty text: note describes
// it and open shows its results. An empty note or nil open, or a run shown
// meanwhile, hides the offer.
func (p *ResultsPane) SetPastRun(note string, open func()) {
	if note == "" || open == nil || p.run != nil {
		p.pastOpen = nil
		appkit.SetHidden(p.pastRun, true)

		return
	}

	p.pastOpen = open
	appkit.SetLinkTitle(p.pastRun, note+" — Show Results")
	appkit.SetHidden(p.pastRun, false)
}

// PastRunView returns the past-run link (smoke checks).
func (p *ResultsPane) PastRunView() objc.ID { return p.pastRun }

// SetEmptyText changes the text shown before anything runs.
func (p *ResultsPane) SetEmptyText(text string) { appkit.SetString(p.empty, text) }

// FocusGrid puts the focus in the grid, or on the statement summary of
// a run without rows; false when neither shows yet.
func (p *ResultsPane) FocusGrid(window objc.ID) bool {
	switch {
	case window == objc.Nil || p.run == nil:
		return false
	case p.grid != nil:
		return objc.Send[bool](window, "makeFirstResponder:", p.Table.View)
	case !viewHidden(p.summary.View):
		// A selectable label takes the focus through its field editor.
		objc.Msg(p.summary.object, "selectText:", objc.Nil)

		return p.Focused(window) == "summary"
	}

	return false
}

// Focused says what of the pane holds window's focus: "grid",
// "summary" (its object name, through the field editor) or "" (smoke
// checks).
func (p *ResultsPane) Focused(window objc.ID) string {
	fr := objc.Msg(window, "firstResponder")

	switch {
	case fr == objc.Nil:
		return ""
	case fr == p.Table.View:
		return "grid"
	case fr == p.summary.object,
		objc.Send[bool](fr, "isKindOfClass:", objc.Cls("NSTextView")) && objc.Msg(fr, "delegate") == p.summary.object:
		return "summary"
	}

	return ""
}

// Current returns the run being shown (nil before the first run).
func (p *ResultsPane) Current() *app.Run { return p.run }

// Snapshot returns the shown run's state as of its last update; false
// when no run is shown.
func (p *ResultsPane) Snapshot() (app.RunSnapshot, bool) { return p.snap, p.run != nil }

// StatusText returns the status line (smoke checks).
func (p *ResultsPane) StatusText() string { return objc.GoString(objc.Msg(p.status, "stringValue")) }

// StatusView returns the status label (smoke checks).
func (p *ResultsPane) StatusView() objc.ID { return p.status }

// WaitingView returns the label that centers an active run's status
// while it has no rows (smoke checks).
func (p *ResultsPane) WaitingView() objc.ID { return p.waiting }

// EmptyView returns the empty placeholder label (smoke checks).
func (p *ResultsPane) EmptyView() objc.ID { return p.empty }

// Update refreshes the pane for r, the shown run or its server sort's
// (main thread; stale runs are ignored).
func (p *ResultsPane) Update(r *app.Run) {
	if r != p.run {
		p.updateAuxRun(r)

		return
	}

	p.snap = r.Snapshot()

	gridAdded := p.snap.Grid != nil && p.grid == nil
	if gridAdded {
		p.grid = p.snap.Grid
		p.cols = p.grid.Columns()
		p.fontSize = p.Table.FontSize()
		appkit.SetHidden(p.Table.Scroll, false)
		p.startQueryOrder()
	}

	if p.grid != nil {
		if !gridAdded {
			p.checkFontSize(true)
		}

		_, lines, _ := p.grid.Size()
		switch {
		case gridAdded:
			p.lines = lines
			p.syncDecimalAlign()
			p.Table.SetColumns(p.columns())
			p.Table.Reload()
			p.Table.ScrollToTop()
		case lines != p.lines:
			first := p.lines == 0
			p.lines = lines
			decChanged := p.syncDecimalAlign()

			// The table refits while its sample of lines fills.
			p.Table.NoteRowsChanged()

			if decChanged {
				p.Table.Redraw()
			}

			if first {
				p.Table.ScrollToTop()
			}
		}

		if !gridAdded {
			p.syncGutter()
		}
	}

	p.setStatus()
	p.SyncExportButton()
	p.showNote()
	p.syncSummary()
	p.tick()
	p.syncScales()
	p.continueSort()
}

func (p *ResultsPane) updateAuxRun(r *app.Run) {
	if r == nil {
		return
	}

	switch r {
	case p.sort.job:
		p.jobUpdate(r)
	case p.derive.job:
		p.deriveUpdate(r)
	}
}

// showNote shows a finished run's neutral note (a table without columns)
// in the quiet banner style, once per run.
func (p *ResultsPane) showNote() {
	if p.snap.State != app.RunDone || p.snap.Note == "" || p.noteID == p.snap.ID {
		return
	}

	p.noteID = p.snap.ID
	p.Banner.ShowNote(p.snap.Note, "", "")
	appkit.SetHidden(p.empty, true)
}

// NoteShown returns the banner's title and whether it shows in the quiet
// note style (smoke checks).
func (p *ResultsPane) NoteShown() (title string, quiet bool) {
	title, _, _ = p.Banner.Text()

	return title, p.Banner.Visible() && p.Banner.Quiet()
}

// tick keeps the elapsed time moving while the run is active.
func (p *ResultsPane) tick() {
	active := p.snap.State == app.RunRunning || p.snap.State == app.RunFetching
	if !active || p.ticking {
		return
	}

	p.ticking = true
	r := p.run

	time.AfterFunc(tickInterval, func() {
		p.post(func() {
			p.ticking = false

			// A run that finished meanwhile was already rendered; updating
			// again could cover an app error shown since (ShowProblem).
			if r == p.run && (p.snap.State == app.RunRunning || p.snap.State == app.RunFetching) {
				p.Update(r)
			}
		})
	})
}

func (p *ResultsPane) setStatus() {
	s := p.snap
	color := "secondaryLabelColor"

	var text string

	switch s.State {
	case app.RunRunning:
		if s.LoadsRows {
			text = "Loading rows… " + seconds(s.Elapsed)
		} else {
			text = "Running… " + seconds(s.Elapsed)
			if s.Stages > 0 {
				text += fmt.Sprintf(" · %d/%d stages", s.StagesDone, s.Stages)
			}

			if s.SlotMs > 0 {
				text += " · " + p.slotText(s.SlotMs)
			}

			if s.Job != nil {
				text += " · " + s.Job.JobID
			}
		}
	case app.RunFetching:
		rows, _, _ := p.grid.Size()
		text = fmt.Sprintf("Loading results… %s rows · %s", app.Count(uint64(rows)), seconds(s.Elapsed)) //nolint:gosec // non-negative
		if sorting := p.sortStatus(); sorting != "" {
			text += " · " + sorting
		}
	case app.RunDone:
		text = p.doneText()
	case app.RunFailed:
		// Once per run: later updates must not cover an app error
		// shown since.
		if p.bannerID != s.ID {
			p.bannerID, p.problem = s.ID, false
			pr := app.Explain(s.Err)
			if p.Explain != nil {
				pr = p.Explain(s)
			}

			p.Banner.ShowStyled(pr.Title, pr.Detail, pr.Hint, pr.Warning)
		}

		text = "Failed after " + seconds(s.Elapsed)
	case app.RunCancelled:
		text = "Cancelled after " + seconds(s.Elapsed)
	}

	objc.Msg(p.status, "setTextColor:", objc.Msg(objc.Cls("NSColor"), color))
	p.showStatus(text, s.State)
}

// showStatus shows a run's status text: centered while the run is
// active and has no rows yet, else on the line over the grid. The JSON
// view is given the same text (onStatus).
func (p *ResultsPane) showStatus(text string, st app.RunState) {
	waiting := text != "" && p.grid == nil && (st == app.RunRunning || st == app.RunFetching)

	appkit.SetString(p.status, text)
	appkit.SetHidden(p.status, waiting)
	appkit.SetString(p.waiting, text)
	appkit.SetHidden(p.waiting, !waiting)
	p.fitStatusLine()

	if p.onStatus != nil {
		p.onStatus(text, st)
	}
}

func (p *ResultsPane) doneText() string {
	s := p.snap
	parts := []string{}

	if s.Kind == "preview" {
		parts = append(parts, s.Title)
	}

	// A server sort's job opened as a result (from Runs, History or a
	// restore) says what it is: its rows are another run's, sorted.
	if label, ok := app.ResortLabel(runSQL(s)); ok {
		parts = append(parts, label)
	} else if label, ok := app.DeriveLabel(runSQL(s)); ok {
		parts = append(parts, label)
	}

	if p.grid != nil {
		rows := p.rowsText()

		// A CTAS's created rows: the statement first ("✓ CREATE TABLE ·
		// 12 rows").
		if s.Summary != nil && len(rows) > 0 {
			parts = append(parts, "✓ "+s.Summary.Head)
			rows[0] = strings.TrimPrefix(rows[0], "✓ ")
		}

		parts = append(parts, rows...)

		if sorting := p.sortStatus(); sorting != "" {
			parts = append(parts, sorting)
		}

		if deriving := p.deriveStatus(); deriving != "" {
			parts = append(parts, deriving)
		}
	} else if res := s.Result; res != nil {
		switch {
		case s.Summary != nil:
			parts = append(parts, "✓ "+s.Summary.Head)
		case res.DMLAffected > 0:
			parts = append(parts, fmt.Sprintf("✓ %s rows affected", app.Count(uint64(res.DMLAffected))))
		case res.Statement != "":
			parts = append(parts, "✓ "+app.StatementTitle(res.Statement)+" completed")
		default:
			parts = append(parts, "✓ completed")
		}
	}

	// Bytes billed are left out: they price on-demand runs only, while the
	// slot time's cost below prices every run.
	if res := s.Result; res != nil {
		if res.BytesProc > 0 {
			parts = append(parts, noBreak(app.Bytes(res.BytesProc))+"\u00a0read")
		}

		if res.CacheHit {
			parts = append(parts, "cached")
		}
	}

	if s.SlotMs > 0 {
		parts = append(parts, p.slotText(s.SlotMs))
	}

	parts = append(parts, seconds(s.Elapsed))

	return strings.Join(parts, " · ")
}

// slotText is a job's slot time so far, with its cost as a second part
// when the slot-hour price is set: "3.2 slot-s · <$0.01".
func (p *ResultsPane) slotText(slotMs int64) string {
	parts := p.pricing.JobUsage(slotMs)
	for i, u := range parts {
		parts[i] = noBreak(u)
	}

	return strings.Join(parts, " · ")
}

func noBreak(s string) string { return strings.ReplaceAll(s, " ", "\u00a0") }

func seconds(d time.Duration) string {
	if d < time.Second {
		return strconv.FormatInt(d.Milliseconds(), 10) + "\u00a0ms"
	}

	return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + "\u00a0s"
}

// columns builds table columns: a row-number gutter, then one per leaf.
// The table fits the leaf columns to their header and first lines.
func (p *ResultsPane) columns() []appkit.TableColumn {
	p.gutterW = p.gutterWidth()
	out := []appkit.TableColumn{{ID: gutterID, Title: gutterTitle, Width: p.gutterW, MinWidth: gutterMinWidth, Fixed: true}}

	for i, c := range p.cols {
		out = append(out, appkit.TableColumn{
			ID: colPrefix + strconv.Itoa(i), Title: p.columnTitle(i), ToolTip: c.Name + " · " + c.Type,
			Width: colMinWidth, MinWidth: colMinWidth, Align: p.cellAlign(i), Italic: p.formatted(i),
			Sortable: results.Orderable(c),
		})
	}

	return out
}

// gutterWidth is the row-number gutter's width: the widest row number the
// result will show, at the pane's font size. A query result counts its
// total, known before its rows load, so the gutter does not widen while
// they stream in. A preview shows a sample of its table, whose total is
// the whole table's: it counts the rows it holds, and widens as it loads
// more.
func (p *ResultsPane) gutterWidth() float64 {
	if p.fontSize <= 0 {
		p.fontSize = p.Table.FontSize()
	}

	var rows int64
	if p.grid != nil {
		rows, _, _ = p.grid.Size()
	}

	if p.snap.Kind == app.RunKindPreview {
		return rowGutterWidth(p.Table, rows)
	}

	return rowGutterWidth(p.Table, max(rows, p.snap.TotalRows))
}

// syncGutter widens or narrows the gutter when the widest row number
// changes, as rows stream in or the total becomes known.
func (p *ResultsPane) syncGutter() {
	if w := p.gutterWidth(); w != p.gutterW {
		p.gutterW = w
		p.Table.SetColumnWidth(gutterID, w)
	}
}

// SetFontSize zooms the grid: its font, the row height and the gutter.
func (p *ResultsPane) SetFontSize(size float64) {
	p.Table.SetFontSize(size)
	p.Table.SetRowHeight(tableRowHeight(p.Table))
	p.checkFontSize(true)
}

// SetFontFamily draws the grid in a font family ("": the system's): its
// cells, the row height and the gutter.
func (p *ResultsPane) SetFontFamily(family string) {
	p.Table.SetFontFamily(family)
	p.Table.SetRowHeight(tableRowHeight(p.Table))
	p.checkFontSize(true)
}

func (p *ResultsPane) checkFontSize(sync bool) {
	// NewTable asks for the row count before p.Table is set.
	if p.Table == nil {
		return
	}

	fs, fam := p.Table.FontSize(), p.Table.FontFamily()
	if fs <= 0 || (fs == p.fontSize && fam == p.fontFamily) {
		return
	}

	p.fontSize, p.fontFamily = fs, fam
	if p.grid == nil {
		return
	}

	if sync {
		p.applyColumnWidths()

		return
	}

	grid := p.grid
	p.post(func() {
		if p.grid == grid && p.fontSize == fs && p.fontFamily == fam {
			p.applyColumnWidths()
		}
	})
}

// applyColumnWidths resizes the gutter for the font size; the table refits
// the other columns itself.
func (p *ResultsPane) applyColumnWidths() { p.syncGutter() }

func columnIndex(id string) (int, bool) {
	if !strings.HasPrefix(id, colPrefix) {
		return 0, false
	}

	i, err := strconv.Atoi(id[len(colPrefix):])

	return i, err == nil
}

// emptyArrayText marks an empty or NULL array in its first column, as the
// BigQuery console does.
const emptyArrayText = "0 rows"

// gridSource adapts the current grid to appkit.TableSource and
// appkit.RecordSource.
type gridSource struct {
	p *ResultsPane

	// The table asks for a line's cells one column at a time; the cells of
	// the last line are kept so a line costs one grid lookup. Appended rows
	// never change, so (grid, line) identifies the cells.
	memoGrid  *results.Grid
	memoLine  int64
	memoCells []results.Cell
	// The row view asks for a line's rules one column at a time too.
	rulesGrid *results.Grid
	rulesLine int64
	rules     []bool
	// multiGrid is the grid multi was worked out for.
	multiGrid *results.Grid
	multi     bool
}

// forget drops the memoized line: it would keep the last drawn grid
// reachable after the pane moved to another run (or to none).
func (s *gridSource) forget() {
	clear(s.memoCells[:cap(s.memoCells)]) // values point into the rows, even past len
	s.memoGrid, s.memoCells = nil, s.memoCells[:0]
	s.rulesGrid, s.multiGrid = nil, nil
	if s.p != nil { // tests use a bare source
		s.p.forgetStyleCaches()
	}
}

// lineCells returns the cells of a visual line, reusing the last lookup.
func (s *gridSource) lineCells(g *results.Grid, line int64) ([]results.Cell, bool) {
	if s.memoGrid != g || s.memoLine != line {
		cells, _, err := g.LineCells(line, s.memoCells)
		s.memoCells = cells

		if err != nil {
			s.memoGrid = nil

			return nil, false
		}

		s.memoGrid, s.memoLine = g, line
	}

	return s.memoCells, true
}

func (s *gridSource) NumberOfRows() int {
	s.p.checkFontSize(false)

	return int(s.p.lines)
}

func (s *gridSource) CellText(row int, column string) appkit.CellText {
	g := s.p.grid
	if g == nil {
		return appkit.CellText{}
	}

	if column == gutterID {
		pos, err := g.Locate(s.p.gridLine(int64(row)))
		if err != nil || !pos.First() {
			return appkit.CellText{}
		}

		return appkit.CellText{Text: app.Count(uint64(pos.Row + 1)), Secondary: true, Right: true} //nolint:gosec // non-negative
	}

	i, ok := columnIndex(column)
	if !ok || i >= len(s.p.cols) {
		return appkit.CellText{}
	}

	if i == 0 {
		s.p.nearEnd(row)
	}

	return s.fitTextAt(g, row, i)
}

// FitText is CellText without the drawing side effect (asking for more
// rows near the end), for auto-fit's sampling.
func (s *gridSource) FitText(row int, column string) appkit.CellText {
	g := s.p.grid
	if g == nil {
		return appkit.CellText{}
	}

	i, ok := columnIndex(column)
	if !ok || i >= len(s.p.cols) {
		return appkit.CellText{}
	}

	return s.fitTextAt(g, row, i)
}

func (s *gridSource) fitTextAt(g *results.Grid, row, i int) appkit.CellText {
	cells, ok := s.lineCells(g, s.p.gridLine(int64(row)))
	if !ok || i >= len(cells) {
		return appkit.CellText{}
	}

	switch cell := cells[i]; cell.Kind {
	case results.Null:
		return appkit.CellText{Text: "null", Secondary: true, Italic: true, Color: s.p.NullColor, Align: s.p.cellAlign(i)}
	case results.Empty:
		return appkit.CellText{Text: emptyArrayText, Secondary: true, Italic: true, Color: s.p.NullColor, Align: s.p.cellAlign(i)}
	case results.Value:
		text := s.p.cellText(i, cell.V)
		c := appkit.CellText{
			Text:        text,
			Right:       s.p.cols[i].Numeric(),
			Align:       s.p.cellAlign(i),
			TrailingPad: s.p.cellTrailingPad(i, text),
		}
		if c.Right {
			c.Color = s.p.NumberColor
		}

		if c.Fill = s.p.cellFill(i, cell.V); c.Fill != objc.Nil {
			c.Color = objc.Nil // label colour: the scale stops keep it legible
		}

		return c
	case results.Blank:
	}

	return appkit.CellText{}
}

// MultiLine reports whether the grid has a repeated column, the only kind
// that gives a row several lines. A flat result then draws as a plain
// table: its bands and rules are the same, line for line.
func (s *gridSource) MultiLine() bool {
	g := s.p.grid
	if g == nil {
		return false
	}

	if s.multiGrid != g {
		s.multiGrid, s.multi = g, slices.ContainsFunc(g.Columns(), func(c results.Column) bool { return c.Repeated })
	}

	return s.multi
}

// RecordBand alternates the zebra band by record in display order, so a
// nested record's lines share one band.
func (s *gridSource) RecordBand(row int) int {
	if v := s.p.sort.view; v != nil {
		return v.Row(int64(row)) & 1
	}

	if s.p.grid == nil {
		return row & 1
	}

	pos, err := s.p.grid.Locate(int64(row))
	if err != nil {
		return row & 1
	}

	return int(pos.Row & 1)
}

// CellRule reports whether a cell inside a nested record is ruled below
// (results.Grid.LineRules).
func (s *gridSource) CellRule(row int, column string) bool {
	g := s.p.grid
	if g == nil {
		return false
	}

	i, ok := columnIndex(column)
	if !ok {
		return false
	}

	if line := s.p.gridLine(int64(row)); s.rulesGrid != g || s.rulesLine != line {
		rules, err := g.LineRules(line, s.rules)
		s.rules = rules

		if err != nil {
			s.rulesGrid = nil

			return false
		}

		s.rulesGrid, s.rulesLine = g, line
	}

	return i < len(s.rules) && s.rules[i]
}

func (s *gridSource) RowSeparator(row int) bool {
	if s.p.grid == nil {
		return false
	}

	pos, err := s.p.grid.Locate(s.p.gridLine(int64(row)))

	return err == nil && pos.Last()
}

// inspectLine opens the value inspector on the double-clicked cell.
func (p *ResultsPane) inspectLine(line int) {
	if p.grid == nil || p.Inspect == nil {
		return
	}

	pos, err := p.grid.Locate(p.gridLine(int64(line)))
	if err != nil {
		return
	}

	row, err := p.grid.Row(pos.Row)
	if err != nil {
		return
	}

	path := ""
	if i, ok := columnIndex(p.Table.ClickedColumn()); ok && i < len(p.cols) {
		path = results.ColumnPath(p.grid.Fields(), row, p.cols[i], pos.Sub)
	}

	p.Inspect(p.grid.Fields(), row, pos.Row, path)
}

// InspectCell opens the value inspector for (line, column index) (smoke).
func (p *ResultsPane) InspectCell(line, col int) {
	if p.grid == nil || p.Inspect == nil {
		return
	}

	pos, err := p.grid.Locate(p.gridLine(int64(line)))
	if err != nil {
		return
	}

	if row, err := p.grid.Row(pos.Row); err == nil {
		p.Inspect(p.grid.Fields(), row, pos.Row, results.ColumnPath(p.grid.Fields(), row, p.cols[col], pos.Sub))
	}
}

// copyRow copies the logical row behind line in form; the row is read
// and the text built off the main thread, and a refused copy (past
// app.MaxCopyBytes) goes to NotifyError.
func (p *ResultsPane) copyRow(form app.RowCopy, line int) {
	if p.grid == nil {
		return
	}

	startCopy(p.post, p.Notify, copyJob{
		run: p.shownRun(), NotifyError: p.notifyError,
		req: app.CopyRequest{Kind: form, Grid: p.grid, Line: p.gridLine(int64(line)), Cols: p.jsonCols},
	})
}

// copyCell copies the whole value of the cell at (line, column index),
// built off the main thread within the copy cap.
func (p *ResultsPane) copyCell(line, col int) {
	if p.grid == nil {
		return
	}

	startCopy(p.post, p.Notify, copyJob{
		run: p.shownRun(), NotifyError: p.notifyError,
		req: app.CopyRequest{Kind: app.CopyCell, Grid: p.grid, Line: p.gridLine(int64(line)), Col: col},
	})
}

// SetPricing sets the slot-time price and currency shown beside a finished job's slot time.
func (p *ResultsPane) SetPricing(pr app.Pricing) {
	p.pricing = pr
	if p.snap.State == app.RunDone {
		p.setStatus()
	}
}

// SetJSONColumns sets Copy Row as Indented JSON's layout width
// ([ui.results] json_width).
func (p *ResultsPane) SetJSONColumns(cols int) { p.jsonCols = cols }

// CopyText returns what the results context-menu item at path ("Copy
// Rows", "Copy ▸ All") copies for line, with lines selected, built at
// once with the current copy limits (smoke checks); ok is false when the
// menu lacks it. The message is the one the copy would show.
func (p *ResultsPane) CopyText(path string, line int, lines []int) (text, msg string, ok bool) {
	if p.grid == nil {
		return "", "", false
	}

	req := app.CopyRequest{
		Grid: p.grid, Line: p.gridLine(int64(line)), Cols: p.jsonCols, Limits: copyLimits, Lines: p.gridLines(intLines(lines)),
	}

	switch path {
	case "Copy Rows":
		req.Kind = app.CopyTSV
	case CopyRowJSONPath:
		req.Kind = app.CopyRowJSON
	case CopyRowIndentedPath:
		req.Kind = app.CopyRowIndented
	case CopyRowsNDJSONPath:
		req.Kind = app.CopyNDJSON
	case CopyAllPath, CopyAllNDJSONPath:
		req = p.copyAllRequest(app.CopyTSV)
		req.Limits = copyLimits

		if path == CopyAllNDJSONPath {
			req.Kind = app.CopyNDJSON
		}
	default:
		return "", "", false
	}

	res := app.BuildCopy(context.Background(), req)

	return res.Text, res.Msg, p.hasMenuItem(line, "", path)
}

// RunMenuItem runs the context-menu item at path ("Copy Rows", "Copy ▸
// Row as JSON") for line and column (a column ID, "" for none), as a
// click on it would; false when the menu lacks it (smoke checks).
func (p *ResultsPane) RunMenuItem(path string, line int, column string) bool {
	it, ok := appkit.FindMenuItem(p.menu(line, column), path)
	if !ok || it.Run == nil {
		return false
	}

	it.Run()

	return true
}

// SyncExportButton shows the Export as button, with its current title,
// for a finished run with a grid, and hides it otherwise (DDL or DML
// without rows, failed and cancelled runs, while running, after Reset,
// and in a pane without ExportAs).
func (p *ResultsPane) SyncExportButton() {
	show := p.ExportAs != nil && p.run != nil && p.grid != nil && p.snap.State == app.RunDone
	if show {
		if title, _ := p.ExportAs(); title != p.exportTitle {
			p.exportTitle = title
			p.exportTitleW = appkit.TitledIconWidth(exportIcon, title)
			appkit.SetTitledIconCompact(p.exportButton, exportIcon, title, p.exportCompact)
		}
	}

	appkit.SetHidden(p.exportButton, !show)
	p.fitStatusLine()
}

// rescaleUI re-measures the Export as button for the interface size after
// a live font_size change: appkit.RescaleWindows scaled its font, but its
// width and the width fitStatusLine reads were measured at the old size.
func (p *ResultsPane) rescaleUI() {
	p.exportTitleW = appkit.TitledIconWidth(exportIcon, p.exportTitle)
	appkit.SetTitledIconCompact(p.exportButton, exportIcon, p.exportTitle, p.exportCompact)
	p.fitStatusLine()
	p.derive.rescaleUI()
}

// Status line fitting (fitStatusLine).
const (
	statusGap        = 8.0 // between the status and the button (the HStack)
	statusTextPad    = 6.0 // the label's own insets
	statusLineInsets = 2 * statusInset
)

// exportIcon is the Export as button's glyph, shown before its title and
// alone when the line is narrow.
var exportIcon = appkit.Icon{Symbol: "square.and.arrow.up"}

// fitStatusLine fits the status line to the pane's width while the Export
// as button shows: the button keeps its title when the status and the
// title fit on one line, else it shows an icon with the title as its
// tooltip; a status still too wide is cut with "…", its whole text in its
// tooltip. Without the button the status wraps as before.
func (p *ResultsPane) fitStatusLine() {
	width := appkit.ViewBounds(p.View).Size.Width
	if width <= 0 {
		return // not laid out yet; the frame change fits it
	}

	shown := !objc.Send[bool](p.exportButton, "isHidden")
	avail := width - statusLineInsets - statusGap
	text := appkit.MeasureText(p.status, 0).Width + statusTextPad

	compact := shown && text+p.exportTitleW > avail
	cut := compact && text+appkit.TitledIconWidth(exportIcon, "") > avail

	if shown && compact != p.exportCompact {
		p.exportCompact = compact
		appkit.SetTitledIconCompact(p.exportButton, exportIcon, p.exportTitle, compact)
	}

	if cut != p.statusCut {
		p.statusCut = cut
		appkit.SetSingleLine(p.status, cut)
	}

	tip := ""
	if cut {
		tip = p.StatusText()
	}

	appkit.SetToolTip(p.status, tip)
}

// clickExport is the Export as button's action.
func (p *ResultsPane) clickExport() {
	if p.ExportAs != nil {
		_, run := p.ExportAs()
		run()
	}
}

// ExportButton returns the Export as button's title (its tooltip when it
// shows as an icon) and whether it shows (smoke checks).
func (p *ResultsPane) ExportButton() (title string, shown bool) {
	title = objc.GoString(objc.Msg(p.exportButton, "title"))
	if p.exportCompact {
		title = objc.GoString(objc.Msg(p.exportButton, "toolTip"))
	}

	return title, !objc.Send[bool](p.exportButton, "isHidden")
}

// StatusLineForm reports how fitStatusLine shows the status line: the
// button as an icon, the status cut to one line (smoke checks).
func (p *ResultsPane) StatusLineForm() (compact, cut bool) { return p.exportCompact, p.statusCut }

// ExportButtonView is the Export as button (smoke checks).
func (p *ResultsPane) ExportButtonView() objc.ID { return p.exportButton }

// ClickExport clicks the Export as button (smoke checks).
func (p *ResultsPane) ClickExport() { objc.Msg(p.exportButton, "performClick:", objc.Nil) }

// MenuItems is the context menu for line and column (smoke checks).
func (p *ResultsPane) MenuItems(line int, column string) []appkit.MenuItem {
	return p.menu(line, column)
}

// SampleNote is the sample note under the status line ("" when hidden;
// smoke checks).
func (p *ResultsPane) SampleNote() string { return p.sample.Text() }

// CopyBusy reports whether a copy is still being built (smoke checks).
func (*ResultsPane) CopyBusy() bool { return copyBusy() }

// HasMenuItem reports whether the context menu of line and column (a
// column ID) lists the item at path (smoke checks).
func (p *ResultsPane) HasMenuItem(line int, column, path string) bool {
	return p.hasMenuItem(line, column, path)
}

func (p *ResultsPane) hasMenuItem(line int, column, path string) bool {
	_, ok := appkit.FindMenuItem(p.menu(line, column), path)

	return ok
}

// menu is the grid's context menu. It reads no selection and formats no
// value: the copy items read them when they run, off the main thread.
func (p *ResultsPane) menu(row int, column string) []appkit.MenuItem {
	if p.grid == nil || row < 0 {
		return nil
	}

	// The copies used most come first, the cell's own above the rows';
	// the other forms wait in the Copy submenu.
	var copies []appkit.MenuItem

	if i, ok := columnIndex(column); ok && i < len(p.cols) {
		if cell, _, err := p.grid.Cell(p.gridLine(int64(row)), i); err == nil && cell.Kind == results.Value {
			copies = append(copies, appkit.MenuItem{
				Title: "Copy Cell Value", Symbol: "doc.on.doc", Run: func() { p.copyCell(row, i) },
			})

			if p.hasFormat(i) {
				copies = append(copies, appkit.MenuItem{
					Title: copyFormattedTitle, Symbol: "doc.on.doc", Run: func() { p.copyFormatted(row, i) },
				})
			}
		}
	}

	copies = append(copies,
		appkit.MenuItem{Title: "Copy Rows", Symbol: "doc.on.doc", Run: func() { p.copySelected(app.CopyTSV, row) }},
		appkit.MenuItem{Title: copySubmenuTitle, Symbol: "doc.on.doc", Submenu: &appkit.Menu{Title: copySubmenuTitle, Items: []appkit.MenuItem{
			{Title: "Row as JSON", Symbol: "curlybraces", Run: func() { p.copyRow(app.CopyRowJSON, row) }},
			{Title: "Row as Indented JSON", Symbol: "curlybraces", Run: func() { p.copyRow(app.CopyRowIndented, row) }},
			{Title: "Rows as NDJSON", Symbol: "curlybraces", Run: func() { p.copySelected(app.CopyNDJSON, row) }},
			{},
			{Title: "All", Symbol: "doc.on.doc", Run: func() { p.copyAll(app.CopyTSV) }},
			{Title: "All as NDJSON", Symbol: "curlybraces", Run: func() { p.copyAll(app.CopyNDJSON) }},
			{},
			{Title: copyTableImageTitle, Symbol: "photo", Run: p.copyTableImage},
		}}},
	)

	view := []appkit.MenuItem{{Title: "Auto-fit Column Widths", Symbol: "arrow.left.and.right", Run: p.AutoFit}}
	if p.OpenWindow != nil && p.run != nil && app.CanOpenResultsWindow(p.snap) {
		view = append(view, openWindowItem(p.OpenWindow))
	}

	var export []appkit.MenuItem
	if p.ExportMenu != nil {
		export = append(export, p.ExportMenu())
	}

	if open := p.OpenInExcel; open != nil {
		export = append(export,
			appkit.MenuItem{Title: openInExcelTitle, Symbol: "tablecells", Run: func() { open(false) }},
			appkit.MenuItem{Title: openInExcelFormattedTitle, Symbol: "tablecells", Run: func() { open(true) }},
		)
	}

	var own []appkit.MenuItem
	if p.RowMenu != nil {
		own = p.RowMenu(row)
	}

	return menuSections(own, copies, view, export)
}

// menuSections joins groups of menu items with a separator between
// non-empty groups, so a menu never starts or ends with one.
func menuSections(groups ...[]appkit.MenuItem) []appkit.MenuItem {
	var items []appkit.MenuItem

	for _, g := range groups {
		if len(g) == 0 {
			continue
		}

		if len(items) > 0 {
			items = append(items, appkit.MenuItem{})
		}

		items = append(items, g...)
	}

	return items
}

// Results context-menu paths of the Copy submenu items, for RunMenuItem,
// HasMenuItem and CopyText (see appkit.FindMenuItem). Tests and smoke
// checks name items by these, so a renamed item needs no hunt for
// copies of its title.
const (
	copySubmenuTitle    = "Copy"
	CopyRowJSONPath     = copySubmenuTitle + appkit.MenuPathSep + "Row as JSON"
	CopyRowIndentedPath = copySubmenuTitle + appkit.MenuPathSep + "Row as Indented JSON"
	CopyRowsNDJSONPath  = copySubmenuTitle + appkit.MenuPathSep + "Rows as NDJSON"
	CopyAllPath         = copySubmenuTitle + appkit.MenuPathSep + "All"
	CopyAllNDJSONPath   = copySubmenuTitle + appkit.MenuPathSep + "All as NDJSON"
	CopyTableImagePath  = copySubmenuTitle + appkit.MenuPathSep + copyTableImageTitle
)

// openWindowItem is the context menus' Open in New Window item.
func openWindowItem(run func()) appkit.MenuItem {
	return appkit.MenuItem{Title: openWindowTitle, Symbol: "macwindow.badge.plus", Run: run}
}

// openWindowTitle names the context menus' item that opens a results
// window.
const openWindowTitle = "Open in New Window"

// fetchAhead is how close (in lines) to the end of the loaded rows the grid
// asks for the next window.
const fetchAhead = 300

// nearEnd asks the run for more rows when the table draws a line close to
// the end of what is loaded (outside the drawing callback).
func (p *ResultsPane) nearEnd(line int) {
	if int64(line) >= p.lines-fetchAhead {
		p.requestMore()
	}
}

// requestMore asks the shown run for the next window (once at a time).
func (p *ResultsPane) requestMore() {
	run, snap := p.shownRun(), p.shownSnap()
	if p.asking || run == nil || !snap.More || snap.LoadingMore {
		return
	}

	p.asking = true

	p.post(func() {
		p.asking = false
		run.FetchMore(app.DefaultFetchWindow)
	})
}

// AutoFit re-sizes the columns to the header and the sampled rows, in
// place: the columns keep their order and the view its scroll position.
// Columns the user resized are fitted again too.
func (p *ResultsPane) AutoFit() {
	if p.grid != nil {
		p.Table.ResetColumnWidths()
	}
}

// LoadedRows returns loaded rows and whether more can be fetched (smoke).
func (p *ResultsPane) LoadedRows() (rows int64, more bool) {
	if p.grid == nil {
		return 0, false
	}

	rows, _, _ = p.grid.Size()

	return rows, p.shownSnap().More
}

// ColumnWidth returns a result column's width (smoke checks).
func (p *ResultsPane) ColumnWidth(i int) float64 {
	col := objc.Msg(p.Table.View, "tableColumnWithIdentifier:", objc.String(colPrefix+strconv.Itoa(i)))
	if col == objc.Nil {
		return 0
	}

	return objc.Send[float64](col, "width")
}

// rowsText describes the shown grid's loaded rows (and whether more can
// be fetched).
func (p *ResultsPane) rowsText() []string {
	s := p.shownSnap()

	var parts []string

	rows, _, _ := p.grid.Size()

	switch {
	case s.More || s.LoadingMore:
		text := "✓ " + app.CountInt(rows)
		if s.TotalRows > rows {
			text += " of " + app.CountInt(s.TotalRows)
		}

		text += " rows loaded"
		if s.LoadingMore {
			text += " · loading more…"
		} else {
			text += " · scroll for more"
		}

		parts = append(parts, text)
	default:
		parts = append(parts, "✓ "+app.Count(uint64(rows))+" rows") //nolint:gosec // non-negative
	}

	if s.Truncated {
		parts = append(parts, "results truncated")
	}

	parts = append(parts, p.scaleNote()...)

	if s.FetchErr != nil {
		parts = append(parts, "✕ loading more failed: "+app.Explain(s.FetchErr).Title)
	}

	return parts
}

// runPlaceholder is the empty results text naming Run's shortcut sym.
func runPlaceholder(sym string) string {
	if sym == "" {
		return "Run a query to see results here."
	}

	return "Run a query with " + sym + " to see results here."
}

// SetRunShortcut shows Run's shortcut sym ("" for none) in the empty
// results text.
func (p *ResultsPane) SetRunShortcut(sym string) {
	appkit.SetString(p.empty, runPlaceholder(sym))
}
