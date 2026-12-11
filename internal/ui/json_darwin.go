//go:build darwin

package ui

import (
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

const (
	jsonLineRunes = app.JSONLineRunes // a line shows this many characters, then a note
	jsonMinWidth  = 600.0
	jsonColMinW   = 200.0
	// jsonOtherEm bounds the width of a non-ASCII rune in the mono cell
	// font, in em (CJK is about 1, emoji and fallback fonts stay under 2).
	jsonOtherEm = 2.0
)

// Test hooks: rows encoded, CoreText measures and column width changes
// made by the JSON view's width logic (main thread).
var jsonEncodes, jsonMeasures, jsonApplies int

// rowSink is where a run's rows open for inspection: the window's
// inspector, or a results window's drawer.
type rowSink interface {
	ShowRow(fields []results.Field, row []any, index int64, focus string)
	ShowRowJSON(fields []results.Field, row []any, index int64)
	SyncRowForm(asJSON bool)
	ForgetRow()
	ShowsResultRow(index int64) bool
	JSONColumns() int
}

var _ rowSink = (*InspectorPane)(nil)

// JSONPane shows one compact JSON object per result row, encoded on demand
// from the grid's chunk cache; the whole result is never materialized.
type JSONPane struct {
	View  objc.ID
	Table *appkit.Table
	// OnZoomScroll receives a ⌘-scroll over the rows in points (positive
	// zooms in).
	OnZoomScroll func(dy float64)
	// OpenWindow opens the results in a new window (nil: no menu item).
	OpenWindow func()

	post   func(func()) // the window's main-thread dispatch
	notify func(string) // app messages (nil: dropped)
	// NotifyError shows copy errors (nil: falls back to notify).
	NotifyError func(string)
	sink        rowSink      // where rows open (nil: nowhere)
	res         *ResultsPane // the results pane whose run the rows are (nil: none)

	grid    *results.Grid
	rows    int64
	total   int64   // the result's row count when known (0: unknown)
	gutterW float64 // the row-number gutter's width last applied
	w       jsonWidth
	note    objc.ID
	// status is the results pane's status line, shown over the rows while
	// the run is not done (statusBox holds it, inset); runText and
	// runState are the last status the results pane showed.
	status, statusBox objc.ID
	runText           string
	runState          app.RunState
	// idleNote is the note Update chose for when no run status shows:
	// before a run, or for a statement that returns no rows.
	idleNote string
	// notifyHook, when set, receives copy messages instead of the
	// status bar (tests).
	notifyHook func(string)
	// sample is the strip over the rows that says when Copy All copied
	// only the loaded rows (sample_darwin.go).
	sample *sampleNote
	// colors by JSON token kind (theme); nil disables syntax coloring.
	colors map[results.JSONKind]objc.ID
}

// jsonWidth is the JSON column's width: the widest line the table has
// shown since the grid was set, measured at the current font.
type jsonWidth struct {
	text    string             // that line as shown (≤ 4,096 runes + note)
	w       float64            // its width + colPadding, ≥ jsonMinWidth
	size    float64            // the font size w and m are for
	family  string             // the font family w and m are for
	m       appkit.MonoMetrics // advances at size
	queued  bool               // an apply is posted
	applied float64            // the width last given to the column
}

// newJSONPane builds a JSON view. post is the window's main-thread
// dispatch, notify shows app messages, rows receives inspected rows and
// res is the results pane whose run the view follows; each may be nil
// for a pane built on its own (tests).
func newJSONPane(post func(func()), notify func(string), rows rowSink, res *ResultsPane) *JSONPane {
	p := &JSONPane{post: orMain(post), notify: notify, sink: rows, res: res}
	p.Table = appkit.NewTable(jsonSource{p: p}, appkit.TableOptions{
		CopyAction: p.copyRows,
		Menu:       p.menu,
		OnSelect: func(rows []int) {
			if len(rows) == 1 {
				p.inspect(rows[0])
			}
		},
		OnReclick: p.reinspect,
		OnCommandScroll: func(dy float64, precise bool) {
			if p.OnZoomScroll != nil {
				p.OnZoomScroll(wheelPoints(dy, precise))
			}
		},
	})
	p.w = jsonWidth{w: jsonMinWidth, applied: jsonMinWidth}
	p.measureFont()
	p.gutterW = rowGutterWidth(p.Table, 0)
	p.Table.SetColumns(p.columns(jsonMinWidth))
	p.note = appkit.SecondaryLabel(jsonBeforeRun)

	// The run's status and the sample strip over the rows; the stack
	// drops them while hidden.
	p.status = appkit.WrappingLabel("", statusFontSize)
	objc.Msg(p.status, "setTextColor:", objc.Msg(objc.Cls("NSColor"), "secondaryLabelColor"))
	p.statusBox = appkit.VStack(0, statusInset, p.status)
	appkit.SetHidden(p.statusBox, true)
	p.sample = newSampleNote(statusInset)
	p.View = appkit.NewView()
	appkit.AddFilling(p.View, appkit.VStack(4, 0, p.statusBox, p.sample.View, p.Table.Scroll), 0)
	appkit.AddCenteredWrapping(p.View, p.note, 16)
	appkit.SetHidden(p.Table.Scroll, true)

	return p
}

// SetRunStatus shows the results pane's status for the run the view
// follows (ResultsPane.onStatus): in place of the rows while it has
// none, over them while the run is not done. "" shows the note Update
// chose (before a run, or a statement without rows).
func (p *JSONPane) SetRunStatus(text string, st app.RunState) {
	p.runText, p.runState = text, st
	p.syncStatus()
}

func (p *JSONPane) syncStatus() {
	note := p.idleNote
	if note == "" {
		note = jsonBeforeRun
	}

	// A finished run with no rows keeps the note (a statement's "returns
	// no rows"); a running, failed or cancelled one shows its status.
	if p.runText != "" && p.runState != app.RunDone {
		note = p.runText
	}

	appkit.SetString(p.note, note)
	appkit.SetString(p.status, p.runText)
	appkit.SetHidden(p.statusBox, p.grid == nil || p.runText == "" || p.runState == app.RunDone)
}

// StatusText returns the run status the view shows, centered or over
// the rows, "" for none (smoke checks).
func (p *JSONPane) StatusText() string {
	switch {
	case p.grid == nil && p.runText != "" && p.runState != app.RunDone:
		return objc.GoString(objc.Msg(p.note, "stringValue"))
	case !objc.Send[bool](p.statusBox, "isHidden"):
		return objc.GoString(objc.Msg(p.status, "stringValue"))
	}

	return ""
}

func (p *JSONPane) columns(jsonW float64) []appkit.TableColumn {
	return []appkit.TableColumn{
		{ID: gutterID, Title: gutterTitle, Width: p.gutterW, MinWidth: gutterMinWidth},
		{ID: "json", Title: "JSON", Width: jsonW, MinWidth: jsonColMinW, MaxWidth: max(jsonW, 100_000.0)},
	}
}

// Note returns the text shown instead of rows (smoke checks).
func (p *JSONPane) Note() string { return appkit.StringValue(p.note) }

// JSON tab texts shown instead of rows.
const (
	jsonBeforeRun = "Run a query to see its rows as JSON."
	jsonStatement = "This statement returns no rows."
	// jsonNotLoaded is a CTAS before Load Rows read its created table.
	jsonNotLoaded = "The created table's rows are not loaded. Click Load Rows in Results to see them here."
)

// Update follows the current run's grid (main thread).
func (p *JSONPane) Update(snap app.RunSnapshot) {
	note := jsonBeforeRun
	switch {
	case app.CanLoadRows(snap):
		note = jsonNotLoaded
	case snap.State == app.RunDone && snap.Grid == nil && snap.Kind != app.RunKindPreview:
		note = jsonStatement
	}

	p.idleNote = note
	if (p.runText == "" || p.runState == app.RunDone) && appkit.StringValue(p.note) != note {
		appkit.SetString(p.note, note)
	}

	if snap.Grid != p.grid {
		// A row from the replaced result stays in the inspector, as it
		// did before, but no longer follows the bottom tab.
		if p.sink != nil {
			p.sink.ForgetRow()
		}

		// The rows reloadData shows widen the column on the next turn of
		// the main loop; nothing is sampled here.
		p.grid, p.rows = snap.Grid, 0
		p.w.text, p.w.w, p.w.applied = "", jsonMinWidth, jsonMinWidth
		p.sample.Set("")

		if p.Table.FontSize() != p.w.size || p.Table.FontFamily() != p.w.family {
			p.measureFont()
		}

		appkit.SetHidden(p.Table.Scroll, p.grid == nil)
		appkit.SetHidden(p.note, p.grid != nil)
		p.syncStatus()

		if p.grid == nil {
			p.rows, p.total, p.gutterW = 0, 0, rowGutterWidth(p.Table, 0)
			p.Table.SetColumns(p.columns(jsonMinWidth))
			p.Table.Reload()

			return
		}

		rows, _, _ := p.grid.Size()
		p.rows, p.total = rows, snap.TotalRows
		p.gutterW = rowGutterWidth(p.Table, max(rows, p.total))

		p.Table.SetColumns(p.columns(jsonMinWidth))
		p.Table.Reload()
		p.Table.ScrollToTop()

		return
	}

	if p.grid == nil {
		return
	}

	p.checkFontSize(true)

	defer p.syncGutter()

	p.total = snap.TotalRows

	if rows, _, _ := p.grid.Size(); rows != p.rows {
		first := p.rows == 0
		p.rows = rows

		p.Table.NoteRowsChanged()

		if first {
			p.Table.ScrollToTop()
		}
	}
}

// SetFontSize zooms the rows: their font, the row height and the JSON
// column's width.
func (p *JSONPane) SetFontSize(size float64) {
	p.Table.SetFontSize(size)
	p.refont()
}

// SetFontFamily draws the rows in a font family ("": the system's): their
// font, the row height and the JSON column's width. JSON lines keep a
// monospaced font (see appkit.Table.SetFontFamily).
func (p *JSONPane) SetFontFamily(family string) {
	p.Table.SetFontFamily(family)
	p.refont()
}

// refont follows a new cell font: the row height and the column's width.
func (p *JSONPane) refont() {
	p.Table.SetRowHeight(tableRowHeight(p.Table))
	p.checkFontSize(true)

	// The table's reload may have asked for the row count already, which
	// rescaled the width and posted the apply: apply it now.
	if p.grid != nil {
		p.applyWidth()
	}
}

// syncGutter resizes the row-number gutter when the widest row number or
// the font size changes.
func (p *JSONPane) syncGutter() {
	if w := rowGutterWidth(p.Table, max(p.rows, p.total)); w != p.gutterW {
		p.gutterW = w
		p.Table.SetColumnWidth(gutterID, w)
	}
}

// checkFontSize rescales the width when the table's font size changed:
// the stored line is measured again at the new size, so zooming out
// narrows the column. sync applies the width at once; from inside a
// delegate callback (NumberOfRows) it is posted instead.
func (p *JSONPane) checkFontSize(sync bool) {
	// NewTable asks for the row count before p.Table is set.
	if p.Table == nil {
		return
	}

	if fs := p.Table.FontSize(); fs <= 0 || (fs == p.w.size && p.Table.FontFamily() == p.w.family) {
		return
	}

	p.measureFont()

	p.w.w = jsonMinWidth
	if p.w.text != "" {
		p.w.w = max(jsonMinWidth, p.lineWidth(p.w.text)+colPadding)
	}

	if p.grid == nil {
		return
	}

	if sync {
		p.applyWidth()
	} else {
		p.queueApply()
	}
}

// measureFont measures the mono cell font's advances at the table's size
// (two CoreText calls).
func (p *JSONPane) measureFont() {
	const probe = 64

	size := p.Table.FontSize()
	jsonMeasures += 2
	p.w.size, p.w.family = size, p.Table.FontFamily()
	p.w.m = appkit.MonoMetrics{
		Advance:  p.Table.MeasureTextWidth(strings.Repeat("0", probe), true) / probe,
		Ellipsis: p.Table.MeasureTextWidth("…", true),
		Other:    jsonOtherEm * size,
	}
}

// lineWidth is text's width at the current font: arithmetic for ASCII,
// one CoreText measure otherwise.
func (p *JSONPane) lineWidth(text string) float64 {
	w, exact := appkit.MonoWidth(text, p.w.m)
	if !exact {
		jsonMeasures++
		w = p.Table.MeasureTextWidth(text, true)
	}

	return w
}

// noteLine widens the column when a line the table shows is wider than
// any shown before. Most lines stop at the arithmetic upper bound.
func (p *JSONPane) noteLine(text string) {
	if text == "" || p.grid == nil {
		return
	}

	// The widest line, drawn again, needs no new measure.
	if ub, _ := appkit.MonoWidth(text, p.w.m); ub+colPadding <= p.w.w || text == p.w.text {
		return
	}

	if w := p.lineWidth(text) + colPadding; w > p.w.w {
		p.w.text, p.w.w = text, w
		p.queueApply()
	}
}

// queueApply posts one apply of the width for the next turn of the main
// loop: cell requests come inside a delegate callback, where the table
// must not change.
func (p *JSONPane) queueApply() {
	if p.w.queued {
		return
	}

	p.w.queued = true
	p.post(func() {
		p.w.queued = false
		if p.grid != nil {
			p.applyWidth()
		}
	})
}

func (p *JSONPane) applyWidth() {
	if p.w.w != p.w.applied {
		p.w.applied = p.w.w
		jsonApplies++
		p.Table.SetColumnWidth("json", p.w.w)
	}
}

// jsonLine is a row's JSON as the view shows it: the first jsonLineRunes
// runes, and how many runes were left out.
type jsonLine struct {
	head string
	more int64
}

// text is the line as drawn: the head, then the cut note if any.
func (l jsonLine) text() string {
	if l.more > 0 {
		return l.head + app.LineCutNote(l.more)
	}

	return l.head
}

func (p *JSONPane) renderedLine(i int64) jsonLine {
	row, err := p.grid.Row(i)
	if err != nil {
		return jsonLine{}
	}

	jsonEncodes++
	head, more := results.RowJSONLine(p.grid.Fields(), row, jsonLineRunes)

	return jsonLine{head: string(head), more: more}
}

// Rows reports how many rows the JSON view lists (smoke checks).
func (p *JSONPane) Rows() int64 { return p.rows }

// Line returns the JSON text of a row as displayed (smoke checks). Unlike
// the table's own cell requests, it does not widen the column.
func (p *JSONPane) Line(i int) string { return jsonSource{p: p, probe: true}.CellText(i, "json").Text }

// LineWidth is the column width row i needs to show its line whole, as
// CoreText measures it (smoke checks).
func (p *JSONPane) LineWidth(i int) float64 {
	return p.Table.MeasureTextWidth(p.Line(i), true) + colPadding
}

// Cell returns a rendered JSON line with its colored spans (smoke checks).
// It does not widen the column.
func (p *JSONPane) Cell(i int) appkit.CellText {
	return jsonSource{p: p, probe: true}.CellText(i, "json")
}

// KeyColor is the theme color for object keys (smoke checks).
func (p *JSONPane) KeyColor() objc.ID { return p.colors[results.JSONKey] }

// NoteView returns the placeholder note label (smoke checks).
func (p *JSONPane) NoteView() objc.ID { return p.note }

// copyRow copies row i in form, read and built off the main thread,
// laid out at the width the inspector shows rows at.
func (p *JSONPane) copyRow(form app.RowCopy, i int64) {
	if p.grid == nil {
		return
	}

	cols := results.DefaultColumns
	if p.sink != nil {
		cols = p.sink.JSONColumns()
	}

	line, err := p.grid.FirstLine(i) // chunk metadata only
	if err != nil {
		return
	}

	p.startCopy(copyJob{req: app.CopyRequest{Kind: form, Grid: p.grid, Line: line, Cols: cols}})
}

// run is the run whose grid the pane shows: the results pane's current
// run, or nil when the pane shows another grid.
func (p *JSONPane) run() *app.Run {
	if p.res == nil {
		return nil
	}

	if r := p.res.Current(); r != nil && r.Snapshot().Grid == p.grid {
		return r
	}

	return nil
}

// startCopy runs a copy of the pane's rows under a hold on its run.
func (p *JSONPane) startCopy(job copyJob) {
	job.run = p.run()

	notify := p.notify
	if p.notifyHook != nil {
		notify = p.notifyHook
	}

	if notify == nil {
		notify = func(string) {}
	}

	if job.NotifyError == nil {
		if p.NotifyError != nil {
			job.NotifyError = p.NotifyError
		} else {
			job.NotifyError = notify
		}
	}

	startCopy(p.post, notify, job)
}

func (p *JSONPane) inspect(i int) {
	if p.grid == nil {
		return
	}

	if p.sink == nil {
		return
	}

	if row, err := p.grid.Row(int64(i)); err == nil {
		p.sink.ShowRowJSON(p.grid.Fields(), row, int64(i))
	}
}

// reinspect shows row i in the inspector again after a click on the row
// that was already selected (the selection did not change). When the
// inspector still shows that row, nothing is rebuilt and it keeps its
// scroll position.
func (p *JSONPane) reinspect(i int) {
	if p.sink == nil || p.sink.ShowsResultRow(int64(i)) {
		return
	}

	p.inspect(i)
}

// copyRows copies the selected rows as NDJSON (⌘C), the selection read
// and the text built off the main thread, within the copy caps.
func (p *JSONPane) copyRows() {
	if p.grid == nil {
		return
	}

	sel := p.Table.Selection()
	if sel.Count() == 0 {
		sel.Close()

		return
	}

	p.startCopy(copyJob{
		req:     app.CopyRequest{Kind: app.CopyNDJSON, Grid: p.grid, Lines: rowLines(p.grid, selectedRows(sel))},
		cleanup: sel.Close,
	})
}

// copyAll copies every loaded row as NDJSON, built off the main thread,
// within the copy caps; a cut copy says to use Export.
func (p *JSONPane) copyAll() {
	if p.grid == nil {
		return
	}

	var cov app.Coverage
	if r := p.run(); r != nil {
		cov = app.SnapshotCoverage(r.Snapshot())
	}

	rows := p.rows
	reqGrid := p.grid

	p.startCopy(copyJob{
		done: func(res app.CopyResult) {
			if p.grid != nil && p.grid == reqGrid {
				p.sample.follow("Copy All copied", res.Sample)
			}
		},
		req: app.CopyRequest{
			Kind: app.CopyNDJSON, Grid: reqGrid, All: true, Coverage: cov,
			Lines: rowLines(reqGrid, func(yield func(int64) bool) {
				for r := range rows {
					if !yield(r) {
						return
					}
				}
			}),
		},
	})
}

// SampleNote is the sample strip's text ("" when hidden; smoke checks).
func (p *JSONPane) SampleNote() string { return p.sample.Text() }

// RunMenuItem runs the context-menu item titled title for row, as a
// click on it would; false when the menu lacks it (smoke checks).
func (p *JSONPane) RunMenuItem(title string, row int) bool {
	for _, it := range p.menu(row, "") {
		if it.Title == title && it.Run != nil {
			it.Run()

			return true
		}
	}

	return false
}

func (p *JSONPane) menu(row int, _ string) []appkit.MenuItem {
	if p.grid == nil {
		return nil
	}

	items := []appkit.MenuItem{{Title: "Copy All as NDJSON", Symbol: "curlybraces", Run: p.copyAll}}

	if row >= 0 {
		head := []appkit.MenuItem{
			{Title: "Copy Row as JSON", Symbol: "curlybraces", Run: func() { p.copyRow(app.CopyRowJSON, int64(row)) }},
			{Title: "Copy Row as Indented JSON", Symbol: "curlybraces", Run: func() { p.copyRow(app.CopyRowIndented, int64(row)) }},
			{Title: "Inspect Row", Symbol: "info.circle", Run: func() { p.inspect(row) }},
			{},
		}

		if p.canOpenWindow() {
			head = append(head, openWindowItem(p.OpenWindow), appkit.MenuItem{})
		}

		return append(head, items...)
	}

	if p.canOpenWindow() {
		items = append(items, appkit.MenuItem{}, openWindowItem(p.OpenWindow))
	}

	return items
}

// canOpenWindow reports whether the menu offers Open in New Window: the
// pane shows the results pane's run, which finished successfully
// (app.CanOpenResultsWindow).
func (p *JSONPane) canOpenWindow() bool {
	if p.OpenWindow == nil {
		return false
	}

	r := p.run()

	return r != nil && app.CanOpenResultsWindow(r.Snapshot())
}

// MenuItems is the context menu for row (-1: none clicked; smoke checks).
func (p *JSONPane) MenuItems(row int) []appkit.MenuItem { return p.menu(row, "") }

// jsonSource feeds the JSON view's table. A probe (Line, Cell) renders a
// row without noting its width: only rows the table shows widen the
// column.
type jsonSource struct {
	p     *JSONPane
	probe bool
}

func (s jsonSource) NumberOfRows() int {
	s.p.checkFontSize(false)

	return int(s.p.rows)
}

func (s jsonSource) RowSeparator(int) bool { return true }

func (s jsonSource) CellText(i int, column string) appkit.CellText {
	if s.p.grid == nil {
		return appkit.CellText{}
	}

	if column == gutterID {
		return appkit.CellText{Text: strconv.Itoa(i + 1), Secondary: true, Right: true}
	}

	// Near the end of the loaded rows, fetch the next window (panes built
	// without a shell, as in tests, have nothing to ask).
	if res := s.p.res; res != nil && int64(i) >= s.p.rows-jsonFetchAhead {
		res.requestMore()
	}

	line := s.p.renderedLine(int64(i))
	text := line.text()
	if !s.probe {
		s.p.noteLine(text)
	}

	c := appkit.CellText{Text: text, Mono: true}

	if colors := s.p.colors; colors != nil || line.more > 0 {
		c.Spans = jsonSpans(line, colors)
	}

	return c
}

// jsonSpans colors a line's head by JSON token (with nil colors, in the
// label color) and shows the cut note, if any, in the secondary color.
// The coloring stops at the cut.
func jsonSpans(line jsonLine, colors map[results.JSONKind]objc.ID) []appkit.Span {
	spans := results.JSONSpans(line.head)
	out := make([]appkit.Span, 0, len(spans)+1)

	for _, sp := range spans {
		out = append(out, appkit.Span{Text: line.head[sp.Start:sp.End], Color: colors[sp.Kind]})
	}

	if line.more > 0 {
		out = append(out, appkit.Span{
			Text:  app.LineCutNote(line.more),
			Color: appkit.SystemColor("secondaryLabelColor"),
		})
	}

	return out
}

const jsonFetchAhead = 100
