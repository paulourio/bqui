//go:build darwin

package ui

import (
	"fmt"
	"math"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/objc"
)

// Plot geometry, in points.
const (
	chartMinLeft    = 40.0  // left margin before Y labels are measured
	chartRight      = 18.0  // right margin
	chartTop        = 8.0   // above the legend
	chartLabelGap   = 6.0   // between axis labels and the plot
	chartLegendRow  = 18.0  // one legend row
	chartLegendRows = 2     // legend rows at most
	chartLegendName = 200.0 // longest legend name
	chartLegendGap  = 14.0  // between legend entries
	chartSwatch     = 10.0
	chartFontSize   = 10.5
	chartMinPlot    = 40.0 // narrower or lower: no plot
	// Axis titles: their font size, the gap between a title and its
	// axis' labels, and the Y title's inset from the canvas' left edge.
	chartTitleSize  = 11.0
	chartTitleGap   = 8.0
	chartTitleInset = 6.0
	// chartTitlePlot is the plot height (X title) or width (Y title) an
	// axis title leaves at least; on a smaller canvas it is left out.
	chartTitlePlot = 120.0
)

// chartLook is the pane's resolved colours and fonts (retained), from the
// theme's appearance and the app's series palette.
type chartLook struct {
	series                          [12]colorscale.SeriesColor
	heatStops                       [3]colorscale.RGB // the theme's colour scale
	fill, edge                      [12]objc.ID
	grid, axis, label, secondary    objc.ID
	guide, band, boxFill, boxBorder objc.ID
	background                      objc.ID
	font, bold, title               objc.ID
	dark                            bool
	palette                         colorscale.Palette
	// legendRow and hoverRow are chartLegendRow and hoverRow at the
	// interface size (0: no look yet; see legendH and hoverH).
	legendRow, hoverRow float64
}

// legendH is a legend row's height at the interface size.
func (l *chartLook) legendH() float64 {
	if l.legendRow > 0 {
		return l.legendRow
	}

	return chartLegendRow
}

// hoverH is a hover box row's height at the interface size.
func (l *chartLook) hoverH() float64 {
	if l.hoverRow > 0 {
		return l.hoverRow
	}

	return hoverRow
}

// palette is the app's chart palette.
func (p *ChartPane) palette() colorscale.Palette {
	if p.host.app == nil || p.host.app.State == nil {
		return colorscale.Tableau10
	}

	return p.host.app.State.ChartPalette()
}

// restyle resolves the colours for the canvas's appearance and the
// app's palette, and redraws.
func (p *ChartPane) restyle() {
	p.setLook(viewDark(p.Canvas))

	if p.notes != objc.Nil {
		p.sync() // the palette note
	}
}

// viewDark reports whether v draws in a dark appearance (its window's,
// else the app's).
func viewDark(v objc.ID) bool {
	names := objc.Array(objc.String(appearanceAqua), objc.String(appearanceDarkAqua))
	best := objc.Msg(objc.Msg(v, "effectiveAppearance"), "bestMatchFromAppearancesWithNames:", names)

	return objc.GoString(best) == appearanceDarkAqua
}

// setLook resolves the colours and fonts for dark or light and the app's
// palette (no redraw: Draw calls it when the appearance changed under
// it).
func (p *ChartPane) setLook(dark bool) {
	pal := p.palette()

	for _, id := range p.look.retained() {
		objc.Release(id)
	}

	th := colorscale.Light
	if dark {
		th = colorscale.Dark
	}

	l := chartLook{series: colorscale.Series(pal, th), dark: dark, palette: pal}
	if p.host.app != nil {
		l.heatStops = heatStops(p.host.app.Theme, dark)
	} else {
		l.heatStops = heatStops(nil, dark)
	}

	p.heatImg.release() // drawn again in the new stops
	rgb := func(c colorscale.RGB) objc.ID { return objc.Retain(appkit.RGB(c.R, c.G, c.B, 1)) }

	for i, c := range l.series {
		l.fill[i], l.edge[i] = rgb(c.Fill), rgb(c.Edge)
	}

	// System colours keep their own alpha (colorWithAlphaComponent:
	// replaces it): only the band and the box fill set one, on colours
	// that are opaque or nearly so.
	sys := func(name string) objc.ID { return objc.Retain(appkit.SystemColor(name)) }
	withAlpha := func(name string, alpha float64) objc.ID {
		return objc.Retain(appkit.WithAlpha(appkit.SystemColor(name), alpha))
	}
	l.grid, l.axis = sys("separatorColor"), sys("tertiaryLabelColor")
	l.label, l.secondary = sys("labelColor"), sys("secondaryLabelColor")
	l.guide, l.band = sys("tertiaryLabelColor"), withAlpha("labelColor", 0.06)
	l.boxFill, l.boxBorder = withAlpha("windowBackgroundColor", 0.95), sys("separatorColor")
	l.background = sys("controlBackgroundColor")
	l.font = objc.Retain(appkit.UIFont(chartFontSize, appkit.WeightRegular, false))
	l.bold = objc.Retain(appkit.UIFont(chartFontSize, appkit.WeightSemibold, false))
	l.legendRow, l.hoverRow = math.Ceil(appkit.UISize(chartLegendRow)), math.Ceil(appkit.UISize(hoverRow))
	l.title = objc.Retain(appkit.UIFont(chartTitleSize, appkit.WeightMedium, false))
	p.look = l
}

// release gives back the retained colours and fonts (the pane closed).
func (l *chartLook) release() {
	for _, id := range l.retained() {
		objc.Release(id)
	}

	*l = chartLook{}
}

func (l *chartLook) retained() []objc.ID {
	out := []objc.ID{l.grid, l.axis, l.label, l.secondary, l.guide, l.band, l.boxFill, l.boxBorder, l.background, l.font, l.bold, l.title}
	out = append(out, l.fill[:]...)
	out = append(out, l.edge[:]...)

	n := 0
	for _, id := range out {
		if id != objc.Nil {
			out[n] = id
			n++
		}
	}

	return out[:n]
}

// paletteNote warns when a colour-blind safe palette draws more series
// than it keeps apart ("" otherwise).
func paletteNote(pal colorscale.Palette, series int) string {
	safe := pal.SafeSeries()
	if series <= safe {
		return ""
	}

	last := min(series, chartdata.MaxSeries)
	if last == safe+1 {
		return fmt.Sprintf("Series %d may be hard to tell apart for colour-blind readers", last)
	}

	return fmt.Sprintf("Series %d–%d may be hard to tell apart for colour-blind readers", safe+1, last)
}

// chartLayout is where a chart's parts go in a canvas of some size.
type chartLayout struct {
	ok     bool
	chart  *chartdata.Chart // the chart it was made for
	bounds appkit.Rect
	plot   appkit.Rect
	y      chart.Axis
	x      chart.Axis      // Continuous X
	bands  chartdata.Bands // Band X
	stride int             // Band X: every stride-th label shows
	legend []legendEntry
	// titles name the axes and series in the user's column names; xTitle
	// and yTitle are where the axis titles go (empty: none).
	titles         chartdata.Titles
	xTitle, yTitle appkit.Rect

	// Heatmap: the rows shown (heatRowsShown), a row's height, every
	// rowStride-th row label shows, and the colour legend's anchors.
	heatRows   int
	rowH       float64
	rowStride  int
	heatLegend string
}

type legendEntry struct {
	series int         // -1: the "+N more" entry, without a swatch
	at     appkit.Rect // swatch and name
	name   string
}

// ChartFrame counts what the last Draw drew (smoke checks: the per-frame
// bounds).
type ChartFrame struct {
	Points, Rects, Labels int
	// Images counts the images drawn (a heatmap's cells), Cells the
	// heatmap cells drawn into one (none when the cached image served).
	Images, Cells int
	Plot          appkit.Rect
}

// FontSize is the size the chart draws its text at (smoke checks).
func (p *ChartPane) FontSize() float64 {
	if p.look.font == objc.Nil {
		return 0
	}

	return objc.Send[float64](p.look.font, "pointSize")
}

// Frame is what the last Draw drew.
func (p *ChartPane) Frame() ChartFrame { return p.frame }

func (p *ChartPane) textW(s string) float64 { return appkit.TextSize(s, p.look.font).Width }

func (p *ChartPane) textH(s string) float64 { return appkit.TextSize(s, p.look.font).Height }

// titleH is an axis title's line height ("" has none).
func (p *ChartPane) titleH(s string) float64 {
	if s == "" {
		return 0
	}

	return appkit.TextSize(s, p.look.title).Height
}

// columnTitle is a column's name as the user calls it: its title in the
// results grid when renamed there.
func (p *ChartPane) columnTitle() func(string) string {
	if p.titles == nil {
		return nil
	}

	return p.titles()
}

// titleSpace is the room an axis title of line height h takes beside
// its axis' labels (none without a title).
func titleSpace(h float64) float64 {
	if h == 0 {
		return 0
	}

	return h + chartTitleGap
}

// xTitleSpace is the height l's X title takes below the X labels, when
// the plot keeps chartTitlePlot of the free height with it; otherwise
// the title is left out (none: 0).
func (p *ChartPane) xTitleSpace(l *chartLayout, free float64) float64 {
	sp := titleSpace(p.titleH(l.titles.X))
	if free-sp < chartTitlePlot {
		l.titles.X, sp = "", 0
	}

	return sp
}

// yTitleSpace is the width l's Y title adds left of the Y labels, when
// the plot keeps chartTitlePlot of the free width with it; otherwise the
// title is left out (none: 0).
func (p *ChartPane) yTitleSpace(l *chartLayout, free float64) float64 {
	sp := titleSpace(p.titleH(l.titles.Y))
	if sp > 0 {
		sp += chartTitleInset - 4
	}

	if free-sp < chartTitlePlot {
		l.titles.Y, sp = "", 0
	}

	return sp
}

// placeTitles puts l's axis titles beside its plot: X centred on the
// plot below the X labels (lineH high), Y turned up and centred on the
// plot at the canvas' left edge.
func (p *ChartPane) placeTitles(l *chartLayout, lineH float64) {
	if h := p.titleH(l.titles.X); h > 0 {
		y := l.plot.Origin.Y + l.plot.Size.Height + chartLabelGap + lineH + chartTitleGap - 2
		l.xTitle = appkit.MakeRect(l.plot.Origin.X, y, l.plot.Size.Width, h)
	}

	if h := p.titleH(l.titles.Y); h > 0 {
		l.yTitle = appkit.MakeRect(l.bounds.Origin.X+chartTitleInset, l.plot.Origin.Y, h, l.plot.Size.Height)
	}
}

// drawTitles draws the axis titles placed by placeTitles.
func (p *ChartPane) drawTitles(l chartLayout) {
	if l.xTitle.Size.Width > 0 {
		appkit.DrawTextAligned(l.titles.X, l.xTitle, p.look.title, p.look.label, appkit.AlignCenter)
		p.frame.Labels++
	}

	if l.yTitle.Size.Height > 0 {
		appkit.DrawTextUp(l.titles.Y, l.yTitle, p.look.title, p.look.label)
		p.frame.Labels++
	}
}

// seriesTitle is series s's name in the layout's titles.
func (l chartLayout) seriesTitle(s int) string {
	if s >= 0 && s < len(l.titles.Series) {
		return l.titles.Series[s]
	}

	if l.chart != nil && s >= 0 && s < len(l.chart.Series) {
		return l.chart.Series[s].Name
	}

	return ""
}

// layoutFor lays c out in bounds: legend on top, Y labels left, X labels
// below. ok is false when the canvas is too small to plot.
func (p *ChartPane) layoutFor(c *chartdata.Chart, bounds appkit.Rect) chartLayout {
	l := chartLayout{chart: c, bounds: bounds}
	if c == nil || !c.HasY {
		return l
	}

	if c.Kind == chartdata.Heatmap {
		return p.heatLayout(c, bounds)
	}

	lineH := p.textH("0")
	l.titles = c.Titles(p.columnTitle())
	l.legend = p.legendFor(c, l.titles.Series, bounds.Size.Width-chartMinLeft-chartRight)
	rows := 0

	for _, e := range l.legend {
		rows = max(rows, int(e.at.Origin.Y/p.look.legendH())+1)
	}

	top := chartTop + float64(rows)*p.look.legendH() + 6
	bottom := lineH + chartLabelGap + 6
	bottom += p.xTitleSpace(&l, bounds.Size.Height-top-bottom)
	plotH := bounds.Size.Height - top - bottom

	if plotH < chartMinPlot {
		return l
	}

	l.y = p.yAxis(c, plotH)

	left := chartMinLeft
	for _, t := range l.y.Ticks {
		left = max(left, p.textW(t.Label)+chartLabelGap+8)
	}

	left += p.yTitleSpace(&l, bounds.Size.Width-left-chartRight)

	plotW := bounds.Size.Width - left - chartRight
	if plotW < chartMinPlot {
		return l
	}

	l.plot = appkit.MakeRect(left, top, plotW, plotH)

	for i := range l.legend {
		l.legend[i].at.Origin.X += left
		l.legend[i].at.Origin.Y += chartTop
	}

	if c.X.Class == chartdata.Continuous {
		l.x = p.xAxis(c, plotW)
	} else {
		l.bands = c.Bands(plotW)
		shown := l.bands.Shown
		l.stride = chart.LabelStride(func(i int) string { return c.Groups[i].Label }, shown,
			chart.Space{ExtentPx: plotW, LabelPx: p.textW})
	}

	p.placeTitles(&l, lineH)
	l.ok = true

	return l
}

// yAxis lays out the Y axis over the plot height: log10 when the chart
// is on that scale (its domain is then positive, and bars rise from the
// axis' bottom), else linear, with zero for bars.
func (p *ChartPane) yAxis(c *chartdata.Chart, h float64) chart.Axis {
	sp := chart.Space{ExtentPx: h, Vertical: true, LabelPx: p.textH}

	if c.Scale == chartdata.Log10 {
		return chart.Log10(c.YDomain, sp, chart.LogOptions{Nice: true, Format: c.AxisFormat()})
	}

	return chart.Linear(c.YDomain, sp, chart.LinearOptions{IncludeZero: c.Kind != chartdata.Line, Nice: true, Format: c.AxisFormat()})
}

// xAxis lays out a number or time X, flipped for a descending order.
func (p *ChartPane) xAxis(c *chartdata.Chart, w float64) chart.Axis {
	sp := chart.Space{ExtentPx: w, LabelPx: p.textW}

	var a chart.Axis

	switch c.X.Axis {
	case chart.TimeAxisZoned:
		a = chart.TimeAxis(c.XDomain, time.Local, sp, chart.TimeOptions{})
	case chart.TimeAxisCivil:
		a = chart.TimeAxis(c.XDomain, time.UTC, sp, chart.TimeOptions{})
	case chart.TimeOfDayAxis:
		a = chart.TimeAxis(c.XDomain, time.UTC, sp, chart.TimeOptions{TimeOfDay: true})
	case chart.NumberAxis:
		a = chart.Linear(c.XDomain, sp, chart.LinearOptions{})
	}

	if c.X.Descending {
		a.Scale.From, a.Scale.To = a.Scale.To, a.Scale.From
		for i := range a.Ticks {
			a.Ticks[i].Pos = a.Scale.Pos(a.Ticks[i].Value)
		}
	}

	return a
}

// legendFor places the series names in rows of width w (relative to the
// legend's origin), at most chartLegendRows rows. Series that do not fit
// are counted in a last "+N more" entry (their values show in the hover).
func (p *ChartPane) legendFor(c *chartdata.Chart, names []string, w float64) []legendEntry {
	if len(c.Series) < 2 {
		return nil
	}

	out := make([]legendEntry, 0, len(c.Series))
	x, row := 0.0, 0

	for i, name := range names {
		nameW := min(p.textW(name), chartLegendName)
		entryW := chartSwatch + 4 + nameW

		if x > 0 && x+entryW > w {
			x, row = 0, row+1
		}

		if row >= chartLegendRows {
			return p.legendMore(out, len(c.Series)-i, w)
		}

		out = append(out, legendEntry{series: i, name: name, at: appkit.MakeRect(x, float64(row)*p.look.legendH(), entryW, p.look.legendH())})
		x += entryW + chartLegendGap
	}

	return out
}

// legendMore ends a full legend with "+N more", taking the place of the
// last entries of its last row until it fits in w.
func (p *ChartPane) legendMore(out []legendEntry, left int, w float64) []legendEntry {
	for len(out) > 0 {
		last := out[len(out)-1]
		text := fmt.Sprintf("+%d more", left)
		textW := p.textW(text)

		if x := last.at.Origin.X + last.at.Size.Width + chartLegendGap; x+textW <= w {
			return append(out, legendEntry{series: -1, name: text, at: appkit.MakeRect(x, last.at.Origin.Y, textW, p.look.legendH())})
		}

		out, left = out[:len(out)-1], left+1
	}

	return out
}

// Draw implements appkit.CanvasHandler.
func (p *ChartPane) Draw(bounds appkit.Rect) {
	if w := bounds.Size.Width; w != p.lastW {
		resized := p.lastW != 0
		p.lastW = w

		if resized {
			p.apply(p.life.Resized(time.Now()))
		}
	}

	if dark := viewDark(p.Canvas); dark != p.look.dark {
		p.setLook(dark) // the window's appearance changed (screenshots)
	}

	// The plot's own background, as tables have, so the label colours
	// read in either appearance whatever is behind the canvas.
	appkit.FillRect(bounds, p.look.background)

	p.frame = ChartFrame{}
	c := p.shown

	if p.layout.chart != c || p.layout.bounds != bounds || !p.layout.ok {
		p.layout = p.layoutFor(c, bounds)
	}

	l := p.layout
	if !l.ok {
		return
	}

	p.frame.Plot = l.plot
	if c.Kind != chartdata.Heatmap { // rows are labelled with their series
		p.drawYAxis(l)
	}

	p.drawXAxis(c, l)
	p.drawTitles(l)

	// The band marks a hovered bar group; a line over categories has the
	// guide instead.
	if (c.Kind == chartdata.Bar || c.Kind == chartdata.Stacked) && p.hover.Active && !p.paused {
		p.drawBand(l)
	}

	switch c.Kind {
	case chartdata.Bar:
		p.drawBars(c, l)
	case chartdata.Stacked:
		p.drawStacked(c, l)
	case chartdata.Heatmap:
		p.drawHeat(c, l)
	case chartdata.Line:
		p.drawLines(c, l)
	}

	if c.Kind == chartdata.Heatmap {
		p.drawHeatLegend(l)
	} else {
		p.drawLegend(l)
	}
	p.drawHover(c, l)
}

// yPos is the canvas y of value v.
func (l chartLayout) yPos(v float64) float64 { return l.plot.Origin.Y + l.y.Scale.Pos(v) }

// xPos is the canvas x of an X value: a point's X on a Continuous axis, a
// group index on a Band one.
func (l chartLayout) xPos(c *chartdata.Chart, v float64) float64 {
	if c.X.Class == chartdata.Continuous {
		return l.plot.Origin.X + l.x.Scale.Pos(v)
	}

	return l.plot.Origin.X + (v+0.5)*l.bands.Step
}

func (p *ChartPane) drawYAxis(l chartLayout) {
	x0, x1 := l.plot.Origin.X, l.plot.Origin.X+l.plot.Size.Width
	h := p.textH("0")

	for _, t := range l.y.Ticks {
		y := l.yPos(t.Value)
		appkit.StrokeLine(appkit.Point{X: x0, Y: y}, appkit.Point{X: x1, Y: y}, 0.5, p.look.grid, nil)
		appkit.DrawTextAligned(t.Label, appkit.MakeRect(0, y-h/2, x0-chartLabelGap, h), p.look.font, p.look.secondary, appkit.AlignRight)
		p.frame.Labels++
	}
}

func (p *ChartPane) drawXAxis(c *chartdata.Chart, l chartLayout) {
	base := l.plot.Origin.Y + l.plot.Size.Height
	appkit.StrokeLine(appkit.Point{X: l.plot.Origin.X, Y: base}, appkit.Point{X: l.plot.Origin.X + l.plot.Size.Width, Y: base}, 1, p.look.axis, nil)

	h := p.textH("0")
	y := base + chartLabelGap - 2

	if c.X.Class == chartdata.Continuous {
		for _, t := range l.x.Ticks {
			x := l.plot.Origin.X + t.Pos
			w := p.textW(t.Label) + 2
			appkit.DrawTextAligned(t.Label, appkit.MakeRect(x-w/2, y, w, h), p.look.font, p.look.secondary, appkit.AlignCenter)
			p.frame.Labels++
		}

		return
	}

	step := max(l.stride, 1)
	slot := l.bands.Step * float64(step)

	for g := 0; g < l.bands.Shown; g += step {
		x := l.xPos(c, float64(g))
		appkit.DrawTextAligned(c.Groups[g].Label, appkit.MakeRect(x-slot/2, y, slot, h), p.look.font, p.look.secondary, appkit.AlignCenter)
		p.frame.Labels++
	}
}

// drawLines strokes each series' downsampled line, under it a casing of
// the edge colour when the fill is low in contrast.
func (p *ChartPane) drawLines(c *chartdata.Chart, l chartLayout) {
	var pts []appkit.Point

	for i, line := range p.lines {
		if i >= len(c.Series) {
			break
		}

		k := i % len(p.look.fill)
		casing, fill := lineWidths(p.look.series[k].HasEdge)

		for _, seg := range line.Segments {
			pts = pts[:0]
			for _, pt := range seg {
				pts = append(pts, appkit.Point{X: l.xPos(c, pt.X), Y: l.yPos(pt.Y)})
			}

			if len(pts) == 1 { // a lone point: a dot
				appkit.FillCircle(pts[0], chartLoneRadius, p.look.fill[k])
			}

			if casing > 0 {
				appkit.StrokePolyline(pts, casing, p.look.edge[k], nil)
			}

			appkit.StrokePolyline(pts, fill, p.look.fill[k], nil)
			p.frame.Points += len(pts)
		}
	}
}

// drawBars fills each group's bars (shares on the Percent scale) from
// zero, with a 1 px edge on fills low in contrast.
func (p *ChartPane) drawBars(c *chartdata.Chart, l chartLayout) {
	zero := l.yPos(math.Max(l.y.Scale.Domain.Min, math.Min(0, l.y.Scale.Domain.Max)))

	for g := range l.bands.Shown {
		for s := range c.Series {
			v := c.BarValue(s, g)
			if math.IsNaN(v) {
				continue
			}

			x0, x1 := l.bands.Bar(g, s)
			y := l.yPos(v)
			r := appkit.MakeRect(l.plot.Origin.X+x0, math.Min(y, zero), x1-x0, math.Abs(zero-y))
			k := s % len(p.look.fill)
			appkit.FillRect(r, p.look.fill[k])

			if p.look.series[k].HasEdge {
				appkit.StrokeRect(edgeRect(r), 1, p.look.edge[k])
			}

			p.frame.Rects++
		}
	}
}

// edgeRect is the path of a 1 pt edge drawn just inside r.
func edgeRect(r appkit.Rect) appkit.Rect {
	const d = 0.5

	return appkit.MakeRect(r.Origin.X+d, r.Origin.Y+d, math.Max(r.Size.Width-2*d, 0), math.Max(r.Size.Height-2*d, 0))
}

func (p *ChartPane) drawLegend(l chartLayout) {
	h := p.textH("0")

	for _, e := range l.legend {
		if e.series < 0 {
			appkit.DrawText(e.name, appkit.MakeRect(e.at.Origin.X, e.at.Origin.Y+(p.look.legendH()-h)/2, e.at.Size.Width+2, h), p.look.font, p.look.secondary)
			p.frame.Labels++

			continue
		}

		k := e.series % len(p.look.fill)
		sw := appkit.MakeRect(e.at.Origin.X, e.at.Origin.Y+(p.look.legendH()-chartSwatch)/2, chartSwatch, chartSwatch)
		appkit.FillRoundedRect(sw, 2, p.look.fill[k])

		if p.look.series[k].HasEdge {
			appkit.StrokeRoundedRect(edgeRect(sw), 2, 1, p.look.edge[k])
		}

		name := appkit.MakeRect(sw.Origin.X+chartSwatch+4, e.at.Origin.Y+(p.look.legendH()-h)/2, e.at.Size.Width-chartSwatch-4, h)
		appkit.DrawText(e.name, name, p.look.font, p.look.label)
		p.frame.Labels++
	}
}
