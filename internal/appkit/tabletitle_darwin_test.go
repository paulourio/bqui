//go:build darwin

package appkit

import (
	"math"
	"testing"
)

// A zoomed table sets its column titles at its zoom ratio, measures them
// there for auto-fit, and grows its header row only once the titles no
// longer fit; back at the grid size everything returns exactly. A table
// at the grid size (the control) keeps AppKit's titles and header.
func TestTableTitlesFollowFontSize(t *testing.T) {
	src := &fitSrc{rows: 5, wide: map[string]int{"a": 1, "b": 1}}

	var (
		zoomed, plain *Table
		grid, h0      float64
	)

	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

	onMain(t, func() {
		grid = GridFontSize()

		var done1, done2 func()
		zoomed, done1 = newFitTable(t, src)
		plain, done2 = newFitTable(t, src)

		t.Cleanup(func() { onMain(t, func() { done1(); done2() }) })

		h0 = zoomed.HeaderHeight()
		if h0 <= 0 {
			t.Fatalf("header height = %v", h0)
		}

		if got := zoomed.TitleFont("a"); got != headerFontSize {
			t.Errorf("title at the grid size = %v, want AppKit's %v", got, headerFontSize)
		}

		// A small step keeps the header row's height.
		zoomed.SetFontSize(grid + 2)

		want := headerFontSize * (grid + 2) / grid
		if got := zoomed.TitleFont("a"); !near(got, want) || !near(zoomed.TitleFontSize(), want) {
			t.Errorf("title one step in = %v (TitleFontSize %v), want %v", got, zoomed.TitleFontSize(), want)
		}

		if got := zoomed.HeaderHeight(); got != h0 {
			t.Errorf("header two points in = %v, want its own %v", got, h0)
		}

		if got, base := zoomed.MeasureTitleWidth("Row"), plain.MeasureTitleWidth("Row"); got <= base {
			t.Errorf("zoomed title width %v, want more than the grid's %v", got, base)
		}

		// The largest zoom: the titles outgrow the header row, which grows.
		zoomed.SetFontSize(32)

		if got := zoomed.TitleFont("b"); !near(got, headerFontSize*32/grid) {
			t.Errorf("title at 32 pt cells = %v, want %v", got, headerFontSize*32/grid)
		}

		if got := zoomed.HeaderHeight(); got <= h0 {
			t.Errorf("header at 32 pt cells = %v, want taller than %v", got, h0)
		}

		if got := plain.HeaderHeight(); got != h0 || plain.TitleFont("a") != headerFontSize {
			t.Errorf("control: header %v title %v, want %v and %v", got, plain.TitleFont("a"), h0, headerFontSize)
		}
	})
	onMain(t, func() {
		// The refit measures the titles at the zoomed size: the Row column
		// is fixed, but "A" alone is wider than its cells' single digit.
		if w := zoomed.FitWidth("a"); w < math.Ceil(zoomed.MeasureTitleWidth("A")) {
			t.Errorf("zoomed fit of a = %v, narrower than its title %v", w, zoomed.MeasureTitleWidth("A"))
		}

		zoomed.SetFontSize(0)

		if got := zoomed.HeaderHeight(); got != h0 || zoomed.TitleFont("a") != headerFontSize {
			t.Errorf("back at the grid size: header %v title %v, want %v and %v", got, zoomed.TitleFont("a"), h0, headerFontSize)
		}

		if zoomed.MeasureTitleWidth("Row") != TextWidth("Row", FontHeader) {
			t.Error("title width at the grid size differs from TextWidth's")
		}
	})
}
