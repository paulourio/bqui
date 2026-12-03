//go:build darwin

package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/objc"
)

const chartMoreSQL = "SELECT order_id, created_at, customer, total FROM orders LIMIT 200"

// chartPicked runs chartMoreSQL and charts it with picks, returning the
// chart once it is drawn.
func chartPicked(t *testing.T, s *Shell, picks chartdata.Picks) *chartdata.Chart {
	t.Helper()

	p := s.Chart

	onMain(t, func() {
		s.SelectTab(TabChart)
		s.RunSQL(chartMoreSQL)
	})
	waitChart(t, "the first chart", func() bool { c, _ := p.Built(); return c != nil && !p.Running() })

	onMain(t, func() { p.SetPicks(picks) })
	waitChart(t, "the picked chart", func() bool {
		c, _ := p.Built()

		return c != nil && c.Kind == picks.Kind && p.Settled()
	})

	var c *chartdata.Chart

	onMain(t, func() {
		c, _ = p.Built()
		appkit.WindowResize(s.Window, 1400, 1100) // room for a box of every series
		layoutShell(s)
		s.SetSplitPositions(200, 300)
		layoutShell(s)
	})

	return c
}

// Stacked bars of total by customer.name and tier: one rect a segment;
// hovering a segment lists the segments top to bottom with it bold, then
// the group's Total.
func TestChartPaneStacked(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	c := chartPicked(t, s, chartdata.Picks{
		Kind: chartdata.Stacked, X: "customer.name", Y: []string{"total"}, Breakdown: "customer.tier",
	})

	var (
		frame ChartFrame
		h     ChartHover
		segs  []chartdata.Segment
		total float64
		top   int
	)

	onMain(t, func() {
		frame = p.Frame()
		segs, total = c.Stack(0, nil)
		top = stackTopDown(segs, nil)[0]

		l := p.layout
		x0, x1 := l.bands.Bar(0, 0)
		mid := (segs[top].Lo + segs[top].Hi) / 2
		p.MouseMoved(appkit.Point{X: l.plot.Origin.X + (x0+x1)/2, Y: l.yPos(mid)})
		h = p.Hover()
	})

	want := 0
	for g := range c.Groups {
		s, _ := c.Stack(g, nil)
		want += len(s)
	}

	if len(c.Groups) != 5 || len(c.Series) != 3 || frame.Rects != want || want != 15 {
		t.Fatalf("%d groups × %d series: %d rects drawn, %d segments", len(c.Groups), len(c.Series), frame.Rects, want)
	}

	if !h.Active || h.Group != 0 || len(h.Rows) != len(segs)+1 {
		t.Fatalf("hover %+v over %d segments", h, len(segs))
	}

	if h.Bold != 0 || h.Names[0] != c.Series[segs[top].Series].Name {
		t.Fatalf("bold row %d (%q), want 0 (%q)", h.Bold, h.Names, c.Series[segs[top].Series].Name)
	}

	if last := len(h.Rows) - 1; h.Names[last] != chartTotal || h.Rows[last] != c.FormatTotal(total) || h.Series[last] != -1 {
		t.Fatalf("last row %q = %q, want Total = %q", h.Names[last], h.Rows[last], c.FormatTotal(total))
	}

	for i, k := range stackTopDown(segs, nil) {
		if se := segs[k].Series; h.Series[i] != se || h.Rows[i] != c.FormatAt(se, 0) {
			t.Fatalf("row %d: series %d %q, want %d %q", i, h.Series[i], h.Rows[i], se, c.FormatAt(se, 0))
		}
	}
}

// 100% stacked bars of total by customer.name and tier: the axis runs
// in percent, each hover row carries its share after its value, and the
// Total row its own; grouped bars at 100% get a Total row too. Linear
// stacked bars are the control: no shares.
func TestChartPanePercent(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	picks := chartdata.Picks{
		Kind: chartdata.Stacked, X: "customer.name", Y: []string{"total"}, Breakdown: "customer.tier", Scale: chartdata.Percent,
	}
	c := chartPicked(t, s, picks)

	var (
		h      ChartHover
		segs   []chartdata.Segment
		total  float64
		title  string
		domain chart.Domain
	)

	hoverTop := func() {
		segs, total = c.Stack(0, nil)
		top := stackTopDown(segs, nil)[0]
		l := p.layout
		x0, x1 := l.bands.Bar(0, 0)
		p.MouseMoved(appkit.Point{X: l.plot.Origin.X + (x0+x1)/2, Y: l.yPos((segs[top].Lo + segs[top].Hi) / 2)})
		h = p.Hover()
	}

	onMain(t, func() {
		hoverTop()
		title = objc.GoString(objc.Msg(p.ScalePicker(), "titleOfSelectedItem"))
		domain = p.layout.y.Scale.Domain
	})

	if c.Scale != chartdata.Percent || title != "100%" || domain.Max > 1 || domain.Max < 0.99 {
		t.Fatalf("scale %v, picker %q, axis %v", c.Scale, title, domain)
	}

	if !h.Active || len(h.Rows) != len(segs)+1 || len(h.Shares) != len(h.Rows) {
		t.Fatalf("hover %+v over %d segments", h, len(segs))
	}

	for i, k := range stackTopDown(segs, nil) {
		se := segs[k].Series
		if h.Rows[i] != c.FormatAt(se, 0) || h.Shares[i] != c.FormatShare(c.Share(se, 0)) || !strings.HasSuffix(h.Shares[i], "%") {
			t.Fatalf("row %d: %q %q, want %q %q", i, h.Rows[i], h.Shares[i], c.FormatAt(se, 0), c.FormatShare(c.Share(se, 0)))
		}
	}

	last := len(h.Rows) - 1
	if h.Names[last] != chartTotal || h.Rows[last] != c.FormatTotal(total) || h.Shares[last] != "100%" {
		t.Fatalf("last row %q = %q %q, want Total = %q", h.Names[last], h.Rows[last], h.Shares[last], c.FormatTotal(total))
	}

	if w, _ := p.boxSize(h); h.Box.W != w || w <= p.shareWidth(h) {
		t.Fatalf("box width %v, measured %v, shares %v", h.Box.W, w, p.shareWidth(h))
	}

	// Grouped bars at 100%: a row per series with its share, then Total.
	var gen int

	onMain(t, func() {
		_, gen = p.Built()
		q := picks
		q.Kind = chartdata.Bar
		p.SetPicks(q)
	})
	waitChart(t, "the 100% bars", func() bool { b, g := p.Built(); return g > gen && b != nil && p.Settled() })

	onMain(t, func() {
		c, _ = p.Built()
		l := p.layout
		x0, x1 := l.bands.Bar(0, 0)
		p.MouseMoved(appkit.Point{X: l.plot.Origin.X + (x0+x1)/2, Y: l.plot.Origin.Y + l.plot.Size.Height - 2})
		h = p.Hover()
	})

	if c.Kind != chartdata.Bar || len(h.Rows) != len(c.Series)+1 || len(h.Shares) != len(h.Rows) || h.Names[len(h.Names)-1] != chartTotal {
		t.Fatalf("bars: %d series, hover %+v", len(c.Series), h)
	}

	for s := range c.Series {
		if h.Shares[s] != c.FormatShare(c.Share(s, 0)) {
			t.Fatalf("bar row %d: share %q, want %q", s, h.Shares[s], c.FormatShare(c.Share(s, 0)))
		}
	}

	// The control: linear stacked bars show no shares.
	onMain(t, func() {
		_, gen = p.Built()
		q := picks
		q.Scale = chartdata.Linear
		p.SetPicks(q)
	})
	waitChart(t, "the linear stacked bars", func() bool { b, g := p.Built(); return g > gen && b != nil && p.Settled() })

	onMain(t, func() {
		c, _ = p.Built()
		hoverTop()
	})

	if c.Scale != chartdata.Linear || h.Shares != nil || h.Names[len(h.Names)-1] != chartTotal {
		t.Fatalf("linear: scale %v, shares %q, names %q", c.Scale, h.Shares, h.Names)
	}
}

// A box cut to the plot's height keeps its Total and the bold row: 12
// stacked segments in a 180 pt plot, hovered on each segment in turn.
func TestCapRowsKeepsBoldAndTotal(t *testing.T) {
	const segments = 12

	// Shares stay with their rows ("+N more" rows have none).
	sh := ChartHover{Tail: 1, Bold: 5}
	for i := range segments {
		sh.Names, sh.Rows, sh.Series = append(sh.Names, fmt.Sprintf("s%d", i)), append(sh.Rows, "1"), append(sh.Series, i)
		sh.Shares = append(sh.Shares, fmt.Sprintf("%d%%", i))
	}

	sh.Names, sh.Rows, sh.Series, sh.Shares = append(sh.Names, chartTotal), append(sh.Rows, "12"), append(sh.Series, -1), append(sh.Shares, "100%")

	cut := capRows(sh, 180, hoverRow)
	if len(cut.Shares) != len(cut.Rows) || cut.Shares[cut.Bold] != "5%" || cut.Shares[len(cut.Shares)-1] != "100%" {
		t.Fatalf("shares %q of rows %q", cut.Shares, cut.Names)
	}

	for i := range cut.Rows {
		if cut.moreRow(i) != (cut.Shares[i] == "") {
			t.Fatalf("row %d %q: share %q", i, cut.Names[i], cut.Shares[i])
		}
	}

	for bold := range segments {
		h := ChartHover{Tail: 1, Bold: bold}
		for i := range segments {
			h.Names, h.Rows, h.Series = append(h.Names, fmt.Sprintf("s%d", i)), append(h.Rows, "1"), append(h.Series, i)
		}

		h.Names, h.Rows, h.Series = append(h.Names, chartTotal), append(h.Rows, "12"), append(h.Series, -1)

		got := capRows(h, 180, hoverRow)
		if got.Bold < 0 || got.Names[got.Bold] != h.Names[bold] || got.Series[got.Bold] != bold {
			t.Fatalf("bold %d: rows %q, bold row %d", bold, got.Names, got.Bold)
		}

		last := len(got.Rows) - 1 // 9 rows fit: int((180-8)/16) - 1
		if got.Names[last] != chartTotal || len(got.Rows) > 9 {
			t.Fatalf("bold %d: %d rows %q", bold, len(got.Rows), got.Names)
		}

		hidden := 0
		for i := range got.Rows {
			if got.moreRow(i) {
				var n int
				_, _ = fmt.Sscanf(got.Names[i], "+%d more", &n)
				hidden += n
			}
		}

		if shown := last - countMore(got); hidden == 0 || hidden != got.More || hidden+shown != segments {
			t.Fatalf("bold %d: %d hidden (More %d), %d shown, rows %q", bold, hidden, got.More, shown, got.Names)
		}
	}
}

func countMore(h ChartHover) int {
	n := 0

	for i := range h.Rows {
		if h.moreRow(i) {
			n++
		}
	}

	return n
}

// A box cut to the plot's height keeps its Total and moves the bold row.
func TestCapRowsKeepsTail(t *testing.T) {
	h := ChartHover{Names: make([]string, 13), Rows: make([]string, 13), Series: make([]int, 13), Tail: 1, Bold: 12}
	h.Names[12] = chartTotal

	got := capRows(h, 120, hoverRow) // 6 rows: 4 kept, "+8 more", Total
	if len(got.Rows) != 6 || got.Names[4] != "+8 more" || got.Names[5] != chartTotal || got.Bold != 5 || !got.moreRow(4) {
		t.Fatalf("rows %q, bold %d", got.Names, got.Bold)
	}

	// A two-row box keeps the bold row, with one "+N more" for the rest.
	two := capRows(ChartHover{Names: h.Names, Rows: h.Rows, Series: h.Series, Tail: 1, Bold: 6}, 72, hoverRow) // 3 rows fit
	if two.Bold != 0 || !two.moreRow(1) || two.Names[1] != "+11 more" || two.Names[2] != chartTotal || len(two.Rows) != 3 {
		t.Fatalf("two-row box: rows %q, bold %d", two.Names, two.Bold)
	}

	h.Bold = 6 // in the middle: "+N more" above and below it
	if got := capRows(h, 120, hoverRow); got.Bold < 0 || got.Bold >= len(got.Rows) || !got.moreRow(0) || got.Names[len(got.Names)-1] != chartTotal {
		t.Fatalf("middle bold: rows %q, bold %d", got.Names, got.Bold)
	}
}

// A heatmap of total by customer.name (columns) and tier (rows): the
// cells are drawn once into the cached image, so a hover redraws one
// image and one outline; a new appearance draws them again. The legend
// names the anchors of the colour mode, and the hover box the cell's
// row and value.
func TestChartPaneHeatmap(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	picks := chartdata.Picks{Kind: chartdata.Heatmap, X: "customer.name", Y: []string{"total"}, Breakdown: "customer.tier"}
	c := chartPicked(t, s, picks)

	var (
		first, hover, again, restyled ChartFrame
		h                             ChartHover
		legend, want                  string
		heatShown, lineShown          bool
		heatTitle, heatTip            string
		plotX                         float64
	)

	onMain(t, func() {
		renderView(p.Canvas)
		first = p.Frame()

		l := p.layout
		cell := l.cellRect(2, 1)
		p.MouseMoved(appkit.Point{X: cell.Origin.X + cell.Size.Width/2, Y: cell.Origin.Y + cell.Size.Height/2})
		h = p.Hover()
		renderView(p.Canvas)
		hover = p.Frame()
		renderView(p.Canvas)
		again = p.Frame()

		p.setLook(!p.look.dark)
		renderView(p.Canvas)
		restyled = p.Frame()

		legend = l.heatLegend
		a := p.heat.Anchors(colorscale.MinAvgMax)
		want = colorscale.Legend(colorscale.MinAvgMax, a, c.AnchorFormat(a))

		pickers, _, _ := p.Pickers()
		_, over := p.Overflow()
		heatShown = slices.Contains(append(pickers, over...), p.HeatPicker()) // in the row or in "⋯"
		heatTitle, heatTip = pickerText(p.HeatPicker())
		plotX = l.plot.Origin.X
	})

	if len(c.Groups) != 5 || len(c.Series) != 3 || !p.heatOK {
		t.Fatalf("%d columns × %d rows, statistics %v", len(c.Groups), len(c.Series), p.heatOK)
	}

	if first.Images != 1 || first.Cells != 0 {
		t.Fatalf("redraw of a drawn heatmap: %d images, %d cells", first.Images, first.Cells)
	}

	if hover.Images != 1 || hover.Cells != 0 || hover.Rects != 1 || again.Cells != 0 {
		t.Fatalf("hover redraw: %d images, %d cells, %d rects; next %d cells", hover.Images, hover.Cells, hover.Rects, again.Cells)
	}

	if restyled.Cells != 15 || restyled.Images != 1 {
		t.Fatalf("new appearance: %d cells, %d images", restyled.Cells, restyled.Images)
	}

	if !h.Active || h.Group != 2 || h.Row != 1 || h.Step < 0 || len(h.Rows) != 1 ||
		h.Names[0] != c.Series[1].Name || h.Rows[0] != c.FormatAt(1, 2) || h.X != c.Groups[2].Label {
		t.Fatalf("hover %+v", h)
	}

	// The mean is no cell's value: rounded, with "≈", not printed in full.
	if legend == "" || legend != want || !strings.HasPrefix(legend, "min = ") || !strings.Contains(legend, "avg ≈ ") {
		t.Fatalf("legend %q, want %q", legend, want)
	}

	if x := plotX * backingScale(p.Canvas); x != math.Round(x) {
		t.Fatalf("plot at x %v: not on a device pixel", plotX)
	}

	if !heatShown || heatTitle != "Min · Avg · Max" || heatTip != "Heatmap colours: Gradient Min-Avg-Max" {
		t.Fatalf("colour picker shown %v, %q, tooltip %q", heatShown, heatTitle, heatTip)
	}

	// Percentiles: recoloured from the same statistics, without a build,
	// with p10/p50/p90 in the legend; a line hides the colour picker.
	picks.Heat = chartdata.GradientPercentiles

	var (
		gen, builds, renders int
		same                 bool
	)

	onMain(t, func() {
		before, _ := p.Built()
		builds, renders = p.Builds(), p.HeatRenders()
		p.SetPicks(picks)
		after, _ := p.Built()
		same = after == before
	})

	time.Sleep(300 * time.Millisecond) // a build, were one started, would show

	onMain(t, func() {
		same = same && p.Builds() == builds
		layoutShell(s)
		renders = p.HeatRenders() - renders
		legend = p.layout.heatLegend
		c, _ := p.Built()
		a := p.heat.Anchors(colorscale.Percentiles)
		want = colorscale.Legend(colorscale.Percentiles, a, c.AnchorFormat(a))
		heatTitle, heatTip = pickerText(p.HeatPicker())
	})

	if legend != want || !strings.HasPrefix(legend, "p10 ") {
		t.Fatalf("percentile legend %q, want %q", legend, want)
	}

	if !same || renders != 1 {
		t.Fatalf("mode change: chart kept %v, cells drawn %d times", same, renders)
	}

	if heatTitle != "p10 · p50 · p90" || heatTip != "Heatmap colours: Gradient Percentiles (10-50-90)" {
		t.Fatalf("colour picker %q, tooltip %q", heatTitle, heatTip)
	}

	picks.Kind = chartdata.Line
	onMain(t, func() { _, gen = p.Built(); p.SetPicks(picks) })
	waitChart(t, "the line", func() bool { _, g := p.Built(); return g > gen && p.Settled() })

	onMain(t, func() {
		pickers, _, _ := p.Pickers()
		_, over := p.Overflow()
		lineShown = slices.Contains(append(pickers, over...), p.HeatPicker())
	})

	if lineShown {
		t.Fatal("colour picker shown on a line")
	}
}

// Log10 on a line of totals, one of them zero: the axis is logarithmic
// and the note counts the zero (bars too, below). Stacked bars and
// heatmaps draw on a linear scale; the Scale picker stays enabled for
// stacked bars (100%) and is disabled for heatmaps.
func TestChartPaneLog10(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	picks := chartdata.Picks{X: "created_at", Y: []string{"total"}, Scale: chartdata.Log10}
	c := chartPicked(t, s, picks)

	var (
		log     bool
		notes   []string
		enabled bool
		dots    int
	)

	onMain(t, func() {
		log = p.layout.y.Scale.Log
		notes = p.Notes()
		enabled = objc.Send[bool](p.ScalePicker(), "isEnabled")

		x := c.Series[0].Points[0].X // the first total left after the zero
		p.MouseMoved(appkit.Point{X: p.layout.xPos(c, x), Y: p.layout.plot.Origin.Y + 10})
		dots = len(p.Hover().Dots)
	})

	if c.Scale != chartdata.Log10 || !log || !enabled {
		t.Fatalf("scale %v, log axis %v, picker enabled %v", c.Scale, log, enabled)
	}

	if !slices.Contains(notes, "Log scale skips 1 zero or negative value") {
		t.Fatalf("notes %q", notes)
	}

	if dots != 1 {
		t.Fatalf("%d hover dots at the first point", dots)
	}

	for _, kind := range []chartdata.Kind{chartdata.Stacked, chartdata.Heatmap, chartdata.Bar} {
		picks.Kind, picks.X, picks.Breakdown = kind, "customer.name", "customer.tier"

		var gen int

		onMain(t, func() { _, gen = p.Built(); p.SetPicks(picks) })
		waitChart(t, kind.String(), func() bool { c, g := p.Built(); return g > gen && c != nil && p.Settled() })

		var (
			scale  chartdata.Scale
			title  string
			tip    string
			skips  bool
			pickOn bool
		)

		onMain(t, func() {
			c, _ := p.Built()
			scale = c.Scale
			b := p.ScalePicker()
			pickOn = objc.Send[bool](b, "isEnabled")
			title = objc.GoString(objc.Msg(b, "titleOfSelectedItem"))
			tip = objc.GoString(objc.Msg(b, "toolTip"))
			skips = slices.Contains(p.Notes(), "Log scale skips 1 zero or negative value")
		})

		want := kind == chartdata.Bar       // the control: bars keep log10
		offers := kind != chartdata.Heatmap // stacked bars still offer 100%
		if pickOn != offers || (scale == chartdata.Log10) != want || (title == "Log10") != want {
			t.Fatalf("%v: picker enabled %v, title %q, scale %v", kind, pickOn, title, scale)
		}

		if skips != want {
			t.Fatalf("%v: log note %v (%q)", kind, skips, p.Notes())
		}

		if !offers && !strings.Contains(tip, "not offered") {
			t.Fatalf("%v: tooltip %q", kind, tip)
		}
	}
}

// A plot past appkit.MaxImagePixels gets its cells drawn once at a lower
// scale (stretched); one too big even at heatMinScale gets no image, a
// note naming the limit, and no retry on the next redraw (from the
// review's probe: the window cannot grow past the VM's screen, so the
// shown heatmap is laid out in a larger plot directly).
func TestChartPaneHeatOverCap(t *testing.T) {
	if heatMaxPixels != appkit.MaxImagePixels {
		t.Fatalf("heatMaxPixels %d, appkit.MaxImagePixels %d", heatMaxPixels, appkit.MaxImagePixels)
	}

	s := newChartShell(t)
	p := s.Chart
	chartPicked(t, s, chartdata.Picks{Kind: chartdata.Heatmap, X: "customer.name", Y: []string{"total"}, Breakdown: "customer.tier"})

	type try struct {
		img1, img2 objc.ID
		renders    int
		pixels     int64
		noted      bool
		labelSet   bool // the notes line changed within the draw
	}

	at := func(side float64) (r try) {
		onMain(t, func() {
			c, _ := p.Built()
			l := p.layout
			l.plot.Size = appkit.Size{Width: side, Height: side}
			l.bands = c.Bands(side)
			l.rowH = side / float64(len(c.Series))

			r0 := p.HeatRenders()
			label := appkit.StringValue(p.notes)
			r.img1 = p.heatImage(c, l)
			r.img2 = p.heatImage(c, l) // the next redraw
			r.renders = p.HeatRenders() - r0
			r.noted = slices.Contains(p.Notes(), heatTooLarge)
			r.labelSet = appkit.StringValue(p.notes) != label

			if r.img1 != objc.Nil {
				rep := objc.Msg(objc.Msg(r.img1, "representations"), "firstObject")
				r.pixels = objc.Send[int64](rep, "pixelsWide") * objc.Send[int64](rep, "pixelsHigh")
			}
		})

		return r
	}

	big := at(4200) // 17.6 Mpx at 1×
	if big.img1 == objc.Nil || big.img2 != big.img1 || big.renders != 1 || big.pixels > appkit.MaxImagePixels || big.noted {
		t.Fatalf("4200² pt: image %v (same next %v), %d renders, %d px, noted %v", big.img1 != objc.Nil, big.img2 == big.img1, big.renders, big.pixels, big.noted)
	}

	huge := at(20000) // needs 0.2 px a point
	if huge.img1 != objc.Nil || huge.renders != 1 || !huge.noted || huge.labelSet {
		t.Fatalf("20000² pt: image %v, %d renders for two redraws, noted %v", huge.img1 != objc.Nil, huge.renders, huge.noted)
	}

	// The notes line is set right after the draw that failed, not in it.
	waitChart(t, "the note in the notes line", func() bool { return strings.Contains(appkit.StringValue(p.notes), heatTooLarge) })
}

// A heatmap of 100 rows (total by name, one row per order) in a low
// pane shows the rows that are at least MinBarPx high, says so after
// chartdata's own row note, and hovers only those rows.
func TestChartPaneHeatRowHeight(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	c := chartPicked(t, s, chartdata.Picks{Kind: chartdata.Heatmap, X: "customer.name", Y: []string{"total"}, Breakdown: "order_id"})

	var (
		l     chartLayout
		notes []string
		h     ChartHover
	)

	onMain(t, func() {
		l = p.heatLayout(c, appkit.MakeRect(0, 0, 600, 150))
		p.layout = l
		notes = p.Notes()
		h = ChartHover{Group: -1, Row: -1}
		p.heatHover(c, l, 0, appkit.Point{X: l.plot.Origin.X + 1, Y: l.plot.Origin.Y + l.plot.Size.Height - 0.5}, &h)
	})

	want := heatRowsShown(len(c.Series), l.plot.Size.Height)
	if len(c.Series) != 100 || !l.ok || l.heatRows != want || want >= 100 || l.rowH < chartdata.MinBarPx {
		t.Fatalf("%d series in %.0f pt: %d rows shown (want %d), %.2f pt each", len(c.Series), l.plot.Size.Height, l.heatRows, want, l.rowH)
	}

	if i := slices.Index(notes, heatRowsNote(want, 100)); i < 0 || !strings.Contains(strings.Join(notes[:i], "|"), "of 200 rows") {
		t.Fatalf("notes %q", notes)
	}

	if h.Row != want-1 {
		t.Fatalf("hover at the bottom: row %d of %d shown", h.Row, want)
	}
}

// A chart that replaces a heatmap frees the heatmap's image and colours
// (from the review's probe).
func TestChartPaneHeatImageFreed(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	picks := chartdata.Picks{Kind: chartdata.Heatmap, X: "customer.name", Y: []string{"total"}, Breakdown: "customer.tier"}
	chartPicked(t, s, picks)

	var held, colours bool

	onMain(t, func() { renderView(p.Canvas); held = p.heatImg.img != objc.Nil })

	if !held { // control: the heatmap has its image
		t.Fatal("no image for the heatmap")
	}

	var gen int

	picks.Kind = chartdata.Line
	onMain(t, func() { _, gen = p.Built(); p.SetPicks(picks) })
	waitChart(t, "the line", func() bool { _, g := p.Built(); return g > gen && p.Settled() })

	onMain(t, func() {
		renderView(p.Canvas)
		held, colours = p.heatImg.img != objc.Nil, p.heatImg.colors[0] != objc.Nil
	})

	if held || colours {
		t.Fatalf("a line holds the heatmap's image %v, colours %v", held, colours)
	}
}

// A heatmap of 100 rows in a colour-blind palette has no colour-blind
// note: its rows use the gradient. Bars of the same picks do.
func TestChartPaneHeatmapNoPaletteNote(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	picks := chartdata.Picks{Kind: chartdata.Heatmap, X: "customer.name", Y: []string{"total"}, Breakdown: "order_id"}
	chartPicked(t, s, picks)

	cb := func() (has bool) {
		onMain(t, func() {
			has = slices.ContainsFunc(p.Notes(), func(n string) bool { return strings.Contains(n, "colour-blind") })
		})

		return has
	}

	onMain(t, func() { s.SetChartPalette(colorscale.OkabeIto) })

	if cb() {
		t.Fatal("colour-blind note on a heatmap")
	}

	var gen int

	picks.Kind = chartdata.Bar
	onMain(t, func() { _, gen = p.Built(); p.SetPicks(picks) })
	waitChart(t, "the bars", func() bool { _, g := p.Built(); return g > gen && p.Settled() })

	if !cb() { // control: 12 series of bars
		t.Fatal("no colour-blind note on 12 series of bars")
	}
}

// pickerText is a pop-up's selected title and its tooltip.
func pickerText(b objc.ID) (title, tip string) {
	return objc.GoString(objc.Msg(b, "titleOfSelectedItem")), objc.GoString(objc.Msg(b, "toolTip"))
}

// During a live resize the heatmap stretches the image it has; its cells
// are drawn again once, when the resize ends.
func TestChartPaneHeatLiveResize(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	chartPicked(t, s, chartdata.Picks{Kind: chartdata.Heatmap, X: "customer.name", Y: []string{"total"}, Breakdown: "customer.tier"})

	var (
		during, after int
		images        int
	)

	onMain(t, func() {
		renderView(p.Canvas)
		r0 := p.HeatRenders()
		p.liveResize = func() bool { return true }

		for _, w := range []float64{1300, 1200, 1100} {
			appkit.WindowResize(s.Window, w, 1100)
			layoutShell(s)
		}

		during, images = p.HeatRenders()-r0, p.Frame().Images

		// The resize ends: the next draw (LiveResizeEnded asks for it)
		// draws the cells at the new size.
		p.liveResize = func() bool { return false }
		p.LiveResizeEnded()
		layoutShell(s)
		after = p.HeatRenders() - r0
	})

	if during != 0 || images != 1 || after != 1 {
		t.Fatalf("live resize: %d renders, %d images drawn; after it: %d renders", during, images, after)
	}
}

// In a narrow window the toolbar stays one row: the pickers that fit
// show in it, the rest are submenus of "⋯" titled with their value, and
// choosing an item there changes the picks. A wide window needs no "⋯".
func TestChartToolbarOverflow(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	chartPicked(t, s, chartdata.Picks{Kind: chartdata.Bar, X: "customer.name", Y: []string{"total"}, Breakdown: "customer.tier"})

	type look struct {
		height    float64
		row, over []objc.ID
		titles    []string
		moreShown bool
		off       []string
	}

	at := func(w float64) (l look) {
		onMain(t, func() {
			appkit.WindowResize(s.Window, w, 700)
			layoutShell(s)
			p.tb.layout()

			var more objc.ID

			l.row, _, _ = p.Pickers()
			more, l.over = p.Overflow()
			l.moreShown = !objc.Send[bool](more, "isHidden")
			l.height = appkit.ViewBounds(p.tb.View).Size.Height
			l.titles = appkit.PopUpTitles(more)
			l.off = offView(append(slices.Clone(l.row), more), p.tb.View, l.moreShown)
		})

		return l
	}

	wide := at(1600)
	if len(wide.row) != 7 || len(wide.over) != 0 || wide.moreShown || wide.height != toolbarRowH {
		t.Fatalf("wide: %d in the row, %d in ⋯ (shown %v), height %v", len(wide.row), len(wide.over), wide.moreShown, wide.height)
	}

	narrow := at(700)
	if len(narrow.over) == 0 || len(narrow.row)+len(narrow.over) != 7 || !narrow.moreShown || narrow.height != toolbarRowH || len(narrow.off) != 0 {
		t.Fatalf("narrow: %d in the row, %d in ⋯ (shown %v), height %v, off the toolbar %q",
			len(narrow.row), len(narrow.over), narrow.moreShown, narrow.height, narrow.off)
	}

	if narrow.titles[0] != "⋯" || len(narrow.titles) != len(narrow.over)+1 || !slices.Contains(narrow.titles, "Sort: X Ascending") {
		t.Fatalf("⋯ items %q", narrow.titles)
	}

	// Choose "X Descending" from the Sort submenu.
	var order chartdata.Order

	onMain(t, func() {
		more, _ := p.Overflow()
		i := slices.Index(appkit.PopUpTitles(more), "Sort: X Ascending")
		sub := objc.Msg(objc.Msg(more, "itemAtIndex:", int64(i)), "submenu")
		objc.Msg(sub, "performActionForItemAtIndex:", int64(1))
		order = p.Picks().Order
	})

	if order != chartdata.XDesc {
		t.Fatalf("order after the ⋯ submenu: %v", order)
	}

	// A heatmap: Scale in "⋯" is disabled and says why, as in the row.
	var (
		gen       int
		scaleOn   bool
		tip, want string
		found     bool
	)

	onMain(t, func() {
		_, gen = p.Built()
		q := *p.Picks()
		q.Kind = chartdata.Heatmap
		p.SetPicks(q)
	})
	waitChart(t, "the heatmap", func() bool { _, g := p.Built(); return g > gen && p.Settled() })

	onMain(t, func() {
		layoutShell(s)
		p.tb.layout()
		more, _ := p.Overflow()

		for i, title := range appkit.PopUpTitles(more) {
			if strings.HasPrefix(title, "Scale: ") {
				it := objc.Msg(more, "itemAtIndex:", int64(i))
				found, scaleOn, tip = true, objc.Send[bool](it, "isEnabled"), objc.GoString(objc.Msg(it, "toolTip"))
			}
		}

		want = scaleNotOffered(chartdata.Heatmap)
	})

	if !found || scaleOn || tip != want {
		t.Fatalf("Scale in ⋯: found %v, enabled %v, tooltip %q (want %q)", found, scaleOn, tip, want)
	}
}

// offView lists the views (more only when shown) not wholly inside the
// toolbar's bounds.
func offView(views []objc.ID, toolbar objc.ID, more bool) []string {
	tb := appkit.ViewBounds(toolbar)

	var out []string

	for i, v := range views {
		if i == len(views)-1 && !more {
			continue
		}

		f := objc.Send[appkit.Rect](v, "convertRect:toView:", appkit.ViewBounds(v), toolbar)
		if f.Origin.X < -0.5 || f.Origin.X+f.Size.Width > tb.Size.Width+0.5 || f.Size.Width <= 0 {
			out = append(out, fmt.Sprintf("view %d at %+v in %+v", i, f, tb.Size))
		}
	}

	return out
}
