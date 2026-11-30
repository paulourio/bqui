//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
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

	if last := len(h.Rows) - 1; h.Names[last] != chartTotal || h.Rows[last] != chartValue(c, total) || h.Series[last] != -1 {
		t.Fatalf("last row %q = %q, want Total = %q", h.Names[last], h.Rows[last], chartValue(c, total))
	}

	for i, k := range stackTopDown(segs, nil) {
		if se := segs[k].Series; h.Series[i] != se || h.Rows[i] != c.FormatAt(se, 0) {
			t.Fatalf("row %d: series %d %q, want %d %q", i, h.Series[i], h.Rows[i], se, c.FormatAt(se, 0))
		}
	}
}

// A box cut to the plot's height keeps its Total and moves the bold row.
func TestCapRowsKeepsTail(t *testing.T) {
	h := ChartHover{Names: make([]string, 13), Rows: make([]string, 13), Series: make([]int, 13), Tail: 1, Bold: 12}
	h.Names[12] = chartTotal

	got := capRows(h, 120) // 6 rows: 4 kept, "+8 more", Total
	if len(got.Rows) != 6 || got.Names[4] != "+8 more" || got.Names[5] != chartTotal || got.Bold != 5 || !got.moreRow(4) {
		t.Fatalf("rows %q, bold %d", got.Names, got.Bold)
	}

	h.Bold = 6 // cut off
	if got := capRows(h, 120); got.Bold != -1 {
		t.Fatalf("bold %d for a row cut off", got.Bold)
	}
}
