//go:build darwin

package ui

import (
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/theme"
)

// runPanes are the panes that show one run: the bottom tabs from Results
// to Job info. A Shell embeds them (s.Results … s.Job); a results window
// has its own.
type runPanes struct {
	Results *ResultsPane
	JSON    *JSONPane
	Chart   *ChartPane
	Plan    *PlanPane
	Graph   *GraphPane
	Job     *JobPane
	// Script lists a script's statements in Results, JSON, Chart, Plan
	// and Graph while the script itself is picked in the job tree; its
	// containers stand in the window for those tabs' views.
	Script *ScriptPanes
	// Statement shows the statement left of the graph; GraphTab holds
	// both and is the Exec Graph tab's view.
	Statement *StatementPane
	GraphTab  *graphTab
}

// runPanesOptions connect the panes to their window.
type runPanesOptions struct {
	Post        func(func())                 // the window's main-thread dispatch
	Notify      func(string)                 // app messages
	NotifyError func(string)                 // error messages (nil: falls back to Notify)
	Fail        func(string, error)          // errors: what failed and why
	Rows        rowSink                      // where inspected rows open
	Chart       chartHost                    // the chart's palette, picks and editor
	Jobs        app.JobsBackend              // Job info
	OnStage     func(*plan.Plan, int64, int) // a selected plan stage (step < 0) or step (step >= 0); nil: none
	Listing     *listingHost                 // what the statement listing's rows do
	Statement   statementPaneStore           // keeps this window's statement pane state (nil: none)
}

func newRunPanes(o runPanesOptions) runPanes {
	res := newResultsPane(o.Post)
	res.Notify, res.NotifyError, res.Fail = o.Notify, o.NotifyError, o.Fail
	json := newJSONPane(o.Post, o.Notify, o.Rows, res)
	json.NotifyError = o.NotifyError
	res.onStatus = json.SetRunStatus // one status text for both tabs

	// The chart's Automatic number format is each column's in the grid,
	// and it calls the columns by their titles there.
	chart := newChartPane(o.Chart)
	chart.formats = res.numberFormats
	chart.titles = res.columnTitles
	chart.rename = res.RenameColumn
	res.onStyles = chart.stylesChanged

	// A stage selected in the graph boxes its SQL, then shows its details
	// as before.
	stmt := newStatementPane(o.Post)
	onStage := func(p *plan.Plan, id int64) {
		stmt.ShowStage(id)

		if o.OnStage != nil {
			o.OnStage(p, id, -1)
		}
	}
	graph := newGraphPane(o.Post, o.Notify, onStage)
	graph.NotifyError = o.NotifyError

	v := runPanes{
		Results:   res,
		JSON:      json,
		Chart:     chart,
		Plan:      newPlanPane(o.Post, o.OnStage),
		Graph:     graph,
		Job:       newJobPane(o.Jobs, o.Post),
		Statement: stmt,
		GraphTab:  newGraphTab(stmt, graph.View, o.Statement),
	}

	listing := o.Listing
	if listing == nil {
		listing = &listingHost{}
	}

	v.Script = newScriptPanes(&v, listing)

	return v
}

// follow routes an update of r: Results and Chart take any run they show
// (they ignore others); JSON, Plan and Graph follow the shown run. It
// reports whether r is the shown run, with its snapshot.
func (v *runPanes) follow(r *app.Run) (shown bool, snap app.RunSnapshot) {
	v.Results.Update(r)
	v.Chart.Update(r)

	if r != v.Results.Current() {
		return false, app.RunSnapshot{}
	}

	snap = r.Snapshot()
	v.JSON.Update(snap)

	v.showJob(snap.JobDetails)

	return true, snap
}

// showJob shows a job's plan in Exec Details and Exec Graph and its
// statement beside the graph (nil clears them). Every path that sets a
// run's plan goes through here, so the statement pane never shows
// another query's SQL beside the graph: a run update, a query switch, a
// Results window's tab and a script's statement pick. Nothing else
// gives Plan or Graph a plan.
func (v *runPanes) showJob(job *bigquery.Job) {
	pl := plan.FromJob(job)
	v.Plan.SetPlan(pl)
	v.Graph.SetPlan(pl)
	v.Statement.SetJob(job, pl)
}

// sqlColors are the theme's SQL token colors, through color (which
// retains them for the window).
func sqlColors(p theme.Palette, color func(string) objc.ID) map[app.SQLKind]objc.ID {
	return map[app.SQLKind]objc.ID{
		app.SQLKeyword: color(p.Tokens["keyword"].Color), app.SQLString: color(p.Tokens["string"].Color),
		app.SQLNumber: color(p.Tokens["number"].Color), app.SQLComment: color(p.Tokens["comment"].Color),
		app.SQLFunction: color(p.Tokens["function"].Color),
	}
}

// applyPalette gives the panes the theme's colors (color converts and
// retains one for the window) and redraws them.
func (v *runPanes) applyPalette(p theme.Palette, color func(string) objc.ID, sql map[app.SQLKind]objc.ID) {
	v.Results.NullColor, v.Results.NumberColor = color(p.Grid.Null), color(p.Grid.Number)
	v.Results.SetScaleStops(scaleStops(p.Scale))
	v.JSON.colors = map[results.JSONKind]objc.ID{
		results.JSONKey: color(p.JSON.Key), results.JSONString: color(p.JSON.String),
		results.JSONNumber: color(p.JSON.Number), results.JSONLiteral: color(p.JSON.Literal),
	}
	v.Graph.Hot = color(p.Plan.Hot)
	v.Graph.Func = color(p.Tokens["function"].Color)
	v.Graph.inks.reset()
	v.Job.src.sqlColors = sql
	v.Statement.SetColors(sql)
	v.Plan.sqlColors = sql

	v.Results.Table.Reload()
	v.JSON.Table.Reload()
	v.Job.Outline.Reload(0)
	v.Plan.Outline.Reload(0)
	appkit.SetNeedsDisplay(v.Graph.Canvas)
	v.Chart.restyle()
}

// setGridFont draws the Results and JSON rows in a font family ("": the
// system's) at a size (ZoomResults).
func (v *runPanes) setGridFont(family string, size float64) {
	v.Results.SetFontFamily(family)
	v.JSON.SetFontFamily(family)
	v.Results.SetFontSize(size)
	v.JSON.SetFontSize(size)
}

// closePanes releases the shown run and stops the chart (the window
// closed).
func (v *runPanes) closePanes() {
	v.Results.Reset()
	v.Results.derive.release()
	v.Results.releaseShades()
	v.JSON.Update(app.RunSnapshot{})
	v.showJob(nil)
	v.Chart.Close()
	v.Job.Close()
	v.Script.hide()
}

func (v *runPanes) addVimHeaderTargets(c *targetCollector, tab int) {
	if c.full() || v == nil {
		return
	}

	switch tab {
	case TabResults:
		if v.Results != nil {
			c.addButton(v.Results.exportButton)
		}
	case TabChart:
		if v.Chart != nil {
			c.addButton(v.Chart.auto)
			c.addChartToolbarTargets(v.Chart.tb)
		}
	case TabGraph:
		if v.Graph != nil {
			c.addButton(v.Graph.Copy)
			c.addButton(v.Graph.callClear)
		}

		if v.Statement != nil {
			c.addButton(v.Statement.Fold)
		}
	}
}

func (v *runPanes) addVimViewportTargets(c *targetCollector, tab int) {
	if c.full() || v == nil {
		return
	}

	switch tab {
	case TabResults:
		if v.Results != nil {
			c.addTableTargets(v.Results.Table, true)
		}
	case TabJSON:
		if v.JSON != nil {
			c.addTableTargets(v.JSON.Table, false)
		}
	case TabPlan:
		if v.Plan != nil {
			c.addOutlineTargets(v.Plan.Outline)
		}
	case TabGraph:
		if v.Graph != nil {
			c.addGraphTargets(v.Graph)
		}
	case TabJob:
		if v.Job != nil {
			c.addOutlineTargets(v.Job.Outline)
		}
	}
}
