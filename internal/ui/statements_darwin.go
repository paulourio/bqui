//go:build darwin

package ui

import (
	"strconv"
	"strings"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// Statement listing limits and texts.
const (
	viewResultsText = "View Results"
	stagesFetching  = "…"
	stagesUnknown   = "—"
	// maxStatementDetails bounds the statements whose jobs the listing
	// reads for their stage counts.
	maxStatementDetails = 200
)

// Statement listing item handles: the row at listing position k is
// 2k+2, its expanded SQL 2k+3 (rows.at maps a position to its
// statement).
func listingItem(stmt int) uint64 { return uint64(2*stmt + 2) } //nolint:gosec // stmt ≥ 0

func listingBody(stmt int) uint64 { return uint64(2*stmt + 3) } //nolint:gosec // stmt ≥ 0

func listingStmt(item uint64) (stmt int, body bool) {
	return int(item-2) / 2, item%2 == 1 //nolint:gosec // handles are small
}

// statementRows is the statement listing's model, shared by the three
// panes that show it (a view has one superview).
type statementRows struct {
	parent  *bigquery.Job
	script  app.Script
	stages  map[string]app.StageCount // by job ID, from jobs.get (stage prefetch)
	pending map[string]bool           // a jobs.get in flight
	limit   bool                      // past MaxStatementDetails: stage counts not fetched
	// index lists the statements shown, by position (nil: all, in
	// execution order); runOf labels a grouped statement's run ("#2 of
	// 3").
	index     []int
	runOf     map[int]string
	pricing   app.Pricing
	state     string // the run's state for the summary (app.Statement…)
	summary   string
	rootItems []uint64
}

// listingHost is what the listing's rows do.
type listingHost struct {
	pick        func(stmt int)         // select a statement (the job tree's pick)
	viewResults func(stmt int)         // View Results
	goTo        func(st app.Statement) // the line:col button (nil: none)
	menu        func(stmt int) []appkit.MenuItem
}

// StatementsPane lists a script's statements: a summary line, an
// optional hint, and one row per statement with its status, position,
// SQL, stages, bytes, cost and a View Results link; a row's triangle
// shows its whole SQL.
type StatementsPane struct {
	View    objc.ID
	Outline *appkit.Outline

	summary, hint objc.ID
	rows          *statementRows
	host          *listingHost
	shown         int // statements listed
}

func newStatementsPane(rows *statementRows, host *listingHost, hint string) *StatementsPane {
	p := &StatementsPane{rows: rows, host: host}
	p.Outline = appkit.NewOutline(statementSource{p}, appkit.OutlineOptions{
		Columns: []appkit.Column{
			{ID: "num", Title: "#", Width: 64, MinWidth: 48},
			{ID: "status", Title: "Status", Width: 110},
			{ID: "pos", Title: "Line", Width: 72},
			{ID: "sql", Title: "SQL", Width: 320, MinWidth: 120},
			{ID: "stages", Title: "Stages", Width: 60},
			{ID: "bytes", Title: "Processed", Width: 86},
			{ID: "cost", Title: "Cost", Width: 70},
			{ID: "results", Title: "", Width: 120},
		},
		AutomaticRowHeights: true,
		OnSelect: func(item uint64) {
			if item == 0 {
				return
			}

			if k, _ := listingStmt(item); host.pick != nil && k < rows.count() {
				host.pick(rows.at(k))
			}
		},
		Menu: func(item uint64) []appkit.MenuItem {
			if item == 0 || host.menu == nil {
				return nil
			}

			k, _ := listingStmt(item)
			if k >= rows.count() {
				return nil
			}

			return host.menu(rows.at(k))
		},
	})
	appkit.SetIdentifier(p.Outline.View, "statement-listing")

	p.summary = appkit.Label("", statusFontSize)
	objc.Msg(p.summary, "setLineBreakMode:", lineBreakTruncatingTail)
	p.hint = appkit.SecondaryLabel(hint)
	objc.Msg(p.hint, "setLineBreakMode:", lineBreakTruncatingTail)
	appkit.SetHidden(p.hint, hint == "")

	// Long lines truncate rather than widen the bottom pane.
	for _, l := range []objc.ID{p.summary, p.hint} {
		appkit.SetCompressionResistance(l, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	}

	top := appkit.VStack(4, statusInset, p.summary, p.hint)
	p.View = appkit.NewView()

	for _, v := range []objc.ID{top, p.Outline.Scroll} {
		appkit.UseAutoLayout(v)
		objc.Msg(p.View, "addSubview:", v)
	}

	lead, trail := appkit.Anchor(p.View, "leadingAnchor"), appkit.Anchor(p.View, "trailingAnchor")
	appkit.Activate(
		appkit.Equal(appkit.Anchor(top, "topAnchor"), appkit.Anchor(p.View, "topAnchor"), 6),
		appkit.Equal(appkit.Anchor(top, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(top, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(p.Outline.Scroll, "topAnchor"), appkit.Anchor(top, "bottomAnchor"), 6),
		appkit.Equal(appkit.Anchor(p.Outline.Scroll, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(p.Outline.Scroll, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(p.Outline.Scroll, "bottomAnchor"), appkit.Anchor(p.View, "bottomAnchor"), 0),
	)

	return p
}

// reload shows the shared rows: a new statement count reloads the
// outline, else the rows redraw in place (expanded SQL stays open).
func (p *StatementsPane) reload() {
	summary := p.rows.summary
	if summary == "" {
		summary = p.rows.summaryLine()
	}

	appkit.SetString(p.summary, summary)
	p.setCostShown(p.rows.pricing.Shown())

	if n := p.rows.count(); n != p.shown {
		p.shown = n
		p.Outline.Reload(0)

		return
	}

	p.Outline.RedrawVisible()
}

func (p *StatementsPane) setCostShown(on bool) {
	if col := objc.Msg(p.Outline.View, "tableColumnWithIdentifier:", objc.String("cost")); col != objc.Nil {
		if objc.Send[bool](col, "isHidden") != !on {
			objc.Msg(col, "setHidden:", !on)
		}
	}
}

// selectStmt selects statement stmt's row without picking it again (the
// OnSelect that follows sees the pick already made).
func (p *StatementsPane) selectStmt(stmt int) {
	if stmt < 0 {
		if objc.Send[int64](p.Outline.View, "numberOfSelectedRows") > 0 {
			p.Outline.Deselect()
		}

		return
	}

	if p.Outline.Selected() != listingItem(stmt) {
		p.Outline.Select(listingItem(stmt))
	}
}

// Summary is the line over the rows (smoke checks).
func (p *StatementsPane) Summary() string { return appkit.StringValue(p.summary) }

// Hint is the line under the summary (smoke checks; "" when hidden).
func (p *StatementsPane) Hint() string {
	if viewHidden(p.hint) {
		return ""
	}

	return appkit.StringValue(p.hint)
}

// Rows is how many statements the pane lists (smoke checks).
func (p *StatementsPane) Rows() int { return p.shown }

// Item is statement stmt's row (smoke checks).
func (p *StatementsPane) Item(stmt int) uint64 { return listingItem(stmt) }

// CellText is the text of column id on statement stmt's row (smoke
// checks).
func (p *StatementsPane) CellText(stmt int, id string) appkit.CellText {
	return statementSource{p}.CellText(listingItem(stmt), id)
}

// CostShown reports whether the cost column shows (smoke checks).
func (p *StatementsPane) CostShown() bool {
	col := objc.Msg(p.Outline.View, "tableColumnWithIdentifier:", objc.String("cost"))

	return col != objc.Nil && !objc.Send[bool](col, "isHidden")
}

// Menu is statement stmt's row menu (smoke checks).
func (p *StatementsPane) Menu(stmt int) []appkit.MenuItem {
	if p.host.menu == nil {
		return nil
	}

	return p.host.menu(stmt)
}

// ClickViewResults runs statement stmt's View Results (smoke checks):
// false when it has none (not done).
func (p *StatementsPane) ClickViewResults(stmt int) bool {
	c := p.CellText(stmt, "results")
	if len(c.Buttons) == 0 {
		return false
	}

	c.Buttons[0].Run()

	return true
}

// count is how many statements the listing shows.
func (r *statementRows) count() int {
	if r.index != nil {
		return len(r.index)
	}

	return len(r.script.Statements)
}

// at is the statement at listing position k.
func (r *statementRows) at(k int) int {
	if r.index != nil {
		return r.index[k]
	}

	return k
}

// ensureRootItems returns the cached root item handles for 0..count()-1.
func (r *statementRows) ensureRootItems() []uint64 {
	n := r.count()
	if cap(r.rootItems) < n {
		r.rootItems = make([]uint64, n)
		for k := range r.rootItems {
			r.rootItems[k] = listingItem(k)
		}
	} else if len(r.rootItems) < n {
		prev := len(r.rootItems)
		r.rootItems = r.rootItems[:n]

		for k := prev; k < n; k++ {
			r.rootItems[k] = listingItem(k)
		}
	}

	return r.rootItems[:n]
}

// summaryLine sums the script up: "5.2 s elapsed · 4 statements · ✓
// Succeeded · 15.9 MiB processed · $0.02".
func (r *statementRows) summaryLine() string {
	sum := app.ScriptSummaryOf(r.parent, r.script, time.Now())
	if r.state != "" {
		sum.State = r.state
	}

	parts := []string{
		seconds(sum.Elapsed) + " elapsed",
		app.CountInt(int64(sum.Statements)) + " " + plural(sum.Statements, "statement"),
		stateWord(sum.State, sum.Error),
		app.Bytes(sum.Processed) + " processed",
	}

	if r.pricing.Shown() {
		parts = append(parts, r.pricing.Format(r.pricing.Cost(sum.SlotMs)))
	}

	line := strings.Join(parts, " · ")
	if note := r.script.Note(); note != "" {
		line += " — " + note
	}

	return line
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}

	return word + "s"
}

// stateWord is a state as the listing words it.
func stateWord(state, errText string) string {
	switch state {
	case app.StatementDone:
		return "✓ Succeeded"
	case app.StatementRunning:
		return "Running"
	case app.StatementPending:
		return "Pending"
	case app.StatementCancelled:
		return "⊘ Cancelled"
	case app.StatementUnknown:
		return "? Unknown"
	case app.StatementFailed:
		if errText != "" {
			return "✕ Failed: " + firstLineOf(errText)
		}

		return "✕ Failed"
	}

	return state
}

func firstLineOf(s string) string {
	line, _, _ := strings.Cut(s, "\n")

	return line
}

// stagesText is a statement's Stages cell: "4", "3 of 4", "…" while its
// job is fetched, "—" when unknown (with why in tip).
func (r *statementRows) stagesText(st *app.Statement) (text, tip string) {
	c := st.Stages
	if got, ok := r.stages[st.Ref.JobID]; ok {
		c = got
	}

	switch {
	case c.Known && c.Done == c.Total:
		return strconv.Itoa(c.Total), ""
	case c.Known:
		return strconv.Itoa(c.Done) + " of " + strconv.Itoa(c.Total), ""
	case r.pending[st.Ref.JobID]:
		return stagesFetching, "Reading the statement's job"
	case r.limit:
		return stagesUnknown, "Stage counts are read for the first " + strconv.Itoa(maxStatementDetails) + " statements only"
	}

	return stagesUnknown, ""
}

// statementSource feeds a StatementsPane.
type statementSource struct{ p *StatementsPane }

func (s statementSource) stmt(item uint64) (*app.Statement, int, bool, bool) {
	if item < 2 {
		return nil, 0, false, false
	}

	k, body := listingStmt(item)
	if k < 0 || k >= s.p.rows.count() {
		return nil, 0, false, false
	}

	i := s.p.rows.at(k)

	return &s.p.rows.script.Statements[i], i, body, true
}

func (s statementSource) Children(parent uint64) []uint64 {
	if parent == 0 {
		return s.p.rows.ensureRootItems()
	}

	if _, _, body, ok := s.stmt(parent); ok && !body {
		k, _ := listingStmt(parent)

		return []uint64{listingBody(k)}
	}

	return nil
}

func (s statementSource) Expandable(item uint64) bool {
	_, _, body, ok := s.stmt(item)

	return ok && !body
}

func (s statementSource) Cell(item uint64) appkit.OutlineCell {
	st, _, body, ok := s.stmt(item)
	if !ok || body {
		return appkit.OutlineCell{}
	}

	return appkit.OutlineCell{Title: strconv.Itoa(st.Number), Symbol: treeSymbol(st.State), Secondary: st.Expression}
}

func (s statementSource) CellText(item uint64, column string) appkit.CellText {
	st, i, body, ok := s.stmt(item)

	switch {
	case !ok, body && column != "sql":
		return appkit.CellText{}
	case body:
		text := st.Text
		if st.TextCut {
			text += "\n… (statement text cut at " + app.Bytes(app.MaxStatementTextBytes) + ")"
		}

		return appkit.CellText{Text: text, Mono: true, Wrap: true, Body: true}
	}

	return s.rowCell(st, i, column)
}

// rowCell is column's cell on statement i's row.
func (s statementSource) rowCell(st *app.Statement, i int, column string) appkit.CellText {
	r := s.p.rows

	switch column {
	case "status":
		text := stateWord(st.State, st.Error)
		if st.Handled {
			text = "✕ Failed (handled): " + firstLineOf(st.Error)
		}

		if st.Expression {
			text = "Expression · " + text
		}

		if run := s.p.rows.runOf[i]; run != "" {
			text = run + " · " + text
		}

		return appkit.CellText{Text: text, Secondary: st.Expression, ToolTip: st.Error}
	case "pos":
		return s.posCell(st)
	case "sql":
		tip := clipUTF8(st.Text, maxSQLTipBytes)
		line := st.FirstLine(maxSQLTipBytes)

		if st.TextCut {
			tip += "\n(statement text cut at " + app.Bytes(app.MaxStatementTextBytes) + ")"
		}

		return appkit.CellText{Text: line, Data: true, Secondary: st.Expression, ToolTip: tip}
	case "stages":
		text, tip := r.stagesText(st)

		return appkit.CellText{Text: text, Right: true, ToolTip: tip}
	case "bytes":
		if st.CacheHit {
			return appkit.CellText{Text: "cached", Secondary: true, Right: true}
		}

		return appkit.CellText{Text: app.Bytes(st.Processed), Right: true}
	case "cost":
		if !r.pricing.Shown() {
			return appkit.CellText{}
		}

		return appkit.CellText{Text: r.pricing.Format(r.pricing.Cost(st.SlotMs)), Right: true}
	case "results":
		return s.resultsCell(st, i)
	}

	return appkit.CellText{}
}

// posCell is a statement's line:col with its go-to button.
func (s statementSource) posCell(st *app.Statement) appkit.CellText {
	if st.Pos.Line <= 0 {
		return appkit.CellText{}
	}

	c := appkit.CellText{Text: strconv.Itoa(st.Pos.Line) + ":" + strconv.Itoa(st.Pos.Column), Mono: true, Right: true}
	if goTo := s.p.host.goTo; goTo != nil && st.Procedure == "" {
		val := *st
		c.Buttons = []appkit.CellButton{{
			Icon: appkit.Icon{Symbol: "text.cursor"}, Tip: "Go to line " + strconv.Itoa(st.Pos.Line) + " in the editor",
			Run: func() { goTo(val) },
		}}
	}

	return c
}

// resultsCell is a finished statement's View Results link.
func (s statementSource) resultsCell(st *app.Statement, i int) appkit.CellText {
	if st.State != app.StatementDone || s.p.host.viewResults == nil {
		return appkit.CellText{}
	}

	view := s.p.host.viewResults

	return appkit.CellText{Text: viewResultsText, Buttons: []appkit.CellButton{{
		Icon: appkit.Icon{Symbol: "tablecells"}, Tip: viewResultsText, Run: func() { view(i) },
	}}}
}
