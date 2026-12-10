//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// gridRowViewClass is the grid's row view. NSTableView builds a key-view
// loop for every row view it prepares (-[NSTableRowData
// _updateKeyViewLoopForRowView:] calls -[NSView _setDefaultKeyViewLoop] on
// the row), and AppKit first lays out the whole row to sort its subviews by
// position. Grid rows hold only non-selectable labels and the separator
// box, none of which can become key views, so that loop links nothing; the
// table itself stays in the window's loop. Overriding the private method
// with a no-op skips the per-row work while scrolling, and the row's
// layout runs in the window's layout pass instead.
//
// This is bqui's only override of a private AppKit method. The public
// alternative, the window's autorecalculatesKeyViewLoop, also stops the
// per-row loops but changes how the whole window computes Tab order. If
// AppKit renames the method, the override becomes inert (rows behave as
// stock NSTableRowView) and TestGridScrollCounts fails.
var gridRowViewClass = objc.LazyClass("BQUIGridRowView", "NSTableRowView", nil, func() []objc.Method {
	return []objc.Method{
		{Sel: "_setDefaultKeyViewLoop", Fn: func(objc.ID, objc.SEL) {}},
		// A selected row hides its cells' fills so the selection highlight
		// shows whole (gridfill_darwin.go).
		{Sel: "setSelected:", Fn: func(self objc.ID, cmd objc.SEL, selected bool) {
			objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableRowView"), cmd, selected)
			syncRowFills(self)
		}},
		// A record table's row takes its record's zebra band whatever
		// colour AppKit gives it (gridrecord_darwin.go).
		{Sel: "setBackgroundColor:", Fn: func(self objc.ID, cmd objc.SEL, color objc.ID) {
			objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableRowView"), cmd, recordBackground(self, color))
		}},
		// A cell placed in a row (new or reused) follows its selection.
		{Sel: "didAddSubview:", Fn: func(self objc.ID, cmd objc.SEL, sub objc.ID) {
			objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableRowView"), cmd, sub)

			if f, ok := cellFills.Get(sub); ok {
				showCellFill(f, objc.Send[bool](self, "isSelected"))
			}
		}},
	}
})

// gridRowClass returns the class of new grid row views (tests swap in the
// stock NSTableRowView as a control).
var gridRowClass = gridRowViewClass
