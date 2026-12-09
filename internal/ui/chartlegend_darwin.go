//go:build darwin

package ui

import (
	"math"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/chartdata"
)

// layoutFor measures the axes and keys in the same fonts used to draw them.
// Only the winning plot needs X ticks, group strides and heatmap cells.
func (p *ChartPane) layoutFor(c *chartdata.Chart, bounds appkit.Rect) chartLayout {
	l := chartLayout{chart: c, bounds: bounds, body: bounds}
	if c == nil || !c.HasY || len(c.Series) == 0 {
		return l
	}

	l.titles = c.Titles(p.columnTitle())
	area := p.reserveChartTitle(&l, bounds)
	rowLabelW := p.rowLabelWidth(c, l.titles.Series)

	base := p.plotIn(l, area, rowLabelW)
	if !base.ok {
		return base
	}

	base = p.placeLegend(l, base, area, rowLabelW)
	p.layoutXAxis(&base)

	return base
}

func (p *ChartPane) reserveChartTitle(l *chartLayout, bounds appkit.Rect) appkit.Rect {
	title := p.resolved.Picks.Title
	h := p.headingH(title)
	if h <= 0 {
		return bounds
	}

	need := chartTop + h + chartHeadingGap
	minBody := chartMinPlot + p.textH("0") + chartLabelGap + chartTop + 6
	if bounds.Size.Height-need < minBody {
		return bounds
	}

	l.chartTitleText = title
	l.chartTitle = appkit.MakeRect(
		bounds.Origin.X+chartHeadingInset,
		bounds.Origin.Y+chartTop,
		max(bounds.Size.Width-2*chartHeadingInset, 0),
		h,
	)

	return appkit.MakeRect(bounds.Origin.X, bounds.Origin.Y+need, bounds.Size.Width, bounds.Size.Height-need)
}

func (p *ChartPane) rowLabelWidth(c *chartdata.Chart, series []string) float64 {
	w := chartMinLeft
	if c.Kind != chartdata.Heatmap {
		return w
	}

	for _, name := range series {
		w = max(w, min(p.textW(name), heatLabelMax)+chartLabelGap+8)
	}

	return w
}

func (p *ChartPane) placeLegend(l, base chartLayout, area appkit.Rect, rowLabelW float64) chartLayout {
	pos := p.resolved.Picks.Legend
	base.position = pos
	if pos == chartdata.LegendHidden {
		return base
	}

	names := l.titles.Series
	if l.chart.Kind == chartdata.Heatmap {
		names = nil
		if a, ok := p.heatAnchors(); ok {
			names = p.heatLegendLabels(l.chart, a)
		}
	}

	widths := make([]float64, len(names))
	for i, name := range names {
		widths[i] = p.textW(name)
	}

	legTitle := p.resolved.Picks.EffectiveLegendTitle(l.titles.Legend)
	legTitleW := p.boldW(legTitle)

	candidate := func(pos chartdata.LegendPosition) chartLayout {
		return p.withLegend(l, base, area, pos, legTitle, legTitleW, names, widths, rowLabelW)
	}

	if pos != chartdata.LegendAutomatic {
		return candidate(pos)
	}

	right, bottom := candidate(chartdata.LegendRight), candidate(chartdata.LegendBottom)
	if bottom.betterLegend(right) {
		return bottom
	}

	return right
}

// betterLegend breaks a tie in complete entries by the remaining plot area.
// The caller considers Right first, so exact ties keep it.
func (l chartLayout) betterLegend(other chartLayout) bool {
	if (len(l.legend) == 0) != (len(other.legend) == 0) {
		return len(l.legend) != 0
	}
	if l.complete != other.complete {
		return l.complete > other.complete
	}

	return l.plot.Size.Width*l.plot.Size.Height > other.plot.Size.Width*other.plot.Size.Height
}

// plotIn lays out the axes within the part of the canvas available to them.
func (p *ChartPane) plotIn(l chartLayout, body appkit.Rect, left float64) chartLayout {
	l.body = body
	lineH := p.textH("0")
	bottom := lineH + chartLabelGap + 6
	bottom += p.xTitleSpace(&l, body.Size.Height-chartTop-bottom)
	h := body.Size.Height - chartTop - bottom
	if h < chartMinPlot {
		return l
	}
	if l.chart.Kind != chartdata.Heatmap {
		l.y = p.yAxis(l.chart, h)
		for _, t := range l.y.Ticks {
			left = max(left, p.textW(t.Label)+chartLabelGap+8)
		}
	}
	left += p.yTitleSpace(&l, body.Size.Width-left-chartRight)
	if l.chart.Kind == chartdata.Heatmap {
		scale := backingScale(p.Canvas)
		left = math.Ceil((body.Origin.X+left)*scale)/scale - body.Origin.X
	}
	w := body.Size.Width - left - chartRight
	if w < chartMinPlot {
		return l
	}

	l.plot = appkit.MakeRect(body.Origin.X+left, body.Origin.Y+chartTop, w, h)
	p.placeTitles(&l, lineH)
	l.ok = true

	return l
}

func (p *ChartPane) layoutXAxis(l *chartLayout) {
	w, h := l.plot.Size.Width, l.plot.Size.Height
	c := l.chart
	if c.X.Class == chartdata.Continuous {
		l.x = p.xAxis(c, w)
		return
	}
	l.bands = c.Bands(w)
	l.stride = chart.LabelStride(func(i int) string { return c.Groups[i].Label }, l.bands.Shown,
		chart.Space{ExtentPx: w, LabelPx: p.textW})
	if c.Kind == chartdata.Heatmap {
		l.heatRows = heatRowsShown(len(c.Series), h)
		l.rowH = h / float64(l.heatRows)
		l.rowStride = chart.LabelStride(func(i int) string { return l.titles.Series[i] }, l.heatRows,
			chart.Space{ExtentPx: h, Vertical: true, LabelPx: p.textH, GapPx: 2})
	}
}

func (p *ChartPane) withLegend(l, base chartLayout, area appkit.Rect, pos chartdata.LegendPosition, title string, titleW float64, names []string, widths []float64, left float64) chartLayout {
	base.position = pos
	body := base.body
	horizontal := pos == chartdata.LegendTop || pos == chartdata.LegendBottom
	w, h := base.plot.Size.Width, base.plot.Size.Height
	switch {
	case horizontal:
		w, h = body.Size.Width, h-chartMinPlot
	case !pos.Inside():
		w -= chartMinPlot
	}
	key := packLegend(title, titleW, names, widths, w-2*legendPadding, h-2*legendPadding, p.look.legendH(), horizontal, p.textW)
	if len(key.entries) == 0 {
		return base
	}

	boxW, boxH := key.width+2*legendPadding, key.height+2*legendPadding
	if !pos.Inside() {
		if horizontal {
			body.Size.Height -= boxH
		} else {
			body.Size.Width -= boxW
		}
		if pos == chartdata.LegendTop {
			body.Origin.Y += boxH
		}
		if pos == chartdata.LegendLeft {
			body.Origin.X += boxW
		}

		fitted := p.plotIn(l, body, left)
		if !fitted.ok {
			return base
		}
		base = fitted
	}
	base.position, base.complete, base.legend = pos, key.complete, key.entries
	base.legendTitle, base.legendTitleAt = key.title, key.titleAt
	base.legendBox = legendBox(pos, area, base.plot, boxW, boxH)

	return base
}

func legendBox(pos chartdata.LegendPosition, bounds, plot appkit.Rect, w, h float64) appkit.Rect {
	x, y := bounds.Origin.X, bounds.Origin.Y
	switch pos {
	case chartdata.LegendTop, chartdata.LegendBottom:
		x += (bounds.Size.Width - w) / 2
		if pos == chartdata.LegendBottom {
			y += bounds.Size.Height - h
		}
	case chartdata.LegendLeft, chartdata.LegendRight:
		y = plot.Origin.Y + (plot.Size.Height-h)/2
		if pos == chartdata.LegendRight {
			x += bounds.Size.Width - w
		}
	default: // inside corners
		x, y = plot.Origin.X, plot.Origin.Y
		if pos == chartdata.LegendInsideTopRight || pos == chartdata.LegendInsideBottomRight {
			x += plot.Size.Width - w
		}
		if pos == chartdata.LegendInsideBottomLeft || pos == chartdata.LegendInsideBottomRight {
			y += plot.Size.Height - h
		}
	}
	return appkit.MakeRect(x, y, w, h)
}

func (p *ChartPane) drawLegend(l chartLayout) {
	if len(l.legend) == 0 {
		return
	}

	if l.position.Inside() {
		appkit.FillRoundedRect(l.legendBox, 4, p.look.background)
		appkit.StrokeRoundedRect(edgeRect(l.legendBox), 4, 1, p.look.boxBorder)
	}

	h := p.textH("0")
	if l.legendTitle != "" && l.legendTitleAt.W > 0 {
		x := l.legendBox.Origin.X + legendPadding + l.legendTitleAt.X
		cy := l.legendBox.Origin.Y + legendPadding + l.legendTitleAt.Y + l.legendTitleAt.H/2
		th := appkit.TextSize("0", p.look.bold).Height
		appkit.DrawText(l.legendTitle, appkit.MakeRect(x, cy-th/2, l.legendTitleAt.W, th), p.look.bold, p.look.label)
		p.frame.Labels++
	}

	for _, e := range l.legend {
		x := l.legendBox.Origin.X + legendPadding + e.at.X
		cy := l.legendBox.Origin.Y + legendPadding + e.at.Y + e.at.H/2
		label := appkit.MakeRect(x, cy-h/2, e.at.W, h)
		ink := p.look.secondary
		if e.series >= 0 {
			sw := appkit.MakeRect(x, cy-chartSwatch/2, chartSwatch, chartSwatch)
			p.drawLegendSwatch(l.chart.Kind, e.series, sw)
			label.Origin.X += legendTextInset
			label.Size.Width -= legendTextInset
			ink = p.look.label
		}
		appkit.DrawText(e.name, label, p.look.font, ink)
		p.frame.Labels++
	}
}

func (p *ChartPane) drawLegendSwatch(kind chartdata.Kind, series int, sw appkit.Rect) {
	if kind == chartdata.Heatmap {
		rgb := p.look.heatStops[series]
		appkit.FillRect(sw, appkit.RGB(rgb.R, rgb.G, rgb.B, 1))
		appkit.StrokeRect(edgeRect(sw), 1, p.look.boxBorder)
		return
	}
	k := series % len(p.look.fill)
	appkit.FillRoundedRect(sw, 2, p.look.fill[k])
	if p.look.series[k].HasEdge {
		appkit.StrokeRoundedRect(edgeRect(sw), 2, 1, p.look.edge[k])
	}
}
