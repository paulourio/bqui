//go:build darwin

package appkit

import (
	"reflect"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// The test binary runs over ssh in the VM, where the app cannot become
// active: NSTableView then tracks a click but does not change the
// selection. These tests set the selection themselves and check what the
// table makes of a click on it; the smoke checks, run in the active app,
// click through AppKit's own selection (json-reclick-inspects).

// reclickLog records a table's selection and re-click callbacks.
type reclickLog struct {
	sel [][]int
	re  []int
}

// reclickTable is a 10-row table in a window.
func reclickTable(log *reclickLog, reclick bool) (*Table, objc.ID) {
	rows := make([]CellText, 10)
	for i := range rows {
		rows[i] = CellText{Text: "row"}
	}

	opts := TableOptions{OnSelect: func(rows []int) { log.sel = append(log.sel, rows) }}
	if reclick {
		opts.OnReclick = func(row int) { log.re = append(log.re, row) }
	}

	tbl := NewTable(&stubTableSrc{rows: len(rows), cols: map[string][]CellText{"c": rows}}, opts)
	win := NewWindow("table-reclick", MakeRect(0, 0, 400, 400))
	AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
	tbl.SetColumns([]TableColumn{{ID: "c", Title: "C", Width: 200}})
	tbl.Reload()
	objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

	return tbl, win
}

// selectOnly selects exactly rows, as a user's earlier clicks would.
func selectOnly(t *Table, rows ...int) {
	set := objc.Msg(objc.Cls("NSMutableIndexSet"), "indexSet")
	for _, r := range rows {
		objc.Msg(set, "addIndex:", uint64(r))
	}

	objc.Msg(t.View, "selectRowIndexes:byExtendingSelection:", set, false)
}

// mouseDownAt is a left mouse-down in the middle of row's cell.
func mouseDownAt(t *Table, row, clicks int, flags uint64) objc.ID {
	cell := objc.Send[Rect](t.View, "frameOfCellAtColumn:row:", int64(0), int64(row))
	at := objc.Send[Point](t.View, "convertPoint:toView:",
		Point{X: cell.Origin.X + cell.Size.Width/2, Y: cell.Origin.Y + cell.Size.Height/2}, objc.Nil)

	return objc.Msg(objc.Cls("NSEvent"),
		"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
		eventLeftMouseDown, at, flags, 0.0, objc.Send[int64](objc.Msg(t.View, "window"), "windowNumber"),
		objc.Nil, int64(0), int64(clicks), float32(1))
}

// What counts as a re-click: a plain single click on the row that was
// the only selected one before the click and still is.
func TestTableReclickedRow(t *testing.T) {
	var log reclickLog

	onMain(t, func() {
		SharedApplication()

		tbl, win := reclickTable(&log, true)
		defer objc.Msg(win, "close")

		for _, c := range []struct {
			name             string
			before, selected []int
			row, clicks      int
			flags            uint64
			want             int
		}{
			{"plain click on the selected row", []int{3}, []int{3}, 3, 1, 0, 3},
			{"click on another row", []int{3}, []int{5}, 5, 1, 0, -1},
			{"click on a row that was not selected", nil, []int{3}, 3, 1, 0, -1},
			{"second click of a double-click", []int{3}, []int{3}, 3, 2, 0, -1},
			{"command-click", []int{3}, nil, 3, 1, ModCommand, -1},
			{"shift-click", []int{3}, []int{3}, 3, 1, ModShift, -1},
			{"option-click", []int{3}, []int{3}, 3, 1, ModOption, -1},
			{"control-click", []int{3}, []int{3}, 3, 1, ModControl, -1},
			{"one of two selected rows", []int{3, 5}, []int{3}, 3, 1, 0, -1},
		} {
			selectOnly(tbl, c.before...)
			before := tbl.soleSelectedRow()
			selectOnly(tbl, c.selected...)

			if got := tbl.reclickedRow(before, mouseDownAt(tbl, c.row, c.clicks, c.flags)); got != c.want {
				t.Errorf("%s: reclickedRow = %d, want %d", c.name, got, c.want)
			}
		}
	})
}

// A click on the selected row reaches OnReclick through the table's
// mouseDown:, after AppKit's own tracking (ClickRow returns), and does
// not run OnSelect.
func TestTableReclickWiring(t *testing.T) {
	var (
		log reclickLog
		tbl *Table
		win objc.ID
	)

	onMain(t, func() {
		SharedApplication()

		tbl, win = reclickTable(&log, true)
		selectOnly(tbl, 3)
	})

	defer onMain(t, func() { objc.Msg(win, "close") })

	// The selection change above posts its OnSelect; start after it.
	onMain(t, func() {
		log = reclickLog{}

		ClickRow(tbl, 3, "c", 1, 0)
	})
	onMain(t, func() {
		if !reflect.DeepEqual(log, reclickLog{re: []int{3}}) {
			t.Errorf("click on the selected row: got %+v, want one OnReclick(3) and no OnSelect", log)
		}
	})
}

// A table without OnReclick takes a click as before (control).
func TestTableClickWithoutReclick(t *testing.T) {
	var log reclickLog

	onMain(t, func() {
		SharedApplication()

		tbl, win := reclickTable(&log, false)
		defer objc.Msg(win, "close")

		selectOnly(tbl, 3)
		ClickRow(tbl, 3, "c", 1, 0)

		if got := tbl.SelectedRows(); !reflect.DeepEqual(got, []int{3}) {
			t.Errorf("selected %v, want [3]", got)
		}
	})
}
