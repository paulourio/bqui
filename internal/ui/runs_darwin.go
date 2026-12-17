//go:build darwin

package ui

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

const runsTimeout = 5 * time.Second

// RunsPane lists the runs of the open query file, newest first: History's
// Runs scope.
type RunsPane struct {
	View  objc.ID
	Table *appkit.Table

	s        *Shell
	runs     []store.Run
	more     bool   // the list was cut at its bound
	filter   string // search words (see SetFilter)
	note     objc.ID
	gen      int
	onChange func() // after each reload (counts)

	// One database query at a time: a new Reload cancels the one in
	// flight, and typing waits runsFilterDelay before reloading.
	loading   context.Context // the load in flight
	cancel    context.CancelFunc
	filterGen int
	queries   int // database queries started (tests)
	pricing   app.Pricing
}

// runsFilterDelay is how long the search waits after a keystroke before
// it queries the database (seconds).
const runsFilterDelay = 0.15

const (
	runsEmptyNote         = "Runs of this query appear here."
	runsNoMatchNote       = "No runs match."
	runsPrefixNoMatchNote = "Prefixes don't apply to Runs — switch to My jobs or Project jobs."
)

// listFit bounds the History and Runs columns: the query column may grow
// to its former fixed width.
var listFit = appkit.FitLimits{Max: 420}

func newRunsPane(s *Shell, onChange func()) *RunsPane {
	p := &RunsPane{s: s, onChange: onChange, pricing: app.DefaultPricing()}

	p.Table = appkit.NewTable(runsSource{p}, appkit.TableOptions{
		Menu:          p.menu,
		OnDoubleClick: p.openResults,
		OnSelect:      p.selected,
		OnReclick:     p.reshow,
		Copy: func(rows []int) string {
			var b strings.Builder
			for _, idx := range rows {
				r, ok := p.run(idx)
				if !ok {
					continue
				}

				if next := b.Len() + len(r.SQL) + 1; next > app.MaxCopyBytes {
					if p.s != nil {
						p.s.notifyError(app.ValueTooLarge(next))
					}

					return ""
				}

				b.WriteString(r.SQL)
				b.WriteByte('\n')
			}

			return b.String()
		},
		AutoFit: true, Fit: listFit,
	})
	p.Table.SetColumns([]appkit.TableColumn{
		{ID: "state", Title: "", Width: 24, MinWidth: 20},
		{ID: "started", Title: "Started", Width: 150},
		{ID: "duration", Title: "Duration", Width: 80},
		{ID: "processed", Title: "Processed", Width: 90},
		{ID: "cost", Title: "Cost", Width: 70},
		{ID: "rows", Title: "Rows", Width: 80},
		{ID: "query", Title: "Query", Width: 420},
		{ID: "job", Title: "Job ID", Width: 260},
	})

	p.note = appkit.SecondaryLabel(runsEmptyNote)
	p.View = appkit.NewView()
	appkit.AddFilling(p.View, p.Table.Scroll, 0)
	appkit.AddCenteredWrapping(p.View, p.note, 16)

	return p
}

// Reload loads the open query's runs matching the filter (off the main
// thread), cancelling a load still in flight.
func (p *RunsPane) Reload() {
	p.gen++
	ws := p.s.workspace()
	gen, filter, file := p.gen, p.filter, ws.Tab().File

	if p.cancel != nil {
		p.cancel()
	}

	ctx, cancel := context.WithTimeout(context.Background(), runsTimeout)
	p.loading, p.cancel = ctx, cancel
	p.queries++

	go func() {
		defer cancel()

		runs, more, _ := ws.FileRuns(ctx, filter)

		p.s.main(func() {
			if gen != p.gen {
				return
			}

			p.loading, p.cancel = nil, nil
			p.runs, p.more = runs, more
			p.Table.Reload()
			appkit.SetHidden(p.note, len(runs) > 0)

			note := runsEmptyNote
			if filter != "" {
				q := app.ParseJobQuery(filter)
				if !q.Qualifiers().Empty() || q.Note() != "" {
					note = runsPrefixNoMatchNote
				} else {
					note = runsNoMatchNote
				}
			}

			appkit.SetString(p.note, note)

			if last, ok := app.LatestQueryRun(runs); filter == "" && ok {
				p.s.rememberLastRun(file, last)
			}

			if p.onChange != nil {
				p.onChange()
			}
		})
	}()
}

// SetFilter lists only the runs whose SQL or job ID matches q, searched in
// the database: each word of q matches as a prefix of a word, and "_" and
// "-" count as word characters (unlike the jobs scopes' substring match).
// A burst of keystrokes reloads once, runsFilterDelay after the last.
func (p *RunsPane) SetFilter(q string) {
	if q == p.filter {
		return
	}

	p.filter = q
	p.filterGen++
	g := p.filterGen

	time.AfterFunc(time.Duration(runsFilterDelay*float64(time.Second)), func() {
		p.s.main(func() {
			if g == p.filterGen {
				p.Reload()
			}
		})
	})
}

// SubmitFilter applies q and reloads the runs immediately (Enter in search).
func (p *RunsPane) SubmitFilter(q string) {
	p.filter = q
	p.filterGen++
	p.Reload()
}

// SetPricing updates slot-time pricing for the Runs Cost column.
func (p *RunsPane) SetPricing(pr app.Pricing) {
	p.pricing = pr
	p.Table.SetColumnHidden("cost", !pr.Shown())
	p.Table.Reload()
}

// CostShown reports whether the Runs Cost column is visible (tests).
func (p *RunsPane) CostShown() bool {
	return !p.Table.ColumnHidden("cost")
}

// Count returns how many runs are listed and whether the list was cut.
func (p *RunsPane) Count() (n int, more bool) { return len(p.runs), p.more }

// Runs returns the listed runs (smoke checks).
func (p *RunsPane) Runs() []store.Run { return p.runs }

// selected shows a selected run's job in the inspector, as the jobs
// scopes do.
func (p *RunsPane) selected(rows []int) {
	if len(rows) != 1 {
		return
	}

	if r, ok := p.run(rows[0]); ok && r.JobID != "" {
		p.s.Inspector.ShowJob(bq.JobRef{Project: r.Project, JobID: r.JobID, Location: r.Location})
	}
}

// NoteView returns the placeholder note label (smoke checks).
func (p *RunsPane) NoteView() objc.ID { return p.note }

func (p *RunsPane) run(i int) (store.Run, bool) {
	if i < 0 || i >= len(p.runs) {
		return store.Run{}, false
	}

	return p.runs[i], true
}

// runByID is the listed run with id (false once a reload dropped it).
func (p *RunsPane) runByID(id int64) (store.Run, bool) {
	for _, r := range p.runs {
		if r.ID == id {
			return r, true
		}
	}

	return store.Run{}, false
}

func (p *RunsPane) openResults(i int) {
	if r, ok := p.run(i); ok {
		p.openRunResults(r)
	}
}

func (p *RunsPane) openRunResults(r store.Run) {
	if r.JobID == "" {
		return
	}

	p.s.SelectTab(TabResults)
	run := p.s.Runner.OpenJob(bq.JobRef{Project: r.Project, JobID: r.JobID, Location: r.Location})
	p.s.showRun(run)
	p.s.noteResultsFile(run, r.FileID) // the query file's column styles
}

// RunAgain runs run i's SQL in the open query, unless a query is running:
// like Run, it is ignored then (and says so).
func (p *RunsPane) RunAgain(i int) {
	if r, ok := p.run(i); ok {
		p.runAgain(r)
	}
}

func (p *RunsPane) runAgain(r store.Run) {
	if p.s.runBlocked() {
		return
	}

	p.s.SelectTab(TabResults)
	p.s.RunSQL(r.SQL)
}

// menu is row i's context menu. Its items act on the run the row showed
// when the menu opened, found again by ID when one is chosen (the list
// may reload meanwhile); a run the list no longer holds does nothing.
func (p *RunsPane) menu(i int, _ string) []appkit.MenuItem {
	r, ok := p.run(i)
	if !ok {
		return nil
	}

	listed := func(act func(store.Run)) func() {
		return func() {
			if now, ok := p.runByID(r.ID); ok {
				act(now)
			}
		}
	}

	items := []appkit.MenuItem{
		{Title: "Insert SQL into Editor", Symbol: "text.insert", Mirror: true, Run: func() { p.s.Editor.AppendText(r.SQL) }},
		{Title: "Run Again", Symbol: "play", Run: listed(p.runAgain)},
		{Title: "Copy SQL", Symbol: "doc.on.doc", Run: func() { copySQLText(p.s, r.SQL) }},
	}

	if r.JobID == "" {
		return items
	}

	row := app.JobRow{Ref: bq.JobRef{Project: r.Project, JobID: r.JobID, Location: r.Location}}

	return append(items, appkit.MenuItem{},
		appkit.MenuItem{Title: "Show Results", Symbol: "tablecells", Run: listed(p.openRunResults)},
		appkit.MenuItem{Title: "Show Details", Symbol: "info.circle", Run: func() { p.s.Inspector.ShowJob(row.Ref) }},
		appkit.MenuItem{Title: "Inspect in New Window", Symbol: "macwindow.badge.plus", Run: func() { p.s.OpenJobInspectorWindow(row.Ref) }},
		appkit.MenuItem{Title: "Copy Job ID", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(r.JobID) }},
		appkit.MenuItem{Title: "Open in BigQuery Console", Symbol: "arrow.up.right.square", Run: func() { appkit.OpenURL(jobConsoleURL(row)) }},
	)
}

type runsSource struct{ p *RunsPane }

func (s runsSource) NumberOfRows() int { return len(s.p.runs) }

func (s runsSource) RowSeparator(int) bool { return true }

// FitText is CellText with the query summary bounded before it is built:
// auto-fit samples up to 200 runs, each up to 16 MiB of SQL.
func (s runsSource) FitText(i int, column string) appkit.CellText {
	if column != "query" {
		return s.CellText(i, column)
	}

	r, ok := s.p.run(i)
	if !ok {
		return appkit.CellText{}
	}

	return appkit.CellText{Text: app.SummaryPrefix(r.SQL, appkit.DefaultFitLimits.TextBytes)}
}

func (s runsSource) CellText(i int, column string) appkit.CellText {
	r, ok := s.p.run(i)
	if !ok {
		return appkit.CellText{}
	}

	switch column {
	case "state":
		state := r.State
		if state == "failed" || state == "cancelled" {
			state = "error"
		}

		return stateCell(state, cmp.Or(r.Error, r.State))
	case "started":
		return appkit.CellText{Text: r.Started.Local().Format(time.DateTime)}
	case "duration":
		return appkit.CellText{Text: seconds(r.Elapsed), Right: true}
	case "processed":
		if r.Bytes == 0 {
			return appkit.CellText{}
		}

		var tip string
		if r.Bytes >= 1024 {
			tip = app.Bytes(r.Bytes)
		}

		return appkit.CellText{Text: app.BytesRound(r.Bytes), Right: true, ToolTip: tip}
	case "cost":
		return slotCostCell(r.SlotMs, s.p.pricing)
	case "rows":
		return appkit.CellText{Text: app.CountInt(r.Rows), Right: true}
	case "query":
		// Bounded like FitText: a run's SQL may be megabytes.
		return appkit.CellText{Text: app.SummaryPrefix(r.SQL, appkit.DefaultFitLimits.TextBytes), ToolTip: app.SQLTip(clipUTF8(r.SQL, maxSQLTipBytes))}
	case "job":
		return appkit.CellText{Text: r.JobID, Secondary: true}
	}

	return appkit.CellText{}
}

// maxLastRuns bounds Shell.lastRuns (one lightweight entry per query file for
// workbook tree tooltips).
const maxLastRuns = 1000

// rememberLastRun keeps a file's latest run for its tree tooltip, stripping
// SQL/Error text that the tooltip never displays.
func (s *Shell) rememberLastRun(path string, r store.Run) {
	if s.lastRuns == nil {
		s.lastRuns = map[string]store.Run{}
	}

	r.SQL, r.Error = "", ""
	s.lastRuns[path] = r

	if len(s.lastRuns) > maxLastRuns {
		evictOldestLastRun(s.lastRuns)
	}
}

func evictOldestLastRun(m map[string]store.Run) {
	var (
		oldestKey string
		oldest    store.Run
		first     = true
	)

	for k, v := range m {
		if first || v.Started.Before(oldest.Started) {
			oldestKey, oldest, first = k, v, false
		}
	}

	if !first {
		delete(m, oldestKey)
	}
}
