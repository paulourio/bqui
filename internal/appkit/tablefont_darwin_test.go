//go:build darwin

package appkit

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// A table with its own font size draws, measures and fits with it, and
// scales hand-sized columns; a table without one (the control) follows the
// grid font size.
func TestTableOwnFontSize(t *testing.T) {
	src := &fitSrc{rows: 20, wide: map[string]int{"a": 3, "b": 3}}

	var (
		zoomed, plain *Table
		orig, fitB    float64
	)

	onMain(t, func() {
		orig = GridFontSize()

		var done1, done2 func()
		zoomed, done1 = newFitTable(t, src)
		plain, done2 = newFitTable(t, src)

		t.Cleanup(func() { onMain(t, func() { SetGridFontSize(orig); done1(); done2() }) })

		fitB = zoomed.ColumnWidth("b")

		zoomed.noteColumnResized(zoomed.colByID["a"], objc.Send[int64](zoomed.View, "columnWithIdentifier:", objc.String("a")))
		zoomed.SetColumnWidth("a", 80)
		zoomed.SetFontSize(2 * orig)

		if got := zoomed.FontSize(); got != 2*orig {
			t.Errorf("zoomed FontSize = %v, want %v", got, 2*orig)
		}

		if got := plain.FontSize(); got != orig {
			t.Errorf("plain FontSize = %v, want the grid size %v", got, orig)
		}

		if w := zoomed.ColumnWidth("a"); w != 160 || !zoomed.UserSized("a") {
			t.Errorf("hand-sized a = %v (user sized %v) at twice the font, want 160", w, zoomed.UserSized("a"))
		}

		wide := strings.Repeat("W", 20)
		if got, want := zoomed.MeasureTextWidth(wide, false), measureAt("", 2*orig, wide, false); got != want || got <= MeasureGridTextWidth(wide, false) {
			t.Errorf("zoomed width = %v, want %v (more than the grid's %v)", got, want, MeasureGridTextWidth(wide, false))
		}

		cell := zoomed.gridCell(zoomed.View, CellText{Text: "x"}, 0)
		if f := objc.Msg(objc.Msg(cell, "textField"), "font"); f != fontsAt("", 2*orig).regular {
			t.Error("zoomed table's cell does not use its own font")
		}

		cell = plain.gridCell(plain.View, CellText{Text: "x"}, 0)
		if f := objc.Msg(objc.Msg(cell, "textField"), "font"); f != fontsAt("", orig).regular {
			t.Error("plain table's cell does not use the grid font")
		}

		// The grid size moves plain tables only.
		SetGridFontSize(orig + 3)

		if zoomed.FontSize() != 2*orig || plain.FontSize() != orig+3 {
			t.Errorf("after SetGridFontSize: zoomed %v, plain %v; want %v, %v", zoomed.FontSize(), plain.FontSize(), 2*orig, orig+3)
		}
	})
	onMain(t, func() {
		if w := zoomed.ColumnWidth("b"); w <= fitB || w != zoomed.FitWidth("b") {
			t.Errorf("zoomed b = %v, want its refit %v (wider than %v)", w, zoomed.FitWidth("b"), fitB)
		}

		zoomed.SetFontSize(0)

		if zoomed.FontSize() != GridFontSize() {
			t.Errorf("SetFontSize(0) = %v, want the grid size %v", zoomed.FontSize(), GridFontSize())
		}
	})
}

// The font set cache stays bounded and rebuilds what it dropped.
func TestFontSetsBounded(t *testing.T) {
	onMain(t, func() {
		for i := range 3 * maxFontSets {
			fontsAt("", 8+float64(i)/4)

			if len(fontSets) > maxFontSets {
				t.Fatalf("%d font sets cached, bound %d", len(fontSets), maxFontSets)
			}
		}

		if fs := fontsAt("", GridFontSize()); fs.regular == objc.Nil || fs.measureMono == objc.Nil {
			t.Error("font set rebuilt after eviction is empty")
		}
	})
}
