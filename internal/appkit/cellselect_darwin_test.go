//go:build darwin

package appkit

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestCellSelectionClicksKeysAndRows drives a cell-selecting table with
// synthesized clicks and arrow keys: a click selects one cell, Shift-click
// a rectangle, arrows move or extend it (skipping the row header), and the
// row header, ⌘A and code select whole rows. Only selected cells hide
// their fills.
func TestCellSelectionClicksKeysAndRows(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		fill := RGB(0.9, 0.2, 0.2, 1)
		src := &stubTableSrc{rows: 4, cols: map[string][]CellText{
			"#": {{Text: "1"}, {Text: "2"}, {Text: "3"}, {Text: "4"}},
			"a": {{Text: "a0", Fill: fill}, {Text: "a1", Fill: fill}, {Text: "a2"}, {Text: "a3"}},
			"b": {{Text: "b0", Fill: fill}, {Text: "b1"}, {Text: "b2"}, {Text: "b3"}},
			"c": {{Text: "c0"}, {Text: "c1"}, {Text: "c2"}, {Text: "c3"}},
		}}
		tbl := NewTable(src, TableOptions{CellSelection: true, RowHeader: "#"})
		win := NewWindow("cell-selection", MakeRect(0, 0, 500, 300))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{{ID: "#", Width: 40}, {ID: "a", Width: 80}, {ID: "b", Width: 80}, {ID: "c", Width: 80}})
		tbl.Reload()
		objc.Msg(tbl.View, "layoutSubtreeIfNeeded")

		click := func(row int, col string, flags uint64) {
			ci := objc.Send[int64](tbl.View, "columnWithIdentifier:", objc.String(col))
			r := objc.Send[Rect](tbl.View, "frameOfCellAtColumn:row:", ci, int64(row))
			clickMiddle(tbl.View, r, 1, flags)
		}
		key := func(code uint16, chars string, flags uint64) {
			objc.Msg(tbl.View, "keyDown:", NewKeyEvent(EventKeyDown, flags, objc.Send[int64](win, "windowNumber"), chars, code))
		}
		expect := func(step string, rows []int, cols []string) {
			t.Helper()

			if got := tbl.SelectedRows(); !slices.Equal(got, rows) {
				t.Errorf("%s: rows %v, want %v", step, got, rows)
			}

			if got := tbl.SelectedColumns(); !slices.Equal(got, cols) {
				t.Errorf("%s: columns %v, want %v", step, got, cols)
			}
		}

		click(1, "b", 0)
		expect("click b1", []int{1}, []string{"b"})

		click(2, "c", ModShift)
		expect("shift-click c2", []int{1, 2}, []string{"b", "c"})

		key(keyLeft, "", 0)
		expect("left", []int{2}, []string{"b"})

		key(keyLeft, "", 0)
		key(keyLeft, "", 0) // stops at a: "#" is the row header
		expect("left twice", []int{2}, []string{"a"})

		key(keyUp, "", ModShift)
		key(keyRight, "", ModShift)
		expect("shift up, shift right", []int{1, 2}, []string{"a", "b"})

		// a1 is selected and hides its fill; b0 (row not selected) shows it.
		if shown, _ := tbl.CellFillShown(1, "a"); shown {
			t.Error("a1 is selected but shows its fill")
		}

		if shown, _ := tbl.CellFillShown(0, "b"); !shown {
			t.Error("b0 is not selected but hides its fill")
		}

		click(0, "c", 0)
		expect("click c0", []int{0}, []string{"c"})

		// c0 is selected; a0 and b0 in the same row are not, and keep
		// their fills.
		if shown, _ := tbl.CellFillShown(0, "a"); !shown {
			t.Error("a0 beside the selected cell hides its fill")
		}

		// A row-header click goes to AppKit, which over ssh tracks it
		// without selecting (table_reclick_darwin_test.go): check that
		// it leaves the cell selection, then select the row as AppKit
		// would.
		click(3, "#", 0)

		if got := tbl.SelectedColumns(); got != nil {
			t.Errorf("row header: columns %v, want whole rows", got)
		}

		selectOnly(tbl, 3)
		expect("row 3", []int{3}, nil)

		key(keyRight, "", 0)
		expect("right from a whole row", []int{3}, []string{"a"})

		objc.Msg(tbl.View, "selectAll:", objc.Nil)
		expect("select all", []int{0, 1, 2, 3}, nil)

		tbl.SelectCells(0, "a", 1, "b")
		expect("SelectCells", []int{0, 1}, []string{"a", "b"})

		tbl.SelectRows(2, 2)
		expect("SelectRows", []int{2}, nil)

		// ⌘-click adds or removes a whole line (AppKit's part does not
		// run over ssh), so the selection becomes whole lines.
		click(1, "b", 0)
		click(3, "c", ModCommand)

		if got := tbl.SelectedColumns(); got != nil {
			t.Errorf("⌘-click: columns %v, want whole rows", got)
		}

		plain := NewTable(echoSrc{rows: 2}, TableOptions{})
		if plain.SelectedColumns() != nil {
			t.Error("a table without cell selection reports columns")
		}
	})
}
