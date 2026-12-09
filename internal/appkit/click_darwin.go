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
// window that is not key on making it key. A mouse-up the table leaves
// (it swallowed the mouse-down) is taken off the queue, so it never ends
// a later click's tracking with this click's modifiers; tracked reports
// whether the table took it. Tests and smoke checks call it on the main
// thread.
func ClickRow(t *Table, row int, col string, clicks int, flags uint64) (tracked bool) {
	ci := objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(col))
	if ci < 0 || row < 0 || row >= t.Rows() {
		return false
	}

	return clickMiddle(t.View, objc.Send[Rect](t.View, "frameOfCellAtColumn:row:", ci, int64(row)), clicks, flags)
}

// eventRightMouseDown is the NSEvent type of a right click.
const eventRightMouseDown = uint64(3)

// RunRowMenuItem right-clicks the middle of the cell at row and column
// col as a user would, without changing the selection, and runs the item
// at path ("Copy Rows", "Copy ▸ Row as JSON"; see FindMenuItem) of the
// menu the table offers. AppKit fills the menu for the clicked cell and
// clears its row highlight when tracking ends. Returns false when the
// menu lacks the item. Smoke checks call it on the main thread.
func RunRowMenuItem(t *Table, row int, col, path string) bool {
	ci := objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(col))
	if ci < 0 || row < 0 || row >= t.Rows() {
		return false
	}

	r := objc.Send[Rect](t.View, "frameOfCellAtColumn:row:", ci, int64(row))
	at := objc.Send[Point](t.View, "convertPoint:toView:",
		Point{X: r.Origin.X + r.Size.Width/2, Y: r.Origin.Y + r.Size.Height/2}, objc.Nil)
	ev := objc.Msg(objc.Cls("NSEvent"),
		"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
		eventRightMouseDown, at, uint64(0), float64(0), objc.Send[int64](objc.Msg(t.View, "window"), "windowNumber"),
		objc.Nil, int64(0), int64(1), float32(1))

	menu := objc.Msg(t.View, "menu")
	if menu == objc.Nil {
		return false
	}

	// Dismiss the menu on the next turn of its tracking loop. Asking for
	// menuForEvent: alone leaves the clicked row outlined on macOS 26.
	cancel := objc.Sel("cancelTrackingWithoutAnimation")
	modes := objc.Array(objc.String("kCFRunLoopCommonModes"))
	objc.Msg(menu, "performSelector:withObject:afterDelay:inModes:", cancel, objc.Nil, 0.0, modes)
	objc.Msg(t.View, "rightMouseDown:", ev)
	objc.Msg(objc.Cls("NSObject"), "cancelPreviousPerformRequestsWithTarget:selector:object:", menu, cancel, objc.Nil)

	titles := splitMenuPath(path)

	for depth, title := range titles {
		i := objc.Send[int64](menu, "indexOfItemWithTitle:", objc.String(title))
		if i < 0 {
			return false
		}

		if depth == len(titles)-1 {
			objc.Msg(menu, "performActionForItemAtIndex:", i)

			return true
		}

		if menu = objc.Msg(objc.Msg(menu, "itemAtIndex:", i), "submenu"); menu == objc.Nil {
			return false
		}
	}

	return false
}

// ClickItem clicks the middle of item's row in outline o, as ClickRow
// does on a table; nothing happens if the item has no row (folded away).
// A plain click on an outline whose rows drag (DragText) reports false:
// its drag check reads the real mouse button, which is up, and leaves
// the queued mouse-up.
func ClickItem(o *Outline, item uint64, clicks int, flags uint64) (tracked bool) {
	row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
	if row < 0 {
		return false
	}

	return clickMiddle(o.View, objc.Send[Rect](o.View, "rectOfRow:", row), clicks, flags)
}

// ClickView clicks the middle of view, such as a button, as ClickRow
// clicks a cell.
func ClickView(view objc.ID, flags uint64) (tracked bool) {
	return clickMiddle(view, objc.Send[Rect](view, "bounds"), 1, flags)
}

// DoubleClickHeaderDivider sends a synthesized double-click on the right
// divider edge of column col in tableView's header (an NSTableView or
// NSOutlineView), returning whether the header view exists and col was found.
// Tests and smoke checks call it on the main thread.
func DoubleClickHeaderDivider(tableView objc.ID, col string) bool {
	if tableView == objc.Nil {
		return false
	}

	header := objc.Msg(tableView, "headerView")
	if header == objc.Nil {
		return false
	}

	ci := objc.Send[int64](tableView, "columnWithIdentifier:", objc.String(col))
	if ci < 0 {
		return false
	}

	r := objc.Send[Rect](header, "headerRectOfColumn:", ci)
	clickPoint(header, Point{X: r.Origin.X + r.Size.Width, Y: r.Origin.Y + r.Size.Height/2}, 2, 0)

	return true
}

// clickMiddle sends view a mouse-down at the middle of r (view
// coordinates) after queuing the matching mouse-up, and removes that
// mouse-up if the view left it.
func clickMiddle(view objc.ID, r Rect, clicks int, flags uint64) (tracked bool) {
	return clickPoint(view, Point{X: r.Origin.X + r.Size.Width/2, Y: r.Origin.Y + r.Size.Height/2}, clicks, flags)
}

func clickPoint(view objc.ID, pt Point, clicks int, flags uint64) (tracked bool) {
	win := objc.Msg(view, "window")
	if win == objc.Nil {
		return false
	}

	at := objc.Send[Point](view, "convertPoint:toView:", pt, objc.Nil)
	wn := objc.Send[int64](win, "windowNumber")
	now := objc.Send[float64](objc.Msg(objc.Cls("NSProcessInfo"), "processInfo"), "systemUptime")

	event := func(kind uint64) objc.ID {
		return objc.Msg(objc.Cls("NSEvent"),
			"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
			kind, at, flags, now, wn, objc.Nil, int64(0), int64(clicks), float32(1))
	}

	objc.Msg(SharedApplication(), "postEvent:atStart:", event(eventLeftMouseUp), false)
	objc.Msg(view, "mouseDown:", event(eventLeftMouseDown))

	const mouseUpMask = uint64(1) << eventLeftMouseUp

	left := objc.Msg(SharedApplication(), "nextEventMatchingMask:untilDate:inMode:dequeue:",
		mouseUpMask, objc.Msg(objc.Cls("NSDate"), "distantPast"), objc.String("kCFRunLoopDefaultMode"), true)

	return left == objc.Nil
}

// DragString is the plain text a drag of item out of outline o carries (""
// when the item is not draggable or carries only a private pasteboard type),
// asked of the data source as AppKit asks it when a drag starts.
func DragString(o *Outline, item uint64) string {
	w := objc.Msg(objc.Msg(o.View, "dataSource"), "outlineView:pasteboardWriterForItem:", o.View, objc.Number(item))
	if w == objc.Nil {
		return ""
	}

	if objc.Send[bool](w, "isKindOfClass:", objc.Cls("NSString")) {
		return objc.GoString(w)
	}

	if objc.Send[bool](w, "isKindOfClass:", objc.Cls("NSPasteboardItem")) {
		if s := objc.Msg(w, "stringForType:", objc.StaticString("public.utf8-plain-text")); s != objc.Nil {
			return objc.GoString(s)
		}
	}

	return ""
}
