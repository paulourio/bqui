//go:build darwin

package appkit

import (
	"math"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// cellAlignment reads the alignment of the text field showing (row, col).
func cellAlignment(tbl *Table, row int, col string) int64 {
	i := objc.Send[int64](tbl.View, "columnWithIdentifier:", objc.String(col))
	cell := objc.Msg(tbl.View, "viewAtColumn:row:makeIfNecessary:", i, int64(row), true)

	return objc.Send[int64](objc.Msg(cell, "textField"), "alignment")
}

// TestTableCellAndTitleAlign aligns a column's cells and title each way
// and back to automatic. Cells are reused between reloads: the cell state
// cache must still apply every change.
func TestTableCellAndTitleAlign(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		align := AlignAuto
		src := &alignSrc{align: &align}

		tbl := NewTable(src, TableOptions{})
		win := NewWindow("align-test", MakeRect(0, 0, 500, 300))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{{ID: "n", Title: "N", Width: 200}, {ID: "s", Title: "S", Width: 200, Align: AlignCenter}})
		tbl.Reload()
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		if got := tbl.ColumnAlign("s"); got != TextAlignmentCenter {
			t.Errorf("TableColumn.Align: title alignment %d, want center %d", got, TextAlignmentCenter)
		}

		cases := []struct {
			a           CellAlign
			cell, title int64
		}{
			{AlignAuto, TextAlignmentRight, textAlignmentNatural}, // the number keeps Right
			{AlignLeft, TextAlignmentLeft, TextAlignmentLeft},
			{AlignCenter, TextAlignmentCenter, TextAlignmentCenter},
			{AlignRight, TextAlignmentRight, TextAlignmentRight},
			{AlignCenter, TextAlignmentCenter, TextAlignmentCenter},
			{AlignAuto, TextAlignmentRight, textAlignmentNatural},
		}

		for _, c := range cases {
			align = c.a
			tbl.SetColumnAlign("n", c.a)
			tbl.Reload()
			objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

			for row := range 3 {
				if got := cellAlignment(tbl, row, "n"); got != c.cell {
					t.Errorf("align %d row %d: cell %d, want %d", c.a, row, got, c.cell)
				}
			}

			if got := tbl.ColumnAlign("n"); got != c.title {
				t.Errorf("align %d: title %d, want %d", c.a, got, c.title)
			}
		}

		// Control: the other column's cells keep the left default.
		if got := cellAlignment(tbl, 0, "s"); got != TextAlignmentLeft {
			t.Errorf("unstyled column: cell %d, want left", got)
		}

		if got := tbl.ColumnAlign("missing"); got != -1 {
			t.Errorf("unknown column: %d", got)
		}
	})
}

// alignSrc serves right-aligned numbers in "n", aligned by *align, and
// plain text in "s".
type alignSrc struct{ align *CellAlign }

func (*alignSrc) NumberOfRows() int { return 3 }

func (s *alignSrc) CellText(_ int, column string) CellText {
	if column == "n" {
		return CellText{Text: "12", Right: true, Align: *s.align}
	}

	return CellText{Text: "text"}
}

func (*alignSrc) RowSeparator(int) bool { return true }

// cellTrailingInset returns the distance between column "n"'s cell right
// edge and its text field's alignment rect right edge.
func cellTrailingInset(tbl *Table, row int) float64 {
	i := objc.Send[int64](tbl.View, "columnWithIdentifier:", objc.String("n"))
	cell := objc.Msg(tbl.View, "viewAtColumn:row:makeIfNecessary:", i, int64(row), true)
	tf := objc.Msg(cell, "textField")
	cellW := objc.Send[Rect](cell, "frame").Size.Width
	alignRect := objc.Send[Rect](tf, "alignmentRectForFrame:", objc.Send[Rect](tf, "frame"))

	return cellW - (alignRect.Origin.X + alignRect.Size.Width)
}

// TestTableDecimalTrailingPad verifies DecimalMetrics, TrailingPad frame
// placement, cell reuse back to zero pad, and auto-fit widening for
// decimal-aligned cells.
func TestTableDecimalTrailingPad(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		pads := []float64{0, 0, 0}
		src := &padSrc{
			texts: []string{"0.125", "12345.6", "42"},
			pads:  &pads,
		}

		tbl := NewTable(src, TableOptions{AutoFit: true})
		win := NewWindow("decimal-pad-test", MakeRect(0, 0, 500, 300))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{{ID: "n", Title: "N", Width: 200, Align: AlignRight}})

		digitW, dotW, ok := tbl.DecimalMetrics(".")
		if !ok || digitW <= 0 || dotW <= 0 {
			t.Fatalf("DecimalMetrics(\".\") = (%v, %v, %v), want positive widths", digitW, dotW, ok)
		}

		if _, _, ok := tbl.DecimalMetrics(""); ok {
			t.Error("DecimalMetrics(\"\") = true, want false")
		}

		// Without padding, every row has cellInset trailing margin.
		tbl.Reload()
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		beforeFit := tbl.FitWidth("n")

		// Apply decimal padding for maxFrac = 3:
		//   row 0 ("0.125"):   pad = 0
		//   row 1 ("12345.6"): pad = 2*digitW
		//   row 2 ("42"):      pad = 3*digitW + dotW
		pads = []float64{0, 2 * digitW, 3*digitW + dotW}
		tbl.Reload()
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		for row, wantPad := range pads {
			got := cellTrailingInset(tbl, row)
			want := cellInset + wantPad
			if math.Abs(got-want) > 0.5 {
				t.Errorf("row %d trailing inset = %.3f, want %.3f (pad %.3f)", row, got, want, wantPad)
			}
		}

		// Verify the rendered decimal-point X coordinate matches across rows 0, 1, 2.
		colIdx := objc.Send[int64](tbl.View, "columnWithIdentifier:", objc.String("n"))
		cellW := objc.Send[Rect](objc.Msg(tbl.View, "viewAtColumn:row:makeIfNecessary:", colIdx, int64(0), true), "frame").Size.Width
		dotX0 := cellW - cellTrailingInset(tbl, 0) - TextWidth("125", FontRegular)
		dotX1 := cellW - cellTrailingInset(tbl, 1) - TextWidth("6", FontRegular)
		intEnd2 := cellW - cellTrailingInset(tbl, 2) + dotW // integer end + dotW == dot end

		if math.Abs(dotX0-dotX1) > 0.5 {
			t.Errorf("decimal dot X mismatch: row 0 %.3f vs row 1 %.3f", dotX0, dotX1)
		}

		if math.Abs(dotX0-intEnd2) > 0.5 {
			t.Errorf("integer alignment mismatch: row 0 dot end %.3f vs row 2 %.3f", dotX0, intEnd2)
		}

		// Auto-fit widens the column to fit "12345.6" + 2*digitW.
		if afterFit := tbl.FitWidth("n"); afterFit <= beforeFit {
			t.Errorf("FitWidth did not widen for TrailingPad: before %.2f, after %.2f", beforeFit, afterFit)
		}

		// Reset padding to zero: reused cells must drop the trailing pad.
		pads = []float64{0, 0, 0}
		tbl.Reload()
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		for row := range 3 {
			if got := cellTrailingInset(tbl, row); math.Abs(got-cellInset) > 0.5 {
				t.Errorf("after reset row %d trailing inset = %.3f, want %.3f", row, got, cellInset)
			}
		}
	})
}

type padSrc struct {
	texts []string
	pads  *[]float64
}

func (s *padSrc) NumberOfRows() int { return len(s.texts) }

func (s *padSrc) CellText(row int, _ string) CellText {
	return CellText{Text: s.texts[row], Right: true, Align: AlignRight, TrailingPad: (*s.pads)[row]}
}

func (*padSrc) RowSeparator(int) bool { return true }
