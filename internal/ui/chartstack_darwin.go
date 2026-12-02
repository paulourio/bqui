//go:build darwin

package ui

import (
	"math"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
)

// chartTotal is the last row of a stacked bar's hover box.
const chartTotal = "Total"

// drawStacked fills each group's segments, positives stacked up from
// zero and negatives down from it, with a 1 px edge on fills low in
// contrast. O(groups shown · series).
func (p *ChartPane) drawStacked(c *chartdata.Chart, l chartLayout) {
	for g := range l.bands.Shown {
		x0, x1 := l.bands.Bar(g, 0)
		p.segs, _ = c.Stack(g, p.segs)

		for _, sg := range p.segs {
			lo, hi := l.yPos(sg.Lo), l.yPos(sg.Hi)
			r := appkit.MakeRect(l.plot.Origin.X+x0, math.Min(lo, hi), x1-x0, math.Abs(lo-hi))

			if !(r.Size.Height > 0) {
				continue
			}

			k := sg.Series % len(p.look.fill)
			appkit.FillRect(r, p.look.fill[k])

			if p.look.series[k].HasEdge {
				appkit.StrokeRect(edgeRect(r), 1, p.look.edge[k])
			}

			p.frame.Rects++
		}
	}
}

// stackHover fills h for group g of a stacked chart: a row per segment
// from the top of the bar to its bottom, then the group's Total, each
// with its share on the Percent scale; the segment under pt (on the bar)
// is bold. O(series).
func (p *ChartPane) stackHover(c *chartdata.Chart, l chartLayout, g int, pt appkit.Point, h *ChartHover) {
	segs, total := c.Stack(g, p.segs)
	p.segs = segs

	hit := -1
	if x0, x1 := l.bands.Bar(g, 0); pt.X-l.plot.Origin.X >= x0 && pt.X-l.plot.Origin.X <= x1 {
		hit = stackHit(segs, l.y.Scale.Value(pt.Y-l.plot.Origin.Y))
	}

	p.order = stackTopDown(segs, p.order)

	for _, i := range p.order {
		s := segs[i].Series
		if i == hit {
			h.Bold = len(h.Rows)
		}

		h.Names, h.Rows, h.Series = append(h.Names, c.Series[s].Name), append(h.Rows, c.FormatAt(s, float64(g))), append(h.Series, s)
		if c.Scale == chartdata.Percent {
			h.Shares = append(h.Shares, c.FormatShare(c.Share(s, g)))
		}
	}

	addTotal(c, h, g, total)
}
