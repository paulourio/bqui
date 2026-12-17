//go:build darwin

package ui

import (
	"cmp"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/app/picker"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// History scopes, in the scope control's order.
const (
	HistoryScopeRuns    = iota // the open query's runs, from the local database
	HistoryScopeMine           // the user's BigQuery jobs
	HistoryScopeProject        // the project's BigQuery jobs
)

const (
	historyLoadAhead   = 10 // rows from the end that trigger the next page
	historyInset       = 8.0
	historySearchW     = 220.0
	historySearchMinW  = 52.0
	historyCountMinW   = 40.0
	historyTabFontSize = 11.0
	historyTabPadding  = 18.0
	historyTabMinW     = 44.0
	// Before the header row scrolls (appkit.HScrollFitPrio), the search
	// field narrows, then the count truncates.
	historySearchPrefPrio = appkit.HScrollFitPrio - 2
	historyCountPrio      = appkit.HScrollFitPrio - 1
	// The search note truncates first, before the search field narrows.
	historyNotePrio = appkit.HScrollFitPrio - 3
)

// HistoryPane lists the open query's runs, or the project's jobs
// (personal or project-wide), by scope.
type HistoryPane struct {
	View  objc.ID
	Table *appkit.Table // jobs scopes
	Model *app.History
	Runs  *RunsPane // Runs scope

	s       *Shell
	scope   *appkit.Segmented
	header  objc.ID // the header row's sideways scroll view
	refresh objc.ID
	count   objc.ID
	search  objc.ID
	// searchNote names the typed qualifiers that don't apply to jobs, or
	// says the Runs scope applies none. withNote and withoutNote place the
	// header's count and search field around it, or without it while it
	// is hidden, so a hidden note takes no room.
	searchNote            objc.ID
	withNote, withoutNote []objc.ID
	help                  *searchHelp
	navigateOff           func()
	jobs                  objc.ID // the jobs table under its empty-state note
	note                  objc.ID
	shown                 bool
	asking                bool
	// shownN and shownFirst are the rows the table last showed, to tell an
	// appended page from replaced rows.
	shownN     int
	shownFirst bq.JobRef

	filter   string
	query    app.JobQuery // filter parsed under the job grammar
	filtered []app.JobRow // BigQuery rows matching filter
	pricing  app.Pricing
}

// rows returns what the table shows for the selected scope and filter.
func (p *HistoryPane) rows() []app.JobRow {
	if p.filter != "" {
		return p.filtered
	}

	return p.Model.Rows()
}

// Rows returns the listed rows (smoke checks).
func (p *HistoryPane) Rows() []app.JobRow { return p.rows() }

// SetFilter filters every scope: the jobs under the job grammar
// (app.ParseJobQuery), whose past:/between: windows and state: filters also go
// to jobs.list, and the runs in the database (see RunsPane.SetFilter).
func (p *HistoryPane) SetFilter(q string) {
	p.filter = q
	p.query = app.ParseJobQuery(q)
	p.Runs.SetFilter(q)

	p.updateSearchNote()

	// A changed window, stateFilter or pruned deep scan refetches the jobs,
	// which reports the change.
	if p.Model.SetQuery(p.query) {
		return
	}

	p.changed()
}

// SubmitFilter handles Return/Enter in the History search field: in Runs it
// queries the local database immediately; in My jobs / Project jobs it always
// tries to fetch jobs (reloading on a missing or changed billing project,
// retrying a failed page, scanning older pages past the automatic cap, or
// refreshing from BigQuery).
func (p *HistoryPane) SubmitFilter(q string) {
	p.filter = q
	p.query = app.ParseJobQuery(q)
	p.updateSearchNote()

	if !p.jobsScope() {
		p.Runs.SubmitFilter(q)

		return
	}

	p.Runs.SetFilter(q)

	if p.Model.Project() != p.s.BillingProject() {
		p.Model.SetQuery(p.query)
		p.Reload()

		return
	}

	if p.Model.SetQuery(p.query) {
		return
	}

	if p.Model.SearchMore() {
		p.updateNote()

		return
	}

	p.changed()
}

// BillingChanged reloads History for the new billing project when a jobs scope
// has been shown, or clears stale rows from the previous project.
func (p *HistoryPane) BillingChanged() {
	if p.Model.Project() == p.s.BillingProject() {
		return
	}

	if p.shown && p.jobsScope() {
		p.Reload()

		return
	}

	if p.Model.Project() != "" {
		p.Model.Reset()
	}
}

func (p *HistoryPane) close() {
	if p.navigateOff != nil {
		p.navigateOff()
		p.navigateOff = nil
	}
}

func newHistoryPane(s *Shell, be app.JobsBackend) *HistoryPane {
	p := &HistoryPane{s: s, pricing: app.DefaultPricing()}
	p.Model = app.NewHistory(be, s.main, p.changed)
	p.Runs = newRunsPane(s, p.runsChanged)

	p.Table = appkit.NewTable(historySource{p}, appkit.TableOptions{
		Menu:          p.menu,
		OnDoubleClick: func(row int) { p.openInEditor(row) },
		OnSelect: func(rows []int) {
			if len(rows) == 1 {
				if r, ok := p.row(rows[0]); ok && r.Ref.JobID != "" {
					p.s.Inspector.ShowJob(r.Ref)
				}
			}
		},
		OnReclick: p.reshowJob,
		Copy: func(rows []int) string {
			var b strings.Builder
			for _, idx := range rows {
				if r, ok := p.row(idx); ok {
					b.WriteString(r.Ref.JobID + "\n")
				}
			}

			return b.String()
		},
		AutoFit: true, Fit: listFit,
	})
	p.Table.SetColumns([]appkit.TableColumn{
		{ID: "state", Title: "", Width: 24, MinWidth: 20},
		{ID: "job", Title: "Job ID", Width: 260},
		{ID: "created", Title: "Created", Width: 150},
		{ID: "duration", Title: "Duration", Width: 80},
		{ID: "processed", Title: "Processed", Width: 90},
		{ID: "cost", Title: "Cost", Width: 70},
		{ID: "query", Title: "Query", Width: 420},
		{ID: "user", Title: "User", Width: 160},
	})

	p.scope = appkit.NewSegmented(historyScopes, func(int) { p.scopeChanged() })
	objc.Msg(p.scope.View, "setControlSize:", controlSizeSmall)
	p.scope.SetFont(historyTabFontSize)
	p.scope.FitWidths(historyTabPadding, historyTabMinW)
	p.count = appkit.SecondaryLabel("")
	// The count truncates to its minimum before the row scrolls, after
	// the search field has narrowed to its own.
	appkit.SetCompressionResistance(p.count, appkit.OrientHorizontal, historyCountPrio)
	p.search = appkit.NewSearchField("Search, as u:ann past:1d", p.SetFilter)
	p.navigateOff = appkit.SearchNavigation(p.search, func(cmd string) bool {
		if cmd == "open" {
			p.SubmitFilter(appkit.StringValue(p.search))

			return true
		}

		return false
	})
	p.searchNote = appkit.SecondaryLabel("")
	appkit.SetIdentifier(p.searchNote, "history-search-note")
	appkit.SetCompressionResistance(p.searchNote, appkit.OrientHorizontal, historyNotePrio)
	appkit.SetHidden(p.searchNote, true)
	p.help = newSearchHelp(app.JobSearchHelp(), s.opts.Deterministic)
	s.searchHelps = append(s.searchHelps, p.help)

	refresh := objc.NewTarget(func(objc.ID) { p.Reload() })
	p.refresh = objc.Msg(objc.Cls("NSButton"), "buttonWithImage:target:action:",
		appkit.SymbolImage("arrow.clockwise", "Refresh"), refresh, objc.Sel(objc.ActionSelector))
	objc.Own(p.refresh, refresh)
	objc.Msg(p.refresh, "setBordered:", false)
	objc.Msg(p.refresh, "setToolTip:", objc.String("Refresh job history"))

	p.jobs = appkit.NewView()
	appkit.AddFilling(p.jobs, p.Table.Scroll, 0)
	p.note = appkit.SecondaryLabel("")
	appkit.AddCenteredWrapping(p.jobs, p.note, 16)

	// The header row scrolls sideways when the pane is narrower than the
	// row, so the History tab asks no minimum width of the pane for it.
	row := appkit.NewView()
	for _, v := range []objc.ID{p.scope.View, p.refresh, p.count, p.searchNote, p.search, p.help.Button} {
		appkit.UseAutoLayout(v)
		objc.Msg(row, "addSubview:", v)
	}

	p.header = appkit.HScroll(row)

	p.View = appkit.NewView()

	for _, v := range []objc.ID{p.header, p.jobs, p.Runs.View} {
		appkit.UseAutoLayout(v)
		objc.Msg(p.View, "addSubview:", v)
	}

	searchPrefW := appkit.EqualConst(appkit.Anchor(p.search, "widthAnchor"), historySearchW)
	objc.Msg(searchPrefW, "setPriority:", historySearchPrefPrio)

	rowLead, rowTrail := appkit.Anchor(row, "leadingAnchor"), appkit.Anchor(row, "trailingAnchor")
	appkit.Activate(
		appkit.Equal(appkit.Anchor(p.scope.View, "topAnchor"), appkit.Anchor(row, "topAnchor"), historyInset/2),
		appkit.Equal(appkit.Anchor(row, "bottomAnchor"), appkit.Anchor(p.scope.View, "bottomAnchor"), historyInset/2),
		appkit.Equal(appkit.Anchor(p.scope.View, "leadingAnchor"), rowLead, historyInset),
		appkit.Equal(appkit.Anchor(p.refresh, "centerYAnchor"), appkit.Anchor(p.scope.View, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.refresh, "leadingAnchor"), appkit.Anchor(p.scope.View, "trailingAnchor"), historyInset),
		appkit.Equal(appkit.Anchor(p.count, "centerYAnchor"), appkit.Anchor(p.scope.View, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.count, "leadingAnchor"), appkit.Anchor(p.refresh, "trailingAnchor"), historyInset),
		appkit.Equal(appkit.Anchor(p.searchNote, "centerYAnchor"), appkit.Anchor(p.scope.View, "centerYAnchor"), 0),
		appkit.GreaterOrEqualConst(appkit.Anchor(p.count, "widthAnchor"), historyCountMinW),
		appkit.Equal(appkit.Anchor(p.search, "centerYAnchor"), appkit.Anchor(p.scope.View, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.help.Button, "centerYAnchor"), appkit.Anchor(p.scope.View, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.help.Button, "trailingAnchor"), rowTrail, -historyInset),
		appkit.Equal(appkit.Anchor(p.search, "trailingAnchor"), appkit.Anchor(p.help.Button, "leadingAnchor"), -historyInset/2),
		appkit.GreaterOrEqualConst(appkit.Anchor(p.search, "widthAnchor"), historySearchMinW),
		appkit.LessOrEqualConst(appkit.Anchor(p.search, "widthAnchor"), historySearchW),
		searchPrefW,
	)

	top, lead, trail := appkit.Anchor(p.View, "topAnchor"), appkit.Anchor(p.View, "leadingAnchor"), appkit.Anchor(p.View, "trailingAnchor")
	appkit.Activate(
		appkit.Equal(appkit.Anchor(p.header, "topAnchor"), top, 0),
		appkit.Equal(appkit.Anchor(p.header, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(p.header, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(p.jobs, "topAnchor"), appkit.Anchor(p.header, "bottomAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.jobs, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(p.jobs, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(p.jobs, "bottomAnchor"), appkit.Anchor(p.View, "bottomAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.Runs.View, "topAnchor"), appkit.Anchor(p.header, "bottomAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.Runs.View, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(p.Runs.View, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(p.Runs.View, "bottomAnchor"), appkit.Anchor(p.View, "bottomAnchor"), 0),
	)

	// Owned by the view: updateSearchNote toggles them, and an inactive
	// constraint has no other owner.
	own := func(c objc.ID) objc.ID { return objc.Own(p.View, objc.Retain(c)) }
	p.withNote = []objc.ID{
		own(appkit.LessOrEqual(appkit.Anchor(p.count, "trailingAnchor"), appkit.Anchor(p.searchNote, "leadingAnchor"), -historyInset)),
		own(appkit.Equal(appkit.Anchor(p.searchNote, "trailingAnchor"), appkit.Anchor(p.search, "leadingAnchor"), -historyInset)),
	}
	p.withoutNote = []objc.ID{
		own(appkit.LessOrEqual(appkit.Anchor(p.count, "trailingAnchor"), appkit.Anchor(p.search, "leadingAnchor"), -historyInset)),
	}
	appkit.Activate(p.withoutNote...)

	p.showScope()

	return p
}

// SearchNote returns the note beside the search field and whether it shows.
func (p *HistoryPane) SearchNote() (text string, shown bool) {
	return appkit.StringValue(p.searchNote), !objc.Send[bool](p.searchNote, "isHidden")
}

// HelpButton returns the search field's "?" button and the help it shows
// (smoke checks).
func (p *HistoryPane) HelpButton() (objc.ID, string) { return p.help.Button, p.help.Text() }

// Header returns the header row's sideways scroll view (tests and smoke
// checks).
func (p *HistoryPane) Header() objc.ID { return p.header }

// HeaderViews returns the header controls for layout inspection (smoke checks).
func (p *HistoryPane) HeaderViews() (scope *appkit.Segmented, refresh, count, search objc.ID) {
	return p.scope, p.refresh, p.count, p.search
}

// historyScopes are the scope switcher's labels.
var historyScopes = []string{HistoryScopeRuns: "Runs", HistoryScopeMine: "My jobs", HistoryScopeProject: "Project jobs"}

// ScopeLabels returns the scope switcher's labels (smoke checks).
func (p *HistoryPane) ScopeLabels() []string {
	out := make([]string, p.scope.SegmentCount())
	for i := range out {
		out[i] = p.scope.SegmentLabel(i)
	}

	return out
}

// SetScope selects a scope (HistoryScopeRuns, …) and reloads it.
func (p *HistoryPane) SetScope(i int) {
	p.scope.Select(i)
	p.scopeChanged()
}

// Scope returns the selected scope.
func (p *HistoryPane) Scope() int { return p.scope.Selected() }

func (p *HistoryPane) jobsScope() bool { return p.scope.Selected() != HistoryScopeRuns }

func (p *HistoryPane) scopeChanged() {
	p.showScope()
	p.Reload()
	p.updateCount()
	p.updateNote()
	p.updateSearchNote()
}

// runsNote is the search note in the Runs scope, whose full-text search
// applies no prefix yet.
const runsNote = "prefixes don't apply to runs yet"

// updateSearchNote shows the note for the filter in the selected scope:
// the qualifiers jobs ignore, or, in Runs, that no prefix applies there.
func (p *HistoryPane) updateSearchNote() {
	note := p.query.Note()
	if !p.jobsScope() {
		note = ""
		if !p.query.Qualifiers().Empty() || p.query.Note() != "" {
			note = runsNote
		}
	}

	appkit.SetString(p.searchNote, note)
	appkit.SetToolTip(p.searchNote, note)
	appkit.SetHidden(p.searchNote, note == "")

	on, off := p.withNote, p.withoutNote
	if note == "" {
		on, off = off, on
	}

	for _, c := range off {
		objc.Msg(c, "setActive:", false)
	}

	for _, c := range on {
		objc.Msg(c, "setActive:", true)
	}
}

// showScope shows the runs list or the jobs table, whichever the scope
// lists.
func (p *HistoryPane) showScope() {
	appkit.SetHidden(p.jobs, !p.jobsScope())
	appkit.SetHidden(p.Runs.View, p.jobsScope())
}

// Shown loads the history the first time the tab is opened.
func (p *HistoryPane) Shown() {
	if !p.shown {
		p.shown = true
		p.Reload()
	}

	p.pageSearch() // paused while the tab was hidden
}

// Reload refetches the selected scope: the open query's runs, or the
// billing project's jobs.
func (p *HistoryPane) Reload() {
	if !p.jobsScope() {
		p.Runs.Reload()

		return
	}

	p.Model.Reload(p.s.BillingProject(), p.scope.Selected() == HistoryScopeProject)
}

// RefreshIfShown reloads the jobs after a run finishes, if the tab was
// ever opened in a jobs scope (the runs list reloads on its own).
func (p *HistoryPane) RefreshIfShown() {
	if p.shown && p.jobsScope() {
		p.Reload()
	}
}

// runsChanged shows the runs count in the Runs segment ("Runs (12)",
// "Runs (200+)" when the list was cut) and, in that scope, the header.
func (p *HistoryPane) runsChanged() {
	n, more := p.Runs.Count()
	p.scope.SetSegmentLabel(HistoryScopeRuns, runsLabel(n, more))
	p.scope.FitWidths(historyTabPadding, historyTabMinW)
	p.updateCount()
}

// runsLabel is the Runs segment's label for n listed runs.
func runsLabel(n int, more bool) string {
	switch {
	case more:
		return "Runs (" + app.CountInt(int64(n)) + "+)"
	case n > 0:
		return "Runs (" + app.CountInt(int64(n)) + ")"
	}

	return historyScopes[HistoryScopeRuns]
}

// SetPricing sets the slot-time price and currency shown in the Cost column
// and header total across My jobs, Project jobs, and Runs.
func (p *HistoryPane) SetPricing(pr app.Pricing) {
	p.pricing = pr
	p.Table.SetColumnHidden("cost", !pr.Shown())
	p.Runs.SetPricing(pr)
	p.updateCount()
	p.Table.Reload()
}

// CostShown reports whether the jobs Cost column is visible (tests).
func (p *HistoryPane) CostShown() bool {
	return !p.Table.ColumnHidden("cost")
}

// updateCount writes the header count for the selected scope.
func (p *HistoryPane) updateCount() {
	if p.jobsScope() {
		p.writeJobsCount(len(p.rows()))

		return
	}

	n, more := p.Runs.Count()
	text, tip := app.FormatRunsHeaderCount(n, more, app.SumRunSlotMs(p.Runs.Runs()), p.pricing)
	appkit.SetString(p.count, text)
	objc.Msg(p.count, "setToolTip:", objc.String(tip))
}

func (p *HistoryPane) changed() {
	asked := p.asking
	p.asking = false

	if p.filter != "" {
		p.filtered = p.Model.Filter(p.query)
	}

	// A page loaded while scrolling must not move the columns.
	rows := p.rows()
	if rowsAppended(p.shownN, p.shownFirst, rows, asked) {
		p.Table.NoteRowsAppended()
	} else {
		p.Table.Reload()
	}

	p.shownN, p.shownFirst = len(rows), bq.JobRef{}
	if len(rows) > 0 {
		p.shownFirst = rows[0].Ref
	}

	if p.jobsScope() {
		p.writeJobsCount(len(rows))
	}

	p.pageSearch()
	p.updateNote()
}

// pageSearch asks for the next page while a search matches none of the
// loaded jobs and the jobs list is on screen, as scrolling to the end of
// the matches does. CanLoadMore stops it at a failed page and
// MaxHistoryRows bounds it; Shown resumes it when the tab shows again.
func (p *HistoryPane) pageSearch() {
	if p.filter != "" && len(p.rows()) == 0 && p.jobsScope() && appkit.IsVisible(p.jobs) && p.Model.CanLoadMore() {
		p.Model.LoadMore()
		p.updateNote()
	}
}

// updateNote shows, over an empty jobs table, why it is empty: loading,
// an error, no match or no jobs (History.EmptyNote).
func (p *HistoryPane) updateNote() {
	t := p.Model.EmptyNote(len(p.rows()), p.filter != "")
	appkit.SetString(p.note, t)
	appkit.SetHidden(p.note, t == "")
	objc.Msg(p.note, "setToolTip:", objc.String(p.Model.EmptyNoteTip()))
	// The note says it all: the header count would repeat it.
	appkit.SetHidden(p.count, t != "" && p.jobsScope())
}

// writeJobsCount writes the jobs count, the loading state or the error.
func (p *HistoryPane) writeJobsCount(n int) {
	switch {
	case p.Model.Err() != nil:
		appkit.SetString(p.count, "✕ "+p.Model.Err().Error())
	case p.Model.Loading() && n == 0:
		appkit.SetString(p.count, "Loading…")
	default:
		cut, cutTip := p.Model.CutNote()
		totals := app.SumJobSlotMs(p.rows())
		text, tip := app.FormatHistoryHeaderCount(n, p.Model.HasMore(), cut, cutTip, totals, p.pricing)

		appkit.SetString(p.count, text)
		objc.Msg(p.count, "setToolTip:", objc.String(tip))
	}
}

// rowsAppended reports whether rows extend what the table showed (prev
// rows starting with first) with a page the table asked for, rather than
// replacing them.
func rowsAppended(prev int, first bq.JobRef, rows []app.JobRow, asked bool) bool {
	return asked && prev > 0 && len(rows) > prev && rows[0].Ref == first
}

func (p *HistoryPane) row(i int) (app.JobRow, bool) {
	rows := p.rows()
	if i < 0 || i >= len(rows) {
		return app.JobRow{}, false
	}

	return rows[i], true
}

// openInEditor opens row i's job as Open Job does (a double-click).
func (p *HistoryPane) openInEditor(i int) {
	if r, ok := p.row(i); ok && strings.TrimSpace(r.SQL) != "" {
		p.s.OpenJob(r.Ref, r.SQL)
	}
}

func (p *HistoryPane) menu(i int, _ string) []appkit.MenuItem {
	r, ok := p.row(i)
	if !ok {
		return nil
	}

	return p.jobMenu(r)
}

// jobMenu is the context menu of a listed job.
func (p *HistoryPane) jobMenu(r app.JobRow) []appkit.MenuItem {
	items := []appkit.MenuItem{
		{Title: "Insert SQL into Editor", Symbol: "text.insert", Mirror: true, Run: func() {
			if r.SQL != "" {
				p.s.Editor.AppendText(r.SQL)
			}
		}},
		{Title: "Run Again", Symbol: "play", Run: func() { p.s.RunJobAgain(r.Ref, r.SQL) }},
	}

	// The job as a draft of a query, with its results and details.
	hasSQL := strings.TrimSpace(r.SQL) != ""
	if hasSQL {
		items = append(items, appkit.MenuItem{Title: openJobTitle, Symbol: openJobSymbol, Run: func() { p.s.OpenJob(r.Ref, r.SQL) }})
	}

	items = append(items, appkit.MenuItem{},
		appkit.MenuItem{Title: "Show Results", Symbol: "tablecells", Run: func() { p.s.SelectTab(TabResults); p.s.showRun(p.s.Runner.OpenJob(r.Ref)) }},
		appkit.MenuItem{Title: "Show Details", Symbol: "info.circle", Run: func() { p.s.Inspector.ShowJob(r.Ref) }},
		appkit.MenuItem{Title: "Inspect in New Window", Symbol: "macwindow.badge.plus", Run: func() { p.s.OpenJobInspectorWindow(r.Ref) }},
	)

	if r.State == "running" || r.State == "pending" {
		items = append(items, appkit.MenuItem{Title: "Cancel Job", Symbol: "xmark.octagon", Run: func() { p.s.CancelJob(r.Ref) }})
	}

	items = append(items, appkit.MenuItem{},
		appkit.MenuItem{Title: "Copy Job ID", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(r.Ref.JobID) }})

	if hasSQL {
		items = append(items, appkit.MenuItem{Title: "Copy SQL", Symbol: "doc.on.doc", Run: func() { copySQLText(p.s, r.SQL) }})
	}

	return append(items,
		appkit.MenuItem{Title: "Open in BigQuery Console", Symbol: "arrow.up.right.square", Run: func() { appkit.OpenURL(jobConsoleURL(r)) }},
	)
}

// Menu returns a listed row's context menu (smoke checks).
func (p *HistoryPane) Menu(i int) []appkit.MenuItem { return p.menu(i, "") }

func jobConsoleURL(r app.JobRow) string {
	q := url.Values{"project": {r.Ref.Project}, "j": {"bq:" + r.Ref.Location + ":" + r.Ref.JobID}, "page": {"queryresults"}}

	return "https://console.cloud.google.com/bigquery?" + q.Encode()
}

type historySource struct{ p *HistoryPane }

func (s historySource) NumberOfRows() int { return len(s.p.rows()) }

func (s historySource) RowSeparator(int) bool { return true }

// maxSQLTipBytes caps the prefix passed to app.SQLTip so megabyte SQL strings
// never stall tooltip rendering on the main thread.
const maxSQLTipBytes = 8 << 10

func clipUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}

	i := maxBytes
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}

	return s[:i]
}

// copySQLText validates sql against app.CheckQuerySQL before copying it to the
// pasteboard.
func copySQLText(s *Shell, sql string) {
	text, err := app.CheckQuerySQL(sql)
	if err != nil {
		if s != nil {
			s.fail("Copy SQL", err)
		}

		return
	}

	appkit.CopyToPasteboard(text)
}

func (s historySource) CellText(i int, column string) appkit.CellText {
	// Load the next page as the user nears the end (outside this callback).
	r, ok := s.p.row(i)
	if ok && i >= len(s.p.rows())-historyLoadAhead && s.p.Model.CanLoadMore() && !s.p.asking {
		s.p.asking = true

		s.p.s.main(s.p.Model.LoadMore)
	}

	if ok && column == "query" {
		// Bounded like FitText: a job's SQL may be megabytes.
		summary := app.SummaryPrefix(r.SQL, appkit.DefaultFitLimits.TextBytes)
		badge := app.JobQueryBadge(r, summary)
		cell := appkit.CellText{
			Text:    summary,
			ToolTip: app.JobQueryTip(badge, app.SQLTip(clipUTF8(r.SQL, maxSQLTipBytes))),
		}
		if badge.Label != "" {
			text, pill := statementBadgeColors(badge.Kind, s.p.s != nil && s.p.s.Dark())
			cell.Badge, cell.BadgeColor, cell.BadgeFill = badge.Label, text, pill
		}

		return cell
	}

	return s.FitText(i, column)
}

// FitText is CellText without loading more history, and with the query
// summary bounded before it is built, for auto-fit.
func (s historySource) FitText(i int, column string) appkit.CellText {
	r, ok := s.p.row(i)
	if !ok {
		return appkit.CellText{}
	}

	switch column {
	case "state":
		return stateCell(r.State, r.Error)
	case "created":
		return createdCell(r.Created)
	case "duration":
		if r.Duration == 0 {
			return appkit.CellText{}
		}

		return appkit.CellText{Text: seconds(r.Duration), Right: true}
	case "processed":
		if r.CacheHit {
			return appkit.CellText{Text: "cached", Secondary: true, Right: true}
		}

		var tip string
		if r.Processed >= 1024 {
			tip = app.Bytes(r.Processed)
		}

		return appkit.CellText{Text: app.BytesRound(r.Processed), Right: true, ToolTip: tip}
	case "cost":
		return slotCostCell(r.SlotMs, s.p.pricing)
	case "user":
		return appkit.CellText{Text: r.User, Secondary: true}
	case "query":
		summary := app.SummaryPrefix(r.SQL, appkit.DefaultFitLimits.TextBytes)
		badge := app.JobQueryBadge(r, summary)

		return appkit.CellText{Text: summary, Badge: badge.Label}
	case "job":
		return appkit.CellText{Text: r.Ref.JobID, Secondary: true}
	}

	return appkit.CellText{}
}

func slotCostCell(slotMs int64, pricing app.Pricing) appkit.CellText {
	if !pricing.Shown() || slotMs <= 0 {
		return appkit.CellText{}
	}

	return appkit.CellText{
		Text:    pricing.Format(pricing.Cost(slotMs)),
		Right:   true,
		ToolTip: app.FormatSlotTime(slotMs) + " at " + pricing.Rate(),
	}
}

func statementBadgeColors(kind app.StatementBadgeKind, dark bool) (text, pill objc.ID) {
	var g picker.CueGroup
	switch kind {
	case app.BadgeScript:
		g = picker.GroupTable
	case app.BadgeDML:
		g = picker.GroupJob
	case app.BadgeDestructive:
		g = picker.GroupSnapshot
	case app.BadgeDDL:
		g = picker.GroupView
	case app.BadgeData:
		g = picker.GroupSpecial
	default:
		g = picker.GroupContainer
	}

	return cueGroupColors(g, dark)
}

// jobSymbol names the SF Symbol for a job state, or "" for an unknown
// state. History and Runs tables share it.
func jobSymbol(state string) string {
	switch state {
	case "done":
		return "checkmark.circle"
	case "error":
		return "xmark.circle"
	case "running":
		return "circle.dotted"
	case "fetching": // a run reading its results
		return "arrow.down.circle"
	case "pending":
		return "clock"
	}

	return ""
}

// stateCell shows a job or run state as its jobSymbol, with tip (else the
// state) as its tooltip. An unknown state stays text.
func stateCell(state, tip string) appkit.CellText {
	tip = cmp.Or(tip, state)

	sym := jobSymbol(state)
	if sym == "" {
		return appkit.CellText{Text: state, Secondary: true, ToolTip: tip}
	}

	return appkit.CellText{Symbol: sym, Secondary: state != "error", ToolTip: tip}
}

// createdCell is History's created column for a job created at t. A job
// BigQuery listed without a creation time has a zero Created (app.JobRow):
// it shows nothing rather than year 0001.
func createdCell(t time.Time) appkit.CellText {
	if t.IsZero() {
		return appkit.CellText{}
	}

	return appkit.CellText{Text: t.Local().Format(time.DateTime)}
}
