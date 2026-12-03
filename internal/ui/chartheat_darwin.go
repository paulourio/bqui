//go:build darwin

package ui

import (
	"fmt"
	"math"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/objc"
)

// Heatmap geometry, in points.
const (
	heatLabelMax = 160.0 // widest row label
	heatCellGap  = 6.0   // cells at least this big a side get a 1 pt gap
	heatOutline  = 2.0   // the hovered cell's outline
)

// heatCache is a heatmap's cells drawn into an image, so that a redraw
// (a hover) draws one image instead of up to 50,000 cells. It is drawn
// again when its key changes: a new chart, a resize, the appearance or
// the theme's stops, Show Values or the font.
type heatCache struct {
	key    heatKey
	img    objc.ID
	colors [heatSteps]objc.ID // retained, for the cells, legend and hover
	// failed: the plot needs more pixels than appkit.MaxImagePixels even
	// at heatMinScale; no image, a note, and no retry until the key
	// changes.
	failed bool
	// renders counts the images drawn over the pane's life (kept by
	// release), for smoke checks.
	renders int
	// values: the image holds the cells' values (they fit); valueCells
	// counts the values drawn into it.
	values     bool
	valueCells int
}

type heatKey struct {
	chart   *chartdata.Chart
	size    appkit.Size
	scale   float64
	anchors colorscale.Anchors
	stops   [3]colorscale.RGB
	values  bool // Show Values is on
	font    objc.ID
}

// release gives back the image and colours.
func (h *heatCache) release() {
	objc.Release(h.img)

	for _, c := range h.colors {
		objc.Release(c)
	}

	*h = heatCache{renders: h.renders, values: h.values, valueCells: h.valueCells}
}

// heatAnchors are the shown heatmap's anchors in its colour mode (ok
// false without statistics).
func (p *ChartPane) heatAnchors() (colorscale.Anchors, bool) {
	if !p.heatOK {
		return colorscale.Anchors{}, false
	}

	return p.heat.Anchors(heatMode(p.resolved.Picks.Heat)), true
}

// heatLayout lays a heatmap out in bounds: the colour legend on top, row
// labels left, X labels below, one row of cells per series and one
// column per X group.
func (p *ChartPane) heatLayout(c *chartdata.Chart, bounds appkit.Rect) chartLayout {
	l := chartLayout{chart: c, bounds: bounds}
	if len(c.Series) == 0 {
		return l
	}

	lineH := p.textH("0")
	l.titles = c.Titles(p.columnTitle())
	top := chartTop + p.look.legendH() + 6
	bottom := lineH + chartLabelGap + 6
	bottom += p.xTitleSpace(&l, bounds.Size.Height-top-bottom)
	plotH := bounds.Size.Height - top - bottom

	left := chartMinLeft
	for _, name := range l.titles.Series {
		left = max(left, min(p.textW(name), heatLabelMax)+chartLabelGap+8)
	}

	left += p.yTitleSpace(&l, bounds.Size.Width-left-chartRight)

	// On a device pixel, so the image's snapped cell edges stay on the
	// screen's pixels (the label widths are fractional).
	scale := backingScale(p.Canvas)
	left = math.Ceil(left*scale) / scale

	plotW := bounds.Size.Width - left - chartRight
	if plotH < chartMinPlot || plotW < chartMinPlot {
		return l
	}

	l.plot = appkit.MakeRect(left, top, plotW, plotH)
	l.bands = c.Bands(plotW)
	l.stride = chart.LabelStride(func(i int) string { return c.Groups[i].Label }, l.bands.Shown,
		chart.Space{ExtentPx: plotW, LabelPx: p.textW})
	l.heatRows = heatRowsShown(len(c.Series), plotH)
	l.rowH = plotH / float64(l.heatRows)
	l.rowStride = chart.LabelStride(func(i int) string { return l.titles.Series[i] }, l.heatRows,
		chart.Space{ExtentPx: plotH, Vertical: true, LabelPx: p.textH, GapPx: 2})

	if a, ok := p.heatAnchors(); ok {
		l.heatLegend = p.heatLegendText(c, a)
	}

	p.placeTitles(&l, lineH)
	l.ok = true

	return l
}

// heatLegend is a heatmap's legend text, kept for the chart and anchors
// it was made for: chartdata's AnchorFormat reads every cell, so it is
// built once per chart and colour mode, not on every layout.
type heatLegend struct {
	chart   *chartdata.Chart
	mode    colorscale.Mode
	anchors colorscale.Anchors
	text    string
}

// heatLegendText is the legend of c's anchors a in the colour mode:
// each anchor as AnchorFormat writes it (exact for a cell's value,
// rounded with "≈" for a computed one).
func (p *ChartPane) heatLegendText(c *chartdata.Chart, a colorscale.Anchors) string {
	m := heatMode(p.resolved.Picks.Heat)
	if p.heatLeg.chart != c || p.heatLeg.mode != m || p.heatLeg.anchors != a {
		p.heatLeg = heatLegend{chart: c, mode: m, anchors: a, text: colorscale.Legend(m, a, c.AnchorFormat(a))}
	}

	return p.heatLeg.text
}

// cellRect is the canvas rect of row r's cell in group g.
func (l chartLayout) cellRect(g, r int) appkit.Rect {
	return appkit.MakeRect(l.plot.Origin.X+float64(g)*l.bands.Step, l.plot.Origin.Y+float64(r)*l.rowH, l.bands.Step, l.rowH)
}

// drawHeat draws the cells (from the cached image) and the row labels.
func (p *ChartPane) drawHeat(c *chartdata.Chart, l chartLayout) {
	if img := p.heatImage(c, l); img != objc.Nil {
		appkit.DrawImage(img, appkit.MakeRect(l.plot.Origin.X, l.plot.Origin.Y, l.bands.Step*float64(l.bands.Shown), l.plot.Size.Height))
		p.frame.Images++
	}

	h := p.textH("0")

	for r := 0; r < l.heatRows; r += max(l.rowStride, 1) {
		y := l.plot.Origin.Y + (float64(r)+0.5)*l.rowH
		x0 := l.yTitle.Origin.X + l.yTitle.Size.Width // right of the Y title, if any
		appkit.DrawTextAligned(l.seriesTitle(r), appkit.MakeRect(x0, y-h/2, l.plot.Origin.X-chartLabelGap-x0, h), p.look.font, p.look.secondary, appkit.AlignRight)
		p.frame.Labels++
	}
}

// heatReuse reports whether the cached image serves key: it was drawn
// for key (or failed for it), or a live resize is under way and only
// the size changed. During a live resize the image drawn for the old
// size is stretched to the new one; the cells are drawn again once the
// resize ends (LiveResizeEnded), not on every frame of it.
func (p *ChartPane) heatReuse(key heatKey) bool {
	old, has := p.heatImg.key, p.heatImg.img != objc.Nil
	if old == key && (has || p.heatImg.failed) {
		return true
	}

	return has && p.liveResize() &&
		old.chart == key.chart && old.anchors == key.anchors && old.stops == key.stops && old.scale == key.scale &&
		old.values == key.values && old.font == key.font
}

// heatTooLarge marks the image failed for its key; its note shows after
// this draw, not during it.
func (p *ChartPane) heatTooLarge() {
	p.heatImg.failed = true

	if p.host.post != nil {
		p.main(func() {
			if !p.closed {
				p.showNotes()
			}
		})
	}
}

// heatImage is the cells of c drawn for layout l, from the cache when
// nothing it depends on changed. Drawing it is O(cells), at most
// MaxHeatCols × MaxHeatRows; a hover redraw costs one image.
func (p *ChartPane) heatImage(c *chartdata.Chart, l chartLayout) objc.ID {
	a, ok := p.heatAnchors()
	if !ok {
		return objc.Nil
	}

	size := appkit.Size{Width: l.bands.Step * float64(l.bands.Shown), Height: l.plot.Size.Height}
	key := heatKey{
		chart: c, size: size, scale: backingScale(p.Canvas), anchors: a, stops: p.look.heatStops,
		values: !p.resolved.Picks.HideValues, font: p.look.font,
	}

	if p.heatReuse(key) {
		return p.heatImg.img
	}

	p.heatImg.release()
	p.heatImg.key = key
	p.heatImg.renders++
	p.heatImg.values, p.heatImg.valueCells = false, 0

	// Past the pixel cap the image is drawn at a lower scale and
	// stretched (soft, not missing); a plot too big even for that gets a
	// note instead.
	scale := fitScale(size.Width, size.Height, key.scale)
	if scale == 0 {
		p.heatTooLarge()

		return objc.Nil
	}

	white, black := appkit.RGB(1, 1, 1, 1), appkit.RGB(0, 0, 0, 1)

	var ink [heatSteps]objc.ID // a value's colour on each step

	for k, rgb := range heatColors(key.stops) {
		p.heatImg.colors[k] = objc.Retain(appkit.RGB(rgb.R, rgb.G, rgb.B, 1))

		ink[k] = black
		if heatInkWhite(rgb) {
			ink[k] = white
		}
	}

	gap := l.bands.Step >= heatCellGap && l.rowH >= heatCellGap

	var texts []string
	if key.values {
		texts = p.heatTexts(c, l, gap)
	}

	p.heatImg.img = appkit.RenderImage(size, scale, func() { p.drawHeatCells(c, l, a, scale, gap, texts, &ink) })
	p.heatImg.values = texts != nil

	return p.heatImg.img
}

// drawHeatCells draws the cells of c, each in its step's colour, into
// the image being rendered at scale, with each one's value from texts
// (nil: none) in its step's ink.
func (p *ChartPane) drawHeatCells(c *chartdata.Chart, l chartLayout, a colorscale.Anchors, scale float64, gap bool,
	texts []string, ink *[heatSteps]objc.ID,
) {
	lineH := p.textH("0")

	for r, s := range c.Series[:l.heatRows] {
		for g := range l.bands.Shown {
			k, ok := heatStep(a, s.Values[g])
			if !ok {
				continue // no value: the plot's background shows
			}

			x0, x1 := cellSpan(g, l.bands.Step, scale, gap)
			y0, y1 := cellSpan(r, l.rowH, scale, gap)
			appkit.FillRect(appkit.MakeRect(x0, y0, x1-x0, y1-y0), p.heatImg.colors[k])
			p.frame.Cells++

			if texts == nil || texts[r*l.bands.Shown+g] == "" {
				continue
			}

			cy := (y0 + y1) / 2
			appkit.DrawTextAligned(texts[r*l.bands.Shown+g], appkit.MakeRect(x0, cy-lineH/2, x1-x0, lineH), p.look.font, ink[k], appkit.AlignCenter)
			p.heatImg.valueCells++
		}
	}
}

// heatTexts are the shown cells' values as hover formats them, row-major,
// or nil when they do not all fit their cells (heatValueTexts). gap: the
// cells are drawn a point apart.
func (p *ChartPane) heatTexts(c *chartdata.Chart, l chartLayout, gap bool) []string {
	cellW, cellH := l.bands.Step, l.rowH
	if gap {
		cellW, cellH = cellW-1, cellH-1
	}

	return heatValueTexts(l.heatRows, l.bands.Shown, cellW, cellH, p.textH("0"),
		func(r, g int) string {
			if !finite(c.Series[r].Values[g]) {
				return ""
			}

			return c.FormatAt(r, float64(g))
		}, p.textW)
}

// LiveResizeEnded implements appkit.CanvasLiveResizeHandler: a heatmap
// stretched during the resize is drawn again at its new size.
func (p *ChartPane) LiveResizeEnded() { p.redraw() }

// heatTooLarge is the note of a heatmap whose image cannot fit
// appkit.MaxImagePixels.
var heatTooLarge = fmt.Sprintf("Heatmap not drawn: the plot needs more than %d Mi image pixels", appkit.MaxImagePixels>>20)

// heatNotes are the pane's own notes on heatmap c: rows left out for
// their height (after chartdata's note on the rows it cut), and an image
// too large to draw.
func (p *ChartPane) heatNotes(c *chartdata.Chart) []string {
	var out []string

	if l := p.layout; l.ok && l.chart == c && l.heatRows < len(c.Series) {
		out = append(out, heatRowsNote(l.heatRows, len(c.Series)))
	}

	if p.heatImg.failed && p.heatImg.key.chart == c {
		out = append(out, heatTooLarge)
	}

	return out
}

// HeatRenders counts the times the pane drew a heatmap's cells into
// its cached image (smoke checks).
func (p *ChartPane) HeatRenders() int { return p.heatImg.renders }

// HeatValues reports whether the heatmap's cached image shows the cells'
// values, and how many it drew (smoke checks and tests).
func (p *ChartPane) HeatValues() (shown bool, cells int) {
	return p.heatImg.values, p.heatImg.valueCells
}

// backingScale is the device pixels a point of v's window has (2 when v
// has no window yet).
func backingScale(v objc.ID) float64 {
	if w := objc.Msg(v, "window"); w != objc.Nil {
		return objc.Send[float64](w, "backingScaleFactor")
	}

	return 2
}

// drawHeatLegend draws the three stops' swatches and the anchors they
// stand for ("p10 = 12 · p50 = 48 · p90 = 310").
func (p *ChartPane) drawHeatLegend(l chartLayout) {
	if l.heatLegend == "" || p.heatImg.colors[0] == objc.Nil {
		return
	}

	x, y := l.plot.Origin.X, chartTop+(p.look.legendH()-chartSwatch)/2

	for _, k := range []int{0, (heatSteps - 1) / 2, heatSteps - 1} {
		sw := appkit.MakeRect(x, y, chartSwatch, chartSwatch)
		appkit.FillRect(sw, p.heatImg.colors[k])
		x += chartSwatch
	}

	appkit.StrokeRect(edgeRect(appkit.MakeRect(l.plot.Origin.X, y, 3*chartSwatch, chartSwatch)), 1, p.look.boxBorder)

	h := p.textH("0")
	appkit.DrawText(l.heatLegend, appkit.MakeRect(x+6, chartTop+(p.look.legendH()-h)/2, l.plot.Size.Width-3*chartSwatch-6, h), p.look.font, p.look.secondary)
	p.frame.Labels++
}

// heatHover fills h for the cell of group g under pt: its X, row and
// value, with the cell's colour as the swatch.
func (p *ChartPane) heatHover(c *chartdata.Chart, l chartLayout, g int, pt appkit.Point, h *ChartHover) {
	r := min(max(int((pt.Y-l.plot.Origin.Y)/l.rowH), 0), l.heatRows-1)
	h.Row, h.Step = r, -1

	if a, ok := p.heatAnchors(); ok {
		if k, ok := heatStep(a, c.Series[r].Values[g]); ok {
			h.Step = k
		}
	}

	h.Names, h.Rows, h.Series = append(h.Names, l.seriesTitle(r)), append(h.Rows, c.FormatAt(r, float64(g))), append(h.Series, -1)
}

// drawHeatHover outlines the hovered cell.
func (p *ChartPane) drawHeatHover(l chartLayout) {
	h := p.hover
	if h.Group < 0 || h.Row < 0 {
		return
	}

	cell := l.cellRect(h.Group, h.Row)
	d := heatOutline / 2
	appkit.StrokeRect(appkit.MakeRect(cell.Origin.X+d, cell.Origin.Y+d, max(cell.Size.Width-2*d, 0), max(cell.Size.Height-2*d, 0)), heatOutline, p.look.label)
	p.frame.Rects++
}
