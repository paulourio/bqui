//go:build darwin

package ui

import (
	"fmt"
	"math"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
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
	X      string         // the box's header: the X value or group label
	Names  []string       // one per series, in legend order
	Rows   []string       // the values, "—" where a series has none
	Group  int            // Band X: the hovered group (-1 on a Continuous X)
	Value  float64        // Continuous X: the snapped X value
	PX     float64        // the canvas x of the hovered X
	Dots   []appkit.Point // Line: a dot on each series at the X
	DotOf  []int          // the series of each dot
	// More counts the series left out of a box too tall for the plot;
	// the last row then reads "+More more" (no value).
	More int
	Box  chartdata.Rect
}

// Hover is the current hover state (smoke checks).
func (p *ChartPane) Hover() ChartHover { return p.hover }

func (p *ChartPane) clearHover() { p.hover = ChartHover{Group: -1} }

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

	if c == nil || p.paused || !l.ok || l.chart != c || !inside(l.plot, pt) {
		return
	}

	h := ChartHover{Active: true, Group: -1}

	if c.X.Class == chartdata.Continuous {
		x, ok := c.NearestX(l.x.Scale.Value(pt.X - l.plot.Origin.X))
		if !ok {
			return
		}

		h.Value, h.PX, h.X = x, l.xPos(c, x), c.FormatX(x)
		vals := c.ValuesAt(x, nil)

		for s, v := range vals {
			if !math.IsNaN(v) && c.Kind == chartdata.Line {
				h.Dots, h.DotOf = append(h.Dots, appkit.Point{X: h.PX, Y: l.yPos(v)}), append(h.DotOf, s)
			}

			h.Names, h.Rows = append(h.Names, c.Series[s].Name), append(h.Rows, c.FormatAt(s, x))
		}
	} else {
		g, ok := l.bands.At(pt.X - l.plot.Origin.X)
		if !ok {
			return
		}

		h.Group, h.PX, h.X = g, l.xPos(c, float64(g)), c.Groups[g].Label

		for s := range c.Series {
			v := c.Series[s].Values[g]
			if !math.IsNaN(v) && c.Kind == chartdata.Line {
				h.Dots, h.DotOf = append(h.Dots, appkit.Point{X: h.PX, Y: l.yPos(v)}), append(h.DotOf, s)
			}

			h.Names, h.Rows = append(h.Names, c.Series[s].Name), append(h.Rows, c.FormatAt(s, float64(g)))
		}
	}

	h = capRows(h, l.plot.Size.Height)
	w, bh := p.boxSize(h)
	plot := chartdata.Rect{X: l.plot.Origin.X, Y: l.plot.Origin.Y, W: l.plot.Size.Width, H: l.plot.Size.Height}
	h.Box = chartdata.PlaceBox(pt.X, pt.Y, w, bh, plot)
	p.hover = h
}

func inside(r appkit.Rect, pt appkit.Point) bool {
	return pt.X >= r.Origin.X && pt.X <= r.Origin.X+r.Size.Width && pt.Y >= r.Origin.Y && pt.Y <= r.Origin.Y+r.Size.Height
}

// capRows keeps the box inside a plot of height plotH: past the rows that
// fit, the last one counts the series left out ("+N more").
func capRows(h ChartHover, plotH float64) ChartHover {
	fit := int((plotH-hoverPad)/hoverRow) - 1 // rows under the header
	if len(h.Rows) <= fit || fit < 2 {
		return h
	}

	h.More = len(h.Rows) - (fit - 1)
	h.Names = append(h.Names[:fit-1:fit-1], fmt.Sprintf("+%d more", h.More))
	h.Rows = append(h.Rows[:fit-1:fit-1], "")

	return h
}

// boxSize measures the hover box: the header, then a row per series
// (swatch, name, value).
func (p *ChartPane) boxSize(h ChartHover) (w, ht float64) {
	w = appkit.TextSize(h.X, p.look.bold).Width

	for i, name := range h.Names {
		w = max(w, chartSwatch+6+p.textW(name)+16+p.textW(h.Rows[i]))
	}

	return min(w+2*hoverPad, hoverMaxW), float64(len(h.Rows)+1)*hoverRow + hoverPad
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

	b := h.Box
	box := appkit.MakeRect(b.X, b.Y, b.W, b.H)
	appkit.FillRoundedRect(box, hoverRadius, p.look.boxFill)
	appkit.StrokeRoundedRect(box, hoverRadius, 1, p.look.boxBorder)

	inner := b.W - 2*hoverPad
	th := p.textH("0")
	y := b.Y + hoverPad/2 + (hoverRow-th)/2
	appkit.DrawText(h.X, appkit.MakeRect(b.X+hoverPad, y, inner, th), p.look.bold, p.look.label)

	for i, name := range h.Names {
		y += hoverRow

		if h.More > 0 && i == len(h.Names)-1 {
			appkit.DrawText(name, appkit.MakeRect(b.X+hoverPad, y, inner, th), p.look.font, p.look.secondary)
			p.frame.Labels++

			break
		}

		k := i % len(p.look.fill)
		sw := appkit.MakeRect(b.X+hoverPad, y+(th-chartSwatch)/2, chartSwatch, chartSwatch)
		appkit.FillRoundedRect(sw, 2, p.look.fill[k])

		if p.look.series[k].HasEdge {
			appkit.StrokeRoundedRect(insetRect(sw, 0.5), 2, 1, p.look.edge[k])
		}

		valW := min(p.textW(h.Rows[i])+2, inner/2)
		appkit.DrawText(name, appkit.MakeRect(b.X+hoverPad+chartSwatch+6, y, inner-chartSwatch-6-valW-8, th), p.look.font, p.look.secondary)
		appkit.DrawTextAligned(h.Rows[i], appkit.MakeRect(b.X+b.W-hoverPad-valW, y, valW, th), p.look.font, p.look.label, appkit.AlignRight)
		p.frame.Labels += 2
	}

	p.frame.Labels++
}
