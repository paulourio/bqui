//go:build darwin

package ui

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/theme"
)

func TestChartLegendLayout(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	c := chartPicked(t, s, chartdata.Picks{Kind: chartdata.Bar, X: "customer.tier", Y: []string{"total"}})
	onMain(t, func() {
		defer func() { appkit.SetUIFontSize(theme.DefaultUIFontSize); p.restyle() }()
		// Resize the window that owns the constrained canvas and open its native
		// menu after AppKit has laid out each size.
		frame := objc.Send[appkit.Rect](s.Window, "frame")
		defer objc.Msg(s.Window, "setFrame:display:", frame, true)
		before := appkit.ViewBounds(p.Canvas).Size
		appkit.WindowResize(s.Window, 900, 700)
		layoutShell(s)
		if p.layout.bounds.Size == before {
			t.Errorf("canvas did not resize from %+v", before)
		}
		m := appkit.CanvasMenu(p.Canvas, p.layout.plot.Origin)
		sub := objc.Msg(objc.Msg(m, "itemWithTitle:", objc.String("Legend")), "submenu")
		it := objc.Msg(sub, "itemWithTitle:", objc.String("Automatic"))
		if it == objc.Nil || objc.Send[int64](it, "state") != 1 {
			t.Error("Automatic is not checked after resizing the window")
		}

		for _, size := range []float64{theme.DefaultUIFontSize, 18} {
			appkit.SetUIFontSize(size)
			p.restyle()
			p.resolved.Picks.Legend = chartdata.LegendAutomatic
			wide := p.layoutFor(c, appkit.MakeRect(0, 0, 1400, 350))
			tall := p.layoutFor(c, appkit.MakeRect(0, 0, 220, 700))
			if wide.position != chartdata.LegendRight || tall.position != chartdata.LegendBottom || wide.betterLegend(wide) {
				t.Errorf("automatic at font %v: wide %v (plot %+v), tall %v (plot %+v), tie %v", size, wide.position, wide.plot, tall.position, tall.plot, wide.betterLegend(wide))
			}
			for pos := chartdata.LegendTop; pos <= chartdata.LegendHidden; pos++ {
				p.resolved.Picks.Legend = pos
				l := p.layoutFor(c, appkit.MakeRect(0, 0, 700, 380))
				box, plot := l.legendBox, l.plot
				if !l.ok || l.plot.Size.Width < chartMinPlot || l.plot.Size.Height < chartMinPlot {
					t.Errorf("%v: plot %+v", pos, l.plot)
					continue
				}
				if pos == chartdata.LegendHidden {
					if len(l.legend) != 0 || l.body != l.bounds {
						t.Errorf("hidden: body %+v key %v", l.body, l.legend)
					}
					continue
				}
				if len(l.legend) != 1 || l.legend[0].name != "total" || !containsLegendRect(l.bounds, box) {
					t.Errorf("%v: key %v box %+v", pos, l.legend, box)
				}
				switch pos {
				case chartdata.LegendTop:
					if box.Origin.Y+box.Size.Height > plot.Origin.Y {
						t.Error("top key overlaps plot")
					}
				case chartdata.LegendBottom:
					if box.Origin.Y < l.xTitle.Origin.Y+l.xTitle.Size.Height {
						t.Error("bottom key overlaps X title")
					}
				case chartdata.LegendLeft:
					if box.Origin.X+box.Size.Width > l.yTitle.Origin.X {
						t.Error("left key overlaps Y title")
					}
				case chartdata.LegendRight:
					if box.Origin.X < plot.Origin.X+plot.Size.Width {
						t.Error("right key overlaps plot")
					}
				default:
					if !containsLegendRect(plot, box) {
						t.Errorf("%v outside plot: %+v in %+v", pos, box, plot)
					}
					right := box.Origin.X > plot.Origin.X
					bottom := box.Origin.Y > plot.Origin.Y
					if right != (pos == chartdata.LegendInsideTopRight || pos == chartdata.LegendInsideBottomRight) ||
						bottom != (pos == chartdata.LegendInsideBottomLeft || pos == chartdata.LegendInsideBottomRight) {
						t.Errorf("wrong corner for %v", pos)
					}
				}
			}
		}
	})
}

func containsLegendRect(outer, inner appkit.Rect) bool {
	return inside(outer, inner.Origin) && inside(outer, appkit.Point{X: inner.Origin.X + inner.Size.Width, Y: inner.Origin.Y + inner.Size.Height})
}

func TestChartLegendDuringBuildAndInDetachedWindow(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	onMain(t, func() { s.SelectTab(TabChart); s.RunSQL(chartMoreSQL) })
	waitChart(t, "automatic chart", func() bool { return p.shown != nil && p.Settled() })
	change := func(pane *ChartPane, pos chartdata.LegendPosition) {
		q := pane.chosenPicks()
		q.Legend = pos
		pane.setPicks(q)
	}
	onMain(t, func() {
		builds := p.Builds()
		change(p, chartdata.LegendLeft)
		q, _ := p.effective()
		if !p.chosenPicks().AutoColumns || q.AutoColumns || q.X == "" || !p.resolved.Auto || p.Builds() != builds {
			t.Errorf("moving automatic chart: %+v, effective %+v", p.chosenPicks(), q)
		}
	})
	w := openCopy(t, s, TabChart)
	if w == nil {
		t.Fatal("no results window")
	}
	defer onMain(t, w.Close)
	waitChart(t, "detached chart", func() bool { return w.Chart().shown != nil && w.Chart().Settled() })
	onMain(t, func() {
		cp := w.Chart()
		if !cp.resolved.Auto || cp.resolved.Picks.Legend != chartdata.LegendLeft {
			t.Errorf("detached chart inherited %+v", cp.resolved)
		}
		change(cp, chartdata.LegendHidden)
		if p.chosenPicks().Legend != chartdata.LegendLeft {
			t.Error("detached edit changed the main chart")
		}

		// Start a new build, then move the key before its result can run on the main thread.
		q, _ := p.effective()
		q.Kind = chartdata.Bar
		p.setPicks(q)
		builds := p.Builds()
		change(p, chartdata.LegendInsideBottomRight)
		if p.Builds() != builds {
			t.Error("moving the legend submitted another build")
		}
	})
	waitChart(t, "new bar chart", func() bool { return p.shown.Kind == chartdata.Bar && p.Settled() })
	onMain(t, func() {
		renderView(p.Canvas)
		_, _, names := p.AxisTitles()
		if p.layout.position != chartdata.LegendInsideBottomRight || !slices.Equal(names, []string{"total"}) {
			t.Errorf("after build: position %v names %q", p.layout.position, names)
		}
	})
}
