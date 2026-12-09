//go:build darwin

package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/theme"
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

func TestChartOptionalTitleAndLegendTitle(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart

	// 1. Optional chart title on an automatic chart keeps AutoColumns, does not
	// trigger a rebuild, and lays out cleanly above plot and every legend position.
	onMain(t, func() { s.SelectTab(TabChart); s.RunSQL(chartMoreSQL) })
	waitChart(t, "automatic chart", func() bool { return p.shown != nil && p.Settled() })

	onMain(t, func() {
		defer func() { appkit.SetUIFontSize(theme.DefaultUIFontSize); p.restyle() }()

		renderView(p.Canvas)
		if p.ChartTitle() != "" || p.LegendTitle() != "" {
			t.Fatalf("defaults: chart title %q, legend title %q", p.ChartTitle(), p.LegendTitle())
		}

		// No default legend field on single-Y chart without breakdown: Show Title
		// is disabled while Rename Title… is enabled.
		m := appkit.CanvasMenu(p.Canvas, p.layout.plot.Origin)
		sub := objc.Msg(objc.Msg(m, "itemWithTitle:", objc.String("Legend")), "submenu")
		objc.Msg(sub, "update")
		showIt := objc.Msg(sub, "itemWithTitle:", objc.String(chartLegendShowTitle))
		renIt := objc.Msg(sub, "itemWithTitle:", objc.String(chartLegendRename))
		if showIt == objc.Nil || objc.Send[bool](showIt, "isEnabled") {
			t.Error("Show Title should be disabled without a legend field or custom title")
		}
		if renIt == objc.Nil || !objc.Send[bool](renIt, "isEnabled") {
			t.Error("Rename Title… should be enabled on a visible legend")
		}

		// Set chart title via prompt: keeps AutoColumns and builds nothing.
		builds := p.Builds()
		var asked string
		p.prompt = answer("Orders Over Time", true, &asked)
		p.promptChartTitle()
		renderView(p.Canvas)

		if asked != "" || p.ChartTitle() != "Orders Over Time" || !p.chosenPicks().AutoColumns || p.Builds() != builds {
			t.Fatalf("after setting chart title: asked %q, title %q, picks %+v, builds %d->%d",
				asked, p.ChartTitle(), p.chosenPicks(), builds, p.Builds())
		}

		// Over-long title is refused and leaves previous title intact.
		p.prompt = answer(strings.Repeat("x", chartdata.MaxTitleBytes+1), true, &asked)
		p.promptChartTitle()
		if p.ChartTitle() != "Orders Over Time" || !strings.Contains(strings.Join(p.Notes(), " "), "256 bytes") {
			t.Fatalf("over-long title: title %q, notes %v", p.ChartTitle(), p.Notes())
		}

		// Geometry across every legend position and UI font size: chart title sits
		// inside canvas bounds, above plot and above legend box (including Top).
		c := p.shown
		for _, size := range []float64{theme.DefaultUIFontSize, 18} {
			appkit.SetUIFontSize(size)
			p.restyle()
			for pos := chartdata.LegendTop; pos <= chartdata.LegendHidden; pos++ {
				p.resolved.Picks.Legend = pos
				l := p.layoutFor(c, appkit.MakeRect(0, 0, 700, 380))
				if !l.ok || l.chartTitleText != "Orders Over Time" || !containsLegendRect(l.bounds, l.chartTitle) {
					t.Errorf("size %v pos %v: bad chart title %+v in %+v", size, pos, l.chartTitle, l.bounds)
					continue
				}
				titleBottom := l.chartTitle.Origin.Y + l.chartTitle.Size.Height
				if titleBottom > l.plot.Origin.Y {
					t.Errorf("size %v pos %v: chart title overlaps plot (%v > %v)", size, pos, titleBottom, l.plot.Origin.Y)
				}
				if pos != chartdata.LegendHidden && titleBottom > l.legendBox.Origin.Y {
					t.Errorf("size %v pos %v: chart title overlaps legend (%v > %v)", size, pos, titleBottom, l.legendBox.Origin.Y)
				}
			}
		}

		// Very short canvas omits chart title cleanly.
		p.resolved.Picks.Legend = chartdata.LegendHidden
		short := p.layoutFor(c, appkit.MakeRect(0, 0, 500, 90))
		if !short.ok || short.chartTitleText != "" {
			t.Errorf("short canvas should omit chart title: ok=%v title=%q", short.ok, short.chartTitleText)
		}

		// Clearing chart title on automatic chart resets picks to nil.
		p.prompt = answer("   ", true, &asked)
		p.promptChartTitle()
		renderView(p.Canvas)
		if p.ChartTitle() != "" || p.Picks() != nil {
			t.Fatalf("after clearing title: title %q, picks %+v", p.ChartTitle(), p.Picks())
		}
	})

	// 2. Breakdown chart: legend title defaults to the breakdown column title,
	// follows grid renames, supports chart-only rename + hide + reset, and
	// lays out vertically (Right) and inline horizontally (Top/Bottom).
	c := chartPicked(t, s, chartdata.Picks{Kind: chartdata.Bar, X: "created_at", Y: []string{"total"}, Breakdown: "customer.tier"})

	onMain(t, func() {
		renderView(p.Canvas)
		if p.LegendTitle() != "customer.tier" {
			t.Fatalf("default breakdown legend title = %q, want customer.tier", p.LegendTitle())
		}

		s.Results.RenameColumn("customer.tier", "Tier")
		renderView(p.Canvas)
		if p.LegendTitle() != "Tier" {
			t.Fatalf("legend title after grid rename = %q, want Tier", p.LegendTitle())
		}

		// Vertical (Right) puts title on row 0 above entries; horizontal (Bottom) puts it inline on row 0.
		p.resolved.Picks.Legend = chartdata.LegendRight
		right := p.layoutFor(c, appkit.MakeRect(0, 0, 700, 380))
		if right.legendTitle != "Tier" || len(right.legend) == 0 || right.legend[0].at.Y <= right.legendTitleAt.Y {
			t.Errorf("Right legend title layout: title=%q at=%+v first=%+v", right.legendTitle, right.legendTitleAt, right.legend)
		}

		p.resolved.Picks.Legend = chartdata.LegendBottom
		bottom := p.layoutFor(c, appkit.MakeRect(0, 0, 700, 380))
		if bottom.legendTitle != "Tier" || len(bottom.legend) == 0 ||
			bottom.legend[0].at.Y != bottom.legendTitleAt.Y || bottom.legend[0].at.X < bottom.legendTitleAt.X+bottom.legendTitleAt.W {
			t.Errorf("Bottom inline legend title layout: title=%q at=%+v first=%+v", bottom.legendTitle, bottom.legendTitleAt, bottom.legend)
		}

		// Rename legend title via prompt: chart-only (grid column stays "Tier"), no rebuild.
		builds := p.Builds()
		var asked string
		p.prompt = answer("Segment", true, &asked)
		p.promptLegendTitle()
		renderView(p.Canvas)

		gridTitle := s.Results.Table.ColumnTitle(colKey(s.Results.ColumnIndex("customer.tier")))
		if asked != "Tier" || p.LegendTitle() != "Segment" || gridTitle != "Tier" || p.Builds() != builds {
			t.Fatalf("after chart-only legend rename: asked %q, legend %q, grid %q, builds %d->%d",
				asked, p.LegendTitle(), gridTitle, builds, p.Builds())
		}

		// Set chart title too before testing detached window inheritance.
		p.prompt = answer("Revenue by Segment", true, &asked)
		p.promptChartTitle()
		renderView(p.Canvas)
	})

	// Detached window inherits both chart title and custom legend title independently.
	w := openCopy(t, s, TabChart)
	if w == nil {
		t.Fatal("no results window")
	}
	defer onMain(t, w.Close)
	waitChart(t, "detached chart", func() bool { return w.Chart().shown != nil && w.Chart().Settled() })

	onMain(t, func() {
		cp := w.Chart()
		renderView(cp.Canvas)
		if cp.ChartTitle() != "Revenue by Segment" || cp.LegendTitle() != "Segment" {
			t.Fatalf("detached inherited titles: chart %q, legend %q", cp.ChartTitle(), cp.LegendTitle())
		}

		var asked string
		cp.prompt = answer("Detached Title", true, &asked)
		cp.promptChartTitle()
		renderView(cp.Canvas)
		if p.ChartTitle() != "Revenue by Segment" {
			t.Error("detached chart title edit mutated main chart")
		}

		// Hide legend title via Show Title toggle, then show again and clear back to field default.
		q := p.chosenPicks()
		q.HideLegendTitle = true
		p.setPicks(q)
		renderView(p.Canvas)
		if p.LegendTitle() != "" {
			t.Fatalf("hidden legend title still drew %q", p.LegendTitle())
		}

		q = p.chosenPicks()
		q.HideLegendTitle = false
		p.setPicks(q)
		renderView(p.Canvas)
		if p.LegendTitle() != "Segment" {
			t.Fatalf("unhidden legend title = %q, want Segment", p.LegendTitle())
		}

		p.prompt = answer("", true, &asked)
		p.promptLegendTitle()
		renderView(p.Canvas)
		if p.LegendTitle() != "Tier" || p.chosenPicks().LegendTitle != "" {
			t.Fatalf("cleared legend title = %q, picks %+v", p.LegendTitle(), p.chosenPicks())
		}

		// After clearing, it follows future grid column renames again.
		s.Results.RenameColumn("customer.tier", "Customer Tier")
		renderView(p.Canvas)
		if p.LegendTitle() != "Customer Tier" {
			t.Fatalf("legend title after second grid rename = %q, want Customer Tier", p.LegendTitle())
		}
	})

	// 3. Heatmap with one Y column: legend title defaults to the Y column's title
	// while HeatLegend still returns the colour stops.
	chartPicked(t, s, chartdata.Picks{Kind: chartdata.Heatmap, X: "customer.name", Y: []string{"total"}, Breakdown: "customer.tier"})
	onMain(t, func() {
		s.Results.RenameColumn("total", "Revenue")
		renderView(p.Canvas)
		if p.LegendTitle() != "Revenue" || p.HeatLegend() == "" {
			t.Fatalf("heatmap legend title %q, heat legend %q", p.LegendTitle(), p.HeatLegend())
		}
	})
}
