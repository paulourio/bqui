//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// fillSrc fills column "v" with *fill on every row; "w" has no fill.
type fillSrc struct{ fill *objc.ID }

func (*fillSrc) NumberOfRows() int { return 6 }

func (s *fillSrc) CellText(_ int, column string) CellText {
	if column == "v" {
		return CellText{Text: "12", Right: true, Fill: *s.fill}
	}

	return CellText{Text: "text"}
}

func (*fillSrc) RowSeparator(int) bool { return true }

// TestGridCellFillsUnderSelection: filled cells show their colour; a
// selected row hides them, deselecting shows them again; cells prepared
// again after a reload hide again; a cell whose fill
// is cleared hides its box, and cells never filled get no box.
func TestGridCellFillsUnderSelection(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		green := objc.Retain(RGB(0.2, 0.6, 0.3, 1))
		defer objc.Release(green)

		fill := green
		tbl := NewTable(&fillSrc{fill: &fill}, TableOptions{})
		win := NewWindow("fill-test", MakeRect(0, 0, 400, 300))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{{ID: "v", Title: "V", Width: 100}, {ID: "w", Title: "W", Width: 100}})
		tbl.Reload()
		layout := func() { objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded") }
		layout()

		check := func(label string, row int, want bool) {
			t.Helper()

			if shown, c := tbl.CellFillShown(row, "v"); shown != want || (want && c != green) {
				t.Errorf("%s: row %d fill shown %v (want %v), color %v", label, row, shown, want, c)
			}
		}

		check("unselected", 1, true)

		if shown, _ := tbl.CellFillShown(1, "w"); shown {
			t.Error("unfilled column shows a fill")
		}

		tbl.SelectRows(1, 2)
		check("selected", 1, false)
		check("selected", 2, false)
		check("other row", 3, true)

		tbl.Reload() // the reload drops the selection; select again
		layout()
		check("reloaded, not selected", 1, true)
		tbl.SelectRows(1, 2)
		check("reloaded selected", 1, false)
		check("reloaded unselected", 4, true)

		tbl.SelectRows(4, 4)
		check("deselected", 1, true)
		check("newly selected", 4, false)

		fill = objc.Nil
		tbl.Reload()
		layout()
		check("cleared", 3, false)
	})
}
