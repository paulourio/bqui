//go:build darwin

package appkit

import (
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
