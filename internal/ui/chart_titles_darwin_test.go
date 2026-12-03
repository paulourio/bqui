//go:build darwin

package ui

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
)

// The chart's axis titles, legend and hover use the grid's column
// titles and follow a rename made in the grid; the chart's Rename
// Column menu renames the grid column too.
func TestChartAxisTitlesFollowRenames(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	chartPicked(t, s, chartdata.Picks{Kind: chartdata.Bar, X: "customer.tier", Y: []string{"total", "order_id"}})

	var (
		before, after chartLayout
		frame         ChartFrame
		h             ChartHover
		menu          []string
		header        string
	)

	onMain(t, func() {
		renderView(p.Canvas)
		before, frame = p.layout, p.Frame()

		s.Results.RenameColumn("total", "Total (USD)")
		renderView(p.Canvas)
		after = p.layout
		header = s.Results.Table.ColumnTitle(colKey(s.Results.ColumnIndex("total")))

		l := p.layout
		p.MouseMoved(appkit.Point{X: l.xPos(l.chart, 0), Y: l.plot.Origin.Y + l.plot.Size.Height/2})
		h = p.Hover()

		for _, it := range p.renameItems() {
			menu = append(menu, it.Title)
		}
	})

	if before.titles.X != "customer.tier" || before.titles.Y != "total, order_id" {
		t.Fatalf("titles before the rename %+v", before.titles)
	}

	// The Y title sits left of the Y labels, the X title below the X
	// labels, both inside the canvas.
	pl, yt, xt := before.plot, before.yTitle, before.xTitle
	if yt.Size.Width <= 0 || yt.Origin.X+yt.Size.Width+chartLabelGap > pl.Origin.X || yt.Origin.X < 0 {
		t.Errorf("Y title at %+v, plot at %+v", yt, pl)
	}

	if xt.Size.Height <= 0 || xt.Origin.Y < pl.Origin.Y+pl.Size.Height+p.textH("0") ||
		xt.Origin.Y+xt.Size.Height > before.bounds.Size.Height {
		t.Errorf("X title at %+v, plot at %+v in %+v", xt, pl, before.bounds)
	}

	if frame.Labels < 2 {
		t.Errorf("%d labels drawn", frame.Labels)
	}

	if header != "Total (USD)" || after.titles.Y != "Total (USD), order_id" {
		t.Fatalf("after the rename: grid title %q, chart titles %+v", header, after.titles)
	}

	if !slices.ContainsFunc(after.legend, func(e legendEntry) bool { return e.name == "Total (USD)" }) {
		t.Errorf("legend %+v", after.legend)
	}

	if !h.Active || !slices.Contains(h.Names, "Total (USD)") {
		t.Errorf("hover %+v", h)
	}

	if want := []string{"X: customer.tier…", "Y: Total (USD)…", "Y: order_id…"}; !slices.Equal(menu, want) {
		t.Fatalf("Rename Column items %q, want %q", menu, want)
	}

	// The chart's menu renames the grid column back.
	var asked, y, title string

	onMain(t, func() {
		p.prompt = answer("", true, &asked)
		p.renameItems()[1].Run()
		renderView(p.Canvas)
		y = p.layout.titles.Y
		title = s.Results.Table.ColumnTitle(colKey(s.Results.ColumnIndex("total")))
	})

	if asked != "Total (USD)" || y != "total, order_id" || title != "total" {
		t.Fatalf("renamed back from the chart: offered %q, Y title %q, grid title %q", asked, y, title)
	}
}

// A canvas too small for a plot of chartTitlePlot with a title leaves
// that title out; one with room keeps both (control). A heatmap's Y
// title is its breakdown, left of the row labels.
func TestChartAxisTitlesFit(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	c := chartPicked(t, s, chartdata.Picks{Kind: chartdata.Bar, X: "customer.tier", Y: []string{"total"}})

	var roomy, low, narrow chartLayout

	onMain(t, func() {
		roomy = p.layoutFor(c, appkit.MakeRect(0, 0, 600, 400))
		low = p.layoutFor(c, appkit.MakeRect(0, 0, 600, 150))
		narrow = p.layoutFor(c, appkit.MakeRect(0, 0, 170, 400))
	})

	if !roomy.ok || roomy.titles.X == "" || roomy.titles.Y == "" {
		t.Fatalf("roomy canvas: ok %v, titles %+v", roomy.ok, roomy.titles)
	}

	if !low.ok || low.titles.X != "" || low.xTitle != (appkit.Rect{}) || low.titles.Y == "" {
		t.Errorf("low canvas: ok %v, titles %+v, X title %+v", low.ok, low.titles, low.xTitle)
	}

	if !narrow.ok || narrow.titles.Y != "" || narrow.yTitle != (appkit.Rect{}) || narrow.titles.X == "" {
		t.Errorf("narrow canvas: ok %v, titles %+v, Y title %+v", narrow.ok, narrow.titles, narrow.yTitle)
	}

	heat := chartdata.Picks{Kind: chartdata.Heatmap, X: "customer.name", Y: []string{"total"}, Breakdown: "customer.tier"}

	onMain(t, func() { p.SetPicks(heat) })
	waitChart(t, "the heatmap", func() bool { c, _ := p.Built(); return c != nil && c.Kind == chartdata.Heatmap && p.Settled() })

	var hl chartLayout

	onMain(t, func() {
		renderView(p.Canvas)
		hl = p.layout
	})

	if hl.titles.Y != "customer.tier" || hl.yTitle.Size.Width <= 0 || hl.yTitle.Origin.X+hl.yTitle.Size.Width >= hl.plot.Origin.X {
		t.Fatalf("heatmap titles %+v, Y title %+v, plot %+v", hl.titles, hl.yTitle, hl.plot)
	}
}

// Copy Image is the canvas inside a margin.
func TestChartImageSize(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	chartPicked(t, s, chartdata.Picks{Kind: chartdata.Bar, X: "customer.tier", Y: []string{"total"}})

	onMain(t, func() {
		b, img := appkit.ViewBounds(p.Canvas).Size, p.ImageSize()
		if img.Width != b.Width+2*chartImagePad || img.Height != b.Height+2*chartImagePad {
			t.Errorf("image %+v for a canvas of %+v", img, b)
		}
	})
}
