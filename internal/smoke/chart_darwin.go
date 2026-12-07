//go:build darwin

package smoke

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

// nsMouseMoved is NSEventTypeMouseMoved (sendMouse sends mouseMoved:).
const nsMouseMoved = 5

const (
	chartWorkbook = "Charts"
	chartSQL      = "SELECT order_id, created_at, customer, total FROM orders LIMIT 200"
	// chartLongSQL streams all its rows (Storage Read API), about eight a
	// pixel column, so downsampling drops points the hover must not use.
	chartLongSQL = "SELECT order_id, created_at, customer, total FROM orders_storage LIMIT 5000"
	chartWait    = 20 * time.Second
)

// chartResult is what the Chart tab flow saw; chartChecks judges it.
type chartResult struct {
	Err string

	Tabs, CompactTabs []string
	Shown             bool

	Auto       chartdata.Resolved
	AutoKind   chartdata.Kind
	AutoSeries int
	AutoRows   int64
	AutoNotes  []string

	HoverNotes                  []string
	HoverX, WantX               float64
	HoverRows                   int
	HoverTotal, WantTotal       string
	FlipBox                     chartdata.Rect
	FlipAt                      float64
	FlipPlot                    appkit.Rect
	BarGroups, BarHoverGroup    int
	BarRects, BarSeries, BarsN  int
	MissingNote                 []string
	MissingTitles               []string
	MissingAfter                []string
	NoXMessage                  string
	NoXButton, NoXAuto, NoXGone bool
	RunningOn, RunningSame      bool
	RunningHover, RunningSwitch bool
	RunningLabel                []string // "Running…" problems: hidden or off the toolbar
	RunningPickers              []string // problems with the pickers before the new rows
	RunningRebuilt              bool     // a picks change redrew the chart before the rows
	ToolbarWide, ToolbarNarrow  []string // controls off the toolbar or out of reach, by width
	ToolbarWidths               [2]float64
	ToolbarOver                 [2]int     // pickers in "⋯"
	ToolbarPlot                 [2]float64 // the plot's height
	PaletteBuilds               int        // builds a palette change started
	ResetPalette                bool
	FailedMsg                   string
	FailedChart, FailedPicks    bool
	ThrottleBuilds              int
	ThrottleSecs                float64
	HiddenBefore, HiddenAfter   int
	ShownAfter                  int
	Persisted, PersistKept      bool
	PersistFile                 bool // the picks are in the query's sidecar file
	Duplicated                  bool
	MovedSidecar, MovedOldGone  bool // Move to another workbook took the sidecar
	HistoryFile                 bool
	HistoryPicks                bool
	ResetKept, ResetShown       bool
	FramePoints, FrameRects     int
	FrameMaxPoints              int
	FrameMaxRects               int
	PaletteTitles               []string
	PaletteChecked              bool
	PaletteNote, PaletteTableau bool
	PaletteSeries               int
	Shots                       []string
}

// chartFlow checks the Chart tab in a workbook of its own: the automatic
// line, hover, bars, missing columns, the run lifecycle, the throttle,
// saved picks (persist, duplicate, History, reset), frame bounds and the
// palette, with screenshots. It leaves Results selected and the query
// that was open before.
func chartFlow(s *ui.Shell, dir string) chartResult {
	var (
		r    chartResult
		orig string
	)

	onMain(func() { orig = s.Workspace.Tab().File })
	defer onMain(func() {
		s.SelectTab(ui.TabResults)

		if orig != "" {
			s.OpenLibraryQuery(orig)
		}
	})

	q, other, err := chartQueries(s)
	if err != nil {
		r.Err = err.Error()

		return r
	}

	onMain(func() {
		chartTabs(s, &r)
		s.OpenLibraryQuery(q.Path)
		s.SelectTab(ui.TabChart)
	})

	steps := []func() error{
		func() error { return chartAuto(s, dir, &r) },
		func() error { return chartHoverLine(s, dir, &r) },
		func() error { return chartBar(s, dir, &r) },
		func() error { return chartToolbarFit(s, dir, &r) },
		func() error { return chartMissing(s, dir, &r) },
		func() error { return chartRunning(s, &r) },
		func() error { return chartFailed(s, &r) },
		func() error { return chartThrottle(s, &r) },
		func() error { return chartPersist(s, dir, q, other, &r) },
		func() error { return chartPalette(s, dir, &r) },
		func() error { return chartReset(s, q, &r) },
	}

	for i, step := range steps {
		if err := step(); err != nil {
			r.Err = fmt.Sprintf("step %d: %v", i+1, err)

			return r
		}
	}

	return r
}

// chartQueries makes the flow's workbook with two queries.
func chartQueries(s *ui.Shell) (q, other store.Query, err error) {
	lib := s.Workspace.Library()
	if lib == nil {
		return q, other, errors.New("no library")
	}

	wb, err := lib.CreateWorkbook(chartWorkbook, time.Now())
	if err != nil {
		return q, other, err
	}

	if q, err = lib.CreateQuery(wb.Name, chartSQL); err != nil {
		return q, other, err
	}

	other, err = lib.CreateQuery(wb.Name, "SELECT order_id, total FROM orders LIMIT 30")

	return q, other, err
}

func chartTabs(s *ui.Shell, r *chartResult) {
	tabs := s.Tabs()
	for i := range tabs.SegmentCount() {
		r.Tabs = append(r.Tabs, tabs.SegmentLabel(i))
	}

	r.CompactTabs = slices.Clone(r.Tabs)
	s.SelectTab(ui.TabChart)
	r.Shown = !objc.Send[bool](s.Chart.View, "isHidden") && tabs.Selected() == ui.TabChart
}

// chartRun runs sql in the open query and waits until its chart is in:
// built after the run ended, with a generation newer than before.
func chartRun(s *ui.Shell, sql string) error {
	var gen int

	onMain(func() { _, gen = s.Chart.Built() })

	if run := waitRun(s, func() { s.RunSQL(sql) }); run == nil {
		return fmt.Errorf("%q did not run", sql)
	}

	return chartSettle(s, gen)
}

// chartSettle waits for a chart (or message) newer than generation gen
// while nothing runs.
func chartSettle(s *ui.Shell, gen int) error {
	if !waitMain(chartWait, func() bool {
		_, g := s.Chart.Built()

		return g > gen && s.Chart.Settled()
	}) {
		return fmt.Errorf("no chart after generation %d", gen)
	}

	onMain(func() { layoutWindow(s.Window); renderChart(s) })

	return nil
}

// renderChart draws the canvas into a bitmap so the pane lays out (the
// window is offscreen).
func renderChart(s *ui.Shell) {
	v := s.Chart.Canvas
	b := objc.Send[appkit.Rect](v, "bounds")

	if rep := objc.Msg(v, "bitmapImageRepForCachingDisplayInRect:", b); rep != objc.Nil {
		objc.Msg(v, "cacheDisplayInRect:toBitmapImageRep:", b, rep)
	}
}

// chartShot captures the pane over the window's background (the pane
// draws none of its own around the plot), in the window's appearance,
// and tells record how it went.
func chartShot(s *ui.Shell, dir, name string, record func(name string, err error)) {
	renderChart(s)

	frame := objc.Msg(objc.Msg(s.Window, "contentView"), "superview")
	v := s.Chart.View
	rect := objc.Send[appkit.Rect](v, "convertRect:toView:", objc.Send[appkit.Rect](v, "bounds"), frame)
	record(name, appkit.WriteRegionPNG(frame, rect, filepath.Join(dir, name)))
}

// shot records a screenshot's outcome (chartShot's record).
func (r *chartResult) shot(name string, err error) {
	if err != nil {
		r.Shots = append(r.Shots, "✕ "+name+": "+err.Error())
	} else {
		r.Shots = append(r.Shots, name)
	}
}

// chartShots captures the pane in light and dark.
func chartShots(s *ui.Shell, dir, name string, record func(name string, err error)) {
	for _, look := range []struct{ suffix, appearance string }{{"", "NSAppearanceNameAqua"}, {"-dark", "NSAppearanceNameDarkAqua"}} {
		objc.Msg(s.Window, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String(look.appearance)))
		layoutWindow(s.Window)
		chartShot(s, dir, name+look.suffix+".png", record)
	}

	objc.Msg(s.Window, "setAppearance:", objc.Nil)
	renderChart(s)
}

func chartAuto(s *ui.Shell, dir string, r *chartResult) error {
	if err := chartRun(s, chartSQL); err != nil {
		return err
	}

	onMain(func() {
		chartShots(s, dir, "pane-chart-line", r.shot)

		c, _ := s.Chart.Built()
		r.Auto = s.Chart.Resolved()
		r.AutoNotes = s.Chart.Notes()

		if c != nil {
			r.AutoKind, r.AutoSeries, r.AutoRows = c.Kind, len(c.Series), c.Rows.Charted
		}
	})

	return nil
}

// plotPoint is a canvas point at fraction fx of the plot's width, at its
// middle height.
func plotPoint(s *ui.Shell, fx float64) appkit.Point {
	pl := s.Chart.Frame().Plot

	return appkit.Point{X: pl.Origin.X + fx*pl.Size.Width, Y: pl.Origin.Y + pl.Size.Height/2}
}

// hoverAt moves the pointer to pt over the canvas as the window would.
func hoverAt(s *ui.Shell, pt appkit.Point) ui.ChartHover {
	sendMouse(s.Chart.Canvas, nsMouseMoved, pt)

	return s.Chart.Hover()
}

func chartHoverLine(s *ui.Shell, dir string, r *chartResult) error {
	if err := chartRun(s, chartLongSQL); err != nil {
		return err
	}

	var err error

	onMain(func() {
		c, _ := s.Chart.Built()
		if c == nil {
			err = errors.New("no chart of 5,000 rows")

			return
		}

		r.HoverNotes = s.Chart.Notes()
		pt := plotPoint(s, 0.37)
		h := hoverAt(s, pt)
		r.HoverX, r.HoverRows = h.Value, len(h.Rows)

		// What NearestX says for that pixel, and the grid's total there.
		pl := s.Chart.Frame().Plot
		want, _ := c.NearestX(s.Chart.XValueAt(pt.X))
		r.WantX = want

		i := slices.IndexFunc(c.Series, func(se chartdata.Series) bool { return se.Name == "total" })
		if i >= 0 && i < len(h.Rows) {
			r.HoverTotal = h.Rows[i]
			r.WantTotal = gridTotalAt(s, c, i, want)
		}

		chartShot(s, dir, "pane-chart-hover.png", r.shot)
		objc.Msg(s.Window, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String("NSAppearanceNameAqua")))
		layoutWindow(s.Window)
		hoverAt(s, pt)
		chartShot(s, dir, "pane-chart-hover-light.png", r.shot)
		objc.Msg(s.Window, "setAppearance:", objc.Nil)
		layoutWindow(s.Window)

		edge := appkit.Point{X: pl.Origin.X + pl.Size.Width - 2, Y: pl.Origin.Y + pl.Size.Height/3}
		r.FlipBox, r.FlipAt, r.FlipPlot = hoverAt(s, edge).Box, edge.X, pl
		s.Chart.MouseExited()
	})

	return err
}

// gridTotalAt is the grid's total of the row whose created_at is x (one
// row per hour), formatted as the chart formats a value of series i.
func gridTotalAt(s *ui.Shell, c *chartdata.Chart, i int, x float64) string {
	snap, ok := s.Results.Snapshot()
	if !ok || snap.Grid == nil {
		return "no grid"
	}

	const firstMicros, hourMicros = 1_704_067_200_000_000, 3_600_000_000

	row := int64(math.Round((x - firstMicros) / hourMicros))

	vals, err := snap.Grid.Row(row)
	if err != nil {
		return err.Error()
	}

	cols := snap.Grid.Columns()
	ci := slices.IndexFunc(cols, func(col results.Column) bool { return col.Name == "total" })

	if ci < 0 {
		return "no total column"
	}

	v, _ := results.LeafValue(vals, cols[ci])
	f, ok := v.(float64)

	if !ok {
		return fmt.Sprintf("total %T", v)
	}

	return c.FormatY(i, f)
}

func chartBar(s *ui.Shell, dir string, r *chartResult) error {
	var gen int

	onMain(func() {
		_, gen = s.Chart.Built()
		s.Chart.SetPicks(chartdata.Picks{Kind: chartdata.Bar, X: "customer.name", Y: []string{"total", "order_id"}})
	})

	if err := chartSettle(s, gen); err != nil {
		return err
	}

	onMain(func() {
		c, _ := s.Chart.Built()
		if c == nil {
			return
		}

		r.BarGroups, r.BarSeries = len(c.Groups), len(c.Series)
		renderChart(s)
		r.BarsN = s.Chart.Frame().Rects

		pl := s.Chart.Frame().Plot
		h := hoverAt(s, appkit.Point{X: pl.Origin.X + pl.Size.Width/(2*float64(max(len(c.Groups), 1))), Y: pl.Origin.Y + pl.Size.Height/2})
		r.BarHoverGroup = h.Group
		renderChart(s)
		r.BarRects = s.Chart.Frame().Rects
		chartShots(s, dir, "pane-chart-bar", r.shot)
		chartShot(s, dir, "pane-chart-hover-bar.png", r.shot)
		s.Chart.MouseExited()
	})

	return nil
}

// chartMissing picks a Y column the result lacks (drawn without it, with
// a note and a "✕ orders (missing)" item that drops it), then an X it
// lacks (no chart; Use Automatic Choice brings the automatic one back).
func chartMissing(s *ui.Shell, dir string, r *chartResult) error {
	var gen int

	onMain(func() {
		_, gen = s.Chart.Built()
		s.Chart.SetPicks(chartdata.Picks{X: "created_at", Y: []string{"total", "orders"}})
	})

	if err := chartSettle(s, gen); err != nil {
		return err
	}

	onMain(func() {
		r.MissingNote = s.Chart.Notes()
		y := s.Chart.YPicker()
		r.MissingTitles = appkit.PopUpTitles(y)
		chartShot(s, dir, "pane-chart-missing.png", r.shot)

		if i := slices.Index(r.MissingTitles, "✕ orders (missing)"); i >= 0 {
			appkit.ChoosePopUpItem(y, i)
		}

		if pk := s.Chart.Picks(); pk != nil {
			r.MissingAfter = pk.Y
		}

		_, gen = s.Chart.Built()
		s.Chart.SetPicks(chartdata.Picks{X: "day", Y: []string{"total"}})
	})

	if err := chartSettle(s, gen); err != nil {
		return err
	}

	onMain(func() {
		r.NoXMessage, r.NoXButton = s.Chart.Message()
		chartShot(s, dir, "pane-chart-missing-x.png", r.shot)
		_, gen = s.Chart.Built()
		s.Chart.UseAutomatic()
	})

	if err := chartSettle(s, gen); err != nil {
		return err
	}

	onMain(func() {
		c, _ := s.Chart.Built()
		r.NoXAuto = c != nil && s.Chart.Picks() == nil
	})

	_, ok, _ := ui.PicksRecord(s.Workspace.ChartPicks(), fileIDOf(s))
	r.NoXGone = !ok

	return nil
}

func fileIDOf(s *ui.Shell) string {
	var id string

	onMain(func() { id = s.Chart.SourceFileID() })

	return id
}

// chartRunning starts a run while the chart shows: it stays, hoverable,
// with "Running…", until the run's rows switch it.
func chartRunning(s *ui.Shell, r *chartResult) error {
	var (
		before *chartdata.Chart
		gen    int
	)

	onMain(func() {
		before, gen = s.Chart.Built()
		s.RunSQL(chartSQL)

		c, g := s.Chart.Built()
		r.RunningOn, r.RunningSame = s.Chart.Running(), c == before && g == gen
		r.RunningHover = hoverAt(s, plotPoint(s, 0.5)).Active
		s.Chart.MouseExited()
		layoutWindow(s.Window)

		pickers, running, toolbar := s.Chart.Pickers()
		r.RunningLabel = offToolbar([]objc.ID{running}, toolbar)
		r.RunningPickers = pickerProblems(pickers)

		// A picks change before the new rows redraws the chart shown.
		pk := s.Chart.Resolved().Picks
		pk.Agg = chartdata.Max
		s.Chart.SetPicks(pk)
	})

	waitMain(chartWait, func() bool {
		_, g := s.Chart.Built()
		r.RunningRebuilt = r.RunningRebuilt || g > gen && s.Chart.Running()

		return g > gen
	})

	if err := chartSettle(s, gen); err != nil {
		return err
	}

	onMain(func() { _, g := s.Chart.Built(); r.RunningSwitch = g > gen })

	return nil
}

// pickerProblems lists pickers that are disabled or titled "(missing)".
func pickerProblems(pickers []objc.ID) []string {
	var out []string

	for i, b := range pickers {
		title := objc.GoString(objc.Msg(b, "titleOfSelectedItem"))
		if objc.Send[bool](b, "pullsDown") {
			title = objc.GoString(objc.Msg(objc.Msg(b, "itemAtIndex:", int64(0)), "title"))
		}

		if !objc.Send[bool](b, "isEnabled") || strings.Contains(title, "(missing)") {
			out = append(out, fmt.Sprintf("picker %d %q enabled %v", i, title, objc.Send[bool](b, "isEnabled")))
		}
	}

	return out
}

// offToolbar lists the views that are hidden or not wholly inside the
// toolbar's bounds (in its coordinates).
func offToolbar(views []objc.ID, toolbar objc.ID) []string {
	tb := objc.Send[appkit.Rect](toolbar, "bounds")

	var out []string

	for i, v := range views {
		f := objc.Send[appkit.Rect](v, "convertRect:toView:", objc.Send[appkit.Rect](v, "bounds"), toolbar)
		if objc.Send[bool](v, "isHiddenOrHasHiddenAncestor") || f.Size.Width <= 0 ||
			f.Origin.X < -0.5 || f.Origin.X+f.Size.Width > tb.Size.Width+0.5 ||
			f.Origin.Y < -0.5 || f.Origin.Y+f.Size.Height > tb.Size.Height+0.5 {
			out = append(out, fmt.Sprintf("view %d at %+v in %+v", i, f, tb.Size))
		}
	}

	return out
}

// chartToolbarFit checks, at the pane's width and in the narrowest
// window, that the toolbar is one row whose controls lie inside it, that
// every picker is reachable there or in "⋯", and that the plot keeps a
// usable height.
func chartToolbarFit(s *ui.Shell, dir string, r *chartResult) error {
	check := func(i int) []string {
		layoutWindow(s.Window)
		renderChart(s)

		row, _, toolbar := s.Chart.Pickers()
		more, over := s.Chart.Overflow()
		r.ToolbarWidths[i], r.ToolbarOver[i] = objc.Send[appkit.Rect](toolbar, "bounds").Size.Width, len(over)
		r.ToolbarPlot[i] = s.Chart.Frame().Plot.Size.Height

		if len(over) > 0 {
			row = append(row, more)
		}

		out := offToolbar(row, toolbar)

		want := 7 // every picker but the heatmap's rows and colours
		if c, _ := s.Chart.Built(); c != nil && c.Kind == chartdata.Heatmap {
			want = 9
		}

		if n := len(row) - min(len(over), 1) + len(over); n != want {
			out = append(out, fmt.Sprintf("%d pickers reachable, want %d", n, want))
		}

		if titles := appkit.PopUpTitles(more); len(over) > 0 && len(titles) != len(over)+1 {
			out = append(out, fmt.Sprintf("⋯ lists %q for %d pickers", titles, len(over)))
		}

		if h := objc.Send[appkit.Rect](toolbar, "bounds").Size.Height; h > 22.5 {
			out = append(out, fmt.Sprintf("toolbar %.0f pt high", h))
		}

		return out
	}

	pumpMainLoop() // the toolbar lays its rows out after a resize
	onMain(func() { r.ToolbarWide = check(0) })

	var frame appkit.Rect

	onMain(func() {
		frame = objc.Send[appkit.Rect](s.Window, "frame")
		appkit.WindowResize(s.Window, layoutNarrowWidth, layoutNarrowHeight)
	})

	pumpMainLoop()

	onMain(func() {
		r.ToolbarNarrow = check(1)
		objc.Msg(s.Window, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String("NSAppearanceNameAqua")))
		chartShot(s, dir, "pane-chart-narrow.png", r.shot)
		objc.Msg(s.Window, "setAppearance:", objc.Nil)
		objc.Msg(s.Window, "setFrame:display:", frame, true)
	})

	pumpMainLoop()

	return nil
}

func chartFailed(s *ui.Shell, r *chartResult) error {
	var picks *chartdata.Picks

	onMain(func() {
		pk := chartdata.Picks{Kind: chartdata.Bar, X: "customer.tier", Y: []string{"total"}}
		s.Chart.SetPicks(pk)
		picks = s.Chart.Picks()
	})

	waitRun(s, func() { s.RunSQL("SELEC order_id FROM orders") })

	waitMain(chartWait, func() bool { m, _ := s.Chart.Message(); return m != "" && !s.Chart.Running() })

	onMain(func() {
		r.FailedMsg, _ = s.Chart.Message()
		c, _ := s.Chart.Built()
		r.FailedChart = c != nil
		r.FailedPicks = s.Chart.Picks() != nil && picks != nil && s.Chart.Picks().Equal(*picks)
	})

	return nil
}

// chartThrottle loads a large result while the chart shows (builds at
// most twice a second), then while Results shows (no builds), then shows
// the chart again (it builds).
func chartThrottle(s *ui.Shell, r *chartResult) error {
	const sql = "SELECT order_id, created_at, customer, total FROM orders_storage LIMIT 300000"

	var b0 int

	onMain(func() { b0 = s.Chart.Builds() })

	start := time.Now()
	waitRun(s, func() { s.RunSQL(sql) })
	waitMain(chartWait, func() bool { return !s.Chart.Running() })

	onMain(func() { r.ThrottleBuilds = s.Chart.Builds() - b0 })
	r.ThrottleSecs = time.Since(start).Seconds()

	onMain(func() {
		s.SelectTab(ui.TabResults)
		r.HiddenBefore = s.Chart.Builds()
	})

	waitRun(s, func() { s.RunSQL(sql) })

	onMain(func() {
		r.HiddenAfter = s.Chart.Builds()
		s.SelectTab(ui.TabChart)
	})

	waitMain(chartWait, func() bool { return s.Chart.Builds() > r.HiddenAfter })
	time.Sleep(time.Second)

	onMain(func() { r.ShownAfter = s.Chart.Builds() })

	return nil
}

// chartPersist: picks of the open query are stored and come back after
// another query's run; Duplicate copies them; a run opened from History
// uses them; frame bounds hold for a long line.
func chartPersist(s *ui.Shell, dir string, q, other store.Query, r *chartResult) error {
	want := chartdata.Picks{Kind: chartdata.Bar, X: "customer.name", Y: []string{"total"}, Agg: chartdata.Avg, Legend: chartdata.LegendLeft}

	onMain(func() { s.OpenLibraryQuery(q.Path) })

	if err := chartRun(s, chartSQL); err != nil {
		return err
	}

	onMain(func() { s.Chart.SetPicks(want) })

	id := fileIDOf(s)
	if !waitStored(s, id, want) {
		return fmt.Errorf("picks of %s not stored", id)
	}

	r.Persisted = true
	r.PersistFile = waitSidecar(q.Path, want)

	// A query not opened before starts on Results; q keeps Chart.
	onMain(func() {
		s.OpenLibraryQuery(other.Path)
		s.SelectTab(ui.TabChart)
	})

	if err := chartRun(s, "SELECT order_id, total FROM orders LIMIT 30"); err != nil {
		return err
	}

	onMain(func() { s.OpenLibraryQuery(q.Path) })

	if err := chartRun(s, chartSQL); err != nil {
		return err
	}

	onMain(func() { r.PersistKept = s.Chart.Picks() != nil && s.Chart.Picks().Equal(want) })

	chartDuplicate(s, q, want, r)
	chartHistory(s, id, want, r)

	return chartFrameBounds(s, dir, r)
}

func waitStored(s *ui.Shell, id string, want chartdata.Picks) bool {
	for deadline := time.Now().Add(chartWait); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if data, ok, err := ui.PicksRecord(s.Workspace.ChartPicks(), id); err == nil && ok {
			if pk, err := chartdata.Decode(data); err == nil && pk.Equal(want) {
				return true
			}
		}
	}

	return false
}

// waitSidecar waits for the sidecar of the query at path to hold want.
func waitSidecar(path string, want chartdata.Picks) bool {
	for deadline := time.Now().Add(chartWait); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if sc, _, err := store.ReadSidecar(path); err == nil && sc.Chart != nil {
			if pk, err := chartdata.Decode(sc.Chart); err == nil && pk.Equal(want) {
				return true
			}
		}
	}

	return false
}

// chartDuplicate duplicates q (the copy's sidecar has its picks), then
// moves the copy to another workbook (its sidecar goes with it).
func chartDuplicate(s *ui.Shell, q store.Query, want chartdata.Picks, r *chartResult) {
	lib := s.Workspace.Library()
	before, _, _ := lib.Queries(q.Workbook)

	onMain(func() { s.DuplicateQuery(q) })

	after, _, _ := lib.Queries(q.Workbook)

	for _, nq := range after {
		if slices.ContainsFunc(before, func(o store.Query) bool { return o.Path == nq.Path }) {
			continue
		}

		r.Duplicated = waitSidecar(nq.Path, want)

		chartMoveSidecar(s, nq, want, r)
	}
}

func chartMoveSidecar(s *ui.Shell, q store.Query, want chartdata.Picks, r *chartResult) {
	wb, err := s.Workspace.Library().CreateWorkbook("", time.Now())
	if err != nil {
		return
	}

	onMain(func() { s.MoveQuery(q, wb.Name, q.Name) })

	moved := filepath.Join(wb.Path, q.Name+".sql")
	r.MovedSidecar = waitSidecar(moved, want)
	_, err = os.Stat(store.SidecarPath(q.Path))
	r.MovedOldGone = errors.Is(err, fs.ErrNotExist)
}

// chartHistory reopens the last run's job as History's Show Results
// does: the pane finds the query it ran from and uses its picks.
func chartHistory(s *ui.Shell, id string, want chartdata.Picks, r *chartResult) {
	var job *app.Run

	onMain(func() {
		if snap, ok := s.Results.Snapshot(); ok && snap.Job != nil {
			job = s.Runner.OpenJob(*snap.Job)
			s.ShowRun(job)
		}
	})

	if job == nil {
		return
	}

	waitMain(chartWait, func() bool { return s.Chart.SourceFileID() == id && s.Chart.Picks() != nil })

	onMain(func() {
		r.HistoryFile = s.Chart.SourceFileID() == id
		r.HistoryPicks = s.Chart.Picks() != nil && s.Chart.Picks().Equal(want)
	})
}

// chartFrameBounds draws a line of 5,000 points and counts the marks,
// with screenshots of its two series and their hover.
func chartFrameBounds(s *ui.Shell, dir string, r *chartResult) error {
	if err := chartRun(s, chartLongSQL); err != nil {
		return err
	}

	var gen int

	onMain(func() {
		_, gen = s.Chart.Built()
		s.Chart.SetPicks(chartdata.Picks{X: "created_at", Y: []string{"order_id", "total"}})
	})

	if err := chartSettle(s, gen); err != nil {
		return err
	}

	onMain(func() {
		c, _ := s.Chart.Built()
		renderChart(s)
		f := s.Chart.Frame()
		r.FramePoints, r.FrameRects = f.Points, f.Rects

		// Two series in Tableau 10: total is orange, cased on light (a
		// 1 pt fill in a 2 pt casing); then the hover over both.
		chartShots(s, dir, "pane-chart-line-2series", r.shot)
		hoverAt(s, plotPoint(s, 0.4))
		chartShots(s, dir, "pane-chart-hover-2series", r.shot)
		s.Chart.MouseExited()

		if c != nil {
			cols := int(f.Plot.Size.Width) + 2
			r.FrameMaxPoints = len(c.Series)*4*cols + len(c.Series)
			r.FrameMaxRects = min(chartdata.MaxBars*len(c.Series), int(f.Plot.Size.Width)/2) + 1
		}
	})

	return nil
}

// chartPalette lists the palettes in the context menu, then draws 10
// series (2 Y × 5 names): Okabe–Ito notes the series past its 8, Tableau
// 10 (the control) does not. It goes back to Tableau 10.
func chartPalette(s *ui.Shell, dir string, r *chartResult) error {
	var gen int

	onMain(func() {
		_, gen = s.Chart.Built()
		s.Chart.SetPicks(chartdata.Picks{Kind: chartdata.Bar, X: "customer.tier", Y: []string{"total", "order_id"}, Breakdown: "customer.name"})
	})

	if err := chartSettle(s, gen); err != nil {
		return err
	}

	onMain(func() {
		m := appkit.CanvasMenu(s.Chart.Canvas, plotPoint(s, 0.5))
		if m == objc.Nil {
			return
		}

		sub := objc.Msg(objc.Msg(m, "itemWithTitle:", objc.String("Palette")), "submenu")
		for i := range objc.Send[int64](sub, "numberOfItems") {
			it := objc.Msg(sub, "itemAtIndex:", i)
			r.PaletteTitles = append(r.PaletteTitles, objc.GoString(objc.Msg(it, "title")))

			if i == 0 {
				r.PaletteChecked = objc.Send[int64](it, "state") == 1
			}
		}

		cb := func() bool {
			return slices.ContainsFunc(s.Chart.Notes(), func(n string) bool { return strings.Contains(n, "colour-blind") })
		}

		c, _ := s.Chart.Built()
		r.PaletteSeries = len(c.Series)
		r.PaletteTableau = cb()
		builds := s.Chart.Builds()
		s.SetChartPalette(1) // Okabe–Ito
		r.PaletteNote = cb()
		r.PaletteBuilds = s.Chart.Builds() - builds
		chartShots(s, dir, "pane-chart-okabe-ito", r.shot)
		s.SetChartPalette(0)
	})

	return nil
}

// chartReset: Reset Interface keeps the query's picks (in its sidecar)
// and the chart drawn with them, and returns the palette to Tableau 10.
func chartReset(s *ui.Shell, q store.Query, r *chartResult) error {
	onMain(func() { s.OpenLibraryQuery(q.Path) })

	if err := chartRun(s, chartSQL); err != nil {
		return err
	}

	onMain(func() {
		s.Chart.SetPicks(chartdata.Picks{Kind: chartdata.Bar, X: "customer.name", Y: []string{"total"}})
	})

	id := fileIDOf(s)
	want := chartdata.Picks{Kind: chartdata.Bar, X: "customer.name", Y: []string{"total"}}
	waitStored(s, id, want)

	onMain(func() {
		s.SetChartPalette(1) // Okabe–Ito, which the reset returns to Tableau 10
		s.ResetLayout()
		s.SelectTab(ui.TabChart)
		r.ResetPalette = s.State.ChartPalette().Name() == "tableau10"
	})

	r.ResetKept = waitStored(s, id, want) && waitSidecar(q.Path, want)

	onMain(func() { r.ResetShown = s.Chart.Picks() != nil && s.Chart.Picks().Equal(want) })

	return nil
}

func chartChecks(rep *Report, r chartResult) {
	if r.Err != "" {
		rep.check("chart-flow", false, "%s", r.Err)
	}

	rep.check("chart-tab", len(r.Tabs) == bottomTabCount && r.Tabs[ui.TabChart] == "Chart" && r.Shown,
		"tabs %q, Chart shown %v", r.Tabs, r.Shown)
	rep.check("chart-auto", r.Auto.Auto && r.Auto.Picks.X == "created_at" && slices.Equal(r.Auto.Picks.Y, []string{"total"}) &&
		r.AutoKind == chartdata.Line && r.AutoSeries == 1 && r.AutoRows == 200 && len(r.AutoNotes) == 0,
		"picks %+v, kind %v, %d series, %d rows, notes %q", r.Auto.Picks, r.AutoKind, r.AutoSeries, r.AutoRows, r.AutoNotes)
	rep.check("chart-hover-line", slices.Contains(r.HoverNotes, "downsampled") && r.HoverRows == 1 && r.HoverX == r.WantX &&
		r.HoverTotal != "" && r.HoverTotal == r.WantTotal,
		"notes %q; hover X %v (nearest %v), %d rows, total %q (grid %q)", r.HoverNotes, r.HoverX, r.WantX, r.HoverRows, r.HoverTotal, r.WantTotal)

	b, pl := r.FlipBox, r.FlipPlot
	rep.check("chart-hover-flip", b.W > 0 && b.X+b.W <= pl.Origin.X+pl.Size.Width+0.5 && b.X+b.W < r.FlipAt && b.X >= pl.Origin.X-0.5,
		"box %+v at x %.1f in plot %+v", b, r.FlipAt, pl)
	rep.check("chart-bar", r.BarGroups == 5 && r.BarSeries == 2 && r.BarsN == 10 && r.BarHoverGroup == 0 && r.BarRects == r.BarsN+1,
		"%d groups × %d series, %d bars, hover group %d, %d rects with the band", r.BarGroups, r.BarSeries, r.BarsN, r.BarHoverGroup, r.BarRects)
	rep.check("chart-missing-y", slices.Contains(r.MissingNote, "Not in this result: orders") &&
		slices.Contains(r.MissingTitles, "✕ orders (missing)") && slices.Equal(r.MissingAfter, []string{"total"}),
		"notes %q, Y items %q, Y after ✕ %q", r.MissingNote, r.MissingTitles, r.MissingAfter)
	rep.check("chart-missing-x", strings.Contains(r.NoXMessage, "day") && r.NoXButton && r.NoXAuto && r.NoXGone,
		"message %q, button %v, automatic after %v, record gone %v", r.NoXMessage, r.NoXButton, r.NoXAuto, r.NoXGone)
	rep.check("chart-running", r.RunningOn && r.RunningSame && r.RunningHover && r.RunningSwitch && len(r.RunningLabel) == 0 &&
		len(r.RunningPickers) == 0 && r.RunningRebuilt,
		"running %v, same chart %v, hover %v, switched %v, Running… problems %q, pickers %q, picks change redrawn before the rows %v",
		r.RunningOn, r.RunningSame, r.RunningHover, r.RunningSwitch, r.RunningLabel, r.RunningPickers, r.RunningRebuilt)
	rep.check("chart-toolbar-fit", len(r.ToolbarWide) == 0 && len(r.ToolbarNarrow) == 0 && r.ToolbarWidths[1] < r.ToolbarWidths[0] &&
		r.ToolbarOver[1] > 0 && r.ToolbarPlot[0] >= 60 && r.ToolbarPlot[1] >= 60, // 60: room for the plot over chartMinPlot (40)
		"toolbar %.0f pt: %d in ⋯, plot %.0f pt high, problems %q; %.0f pt: %d in ⋯, plot %.0f pt high, problems %q",
		r.ToolbarWidths[0], r.ToolbarOver[0], r.ToolbarPlot[0], r.ToolbarWide, r.ToolbarWidths[1], r.ToolbarOver[1], r.ToolbarPlot[1], r.ToolbarNarrow)
	rep.check("chart-failed", r.FailedMsg == "The query failed." && !r.FailedChart && r.FailedPicks,
		"message %q, chart kept %v, picks kept %v", r.FailedMsg, r.FailedChart, r.FailedPicks)
	rep.check("chart-throttle", r.ThrottleBuilds >= 1 && float64(r.ThrottleBuilds) <= 2*r.ThrottleSecs+1 &&
		r.HiddenAfter == r.HiddenBefore && r.ShownAfter > r.HiddenAfter && r.ShownAfter <= r.HiddenAfter+2,
		"%d builds in %.1f s visible; hidden %d → %d; shown → %d", r.ThrottleBuilds, r.ThrottleSecs, r.HiddenBefore, r.HiddenAfter, r.ShownAfter)
	rep.check("chart-persist", r.Persisted && r.PersistKept && r.PersistFile,
		"stored %v, back after another query %v, in the sidecar file %v", r.Persisted, r.PersistKept, r.PersistFile)
	rep.check("chart-duplicate", r.Duplicated, "copy's sidecar has the picks %v", r.Duplicated)
	rep.check("chart-move-sidecar", r.MovedSidecar && r.MovedOldGone,
		"sidecar in the new workbook with the picks %v, gone from the old one %v", r.MovedSidecar, r.MovedOldGone)
	rep.check("chart-history", r.HistoryFile && r.HistoryPicks, "file found %v, picks used %v", r.HistoryFile, r.HistoryPicks)
	rep.check("chart-reset", r.ResetKept && r.ResetShown && r.ResetPalette,
		"picks kept in the sidecar %v, still drawn %v, palette back to Tableau 10 %v", r.ResetKept, r.ResetShown, r.ResetPalette)
	rep.check("chart-frame-bounds", r.FramePoints > 0 && r.FramePoints <= r.FrameMaxPoints && r.FrameRects <= r.FrameMaxRects,
		"%d points (≤ %d), %d rects (≤ %d)", r.FramePoints, r.FrameMaxPoints, r.FrameRects, r.FrameMaxRects)
	rep.check("chart-palette", len(r.PaletteTitles) == 3 && r.PaletteChecked && strings.HasPrefix(r.PaletteTitles[1], "Okabe") &&
		r.PaletteSeries == 10 && r.PaletteNote && !r.PaletteTableau && r.PaletteBuilds == 0,
		"titles %q, default checked %v; %d series: colour-blind note with Okabe–Ito %v, with Tableau 10 %v; builds for the change %d",
		r.PaletteTitles, r.PaletteChecked, r.PaletteSeries, r.PaletteNote, r.PaletteTableau, r.PaletteBuilds)

	bad := slices.ContainsFunc(r.Shots, func(n string) bool { return strings.HasPrefix(n, "✕") })
	rep.check("chart-screenshots", len(r.Shots) >= 6 && !bad, "%q", r.Shots)
}
