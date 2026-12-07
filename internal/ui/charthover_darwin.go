//go:build darwin

package ui

import (
	"fmt"
	"math"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/objc"
)

// Hover box geometry, in points.
const (
	hoverRow    = 16.0
	hoverPad    = 8.0
	hoverDot    = 3.5
	hoverRadius = 6.0
	hoverMaxW   = 320.0
)

// hoverDash is the hover guide's dash pattern.
var hoverDash = []float64{4, 3}

// ChartHover is what the pointer shows over the chart: the X under it and
// each series' value there, in legend order (from the chart's aggregated
// values, never the downsampled line).
type ChartHover struct {
	Active bool
	X      string   // the box's header: the X value or group label
	Names  []string // one per series, in legend order
	Rows   []string // the values, "—" where a series has none
	// Shares are each row's share of its X group on the Percent scale
	// ("12.5%", nil on other scales), shown after the value.
	Shares []string
	Series []int          // each row's series (-1: none, as Total)
	Group  int            // Band X: the hovered group (-1 on a Continuous X)
	Value  float64        // Continuous X: the snapped X value
	PX     float64        // the canvas x of the hovered X
	Dots   []appkit.Point // Line: a dot on each series at the X
	DotOf  []int          // the series of each dot
	// Bold is the row drawn bold (-1: none): a stacked bar's segment under
	// the pointer. Tail rows at the end (a stacked bar's Total) stay when
	// the box is cut to the plot's height.
	Bold, Tail int
	// Row is a heatmap's hovered row (-1: none), Step its cell's colour
	// step (-1: no value).
	Row, Step int
	// More counts the series left out of a box too tall for the plot,
	// in "+N more" rows (without a value) above or below the rows shown.
	More int
	Box  chartdata.Rect
}

// Hover is the current hover state (smoke checks).
func (p *ChartPane) Hover() ChartHover { return p.hover }

func (p *ChartPane) clearHover() { p.hover = ChartHover{Group: -1, Bold: -1, Row: -1, Step: -1} }

// MouseMoved implements appkit.CanvasHoverHandler.
func (p *ChartPane) MouseMoved(pt appkit.Point) {
	p.pointer, p.pointerIn = pt, true
	p.hoverAt(pt)
	p.redraw()
}

// MouseExited implements appkit.CanvasHoverHandler.
func (p *ChartPane) MouseExited() {
	p.pointerIn = false
	p.clearHover()
	p.redraw()
}

// MouseDown implements appkit.CanvasHandler.
func (p *ChartPane) MouseDown(appkit.Point) {}

// hoverAt finds what is under pt: O(series · log points) on a Continuous
// X (NearestX, FormatAt), O(series) on a Band X.
func (p *ChartPane) hoverAt(pt appkit.Point) {
	c, l := p.shown, p.layout
	p.clearHover()

	if c == nil || p.paused || !l.ok || l.chart != c || !inside(l.plot, pt) || (l.position.Inside() && len(l.legend) > 0 && inside(l.legendBox, pt)) {
		return
	}

	h := ChartHover{Active: true, Group: -1, Bold: -1, Row: -1, Step: -1}

	var ok bool
	if c.X.Class == chartdata.Continuous {
		ok = p.continuousHover(c, l, pt, &h)
	} else {
		ok = p.bandHover(c, l, pt, &h)
	}

	if !ok {
		return
	}

	h = capRows(h, l.plot.Size.Height, p.look.hoverH())
	w, bh := p.boxSize(h)
	plot := chartdata.Rect{X: l.plot.Origin.X, Y: l.plot.Origin.Y, W: l.plot.Size.Width, H: l.plot.Size.Height}
	h.Box = chartdata.PlaceBox(pt.X, pt.Y, w, bh, plot)
	p.hover = h
}

// continuousHover snaps to the drawn X nearest pt on a number or time
// axis; false when there is none.
func (p *ChartPane) continuousHover(c *chartdata.Chart, l chartLayout, pt appkit.Point, h *ChartHover) bool {
	x, ok := c.NearestX(l.x.Scale.Value(pt.X - l.plot.Origin.X))
	if !ok {
		return false
	}

	h.Value, h.PX, h.X = x, l.xPos(c, x), c.FormatX(x)
	p.vals = c.ValuesAt(x, p.vals)
	seriesHover(c, l, h, p.vals, x)

	return true
}

// bandHover takes the X group under pt; false outside the groups.
func (p *ChartPane) bandHover(c *chartdata.Chart, l chartLayout, pt appkit.Point, h *ChartHover) bool {
	g, ok := l.bands.At(pt.X - l.plot.Origin.X)
	if !ok {
		return false
	}

	h.Group, h.PX, h.X = g, l.xPos(c, float64(g)), c.Groups[g].Label

	switch c.Kind {
	case chartdata.Stacked:
		p.stackHover(c, l, g, pt, h)
	case chartdata.Heatmap:
		p.heatHover(c, l, g, pt, h)
	case chartdata.Line, chartdata.Bar:
		p.vals = c.ValuesAt(float64(g), p.vals)
		seriesHover(c, l, h, p.vals, float64(g))

		if c.Scale == chartdata.Percent {
			total := 0.0

			for _, s := range h.Series {
				h.Shares = append(h.Shares, c.FormatShare(c.Share(s, g)))
				if v := p.vals[s]; !math.IsNaN(v) && !math.IsInf(v, 0) {
					total += v
				}
			}

			addTotal(c, h, g, total)
		}
	}

	return true
}

// addTotal ends h with group g's Total row (the sum of its drawn values,
// total), with 100% on the Percent scale; it stays when the box is cut
// (Tail).
func addTotal(c *chartdata.Chart, h *ChartHover, g int, total float64) {
	h.Names, h.Rows, h.Series = append(h.Names, chartTotal), append(h.Rows, c.FormatTotal(total)), append(h.Series, -1)
	if c.Scale == chartdata.Percent {
		h.Shares = append(h.Shares, c.FormatShare(c.TotalShare(g)))
	}

	h.Tail = 1
}

// seriesHover adds a row per series with its value at x (vals, in legend
// order) and, on a line, a dot where the series crosses x.
func seriesHover(c *chartdata.Chart, l chartLayout, h *ChartHover, vals []float64, x float64) {
	for s, v := range vals {
		if y := l.yPos(v); c.Kind == chartdata.Line && !math.IsNaN(y) { // NaN: no value, or none on a log scale
			h.Dots, h.DotOf = append(h.Dots, appkit.Point{X: h.PX, Y: y}), append(h.DotOf, s)
		}

		h.Names, h.Rows, h.Series = append(h.Names, l.seriesTitle(s)), append(h.Rows, c.FormatAt(s, x)), append(h.Series, s)
	}
}

func inside(r appkit.Rect, pt appkit.Point) bool {
	return pt.X >= r.Origin.X && pt.X <= r.Origin.X+r.Size.Width && pt.Y >= r.Origin.Y && pt.Y <= r.Origin.Y+r.Size.Height
}

// capRows keeps the box inside a plot of height plotH: the rows that do
// not fit are counted in "+N more" rows in their place, above or below
// the rows shown (cutRows), so the bold row (a stacked bar's hovered
// segment) stays in sight; the h.Tail rows (its Total) always show.
// rowH is a row's height (≤ 0: hoverRow).
func capRows(h ChartHover, plotH, rowH float64) ChartHover {
	if !(rowH > 0) {
		rowH = hoverRow
	}

	fit := int((plotH-hoverPad)/rowH) - 1 // rows under the header
	tail := min(max(h.Tail, 0), len(h.Rows))
	body := len(h.Rows) - tail

	inBody := h.Bold
	if inBody >= body { // a tail row shows anyway
		inBody = -1
	}

	lo, hi, one := cutRows(len(h.Rows), tail, fit, inBody)
	if lo == 0 && hi == body {
		return h
	}

	var out ChartHover

	add := func(name, row, share string, series int) {
		out.Names, out.Rows, out.Series = append(out.Names, name), append(out.Rows, row), append(out.Series, series)
		if h.Shares != nil {
			out.Shares = append(out.Shares, share)
		}
	}

	seriesOf := func(i int) int {
		if i < len(h.Series) {
			return h.Series[i]
		}

		return i
	}

	row := func(i int) { add(h.Names[i], h.Rows[i], h.share(i), seriesOf(i)) }
	more := func(n int) { add(fmt.Sprintf("+%d more", n), "", "", -1) }

	if lo > 0 && !one {
		more(lo)
	}

	bold := -1

	for i := lo; i < hi; i++ {
		if i == h.Bold {
			bold = len(out.Rows)
		}

		row(i)
	}

	switch {
	case one: // one marker for the rows above and below
		more(lo + body - hi)
	case hi < body:
		more(body - hi)
	}

	for i := body; i < len(h.Rows); i++ {
		if i == h.Bold {
			bold = len(out.Rows)
		}

		row(i)
	}

	h.Names, h.Rows, h.Shares, h.Series = out.Names, out.Rows, out.Shares, out.Series
	h.Bold, h.More = bold, body-(hi-lo)

	return h
}

// moreRow reports whether row i of h is a "+N more" row (the only rows
// without a value).
func (h ChartHover) moreRow(i int) bool { return i < len(h.Rows) && h.Rows[i] == "" }

// share is row i's share ("" when the box has none).
func (h ChartHover) share(i int) string {
	if i < len(h.Shares) {
		return h.Shares[i]
	}

	return ""
}

// hoverShareGap is the room between a row's value and its share.
const hoverShareGap = 10.0

// shareWidth is the width of the hover box's share column: its widest
// share, in bold as the widest a row may be; 0 without shares.
func (p *ChartPane) shareWidth(h ChartHover) float64 {
	w := 0.0
	for _, s := range h.Shares {
		w = max(w, appkit.TextSize(s, p.look.bold).Width)
	}

	return w
}

// boxSize measures the hover box: the header, then a row per series
// (swatch, name, value and, on the Percent scale, share).
func (p *ChartPane) boxSize(h ChartHover) (w, ht float64) {
	w = appkit.TextSize(h.X, p.look.bold).Width
	extra := 0.0

	if sw := p.shareWidth(h); sw > 0 {
		extra = hoverShareGap + sw
	}

	for i, name := range h.Names {
		font := p.look.font
		if i == h.Bold {
			font = p.look.bold
		}

		w = max(w, chartSwatch+6+appkit.TextSize(name, font).Width+16+appkit.TextSize(h.Rows[i], font).Width+extra)
	}

	return min(w+2*hoverPad, appkit.UISize(hoverMaxW)+extra), float64(len(h.Rows)+1)*p.look.hoverH() + hoverPad
}

// drawBand shades the hovered group behind its bars.
func (p *ChartPane) drawBand(l chartLayout) {
	if p.hover.Group < 0 {
		return
	}

	x := l.plot.Origin.X + float64(p.hover.Group)*l.bands.Step
	appkit.FillRect(appkit.MakeRect(x, l.plot.Origin.Y, l.bands.Step, l.plot.Size.Height), p.look.band)
	p.frame.Rects++
}

// drawHover draws the guide, the dots and the box over the marks.
func (p *ChartPane) drawHover(c *chartdata.Chart, l chartLayout) {
	h := p.hover
	if !h.Active || p.paused {
		return
	}

	if c.Kind == chartdata.Line {
		top, bottom := l.plot.Origin.Y, l.plot.Origin.Y+l.plot.Size.Height
		appkit.StrokeLine(appkit.Point{X: h.PX, Y: top}, appkit.Point{X: h.PX, Y: bottom}, 1, p.look.guide, hoverDash)

		ring := appkit.SystemColor("controlBackgroundColor")
		for i, d := range h.Dots {
			k := h.DotOf[i] % len(p.look.fill)
			appkit.FillCircle(d, hoverDot+1.5, ring)
			appkit.FillCircle(d, hoverDot, p.look.fill[k])

			if p.look.series[k].HasEdge {
				dot := appkit.MakeRect(d.X-hoverDot+0.5, d.Y-hoverDot+0.5, 2*hoverDot-1, 2*hoverDot-1)
				appkit.StrokeRoundedRect(dot, hoverDot-0.5, 1, p.look.edge[k])
			}

			p.frame.Points++
		}
	}

	if c.Kind == chartdata.Heatmap {
		p.drawHeatHover(l)
	}

	b := h.Box
	box := appkit.MakeRect(b.X, b.Y, b.W, b.H)
	appkit.FillRoundedRect(box, hoverRadius, p.look.boxFill)
	appkit.StrokeRoundedRect(box, hoverRadius, 1, p.look.boxBorder)

	inner := b.W - 2*hoverPad
	th := p.textH("0")
	row := p.look.hoverH()
	y := b.Y + hoverPad/2 + (row-th)/2
	appkit.DrawText(h.X, appkit.MakeRect(b.X+hoverPad, y, inner, th), p.look.bold, p.look.label)

	shareW, right := p.shareWidth(h), b.X+b.W-hoverPad // right: where the value ends
	if shareW > 0 {
		right -= hoverShareGap + shareW
		inner -= hoverShareGap + shareW
	}

	for i, name := range h.Names {
		y += row

		if h.moreRow(i) {
			appkit.DrawText(name, appkit.MakeRect(b.X+hoverPad, y, inner, th), p.look.font, p.look.secondary)
			p.frame.Labels++

			continue
		}

		p.drawSwatch(h, i, appkit.MakeRect(b.X+hoverPad, y+(th-chartSwatch)/2, chartSwatch, chartSwatch))

		font, nameColor := p.look.font, p.look.secondary
		if i == h.Bold {
			font, nameColor = p.look.bold, p.look.label
		}

		valW := min(appkit.TextSize(h.Rows[i], font).Width+2, inner/2)
		appkit.DrawText(name, appkit.MakeRect(b.X+hoverPad+chartSwatch+6, y, inner-chartSwatch-6-valW-8, th), font, nameColor)
		appkit.DrawTextAligned(h.Rows[i], appkit.MakeRect(right-valW, y, valW, th), font, p.look.label, appkit.AlignRight)
		p.frame.Labels += 2

		if s := h.share(i); s != "" {
			appkit.DrawTextAligned(s, appkit.MakeRect(b.X+b.W-hoverPad-shareW, y, shareW, th), font, nameColor, appkit.AlignRight)
			p.frame.Labels++
		}
	}

	p.frame.Labels++
}

// drawSwatch draws row i's series colour in r (none for a row without a
// series, as Total).
func (p *ChartPane) drawSwatch(h ChartHover, i int, r appkit.Rect) {
	if h.Row >= 0 { // a heatmap cell: its colour
		if h.Step >= 0 && p.heatImg.colors[h.Step] != objc.Nil {
			appkit.FillRoundedRect(r, 2, p.heatImg.colors[h.Step])
			appkit.StrokeRoundedRect(edgeRect(r), 2, 1, p.look.boxBorder)
		}

		return
	}

	s := i
	if i < len(h.Series) {
		s = h.Series[i]
	}

	if s < 0 {
		return
	}

	k := s % len(p.look.fill)
	appkit.FillRoundedRect(r, 2, p.look.fill[k])

	if p.look.series[k].HasEdge {
		appkit.StrokeRoundedRect(edgeRect(r), 2, 1, p.look.edge[k])
	}
}
