//go:build darwin

package smoke

import (
	"fmt"
	"strings"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// selectScrollRepeats is how many times each selection is timed.
const selectScrollRepeats = 3

// selectScrollQueryBytes is the size of the view query the inspector
// scrolls through: a long query from a tool, past the 2,000-line cut.
const selectScrollQueryBytes = 64 << 10

// selectScrollPhase times what a person does that was slow on macOS 26
// (reported 2026-12-05): ⌘A in a grid then a click on one row, in
// Results and in Preview; and scrolling down then up through the JSON
// view and through a view's long query in the inspector. Each step is
// timed on the main thread, drawing included.
func selectScrollPhase(s *ui.Shell, ph *phaseRun) ([]time.Duration, string) {
	var ops, notes []string

	var all []time.Duration

	add := func(name string, ds []time.Duration) {
		worst := time.Duration(0)
		for _, d := range ds {
			worst = max(worst, d)
		}

		ph.timing(name, worst)
		all = append(all, ds...)
		ops = append(ops, fmt.Sprintf("%s %v", name, worst.Round(time.Millisecond)))
	}

	// Results: the query phase's rows.
	sel, one, rows := timeSelectAll(s, s.Results.Table)
	add("results_select_all", sel)
	add("results_click_one", one)
	ph.count("results_rows", int64(rows))

	// Preview: a table's preview in the inspector.
	if t, why := previewTable(s); t != nil {
		sel, one, rows = timeSelectAll(s, t)
		add("preview_select_all", sel)
		add("preview_click_one", one)
		ph.count("preview_rows", int64(rows))
	} else {
		notes = append(notes, "no preview: "+why)
	}

	// JSON view of the results, down to the end and back.
	onMain(func() { s.SelectTab(ui.TabJSON) })
	pumpMainLoop()

	down, up, steps := scrollDownUp(s, s.JSON.Table.Scroll)
	add("json_down_step", down)
	add("json_up_step", up)
	ph.timing("json_down_total", sum(down))
	ph.timing("json_up_total", sum(up))
	ph.count("json_steps", int64(steps))
	onMain(func() { s.SelectTab(ui.TabResults) })

	// A view's long query in the inspector's Details.
	showLongView(s)

	down, up, steps = scrollDownUp(s, s.Inspector.DetailsOutline().Scroll)
	add("view_query_down_step", down)
	add("view_query_up_step", up)
	ph.timing("view_query_down_total", sum(down))
	ph.timing("view_query_up_total", sum(up))
	ph.count("view_query_steps", int64(steps))

	return all, strings.Join(append(ops, notes...), "; ")
}

// timeSelectAll selects every row of t as ⌘A does and then one row as a
// click does, selectScrollRepeats times, and returns both durations and
// t's row count.
func timeSelectAll(s *ui.Shell, t *appkit.Table) (selectAll, clickOne []time.Duration, rows int) {
	onMain(func() { rows = t.Rows() })

	if rows == 0 {
		return nil, nil, 0
	}

	var col string

	onMain(func() {
		cols := objc.Msg(t.View, "tableColumns")
		col = objc.GoString(objc.Msg(objc.Msg(cols, "objectAtIndex:", min(uint64(1), objc.Send[uint64](cols, "count")-1)), "identifier"))
	})

	for i := range selectScrollRepeats {
		selectAll = append(selectAll, timedMain(s, func() { objc.Msg(t.View, "selectAll:", objc.Nil) }))

		// A real click (mouse-down and mouse-up through the table), as
		// a person deselects: it goes through the table's mouse handling
		// and AppKit's drag check, which selectRowIndexes skips.
		r := (i + 1) * rows / (selectScrollRepeats + 1)
		clickOne = append(clickOne, timedMain(s, func() {
			objc.Msg(t.View, "scrollRowToVisible:", int64(r))
			appkit.ClickRow(t, r, col, 1, 0)
		}))
	}

	onMain(func() { t.SelectRows(0, 0) })

	return selectAll, clickOne, rows
}

// scrollDownUp scrolls scroll's document from the top to the bottom in
// half-page steps, then back to the top, and returns each step's main
// thread time per direction and the step count each way.
func scrollDownUp(s *ui.Shell, scroll objc.ID) (down, up []time.Duration, steps int) {
	var docH, pageH float64

	onMain(func() {
		appkit.ScrollDocumentTo(scroll, appkit.Point{})
		docH = appkit.ViewBounds(objc.Msg(scroll, "documentView")).Size.Height
		pageH = appkit.ViewBounds(objc.Msg(scroll, "contentView")).Size.Height
	})

	if docH <= pageH || pageH <= 0 {
		return nil, nil, 0
	}

	step := pageH / 2
	maxY := docH - pageH

	for y := step; y < maxY+step; y += step {
		yy := min(y, maxY)
		down = append(down, timedMain(s, func() { appkit.ScrollDocumentTo(scroll, appkit.Point{Y: yy}) }))
	}

	for y := maxY - step; y > -step; y -= step {
		yy := max(y, 0)
		up = append(up, timedMain(s, func() { appkit.ScrollDocumentTo(scroll, appkit.Point{Y: yy}) }))
	}

	return down, up, len(down)
}

// previewTable loads a table's preview in the inspector and returns its
// grid, or nil and why it did not load.
func previewTable(s *ui.Shell) (*appkit.Table, string) {
	info := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "users"}
	onMain(func() { s.Inspector.Show(info) })

	if !waitMain(loadTimeout, func() bool { return s.Inspector.Current().Name == info.Name && s.Inspector.TableLoaded() }) {
		var cur string

		onMain(func() { cur = s.Inspector.Current().Name })

		return nil, fmt.Sprintf("table metadata did not load (inspector shows %q)", cur)
	}

	onMain(func() { s.Inspector.SelectSegment(2) })

	preview := s.Inspector.PreviewPane()
	if !waitMain(runTimeout, func() bool { run := preview.Current(); return run != nil && run.Snapshot().State == app.RunDone }) {
		var state string

		onMain(func() {
			if run := preview.Current(); run != nil {
				state = fmt.Sprint(run.Snapshot().State)
			} else {
				state = "no run"
			}
		})

		return nil, "preview did not finish: " + state
	}

	pumpMainLoop()

	return preview.Table, ""
}

// showLongView shows a view whose query is selectScrollQueryBytes of a
// reporting query in the inspector's Details.
func showLongView(s *ui.Shell) {
	info := app.ObjectInfo{Kind: app.KindView, Project: app.FakeProject, Dataset: "analytics", Name: "long_view"}
	tbl := &bigquery.Table{
		Type:           "VIEW",
		TableReference: &bigquery.TableReference{ProjectId: app.FakeProject, DatasetId: "analytics", TableId: "long_view"},
		View:           &bigquery.ViewDefinition{Query: jobDetailsPipelineSQL(selectScrollQueryBytes / 80)},
	}

	onMain(func() {
		s.Inspector.ShowTable(info, tbl)
		s.Inspector.SelectSegment(1)
	})
	pumpMainLoop()
}

func sum(ds []time.Duration) time.Duration {
	var t time.Duration
	for _, d := range ds {
		t += d
	}

	return t
}
