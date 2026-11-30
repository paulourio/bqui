//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// NSEvent types for ClickRow.
const (
	eventLeftMouseDown = uint64(1)
	eventLeftMouseUp   = uint64(2)
)

// ClickRow clicks the middle of the cell at row and column col as a
// user would: a mouse-down on the table and the matching mouse-up, with
// clicks as the click count (2 for the second click of a double-click)
// and flags as the modifier flags. The mouse-up is queued first, so the
// table's tracking loop takes it and returns. The mouse-down goes to the
// table itself, not through the window, which would spend a click on a
// window that is not key on making it key. Tests and smoke checks call
// it on the main thread.
func ClickRow(t *Table, row int, col string, clicks int, flags uint64) {
	win := objc.Msg(t.View, "window")
	ci := objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(col))

	if win == objc.Nil || ci < 0 || row < 0 || row >= t.Rows() {
		return
	}

	cell := objc.Send[Rect](t.View, "frameOfCellAtColumn:row:", ci, int64(row))
	mid := Point{X: cell.Origin.X + cell.Size.Width/2, Y: cell.Origin.Y + cell.Size.Height/2}
	at := objc.Send[Point](t.View, "convertPoint:toView:", mid, objc.Nil)
	wn := objc.Send[int64](win, "windowNumber")
	now := objc.Send[float64](objc.Msg(objc.Cls("NSProcessInfo"), "processInfo"), "systemUptime")

	event := func(kind uint64) objc.ID {
		return objc.Msg(objc.Cls("NSEvent"),
			"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
			kind, at, flags, now, wn, objc.Nil, int64(0), int64(clicks), float32(1))
	}

	objc.Msg(SharedApplication(), "postEvent:atStart:", event(eventLeftMouseUp), false)
	objc.Msg(t.View, "mouseDown:", event(eventLeftMouseDown))
}
