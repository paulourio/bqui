//go:build darwin

package ui

import (
	"slices"
	"strconv"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// Texts of the tabs while a script itself is picked.
const (
	scriptPlanHint  = "A script has no plan of its own: pick a statement to see its stages."
	scriptGraphHint = "A script has no plan of its own: pick a statement to see its graph."
	scriptChartNote = "Pick a statement to chart its results."
)

// Tab containers ScriptPanes wraps, by index.
const (
	spResults = iota
	spJSON
	spChart
	spPlan
	spGraph
	spCount
)

// ScriptPanes shows a script's statement listing in the tabs that follow
// the picked job, while the script itself is picked: Results, Exec Details
// and Exec Graph list the statements, JSON has one line per statement,
// Chart asks for a statement. Each tab's container holds the tab's own
// view and the listing's, one of them hidden.
type ScriptPanes struct {
	rows *statementRows
	host *listingHost

	Results, Plan, Graph *StatementsPane
	JSON                 *appkit.Table
	jsonPane             *JSONPane // its theme colors
	chartNote            objc.ID
	lines                [][]byte

	tabs [spCount]objc.ID // containers
	own  [spCount]objc.ID // the tabs' own views
	over [spCount]objc.ID // the listing's views
	on   bool
}

func newScriptPanes(v *runPanes, host *listingHost) *ScriptPanes {
	sp := &ScriptPanes{rows: &statementRows{}, host: host, jsonPane: v.JSON}
	sp.Results = newStatementsPane(sp.rows, host, "")
	sp.Plan = newStatementsPane(sp.rows, host, scriptPlanHint)
	sp.Graph = newStatementsPane(sp.rows, host, scriptGraphHint)
	sp.JSON = appkit.NewTable(listingJSONSource{sp}, appkit.TableOptions{})
	sp.JSON.SetColumns([]appkit.TableColumn{{ID: gutterID, Width: 40, Fixed: true}, {ID: "json", Width: 2000}})
	sp.chartNote = appkit.SecondaryLabel(scriptChartNote)

	chartBox := appkit.NewView()
	appkit.AddCenteredWrapping(chartBox, sp.chartNote, 16)

	sp.own = [spCount]objc.ID{v.Results.View, v.JSON.View, v.Chart.View, v.Plan.View, v.GraphTab.View}
	sp.over = [spCount]objc.ID{sp.Results.View, sp.JSON.Scroll, chartBox, sp.Plan.View, sp.Graph.View}

	for i := range sp.tabs {
		sp.tabs[i] = appkit.NewView()
		appkit.AddFilling(sp.tabs[i], sp.own[i], 0)
		appkit.AddFilling(sp.tabs[i], sp.over[i], 0)
		appkit.SetHidden(sp.over[i], true)
	}

	return sp
}

// Tabs are the containers in place of the Results, JSON, Chart, Plan
// and Graph views, in that order.
func (sp *ScriptPanes) Tabs() [spCount]objc.ID { return sp.tabs }

// show lists parent's statements (state: the run's, for the summary) in
// place of the tabs' own views; picked is the statement to select (-1:
// none).
func (sp *ScriptPanes) show(parent *bigquery.Job, script app.Script, state string, pricing app.Pricing, d stageDetails, v listingView) {
	r := sp.rows
	listed := !sameStatements(r.script, script) || !slices.Equal(r.index, v.index) // a new listing, not a stage count
	r.parent, r.script, r.state, r.pricing = parent, script, state, pricing
	r.stages, r.pending, r.limit = d.Stages, d.Pending, d.Limit
	r.index, r.runOf = v.index, v.runOf
	r.summary = r.summaryLine()

	for _, p := range []*StatementsPane{sp.Results, sp.Plan, sp.Graph} {
		p.reload()
	}

	if listed || !sp.on {
		sp.lines = app.ScriptListingJSON(v.script(script))
		sp.JSON.Reload()
	}
	sp.selectStmt(-1) // a click on any row picks it again
	sp.setOn(true)
}

// listingView is what the listing shows of a script: every statement in
// execution order, or the runs of one group (index), each grouped run
// labelled (runOf).
type listingView struct {
	index []int
	runOf map[int]string
}

// script is s narrowed to the view's statements.
func (v listingView) script(s app.Script) app.Script {
	if v.index == nil {
		return s
	}

	out := s
	out.Statements = make([]app.Statement, 0, len(v.index))

	for _, i := range v.index {
		out.Statements = append(out.Statements, s.Statements[i])
	}

	return out
}

// sameStatements reports two listings sharing their statements (the
// same load: only stage counts or the summary changed since).
func sameStatements(a, b app.Script) bool {
	return len(a.Statements) == len(b.Statements) &&
		(len(a.Statements) == 0 || &a.Statements[0] == &b.Statements[0])
}

// hide shows the tabs' own views again.
func (sp *ScriptPanes) hide() { sp.setOn(false) }

func (sp *ScriptPanes) setOn(on bool) {
	if sp.on == on {
		return
	}

	sp.on = on

	for i := range sp.tabs {
		appkit.SetHidden(sp.own[i], on)
		appkit.SetHidden(sp.over[i], !on)
	}
}

// Shown reports whether the listing shows (smoke checks).
func (sp *ScriptPanes) Shown() bool { return sp.on }

// JSONLines is how many JSON lines the listing shows (smoke checks).
func (sp *ScriptPanes) JSONLines() int { return len(sp.lines) }

// JSONLine is line i of the listing's JSON (smoke checks).
func (sp *ScriptPanes) JSONLine(i int) string {
	if i < 0 || i >= len(sp.lines) {
		return ""
	}

	return string(sp.lines[i])
}

// ChartNote is what Chart says while the script is picked (smoke checks).
func (sp *ScriptPanes) ChartNote() string { return appkit.StringValue(sp.chartNote) }

// selectStmt selects a statement's row in each listing.
func (sp *ScriptPanes) selectStmt(stmt int) {
	for _, p := range []*StatementsPane{sp.Results, sp.Plan, sp.Graph} {
		p.selectStmt(stmt)
	}
}

// listingJSONSource feeds the listing's JSON lines.
type listingJSONSource struct{ sp *ScriptPanes }

func (s listingJSONSource) NumberOfRows() int { return len(s.sp.lines) }

func (s listingJSONSource) RowSeparator(int) bool { return true }

func (s listingJSONSource) CellText(i int, column string) appkit.CellText {
	if i < 0 || i >= len(s.sp.lines) {
		return appkit.CellText{}
	}

	if column == gutterID {
		return appkit.CellText{Text: strconv.Itoa(i + 1), Secondary: true, Right: true}
	}

	line := jsonLine{head: string(s.sp.lines[i])}

	return appkit.CellText{Text: line.head, Mono: true, Spans: jsonSpans(line, s.sp.jsonPane.colors)}
}
