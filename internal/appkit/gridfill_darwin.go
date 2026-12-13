//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// Grid cell fills: a cell's background colour (CellText.Fill), drawn by a
// custom NSBox under the cell's text. A cell gets its box the first time
// it needs one, so grids without fills keep their cells as they were. A
// selected cell (a selected row's cells, or in a cell selection only the
// selected columns' cells) hides its fill so the selection highlight
// shows whole (focused or not); deselecting shows it again.

// cellFill is a grid cell's fill box and the colour it should show (nil:
// none).
type cellFill struct {
	box   objc.ID
	color objc.ID
}

var cellFills objc.Registry[*cellFill] // grid cell → its fill

// setCellFill gives cell the fill color (nil: none), shown unless the
// cell is selected (cellSelected).
func setCellFill(cell, color objc.ID) {
	f, ok := cellFills.Get(cell)
	if !ok {
		if color == objc.Nil {
			return // never filled: no box
		}

		b := objc.Send[Rect](cell, "bounds")
		box := objc.Msg(objc.Msg(objc.Cls("NSBox"), "alloc"), "initWithFrame:", b)
		objc.Msg(box, "setBoxType:", boxCustom)
		objc.Msg(box, "setTitlePosition:", noTitle)
		objc.Msg(box, "setBorderWidth:", 0.0)
		objc.Msg(box, "setAutoresizingMask:", autoresizeWidth|autoresizeHeight)
		objc.Msg(cell, "addSubview:positioned:relativeTo:", box, windowBelow, objc.Nil)
		objc.Release(box)

		f = &cellFill{box: box}
		cellFills.Bind(cell, f)
	}

	if f.color != color {
		f.color = color
		if color != objc.Nil {
			objc.MsgIDs(f.box, "setFillColor:", color)
		}
	}

	showCellFill(f, cellSelected(objc.Msg(cell, "superview"), cell))
}

func showCellFill(f *cellFill, selected bool) {
	hide := f.color == objc.Nil || selected
	if objc.Send[bool](f.box, "isHidden") != hide {
		objc.MsgBool(f.box, "setHidden:", hide)
	}
}

// syncRowFills shows or hides the fills of a row view's cells for its
// selection.
func syncRowFills(row objc.ID) {
	if cellFills.Len() == 0 {
		return
	}

	for _, cell := range objc.ArrayItems(objc.Msg(row, "subviews")) {
		if f, ok := cellFills.Get(cell); ok {
			showCellFill(f, cellSelected(row, cell))
		}
	}
}

// CellFillShown reports whether the cell at (row, column) shows a fill,
// and its colour (tests and smoke checks).
func (t *Table) CellFillShown(row int, column string) (shown bool, color objc.ID) {
	i := objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(column))
	if i < 0 {
		return false, objc.Nil
	}

	cell := objc.Msg(t.View, "viewAtColumn:row:makeIfNecessary:", i, int64(row), false)

	f, ok := cellFills.Get(cell)
	if !ok {
		return false, objc.Nil
	}

	return !objc.Send[bool](f.box, "isHidden"), f.color
}

const (
	autoresizeHeight = uint64(1 << 4)
	windowBelow      = int64(-1)
)

// fillUnknown marks a grid cell state whose fill is unknown (a fresh
// state for a cell that may hold a fill from before), so the next fill
// is always applied.
const fillUnknown = ^objc.ID(0)
