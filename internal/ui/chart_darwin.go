//go:build darwin

package ui

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// Chart tab texts shown instead of a chart.
const (
	chartBeforeRun   = "Run a query to chart its results."
	chartNoRows      = "The result has no rows to chart."
	chartStatement   = "This statement returns no rows to chart."
	chartNotLoaded   = "The created table's rows are not loaded. Click Load Rows in Results to chart them."
	chartFailed      = "The query failed."
	chartWaiting     = "The chart appears when the first rows arrive."
	chartNoValues    = "Nothing to draw: the Y columns have no values in these rows."
	chartUseAuto     = "Use Automatic Choice"
	chartPicksLoad   = 5 * time.Second // a stored picks load gives up after this
	chartNotesInset  = 10.0
	chartNotesHeight = 16.0
)

// chartSource is the query a shown run came from, whose stored picks the
// chart uses: a file of the library (FileID, Path), or a job opened from
// History whose file is looked up (Job). Neither: a query of an unsaved
// buffer (Query) or a preview, charted with picks kept in memory only.
type chartSource struct {
	FileID, Path string
	Job          *bq.JobRef
	Query        bool // a query run (not a preview)
	// AwaitJob: a job's results whose job reference arrives with the
	// run's first update (Runner.OpenJob); the picks load starts then.
	AwaitJob bool
}

// sameQuery reports whether a and b are runs of one query, whose picks
// carry over: the same file, or both unsaved query runs.
func sameQuery(a, b chartSource) bool {
	return a.Job == nil && b.Job == nil && a.Query && b.Query && a.FileID == b.FileID
}

// ChartPane is the Chart tab: the shown run's result drawn as a line or
// bar chart, with pickers for its columns and options. Builds run on the
// pane's app.ChartWorker; app.ChartRun decides when. The main thread only
// lays out and draws the immutable chart it was handed.
type ChartPane struct {
	View   objc.ID
	Canvas objc.ID

	host    chartHost
	tb      *chartToolbar
	notes   objc.ID
	message objc.ID
	auto    objc.ID // the "Use Automatic Choice" button

	life   app.ChartRun
	worker *app.ChartWorker
	closed bool

	run  *app.Run
	snap app.RunSnapshot
	src  chartSource

	// picks are the user's (nil: the automatic choice); loads counts
	// stored-picks loads so a stale one is dropped; refused is the note of
	// a picks change that was refused.
	picks        *chartdata.Picks
	loads        int
	loadingPicks bool
	refused      string

	// The chart on screen and what was built with it. paused: a catch-up
	// took over its memory; draw its lines but do not hover it.
	shown       *chartdata.Chart
	resolved    chartdata.Resolved
	lines       []chart.Line
	downsampled bool
	paused      bool
	failed      bool
	buildErr    string
	// shownJob is the job the shown chart came from: its grid and options
	// serve picks changes while the next run has no rows yet, and its
	// columns fill the pickers then. deferred notes a change that has to
	// wait for the new rows.
	shownJob app.ChartJob
	deferred string

	// formats are the grid's number formats by column (nil: none), the
	// Automatic number format; jobFormats are those of the last build
	// job, so a style change that changes none rebuilds nothing.
	formats    func() map[string]numfmt.Spec
	jobFormats map[string]numfmt.Spec
	// titles gives the grid's column titles (nil: the column names) for
	// the axis titles, legend and hover; rename renames a grid column
	// (nil: the chart offers no Rename).
	titles func() func(column string) string
	rename func(column, title string)
	// prompt asks for a column's new name (nil: appkit.Prompt; tests
	// answer it).
	prompt func(message, info, value string) (string, bool)

	// visible: the Chart tab is selected. pointer is where the mouse last
	// moved over the canvas (pointerIn while it is there), so the hover
	// follows a chart that is replaced under it.
	visible   bool
	pointer   appkit.Point
	pointerIn bool

	hover ChartHover
	segs  []chartdata.Segment // a stacked group's segments (reused)
	order []int               // their top-to-bottom order (reused)
	vals  []float64           // the series' values at the hovered X (reused)

	look   chartLook
	layout chartLayout // of the last Draw
	frame  ChartFrame
	lastW  float64

	// heat summarizes a heatmap's cells (heatOK), built with it; heatImg
	// is its cells drawn.
	heat    colorscale.Stats
	heatOK  bool
	heatImg heatCache
	heatLeg heatLegend

	// liveResize reports a live resize under way (the canvas's
	// inLiveResize; tests replace it).
	liveResize func() bool

	tickAt  time.Time
	tickSeq int
}

// chartHost is what a chart pane needs from its window: its main-thread
// dispatch, the app (palette, theme), where picks are stored and the
// query its editor has open.
type chartHost struct {
	post  func(func())                 // nil: objc.Main (panes built on their own in tests)
	app   *App                         // palette, theme, SetChartPalette (nil: defaults)
	picks *app.ChartPicks              // nil: picks live in the pane only
	open  func() (fileID, path string) // the editor's query (nil: none)
	// source is the query a run's picks belong to (nil: none, picks
	// in memory only); notify shows app messages (nil: dropped);
	// notifyError shows error messages (nil: falls back to notify).
	source      func(*app.Run) chartSource
	notify      func(string)
	notifyError func(string)
}

// main runs fn on the main thread through the host's dispatch.
func (p *ChartPane) main(fn func()) {
	if p.host.post == nil {
		objc.Main(fn) // no window: panes built on their own in tests

		return
	}

	p.host.post(fn)
}

// notify shows an app message through the host (dropped without one).
func (p *ChartPane) notify(msg string) {
	if p.host.notify != nil {
		p.host.notify(msg)
	}
}

// notifyError shows an error message through the host (falls back to notify).
func (p *ChartPane) notifyError(msg string) {
	if p.host.notifyError != nil {
		p.host.notifyError(msg)

		return
	}

	p.notify(msg)
}

// openQuery is the query the host's editor has open; false when the host
// has no editor.
func (p *ChartPane) openQuery() (fileID, path string, ok bool) {
	if p.host.open == nil {
		return "", "", false
	}

	fileID, path = p.host.open()

	return fileID, path, true
}

func newChartPane(h chartHost) *ChartPane {
	p := &ChartPane{host: h}
	p.worker = app.NewChartWorker(func(r app.ChartResult) {
		// Not through Shell.main, which drops work for a closed window:
		// onResult releases the chart of a closed pane itself.
		objc.Main(func() { p.onResult(r) }) // the guard: onResult checks p.closed
	})

	p.Canvas = appkit.NewCanvas(p)
	appkit.SetCanvasFocusable(p.Canvas, true)
	p.liveResize = func() bool { return objc.Send[bool](p.Canvas, "inLiveResize") }
	p.tb = newChartToolbar(p)
	p.notes = appkit.Label("", 11)
	objc.Msg(p.notes, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	appkit.SetCompressionResistance(p.notes, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	p.message = appkit.WrappingLabel(chartBeforeRun, 13)
	objc.Msg(p.message, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	objc.Msg(p.message, "setAlignment:", appkit.TextAlignmentCenter)
	p.auto = appkit.Button(chartUseAuto, p.UseAutomatic)
	appkit.SetHidden(p.auto, true)

	p.View = appkit.NewView()

	for _, v := range []objc.ID{p.tb.View, p.notes, p.Canvas} {
		appkit.UseAutoLayout(v)
		objc.Msg(p.View, "addSubview:", v)
	}

	center := appkit.VStack(10, 0, p.message, p.auto)
	objc.Msg(center, "setAlignment:", int64(9)) // NSLayoutAttributeCenterX
	appkit.UseAutoLayout(center)
	objc.Msg(p.View, "addSubview:", center)

	lead, trail := appkit.Anchor(p.View, "leadingAnchor"), appkit.Anchor(p.View, "trailingAnchor")
	appkit.Activate(
		appkit.Equal(appkit.Anchor(p.tb.View, "topAnchor"), appkit.Anchor(p.View, "topAnchor"), 4),
		appkit.Equal(appkit.Anchor(p.tb.View, "leadingAnchor"), lead, chartNotesInset-2),
		appkit.Equal(appkit.Anchor(p.tb.View, "trailingAnchor"), trail, -chartNotesInset),
		appkit.Equal(appkit.Anchor(p.notes, "topAnchor"), appkit.Anchor(p.tb.View, "bottomAnchor"), 2),
		appkit.Equal(appkit.Anchor(p.notes, "leadingAnchor"), lead, chartNotesInset),
		appkit.LessOrEqual(appkit.Anchor(p.notes, "trailingAnchor"), trail, -chartNotesInset),
		appkit.EqualConst(appkit.Anchor(p.notes, "heightAnchor"), chartNotesHeight),
		appkit.Equal(appkit.Anchor(p.Canvas, "topAnchor"), appkit.Anchor(p.notes, "bottomAnchor"), 2),
		appkit.Equal(appkit.Anchor(p.Canvas, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(p.Canvas, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(p.Canvas, "bottomAnchor"), appkit.Anchor(p.View, "bottomAnchor"), 0),
		appkit.Equal(appkit.Anchor(center, "centerXAnchor"), appkit.Anchor(p.Canvas, "centerXAnchor"), 0),
		appkit.Equal(appkit.Anchor(center, "centerYAnchor"), appkit.Anchor(p.Canvas, "centerYAnchor"), 0),
		appkit.LessOrEqual(appkit.Anchor(center, "widthAnchor"), appkit.Anchor(p.Canvas, "widthAnchor"), -32),
	)

	p.restyle()
	p.sync()

	return p
}

// store is the app's chart picks writer (nil: nothing is stored).
func (p *ChartPane) store() *app.ChartPicks {
	return p.host.picks
}

// Show switches to run r, which came from src. The drawn chart stays,
// fully interactive, until r's first rows build a new one. The picks of
// another query are loaded off the main thread; the first build waits for
// them (app.ChartPicksWait at most).
func (p *ChartPane) Show(r *app.Run, src chartSource) {
	p.worker.Cancel()
	p.run, p.snap, p.failed, p.buildErr = r, r.Snapshot(), false, ""

	same := sameQuery(src, p.src)
	p.src = src

	loading := false
	if !same {
		p.loads++
		p.loadingPicks = false
		p.picks, p.refused = nil, ""
		// A job's reference comes with its first update: the first build
		// waits for its picks as for a file's (ChartPicksWait at most).
		loading = p.loadPicks() || src.AwaitJob
	}

	p.apply(p.life.Show(p.snap.ID, loading, time.Now()))
	p.Update(r)
}

// source is the query whose picks r's chart uses, when the pane shows r;
// otherwise the source showRun would give it.
func (p *ChartPane) source(r *app.Run) chartSource {
	if r == p.run {
		return p.src
	}

	if p.host.source == nil {
		return chartSource{}
	}

	return p.host.source(r)
}

// Clear forgets the shown run and its chart: the pane shows what it shows
// before any run (another query with nothing to show was opened).
func (p *ChartPane) Clear() {
	if p.closed {
		return
	}

	p.worker.Cancel()
	p.life.Clear()
	p.loads++
	p.loadingPicks = false
	p.clearChart()
	p.run, p.snap, p.src, p.picks, p.refused = nil, app.RunSnapshot{}, chartSource{}, nil, ""
	p.failed, p.buildErr = false, ""
	p.sync()
}

// ShowPicked switches to run r with a copy of picks (nil: the automatic
// choice), stored nowhere: a results window's chart.
func (p *ChartPane) ShowPicked(r *app.Run, picks *chartdata.Picks) {
	p.worker.Cancel()
	p.run, p.snap, p.failed, p.buildErr = r, r.Snapshot(), false, ""
	p.src = chartSource{}
	p.picks, p.refused = nil, ""
	p.loads++ // a load in flight is stale
	p.loadingPicks = false

	if picks != nil {
		c := *picks
		c.Y = slices.Clone(c.Y)
		p.picks = &c
	}

	p.apply(p.life.Show(p.snap.ID, false, time.Now()))
	p.Update(r)
}

// Update follows the shown run (main thread; other runs are ignored).
func (p *ChartPane) Update(r *app.Run) {
	if r == nil || r != p.run {
		return
	}

	p.snap = r.Snapshot()

	if p.src.AwaitJob && p.snap.Job != nil {
		ref := *p.snap.Job
		p.src = chartSource{Job: &ref}
		p.loadPicks()
	}

	rows := gridRows(p.snap.Grid)
	p.apply(p.life.Update(p.snap.ID, chartPhase(p.snap.State), rows, time.Now()))
	p.sync()
}

// SetVisible tells the pane whether the Chart tab is selected: a hidden
// pane builds nothing and leaves its pickers as they are until it shows.
func (p *ChartPane) SetVisible(v bool) {
	p.visible = v
	p.apply(p.life.Visible(v, time.Now()))

	if v {
		p.tb.sync()
	}
}

// Close stops the worker without waiting for it (it releases its table
// once its build stops) and releases the chart and colours (the window
// closed). O(1) on the main thread.
func (p *ChartPane) Close() {
	if p.closed {
		return
	}

	p.closed = true
	p.worker.Close()
	p.clearChart()
	p.run, p.snap, p.src, p.picks = nil, app.RunSnapshot{}, chartSource{}, nil
	p.segs, p.order, p.vals = nil, nil, nil
	p.look.release()
	p.heatImg.release()
}

func chartPhase(st app.RunState) app.ChartPhase {
	switch st {
	case app.RunDone, app.RunCancelled:
		return app.ChartDone
	case app.RunFailed:
		return app.ChartFailed
	case app.RunRunning, app.RunFetching:
	}

	return app.ChartLoading
}

// gridRows is the rows g holds (0 without a grid).
func gridRows(g *results.Grid) int64 {
	if g == nil {
		return 0
	}

	rows, _, _ := g.Size()

	return rows
}

// apply executes a lifecycle step.
func (p *ChartPane) apply(st app.ChartStep) {
	if p.closed {
		return
	}

	if st.Clear {
		p.clearChart()
		p.failed = true
		p.worker.Cancel()
		p.sync()
	}

	if st.Drop {
		p.clearChart()
		p.worker.Drop()
		p.sync()
	}

	if st.Touch && p.picks != nil && p.src.FileID != "" {
		if cp := p.store(); cp != nil {
			cp.Touch(p.src.FileID, p.savePath())
		}
	}

	switch {
	case st.Build:
		p.worker.Submit(p.job(st.Gen))
	case st.Relayout && p.shown == nil:
		_, next := p.life.BuildDone(st.Gen, time.Now())
		p.apply(next)
	case st.Relayout:
		p.worker.Submit(app.ChartJob{Gen: st.Gen, Relayout: p.shown, Columns: p.columns()})
	}

	if st.After > 0 {
		p.schedule(st.After)
	}
}

// job is the build request for the shown run's current state.
func (p *ChartPane) job(gen int) app.ChartJob {
	rows := gridRows(p.snap.Grid)
	done := p.snap.State != app.RunRunning && p.snap.State != app.RunFetching
	j := app.ChartJob{
		Gen: gen, Grid: p.snap.Grid, Columns: p.columns(),
		Options: chartdata.Options{
			Loaded: rows, Total: p.snap.TotalRows, Complete: done && !p.snap.LoadingMore, Loc: time.Local,
		},
	}

	if p.snap.Grid == nil && p.shown != nil && p.shownJob.Grid != nil {
		// The next run has no rows yet: the chart shown stays interactive,
		// rebuilt from its own result's rows.
		j.Grid, j.Options = p.shownJob.Grid, p.shownJob.Options
	}

	if p.picks != nil {
		pk := *p.picks
		j.Picks = &pk
	}

	if p.formats != nil {
		f := p.formats()
		p.jobFormats = f
		j.Options.Format = func(column string) numfmt.Spec {
			if s, ok := f[column]; ok {
				return s
			}

			return numfmt.Number()
		}
	}

	return j
}

// stylesChanged lays the chart out again for the grid's column titles,
// and rebuilds it when the grid's number formats changed and the chart
// follows them (Number Format is Automatic).
func (p *ChartPane) stylesChanged() {
	if p.closed {
		return
	}

	// Titles change the margins, the legend and the hover. Lay out now,
	// not on the next Draw: the chart stays hoverable meanwhile (a new
	// run resets the grid's styles while the last chart shows).
	if p.layout.ok && p.layout.chart == p.shown {
		p.layout = p.layoutFor(p.shown, p.layout.bounds)
		p.rehover()
		p.redraw()
	}

	if p.formats == nil || p.run == nil {
		return
	}

	if picks, _ := p.effective(); picks.Format != "" {
		return
	}

	if maps.Equal(p.formats(), p.jobFormats) {
		return
	}

	p.apply(p.life.PicksChanged(time.Now()))
	p.sync()
}

// columns is the plot width in pixel columns lines are laid out for.
func (p *ChartPane) columns() int {
	w := appkit.ViewBounds(p.Canvas).Size.Width - chartMinLeft - chartRight
	if p.layout.ok {
		w = p.layout.plot.Size.Width
	}

	return max(int(w), 16)
}

// schedule asks for a lifecycle Tick after d, unless one comes sooner.
func (p *ChartPane) schedule(d time.Duration) {
	at := time.Now().Add(d)
	if !p.tickAt.IsZero() && !p.tickAt.After(at) {
		return
	}

	p.tickAt = at
	p.tickSeq++
	seq := p.tickSeq

	time.AfterFunc(d, func() {
		p.main(func() {
			if p.closed || seq != p.tickSeq {
				return
			}

			p.tickAt = time.Time{}
			p.apply(p.life.Tick(time.Now()))
		})
	})
}

// onResult takes a worker result on the main thread.
func (p *ChartPane) onResult(r app.ChartResult) {
	if p.closed {
		if r.Chart != nil && !r.Relayout && !r.Handover {
			r.Chart.Release()
		}

		return
	}

	switch {
	case r.Handover:
		if r.Chart == p.shown {
			p.paused = true
			p.clearHover()
		}

		return
	case r.CatchUp:
		p.paused = false

		switch {
		case r.Chart == nil:
		case p.life.CatchUp(r.Gen):
			p.swap(r)
		default:
			r.Chart.Release()
		}

		p.redraw()

		return
	}

	accept, step := p.life.BuildDone(r.Gen, time.Now())

	switch {
	case r.Relayout:
		if accept && r.Err == nil && r.Chart == p.shown {
			p.lines, p.downsampled = r.Lines, r.Downsampled
			p.layout = chartLayout{} // laid out again for the new width
			p.rehover()
			p.sync()
		}
	case !accept:
		if r.Chart != nil {
			r.Chart.Release()
		}
	case r.Cancelled():
		// The run closed under the build: a newer one follows, or, for a
		// picks change before the next run's rows, those rows will draw it.
		if p.snap.Grid == nil && p.shown != nil {
			p.deferred = "The change shows when the new result's rows arrive"
			p.sync()
		}
	case r.Err != nil:
		p.clearChart()
		p.resolved = r.Resolved
		p.buildErr = r.Err.Error()
		p.sync()
	default:
		p.swap(r)
	}

	p.apply(step)
}

// swap shows r's chart (nil: its message) and releases the one it
// replaces.
func (p *ChartPane) swap(r app.ChartResult) {
	if old := p.shown; old != nil && old != r.Chart {
		old.Release()
	}

	p.shown, p.lines, p.downsampled, p.resolved = r.Chart, r.Lines, r.Downsampled, r.Resolved
	p.shownJob, p.buildErr, p.paused, p.deferred = r.Job, "", false, ""
	p.heat, p.heatOK = r.Heat, r.HeatOK

	if p.picks != nil { // a mode picked since the build started (recolourOnly)
		p.resolved.Picks.Heat, p.resolved.Picks.HideValues = p.picks.Heat, p.picks.HideValues
	}

	p.resolved.Picks = p.resolved.Picks.WithDisplay(p.chosenPicks())

	if r.Chart == nil || r.Chart.Kind != chartdata.Heatmap { // the image and its chart go
		p.heatImg.release()
		p.heatLeg = heatLegend{}
	}
	p.layout = chartLayout{}
	p.rehover()
	p.sync()
}

func (p *ChartPane) clearChart() {
	if p.shown != nil {
		p.shown.Release()
	}

	p.shown, p.lines, p.downsampled, p.resolved, p.paused = nil, nil, false, chartdata.Resolved{}, false
	p.shownJob, p.deferred = app.ChartJob{}, ""
	p.layout, p.frame = chartLayout{}, ChartFrame{}
	p.heat, p.heatOK, p.heatLeg = colorscale.Stats{}, false, heatLegend{}
	p.heatImg.release()
	p.clearHover()
}

// rehover shows the hover again where the pointer rests, for the chart
// now shown (a build during loading, a catch-up or a relayout replaced
// the one it was over).
func (p *ChartPane) rehover() {
	p.clearHover()

	if p.pointerIn && p.shown != nil {
		if p.layout.chart != p.shown {
			p.layout = p.layoutFor(p.shown, appkit.ViewBounds(p.Canvas))
		}

		p.hoverAt(p.pointer)
	}
}

// sync refreshes the message, notes, toolbar and canvas.
func (p *ChartPane) sync() {
	text, auto := p.messageText()
	appkit.SetString(p.message, text)
	appkit.SetHidden(p.message, text == "")
	appkit.SetHidden(p.auto, !auto)

	p.showNotes()
	p.tb.sync()
	p.redraw()
}

// showNotes shows Notes in the notes line (its tooltip lists them one a
// line).
func (p *ChartPane) showNotes() {
	notes := p.Notes()
	appkit.SetString(p.notes, strings.Join(notes, " · "))
	objc.Msg(p.notes, "setToolTip:", objc.String(strings.Join(notes, "\n")))
}

func (p *ChartPane) redraw() { appkit.SetNeedsDisplay(p.Canvas) }

// messageText is what the pane says instead of a chart ("" when a chart
// is drawn), and whether the Use Automatic Choice button goes with it.
func (p *ChartPane) messageText() (string, bool) {
	rows := gridRows(p.snap.Grid)
	done := p.run != nil && !p.life.Running()

	switch {
	case p.shown != nil && p.shown.HasY:
		return "", false
	case p.run == nil:
		return chartBeforeRun, false
	case p.failed:
		return chartFailed, false
	case p.buildErr != "":
		return "The chart could not be built: " + p.buildErr, false
	case p.resolved.NoChart != "":
		return p.resolved.NoChart, !p.resolved.Auto
	case p.shown != nil:
		return chartNoValues, false
	case app.CanLoadRows(p.snap):
		return chartNotLoaded, false
	case done && p.snap.Grid == nil:
		return chartStatement, false
	case done && rows == 0:
		return chartNoRows, false
	}

	return chartWaiting, false
}

// Notes are the chart's notes in the order shown: the limits and
// fallbacks of the build, the layout's, and the pane's own.
func (p *ChartPane) Notes() []string {
	var out []string

	if c := p.shown; c != nil {
		out = p.chartNotes(c)
	} else if p.resolved.NoChart == "" {
		for _, n := range p.resolved.Notes {
			out = append(out, n.Text)
		}
	}

	if p.refused != "" {
		out = append(out, p.refused)
	}

	if p.deferred != "" {
		out = append(out, p.deferred)
	}

	return out
}

// chartNotes are the notes of the chart shown: its build's, its
// layout's and the pane's for it.
func (p *ChartPane) chartNotes(c *chartdata.Chart) []string {
	out := make([]string, 0, len(c.Notes)+4)

	for _, n := range c.Notes {
		out = append(out, n.Text)
	}

	if p.downsampled && c.Kind == chartdata.Line { // only lines draw the downsampled points
		out = append(out, "downsampled")
	}

	if p.layout.ok && p.layout.chart == c {
		if n, ok := p.layout.bands.Note(); ok {
			out = append(out, n.Text)
		}
	}

	if c.Kind == chartdata.Heatmap { // its rows use the gradient, not the series palette
		return append(out, p.heatNotes(c)...)
	}

	if n := paletteNote(p.palette(), len(c.Series)); n != "" {
		out = append(out, n)
	}

	return out
}

// effective is what the pickers show: the user's picks, else the
// automatic choice the last build resolved, else the automatic choice
// for the shown run's columns.
func (p *ChartPane) effective() (chartdata.Picks, []results.Column) {
	var cols []results.Column

	switch {
	case p.snap.Grid != nil:
		cols = p.snap.Grid.Columns()
	case p.shownJob.Grid != nil:
		// The next run has no rows yet: the pickers show the chart shown.
		cols = p.shownJob.Grid.Columns()
	}

	q := p.chosenPicks()
	if !q.AutoColumns {
		return q, cols
	}

	auto := p.resolved.Picks
	if !p.resolved.Auto {
		auto, _ = chartdata.Automatic(cols)
	}
	auto = auto.WithDisplay(q)
	return auto, cols
}

// chosenPicks represents an automatic chart independently of the current
// result's inferred columns, so changing titles or legend cannot pin them.
func (p *ChartPane) chosenPicks() chartdata.Picks {
	if p.picks != nil {
		return *p.picks
	}
	return chartdata.Picks{AutoColumns: true}
}

// setPicks applies a picks change from the toolbar: stored for the query
// (when it has a file), then built at once. Picks over a limit are
// refused with a note and the previous ones stay.
func (p *ChartPane) setPicks(np chartdata.Picks) {
	data, err := np.Encode()
	if err != nil {
		p.refused = "Not changed: " + strings.TrimPrefix(err.Error(), "chartdata: ")
		p.sync()

		return
	}

	p.refused = ""

	allAutomatic := np.AutoColumns && np.IsDefaultDisplay()
	if cp := p.store(); cp != nil && p.src.FileID != "" {
		if allAutomatic {
			cp.Forget(p.src.FileID)
		} else if err := cp.Save(p.src.FileID, p.savePath(), data); err != nil {
			p.refused = "Not saved: " + err.Error()
		}
	}

	old := p.chosenPicks()
	displayOnly := !old.SameDisplay(np) && old.WithDisplay(np).Equal(np)
	recolour := p.recolourOnly(np)
	p.picks = &np
	if allAutomatic {
		p.picks = nil
	}
	p.loads++ // a load still in flight would overwrite the change
	p.loadingPicks = false

	if displayOnly {
		p.updateDisplay(np)
		p.sync()
		return
	}

	if recolour { // the cells' statistics hold both modes' anchors
		p.resolved.Picks.Heat, p.resolved.Picks.HideValues = np.Heat, np.HideValues
		p.layout = chartLayout{}
		p.sync()

		return
	}

	p.apply(p.life.PicksChanged(time.Now()))
	p.sync()
}

// updateDisplay applies title and legend options without rebuilding data,
// relaying out and repicking the hover at the resting pointer.
func (p *ChartPane) updateDisplay(q chartdata.Picks) {
	p.resolved.Picks = p.resolved.Picks.WithDisplay(q)
	p.layout = p.layoutFor(p.shown, appkit.ViewBounds(p.Canvas))
	p.rehover()
}

// recolourOnly reports whether np changes only the colour mode or Show
// Values of the heatmap shown, which redraws from the statistics it has
// without a build.
func (p *ChartPane) recolourOnly(np chartdata.Picks) bool {
	c, q := p.shown, p.resolved.Picks
	if c == nil || c.Kind != chartdata.Heatmap || !p.heatOK || p.paused || np.Heat == q.Heat && np.HideValues == q.HideValues {
		return false
	}

	q.Heat, q.HideValues = np.Heat, np.HideValues

	return q.Equal(np)
}

// savePath is the query file the picks are saved for: the editor's when
// it shows that query (it may have been renamed or moved since the run),
// else the path known at the run ("" for a result opened from History,
// which keeps the record's library).
func (p *ChartPane) savePath() string {
	if id, path, ok := p.openQuery(); ok && id == p.src.FileID {
		return path
	}

	return p.src.Path
}

// UseAutomatic drops the user's picks for good (the stored record too)
// and draws the automatic choice.
func (p *ChartPane) UseAutomatic() {
	if cp := p.store(); cp != nil && p.src.FileID != "" {
		cp.Forget(p.src.FileID)
	}

	p.ForgetPicks()
}

// ForgetPicks returns the pane to the automatic choice (UseAutomatic
// removes the stored picks itself).
func (p *ChartPane) ForgetPicks() {
	p.picks, p.refused = nil, ""
	p.loads++
	p.loadingPicks = false
	p.apply(p.life.PicksChanged(time.Now()))
	p.sync()
}

// loadPicks starts loading the source's stored picks; false when there
// is nothing to load.
func (p *ChartPane) loadPicks() bool {
	cp, src := p.store(), p.src
	if cp == nil || (src.FileID == "" && src.Job == nil) {
		return false
	}

	p.loads++
	gen := p.loads
	p.loadingPicks = true

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), chartPicksLoad)
		defer cancel()

		var (
			data []byte
			ok   bool
			err  error
		)

		fileID := src.FileID
		if src.Job != nil {
			fileID, data, ok, err = cp.ForJob(ctx, src.Job.Project, src.Job.JobID)
		} else {
			data, ok, err = cp.Load(ctx, fileID)
		}

		p.main(func() { p.picksLoaded(gen, fileID, data, ok, err) })
	}()

	return true
}

// picksLoaded adopts loaded picks if no newer load or change came first.
// Undecodable picks give the automatic choice; the record is kept.
func (p *ChartPane) picksLoaded(gen int, fileID string, data []byte, ok bool, err error) {
	if p.closed || gen != p.loads {
		return
	}

	p.loadingPicks = false
	log := slog.Default()
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Warn("chart picks unavailable", "file", fileID, "err", err)
	}

	if p.src.Job != nil && fileID != "" {
		p.src.FileID = fileID
		if id, path, open := p.openQuery(); open && id == fileID {
			p.src.Path = path
		}
	}

	var picks *chartdata.Picks

	if ok {
		if pk, err := chartdata.Decode(data); err != nil {
			log.Warn("chart picks unreadable; using the automatic choice", "file", fileID, "err", err)
		} else {
			picks = &pk
		}
	}

	old := p.chosenPicks()
	p.picks = picks
	next := p.chosenPicks()
	if !old.SameDisplay(next) {
		p.updateDisplay(next)
		old = old.WithDisplay(next)
	}
	changed := !old.Equal(next)
	p.apply(p.life.PicksLoaded(changed, time.Now()))
	p.sync()
}

// chartSource is the query run r came from: the file an editor run
// started from (still open, so its path is the editor's), or the job of a
// result opened from History, the Runs list or the last session.
func (s *Shell) chartSource(r *app.Run) chartSource {
	snap := r.Snapshot()

	id, ok := s.runFiles[snap.ID]
	if !ok {
		id = s.resultsFileOf(snap.ID)
	}

	if id != "" {
		path := s.Workspace.Sidecars().PathOf(id)
		if path == "" {
			path = s.Workspace.Tab().File
		}

		return chartSource{FileID: id, Path: path, Query: true}
	}

	if snap.Kind == app.RunKindJob {
		if snap.Job == nil {
			return chartSource{AwaitJob: true}
		}

		ref := *snap.Job

		return chartSource{Job: &ref}
	}

	return chartSource{Query: snap.Kind == app.RunKindQuery}
}

// Read-only state for smoke checks and tests.

// Built is the chart on screen (nil: none) and its build generation.
func (p *ChartPane) Built() (*chartdata.Chart, int) { return p.shown, p.life.Shown() }

// Resolved is the picks the shown chart resolved to.
func (p *ChartPane) Resolved() chartdata.Resolved { return p.resolved }

// Picks are the user's picks (nil: automatic).
func (p *ChartPane) Picks() *chartdata.Picks { return p.picks }

// SourceFileID is the query file whose picks the pane uses.
func (p *ChartPane) SourceFileID() string { return p.src.FileID }

// Running reports whether the toolbar shows "Running…".
func (p *ChartPane) Running() bool { return p.life.Running() }

// Settled reports that the shown run ended and no build runs or waits.
func (p *ChartPane) Settled() bool { return !p.life.Running() && p.life.Idle() }

// Builds counts the full builds started.
func (p *ChartPane) Builds() int { return p.life.Builds() }

// Message is the text shown instead of a chart, and whether the Use
// Automatic Choice button shows.
func (p *ChartPane) Message() (string, bool) {
	return appkit.StringValue(p.message), !objc.Send[bool](p.auto, "isHidden")
}

// YPicker is the Y pull-down (smoke checks).
func (p *ChartPane) YPicker() objc.ID { return p.tb.Y }

// XValueAt is the X value under canvas x on the drawn chart's continuous
// axis (smoke checks).
func (p *ChartPane) XValueAt(x float64) float64 {
	return p.layout.x.Scale.Value(x - p.layout.plot.Origin.X)
}

// AxisTitles are the axis titles the last Draw drew ("": none), and
// the series names of its legend (smoke checks).
func (p *ChartPane) AxisTitles() (x, y string, legend []string) {
	if !p.layout.ok {
		return "", "", nil
	}

	for _, e := range p.layout.legend {
		legend = append(legend, e.name)
	}

	return p.layout.titles.X, p.layout.titles.Y, legend
}

// ChartTitle is the drawn chart title ("" when none or omitted).
func (p *ChartPane) ChartTitle() string {
	if !p.layout.ok {
		return ""
	}

	return p.layout.chartTitleText
}

// LegendTitle is the drawn legend title ("" when none or omitted).
func (p *ChartPane) LegendTitle() string {
	if !p.layout.ok {
		return ""
	}

	return p.layout.legendTitle
}

// HeatLegend is the drawn heatmap's legend text ("" for none).
func (p *ChartPane) HeatLegend() string {
	if p.layout.chart == nil || p.layout.chart.Kind != chartdata.Heatmap {
		return ""
	}
	_, _, names := p.AxisTitles()
	return strings.Join(names, " · ")
}

// BandPoint is the canvas point at the middle of X group g at value v on
// the drawn Band chart (smoke checks): on a heatmap, v is a row.
func (p *ChartPane) BandPoint(g int, v float64) appkit.Point {
	l := p.layout
	if l.chart != nil && l.chart.Kind == chartdata.Heatmap {
		c := l.cellRect(g, int(v))

		return appkit.Point{X: c.Origin.X + c.Size.Width/2, Y: c.Origin.Y + c.Size.Height/2}
	}

	return appkit.Point{X: l.xPos(l.chart, float64(g)), Y: l.yPos(v)}
}

// SetPicks applies picks as the toolbar would (smoke checks).
func (p *ChartPane) SetPicks(pk chartdata.Picks) { p.setPicks(pk) }

// PicksRecord reads the stored picks of fileID (smoke checks; off the
// main thread).
func PicksRecord(cp *app.ChartPicks, fileID string) ([]byte, bool, error) {
	if cp == nil {
		return nil, false, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), chartPicksLoad)
	defer cancel()

	return cp.Load(ctx, fileID)
}
