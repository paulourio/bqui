//go:build darwin

package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// menuAt is the item at path (titles from the top) of items, or nil.
func menuAt(items []appkit.MenuItem, path ...string) *appkit.MenuItem {
	for d, title := range path {
		i := slices.IndexFunc(items, func(it appkit.MenuItem) bool { return it.Title == title })
		if i < 0 {
			return nil
		}

		if d == len(path)-1 {
			return &items[i]
		}

		if items[i].Submenu == nil {
			return nil
		}

		items = items[i].Submenu.Items
	}

	return nil
}

// reachable reports whether picker b is in the toolbar's row or in "⋯".
func reachable(p *ChartPane, b objc.ID) bool {
	pickers, _, _ := p.Pickers()
	_, over := p.Overflow()

	return slices.Contains(append(pickers, over...), b)
}

// A heatmap shows its values in cells wide enough for them, in an image
// drawn once; Show Values off redraws the cells without a build. Its
// rows have their own order picker beside Sort, labelled "Columns".
func TestChartPaneHeatValuesAndRows(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	picks := chartdata.Picks{Kind: chartdata.Heatmap, X: "customer.name", Y: []string{"total"}, Breakdown: "customer.tier"}
	c := chartPicked(t, s, picks)

	var (
		shown                bool
		cells                int
		rowsShown, labelShow bool
		rowsTitle, sortTip   string
		show                 *appkit.MenuItem
	)

	onMain(t, func() {
		layoutShell(s)
		shown, cells = p.HeatValues()
		rowsShown, labelShow = reachable(p, p.tb.Rows), !objc.Send[bool](p.tb.sortLabel, "isHidden")
		rowsTitle, _ = pickerText(p.tb.Rows)
		_, sortTip = pickerText(p.tb.Sort)
		show = menuAt(p.Menu(appkit.Point{}), chartShowValues)
	})

	if !shown || cells != len(c.Groups)*len(c.Series) {
		t.Fatalf("values shown %v in %d cells of %d×%d", shown, cells, len(c.Groups), len(c.Series))
	}

	if !rowsShown || !labelShow || rowsTitle != "Total Descending" || sortTip != "Order of the heatmap's columns" {
		t.Fatalf("rows picker %v %q, Columns label %v, Sort tooltip %q", rowsShown, rowsTitle, labelShow, sortTip)
	}

	if show == nil || show.Checked == nil || !show.Checked() || show.Run == nil {
		t.Fatalf("Show Values item %+v", show)
	}

	// Show Values off: no build, the cells drawn once more, no values.
	var builds, renders int

	onMain(t, func() {
		builds, renders = p.Builds(), p.HeatRenders()
		show.Run()
	})

	time.Sleep(300 * time.Millisecond) // a build, were one started, would show

	onMain(t, func() {
		layoutShell(s)
		shown, _ = p.HeatValues()
		builds, renders = p.Builds()-builds, p.HeatRenders()-renders
		show = menuAt(p.Menu(appkit.Point{}), chartShowValues)
	})

	if shown || builds != 0 || renders != 1 || show.Checked() {
		t.Fatalf("values off: shown %v, %d builds, %d renders, checked %v", shown, builds, renders, show.Checked())
	}

	// Rows by name, descending: a build; the columns keep their order.
	var gen int

	onMain(t, func() {
		_, gen = p.Built()
		objc.Msg(p.tb.Rows, "selectItemAtIndex:", int64(3))
		p.tb.items[pickRows][3].Run()
	})
	waitChart(t, "rows by name", func() bool { _, g := p.Built(); return g > gen && p.Settled() })

	var sorted *chartdata.Chart

	onMain(t, func() { sorted, _ = p.Built(); rowsTitle, _ = pickerText(p.tb.Rows) })

	names := make([]string, 0, len(sorted.Series))
	for _, se := range sorted.Series {
		names = append(names, se.Name)
	}

	if !slices.IsSortedFunc(names, func(a, b string) int { return strings.Compare(b, a) }) || len(names) != 3 ||
		!slices.Equal(groupLabels(sorted), groupLabels(c)) || rowsTitle != "Name Descending" {
		t.Fatalf("rows %q, columns %q (were %q), picker %q", names, groupLabels(sorted), groupLabels(c), rowsTitle)
	}

	// A line has no row order, Columns label or Show Values.
	picks.Kind = chartdata.Line

	onMain(t, func() { _, gen = p.Built(); p.SetPicks(picks) })
	waitChart(t, "the line", func() bool { _, g := p.Built(); return g > gen && p.Settled() })

	onMain(t, func() {
		layoutShell(s)
		rowsShown, labelShow = reachable(p, p.tb.Rows), !objc.Send[bool](p.tb.sortLabel, "isHidden")
		show = menuAt(p.Menu(appkit.Point{}), chartShowValues)
	})

	if rowsShown || labelShow || show != nil {
		t.Fatalf("line: rows picker %v, Columns label %v, Show Values %+v", rowsShown, labelShow, show)
	}
}

func groupLabels(c *chartdata.Chart) []string {
	out := make([]string, 0, len(c.Groups))
	for _, g := range c.Groups {
		out = append(out, g.Label)
	}

	return out
}

// Number Format: Automatic follows the grid's format of the Y column and
// rebuilds when it changes; a pick overrides it for every value.
func TestChartPaneNumberFormat(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart
	chartPicked(t, s, chartdata.Picks{Kind: chartdata.Bar, X: "customer.name", Y: []string{"total"}})

	var (
		items []appkit.MenuItem
		gen   int
	)

	onMain(t, func() { items = p.Menu(appkit.Point{}) })

	auto, pct := menuAt(items, "Number Format", "Automatic"), menuAt(items, "Number Format", "Percentage")
	if auto == nil || !auto.Checked() || pct == nil || pct.Checked() || pct.Run == nil ||
		menuAt(items, "Number Format", "Yes/No") != nil || menuAt(items, "Number Format", "Seconds") != nil {
		t.Fatalf("Number Format items %+v", menuAt(items, "Number Format").Submenu.Items)
	}

	// Automatic has no precision of its own: Precision is disabled.
	if it := menuAt(items, "Number Format", chartPrecision); it == nil || it.Submenu != nil || it.Run != nil {
		t.Fatalf("Precision under Automatic: %+v", it)
	}

	// The grid's Currency on total: the chart follows it.
	onMain(t, func() {
		_, gen = p.Built()
		i := slices.IndexFunc(s.Results.cols, func(c results.Column) bool { return c.Name == "total" })
		s.Results.setStyle(i, colstyle.Style{Format: colstyle.Format{Kind: colstyle.FormatCurrency}})
	})
	waitChart(t, "the grid's format", func() bool { _, g := p.Built(); return g > gen && p.Settled() })

	var value string

	onMain(t, func() { c, _ := p.Built(); value = c.FormatAt(0, 0) })

	// The symbol is [ui.usage] currency_symbol, "$" by default.
	if !strings.HasPrefix(value, "$") {
		t.Fatalf("Automatic with the grid's Currency: %q", value)
	}

	// Percentage overrides it, axis included.
	onMain(t, func() { _, gen = p.Built(); pct.Run() })
	waitChart(t, "Percentage", func() bool { _, g := p.Built(); return g > gen && p.Settled() })

	var axis string

	onMain(t, func() {
		c, _ := p.Built()
		value = c.FormatAt(0, 0)
		axis, _ = c.AxisFormat().Format(numfmt.Float(0.5))
		items = p.Menu(appkit.Point{})
	})

	if !strings.HasSuffix(value, "%") || axis != "50%" || !menuAt(items, "Number Format", "Percentage").Checked() {
		t.Fatalf("Percentage: value %q, axis %q", value, axis)
	}

	// Precision ▸ 0 rounds the picked format, axis included.
	zero := menuAt(items, "Number Format", chartPrecision, "0")
	if zero == nil || zero.Run == nil || !menuAt(items, "Number Format", chartPrecision, "Auto").Checked() {
		t.Fatalf("Precision items under Percentage: %+v", menuAt(items, "Number Format", chartPrecision))
	}

	onMain(t, func() { _, gen = p.Built(); zero.Run() })
	waitChart(t, "Precision 0", func() bool { _, g := p.Built(); return g > gen && p.Settled() })

	onMain(t, func() {
		c, _ := p.Built()
		axis, _ = c.AxisFormat().Format(numfmt.Float(0.125))
		items = p.Menu(appkit.Point{})
	})

	if axis != "13%" || !menuAt(items, "Number Format", chartPrecision, "0").Checked() {
		t.Fatalf("Percentage with Precision 0: axis %q", axis)
	}

	// A grid change now rebuilds nothing.
	var builds int

	onMain(t, func() {
		builds = p.Builds()
		i := slices.IndexFunc(s.Results.cols, func(c results.Column) bool { return c.Name == "total" })
		s.Results.setStyle(i, colstyle.Style{})
	})

	time.Sleep(300 * time.Millisecond)

	onMain(t, func() { builds = p.Builds() - builds })

	if builds != 0 {
		t.Fatalf("a grid change under a picked format built %d times", builds)
	}

	// Automatic clears the precision: none stays hidden.
	var picks chartdata.Picks

	onMain(t, func() {
		menuAt(p.Menu(appkit.Point{}), "Number Format", "Automatic").Run()
		picks, _ = p.effective()
	})

	if picks.Format != "" || !picks.Precision.IsAuto() {
		t.Fatalf("Automatic kept format %q precision %v", picks.Format, picks.Precision)
	}
}
