//go:build darwin

package smoke

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/ui"
)

const (
	chartMoreWorkbook = "Charts more"
	// chartRefundsSQL has negative totals: the fake's silver orders are
	// refunds.
	chartRefundsSQL = "SELECT order_id, created_at, customer, total FROM refunds LIMIT 200"
)

// chartMoreResult is what the stacked bar, heatmap and log10 flow saw;
// chartMoreChecks judges it.
type chartMoreResult struct {
	Err string

	StackGroups, StackSeries int
	StackSegs, StackTiers    []int // segments drawn and tiers present, per group
	StackNeg                 bool  // a segment lies below zero
	StackRects, StackWant    int
	StackRows, StackHovered  int // box rows; segments of the hovered group
	StackBold, StackUnder    string
	StackTotal, StackSum     string

	// The same stacked bars at 100%: the Scale picker's title, the Y
	// domain and axis format, and the hover of the first bar's top
	// segment (its rows and shares, and the shares the chart computes).
	PctTitle              string
	PctDomain             [2]float64
	PctPercentAxis        bool
	PctRows, PctSegs      int
	PctShares, PctWant    []string
	PctTotal, PctTotalRow string // the group's sum; the Total row's value
	PctNotes              []string

	HeatCols, HeatRows   int
	HeatRowNames         []string
	HeatHover            ui.ChartHover
	HeatWantName         string
	HeatWantValue        string
	HeatWantX            string
	HeatLegend, HeatWant [2]string // min-avg-max, percentiles
	ModeBuilds           int       // builds the colour-mode change started
	ModeSame             bool      // the same chart recoloured
	// HeatValues: the cells show their values (HeatValueCells of them).
	HeatValues     bool
	HeatValueCells int

	CacheFirst, CacheHover ui.ChartFrame
	// Renders of the cells: before the hover, after its redraw, after a
	// change of appearance.
	Renders [3]int

	LogScale    chartdata.Scale
	LogNotes    []string
	LogBarNotes []string
	LogWant     string // both notes; the grid has more than one such total
	ScaleOn     map[chartdata.Kind]bool
	ScaleTips   map[chartdata.Kind]string
	LegendMoved bool      // the native menu moved the one-series key across the resting pointer
	Copy        imageCopy // the log10 chart, copied as an image
	// Titles: the axis titles before the grid renamed total, after, and
	// after it got its name back; the grid's title after the rename and
	// after the restore.
	Titles                 [3][2]string
	GridRenamed, GridAfter string
	// Workbooks focus: RunSQL invoked while Workbooks.Outline holds focus
	// keeps TabChart selected and builds the chart.
	WorkbooksFocusedBefore bool
	WorkbooksTabKept       bool
	WorkbooksChartBuilt    bool
	Shots                  []string
	shotsOK, shotsFailed   int
}

// chartMoreFlow checks stacked bars (with negative values), heatmaps in
// both colour modes, the heatmap's cached cells, and the log10 scale,
// with screenshots in light and dark. It leaves Results selected and the
// query that was open before.
func chartMoreFlow(s *ui.Shell, dir string) chartMoreResult {
	r := chartMoreResult{ScaleOn: map[chartdata.Kind]bool{}, ScaleTips: map[chartdata.Kind]string{}}

	var orig string

	onMain(func() { orig = s.Workspace.Tab().File })
	defer onMain(func() {
		s.Chart.MouseExited()
		s.SelectTab(ui.TabResults)

		if orig != "" {
			s.OpenLibraryQuery(orig)
		}
	})

	lib := s.Workspace.Library()
	if lib == nil {
		r.Err = "no library"

		return r
	}

	wb, err := lib.CreateWorkbook(chartMoreWorkbook, time.Now())
	if err != nil {
		r.Err = err.Error()

		return r
	}

	q, err := lib.CreateQuery(wb.Name, chartRefundsSQL)
	if err != nil {
		r.Err = err.Error()

		return r
	}

	onMain(func() {
		s.OpenLibraryQuery(q.Path)
		s.SelectTab(ui.TabChart)
	})

	if err := chartRun(s, chartRefundsSQL); err != nil {
		r.Err = err.Error()

		return r
	}

	for i, step := range []func() error{
		func() error { return chartStacked(s, dir, &r) },
		func() error { return chartPercent(s, dir, &r) },
		func() error { return chartHeatmap(s, dir, &r) },
		func() error { return chartLog(s, dir, &r) },
		func() error { chartRename(s, &r, 0, ""); chartRename(s, &r, 1, chartRenamed); return nil },
		func() error {
			onMain(func() { r.LegendMoved = chartMoveLegend(s) })
			r.Copy = copyChartImage(s, dir)
			return nil
		},
		func() error { chartRename(s, &r, 2, ""); return nil },
		func() error { return chartFromWorkbooks(s, &r) },
	} {
		if err := step(); err != nil {
			r.Err = fmt.Sprintf("step %d: %v", i+1, err)

			return r
		}
	}

	return r
}

// chartRenamed is the name chartRename gives the total column.
const chartRenamed = "Refund total"

// chartRename gives the grid's total column title ("" without one, the
// first call only reads), draws the chart and records its axis titles
// as Titles[i] and the grid's title.
func chartRename(s *ui.Shell, r *chartMoreResult, i int, title string) {
	onMain(func() {
		if i > 0 {
			s.Results.RenameColumn("total", title)
		}

		renderChart(s)
		x, y, _ := s.Chart.AxisTitles()
		r.Titles[i] = [2]string{x, y}
		grid := s.Results.Table.ColumnTitle("c" + strconv.Itoa(s.Results.ColumnIndex("total")))

		switch i {
		case 1:
			r.GridRenamed = grid
		case 2:
			r.GridAfter = grid
		}
	})
}

// chartFromWorkbooks invokes RunSQL while Workbooks.Outline holds focus
// and TabChart is selected, verifying focusAfterRun keeps TabChart and
// builds the chart instead of evicting back to Results.
func chartFromWorkbooks(s *ui.Shell, r *chartMoreResult) error {
	onMain(func() {
		s.SelectTab(ui.TabChart)
		s.SelectSidebar(ui.SidebarWorkbooks)
		s.Workbooks.Outline.Focus()
		r.WorkbooksFocusedBefore = s.Workbooks.Outline.Focused()
	})

	defer onMain(func() { s.SelectSidebar(ui.SidebarExplorer) })

	if err := chartRun(s, chartRefundsSQL); err != nil {
		return err
	}

	onMain(func() {
		r.WorkbooksTabKept = s.Tabs().Selected() == ui.TabChart && !objc.Send[bool](s.Chart.View, "isHidden")
		c, _ := s.Chart.Built()
		r.WorkbooksChartBuilt = c != nil && c.Rows.Charted > 0
	})

	return nil
}

// chartMoveLegend exercises the canvas's native submenu on the one-series
// chart before copying that placement to the pasteboard.
func chartMoveLegend(s *ui.Shell) bool {
	p := s.Chart
	menu := appkit.CanvasMenu(p.Canvas, plotPoint(s, 0.5))
	sub := objc.Msg(objc.Msg(menu, "itemWithTitle:", objc.String("Legend")), "submenu")
	if sub == objc.Nil {
		return false
	}
	choose := func(title string) bool {
		i := objc.Send[int64](sub, "indexOfItemWithTitle:", objc.String(title))
		if i < 0 {
			return false
		}
		objc.Msg(sub, "update")
		objc.Msg(sub, "performActionForItemAtIndex:", i)
		renderChart(s)
		return true
	}
	builds := p.Builds()
	if !choose("Hidden") {
		return false
	}
	pl := p.Frame().Plot
	p.MouseMoved(appkit.Point{X: pl.Origin.X + 3, Y: pl.Origin.Y + 3})
	_, _, names := p.AxisTitles()
	if !p.Hover().Active || len(names) != 0 || !choose("Inside Top Left") {
		return false
	}
	_, _, names = p.AxisTitles()
	it := objc.Msg(sub, "itemWithTitle:", objc.String("Inside Top Left"))
	objc.Msg(sub, "update")
	return objc.Send[int64](it, "state") == 1 && !p.Hover().Active && slices.Equal(names, []string{chartRenamed}) && p.Builds() == builds
}

// copyChartImage presses the chart's Copy Image button: the image is the
// canvas inside a margin.
func copyChartImage(s *ui.Shell, dir string) imageCopy {
	var size appkit.Size

	onMain(func() {
		s.Chart.MouseExited()
		size = s.Chart.ImageSize()
	})

	return copyImageVia(s, dir, "copied-chart.png", s.Chart.CopyButton(), s.Chart.Canvas, s.Chart.Canvas, size)
}

// chartPick applies picks and waits for their chart.
func chartPick(s *ui.Shell, picks chartdata.Picks) (*chartdata.Chart, error) {
	var gen int

	onMain(func() {
		s.Chart.MouseExited()
		_, gen = s.Chart.Built()
		s.Chart.SetPicks(picks)
	})

	if err := chartSettle(s, gen); err != nil {
		return nil, err
	}

	var c *chartdata.Chart

	onMain(func() { c, _ = s.Chart.Built() })

	if c == nil || c.Kind != picks.Kind {
		return nil, fmt.Errorf("no %v chart", picks.Kind)
	}

	return c, nil
}

// scaleState records whether the Scale picker is enabled for kind.
func scaleState(s *ui.Shell, kind chartdata.Kind, r *chartMoreResult) {
	b := s.Chart.ScalePicker()
	r.ScaleOn[kind] = objc.Send[bool](b, "isEnabled")
	r.ScaleTips[kind] = objc.GoString(objc.Msg(b, "toolTip"))
}

// chartStacked: total by customer.name, stacked by tier, silver below
// zero. Hover the middle of a segment below zero in the first bar.
func chartStacked(s *ui.Shell, dir string, r *chartMoreResult) error {
	c, err := chartPick(s, chartdata.Picks{Kind: chartdata.Stacked, X: "customer.name", Y: []string{"total"}, Breakdown: "customer.tier"})
	if err != nil {
		return err
	}

	onMain(func() {
		scaleState(s, chartdata.Stacked, r)
		r.StackGroups, r.StackSeries = len(c.Groups), len(c.Series)
		renderChart(s)
		r.StackRects = s.Chart.Frame().Rects
		stackCounts(c, r)
		chartShots(s, dir, "pane-chart-stacked", r.shot)
		stackHover(s, dir, c, r)
	})

	return nil
}

// stackCounts records each group's segments and the tiers it has values
// for.
func stackCounts(c *chartdata.Chart, r *chartMoreResult) {
	for g := range c.Groups {
		segs, _ := c.Stack(g, nil)
		r.StackSegs = append(r.StackSegs, len(segs))
		r.StackWant += len(segs)
		r.StackNeg = r.StackNeg || slices.ContainsFunc(segs, func(sg chartdata.Segment) bool { return sg.Lo < 0 })

		tiers := 0
		for _, se := range c.Series {
			if !math.IsNaN(se.Values[g]) {
				tiers++
			}
		}

		r.StackTiers = append(r.StackTiers, tiers)
	}
}

// stackHover hovers the middle of the first bar's segment below zero.
func stackHover(s *ui.Shell, dir string, c *chartdata.Chart, r *chartMoreResult) {
	segs, _ := c.Stack(0, nil)
	at := slices.IndexFunc(segs, func(sg chartdata.Segment) bool { return sg.Lo < 0 })
	if at < 0 {
		return
	}

	h := hoverAt(s, s.Chart.BandPoint(0, (segs[at].Lo+segs[at].Hi)/2))
	r.StackRows, r.StackHovered = len(h.Rows), len(segs)
	r.StackUnder = c.Series[segs[at].Series].Name

	if h.Bold >= 0 && h.Bold < len(h.Names) {
		r.StackBold = h.Names[h.Bold]
	}

	sum := 0.0
	for _, sg := range segs {
		sum += c.Series[sg.Series].Values[0]
	}

	if n := len(h.Rows); n > 0 && h.Names[n-1] == "Total" {
		r.StackTotal = h.Rows[n-1]
	}

	r.StackSum = c.FormatY(0, sum)
	chartShots(s, dir, "pane-chart-hover-stacked", r.shot)
}

// chartPercent: the stacked bars of chartStacked at 100%. Hover the
// middle of the first bar's top segment.
func chartPercent(s *ui.Shell, dir string, r *chartMoreResult) error {
	c, err := chartPick(s, chartdata.Picks{
		Kind: chartdata.Stacked, X: "customer.name", Y: []string{"total"}, Breakdown: "customer.tier", Scale: chartdata.Percent,
	})
	if err != nil {
		return err
	}

	onMain(func() {
		r.PctTitle = objc.GoString(objc.Msg(s.Chart.ScalePicker(), "titleOfSelectedItem"))
		r.PctDomain = [2]float64{c.YDomain.Min, c.YDomain.Max}
		r.PctPercentAxis = c.Scale == chartdata.Percent && c.AxisFormat() == numfmt.Percent()
		renderChart(s)
		chartShots(s, dir, "pane-chart-stacked-100", r.shot)

		segs, total := c.Stack(0, nil)
		if len(segs) == 0 {
			return
		}

		top := segs[len(segs)-1] // the last positive segment is the top
		for _, sg := range segs {
			if sg.Lo >= 0 {
				top = sg
			}
		}

		h := hoverAt(s, s.Chart.BandPoint(0, (top.Lo+top.Hi)/2))
		r.PctRows, r.PctSegs, r.PctShares = len(h.Rows), len(segs), h.Shares

		for _, se := range h.Series {
			if se >= 0 {
				r.PctWant = append(r.PctWant, c.FormatShare(c.Share(se, 0)))
			}
		}

		r.PctWant = append(r.PctWant, c.FormatShare(c.TotalShare(0)))
		r.PctTotal = c.FormatTotal(total)

		if n := len(h.Rows); n > 0 {
			r.PctTotalRow = h.Rows[n-1]
		}

		r.PctNotes = s.Chart.Notes()
		chartShots(s, dir, "pane-chart-hover-stacked-100", r.shot)
	})

	return nil
}

// heatLegendWant is the legend a heatmap of c should show in mode m,
// from its own cell values.
func heatLegendWant(c *chartdata.Chart, m colorscale.Mode) string {
	st, ok := colorscale.Summarize(c.HeatValues())
	if !ok {
		return "no cell values"
	}

	a := st.Anchors(m)

	return colorscale.Legend(m, a, c.AnchorFormat(a))
}

// chartHeatmap: the same picks as a heatmap, then in percentiles. The
// cells draw once, a hover redraws one image and an outline, and a new
// appearance draws them again.
func chartHeatmap(s *ui.Shell, dir string, r *chartMoreResult) error {
	picks := chartdata.Picks{Kind: chartdata.Heatmap, X: "customer.name", Y: []string{"total"}, Breakdown: "customer.tier"}

	c, err := chartPick(s, picks)
	if err != nil {
		return err
	}

	onMain(func() {
		r.CacheFirst = s.Chart.Frame()
		scaleState(s, chartdata.Heatmap, r)
		r.HeatCols, r.HeatRows = len(c.Groups), len(c.Series)

		for _, se := range c.Series {
			r.HeatRowNames = append(r.HeatRowNames, se.Name)
		}

		r.HeatLegend[0], r.HeatWant[0] = s.Chart.HeatLegend(), heatLegendWant(c, colorscale.MinAvgMax)
		chartShots(s, dir, "pane-chart-heatmap", r.shot)

		if len(c.Groups) < 3 || len(c.Series) < 2 {
			return
		}

		renderChart(s) // in the window's own appearance again
		r.Renders[0] = s.Chart.HeatRenders()
		r.HeatValues, r.HeatValueCells = s.Chart.HeatValues()
		r.HeatHover = hoverAt(s, s.Chart.BandPoint(2, 1))
		r.HeatWantName, r.HeatWantValue, r.HeatWantX = c.Series[1].Name, c.FormatAt(1, 2), c.Groups[2].Label
		renderChart(s)
		r.CacheHover = s.Chart.Frame()
		r.Renders[1] = s.Chart.HeatRenders()

		// Light, then dark: the second draws the cells again whatever
		// appearance the window had.
		chartShots(s, dir, "pane-chart-hover-heatmap", r.shot)
		objc.Msg(s.Window, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String("NSAppearanceNameAqua")))
		layoutWindow(s.Window)
		renderChart(s)
		objc.Msg(s.Window, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String("NSAppearanceNameDarkAqua")))
		layoutWindow(s.Window)
		renderChart(s)
		r.Renders[2] = s.Chart.HeatRenders()
		objc.Msg(s.Window, "setAppearance:", objc.Nil)
		layoutWindow(s.Window)
	})

	// Percentiles: recoloured from the statistics shown, without a build.
	picks.Heat = chartdata.GradientPercentiles
	builds := 0

	onMain(func() {
		s.Chart.MouseExited()
		builds = s.Chart.Builds()
		s.Chart.SetPicks(picks)
	})

	time.Sleep(500 * time.Millisecond) // a build, were one started, would show

	onMain(func() {
		layoutWindow(s.Window)
		renderChart(s)
		r.ModeBuilds = s.Chart.Builds() - builds
		r.ModeSame = chartShown(s) == c
		r.HeatLegend[1], r.HeatWant[1] = s.Chart.HeatLegend(), heatLegendWant(c, colorscale.Percentiles)
		chartShots(s, dir, "pane-chart-heatmap-percentiles", r.shot)
	})

	return nil
}

func chartShown(s *ui.Shell) *chartdata.Chart {
	c, _ := s.Chart.Built()

	return c
}

// chartLog: log10 on a line of totals and on bars: each note counts the
// zero and negative totals (refunds) left out, as the grid has them.
func chartLog(s *ui.Shell, dir string, r *chartMoreResult) error {
	c, err := chartPick(s, chartdata.Picks{X: "created_at", Y: []string{"total"}, Scale: chartdata.Log10})
	if err != nil {
		return err
	}

	var skipped int

	onMain(func() {
		scaleState(s, chartdata.Line, r)
		r.LogScale, r.LogNotes = c.Scale, s.Chart.Notes()
		chartShots(s, dir, "pane-chart-log", r.shot)
		skipped, err = gridNonPositive(s, "total")
	})

	if err != nil {
		return err
	}

	r.LogWant = fmt.Sprintf("Log scale skips %d zero or negative values", skipped)

	if _, err = chartPick(s, chartdata.Picks{Kind: chartdata.Bar, X: "customer.name", Y: []string{"total"}, Scale: chartdata.Log10}); err != nil {
		return err
	}

	onMain(func() {
		scaleState(s, chartdata.Bar, r)
		r.LogBarNotes = s.Chart.Notes()
		skipped, err = gridNonPositive(s, "total")
	})

	return err
}

// gridNonPositive counts the shown result's rows whose column is zero or
// negative.
func gridNonPositive(s *ui.Shell, column string) (int, error) {
	snap, ok := s.Results.Snapshot()
	if !ok || snap.Grid == nil {
		return 0, errors.New("no grid")
	}

	cols := snap.Grid.Columns()

	ci := slices.IndexFunc(cols, func(col results.Column) bool { return col.Name == column })
	if ci < 0 {
		return 0, fmt.Errorf("no column %s", column)
	}

	rows, _, _ := snap.Grid.Size()
	n := 0

	for i := range rows {
		vals, err := snap.Grid.Row(i)
		if err != nil {
			return 0, err
		}

		if v, _ := results.LeafValue(vals, cols[ci]); v != nil {
			if f, ok := v.(float64); ok && f <= 0 {
				n++
			}
		}
	}

	return n, nil
}

// shot records a screenshot's outcome (chartShots' callback).
func (r *chartMoreResult) shot(name string, err error) {
	if err != nil {
		r.Shots = append(r.Shots, "✕ "+name+": "+err.Error())
		r.shotsFailed++

		return
	}

	r.Shots = append(r.Shots, name)
	r.shotsOK++
}

func chartMoreChecks(rep *Report, r chartMoreResult) {
	if r.Err != "" {
		rep.check("chart-more-flow", false, "%s", r.Err)
	}

	rep.check("chart-legend-menu", r.LegendMoved, "native placement, single renamed key and stationary hover %v", r.LegendMoved)
	rep.check("chart-copy-image", r.Copy.ok(), "%s", r.Copy)
	rep.check("chart-axis-titles", r.Titles == [3][2]string{
		{"customer.name", "total"}, {"customer.name", chartRenamed}, {"customer.name", "total"},
	} && r.GridRenamed == chartRenamed && r.GridAfter == "total",
		"axis titles %q (before, renamed, restored); grid title renamed %q, restored %q", r.Titles, r.GridRenamed, r.GridAfter)

	rep.check("chart-stacked", r.StackGroups == 5 && r.StackSeries == 3 && slices.Equal(r.StackSegs, r.StackTiers) &&
		r.StackNeg && r.StackRects == r.StackWant && r.StackRows == r.StackHovered+1 &&
		r.StackBold != "" && r.StackBold == r.StackUnder && r.StackTotal != "" && r.StackTotal == r.StackSum,
		"%d groups × %d series; segments %v, tiers %v; below zero %v; %d rects for %d segments; box %d rows for %d segments; bold %q under %q; Total %q, sum %q",
		r.StackGroups, r.StackSeries, r.StackSegs, r.StackTiers, r.StackNeg, r.StackRects, r.StackWant,
		r.StackRows, r.StackHovered, r.StackBold, r.StackUnder, r.StackTotal, r.StackSum)

	rep.check("chart-stacked-100", r.PctTitle == "100%" && r.PctPercentAxis && r.PctDomain[0] >= -1 && r.PctDomain[1] <= 1 &&
		r.PctDomain[0] < 0 && r.PctSegs > 0 && r.PctRows == r.PctSegs+1 && slices.Equal(r.PctShares, r.PctWant) &&
		!slices.ContainsFunc(r.PctShares, func(s string) bool { return !strings.HasSuffix(s, "%") || strings.HasPrefix(s, "-") }) &&
		len(r.PctShares) > 0 && r.PctShares[len(r.PctShares)-1] == "100%" && r.PctTotalRow == r.PctTotal &&
		slices.ContainsFunc(r.PctNotes, func(n string) bool { return strings.HasPrefix(n, "Shares use the size of negative values in ") }),
		"picker %q; percent axis %v, domain %v; box %d rows for %d segments; shares %q, want %q (Total 100%%); Total %q, sum %q; notes %q",
		r.PctTitle, r.PctPercentAxis, r.PctDomain, r.PctRows, r.PctSegs, r.PctShares, r.PctWant, r.PctTotalRow, r.PctTotal, r.PctNotes)

	h := r.HeatHover
	rep.check("chart-heatmap", r.HeatCols == 5 && r.HeatRows == 3 && h.Active && h.Group == 2 && h.Row == 1 &&
		len(h.Rows) == 1 && h.Names[0] == r.HeatWantName && h.Rows[0] == r.HeatWantValue && h.X == r.HeatWantX &&
		r.HeatLegend == r.HeatWant && strings.HasPrefix(r.HeatLegend[0], "min = ") && strings.HasPrefix(r.HeatLegend[1], "p10 ") &&
		strings.Contains(r.HeatLegend[0], "avg ≈ ") && r.ModeBuilds == 0 && r.ModeSame,
		"%d columns × %d rows %q; hover %q row %d %q = %q (want %q %q = %q); legends %q, want %q; mode change: %d builds, same chart %v",
		r.HeatCols, r.HeatRows, r.HeatRowNames, h.X, h.Row, h.Names, h.Rows, r.HeatWantX, r.HeatWantName, r.HeatWantValue,
		r.HeatLegend, r.HeatWant, r.ModeBuilds, r.ModeSame)

	rep.check("chart-heat-values", r.HeatValues && r.HeatValueCells == r.HeatCols*r.HeatRows,
		"values shown %v in %d cells of %d×%d", r.HeatValues, r.HeatValueCells, r.HeatCols, r.HeatRows)

	rep.check("chart-heat-cache", r.CacheFirst.Images == 1 && r.Renders[0] > 0 &&

		r.CacheHover.Images == 1 && r.CacheHover.Cells == 0 && r.CacheHover.Rects <= 1 &&
		r.Renders[1] == r.Renders[0] && r.Renders[2] > r.Renders[1],
		"draw %d images; hover redraw %d images, %d cells, %d rects; cell renders %v (before hover, after, after new appearances)",
		r.CacheFirst.Images, r.CacheHover.Images, r.CacheHover.Cells, r.CacheHover.Rects, r.Renders)

	on := r.ScaleOn
	rep.check("chart-log", r.LogScale == chartdata.Log10 && slices.Contains(r.LogNotes, r.LogWant) && slices.Contains(r.LogBarNotes, r.LogWant) &&
		on[chartdata.Line] && on[chartdata.Bar] && on[chartdata.Stacked] && !on[chartdata.Heatmap] &&
		!strings.Contains(r.ScaleTips[chartdata.Stacked], "not offered") && strings.Contains(r.ScaleTips[chartdata.Heatmap], "not offered"),
		"line scale %v, notes %q; bar notes %q (want %q in both); scale picker enabled %v, tips %q",
		r.LogScale, r.LogNotes, r.LogBarNotes, r.LogWant, on, r.ScaleTips)

	rep.check("chart-workbooks-focus", r.WorkbooksFocusedBefore && r.WorkbooksTabKept && r.WorkbooksChartBuilt,
		"Workbooks focused before run %v, Chart tab kept %v, chart built %v",
		r.WorkbooksFocusedBefore, r.WorkbooksTabKept, r.WorkbooksChartBuilt)
	rep.check("chart-more-screenshots", r.shotsOK >= 12 && r.shotsFailed == 0, "%q", r.Shots)
}
