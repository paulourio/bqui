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
		// A cell placed in a row (new or reused) follows its selection.
		{Sel: "didAddSubview:", Fn: func(self objc.ID, cmd objc.SEL, sub objc.ID) {
			objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableRowView"), cmd, sub)

			if f, ok := cellFills.Get(sub); ok {
				showCellFill(f, cellSelected(self, sub))
			}
		}},
	}
})

// gridRowClass returns the class of new grid row views (tests swap in the
// stock NSTableRowView as a control).
var gridRowClass = gridRowViewClass

// recordRowMethods override a record table's row view: the row takes its
// record's zebra band whatever colour AppKit gives it
// (gridrecord_darwin.go). AppKit sets the colour of every row it prepares
// on macOS 27, so only record tables' rows carry this Go callback.
func recordRowMethods() []objc.Method {
	return []objc.Method{
		{Sel: "setBackgroundColor:", Fn: func(self objc.ID, cmd objc.SEL, color objc.ID) {
			objc.SendSuperIDs(self, objc.Cls("NSTableRowView"), cmd, recordBackground(self, color))
		}},
	}
}

// recordRowViewClass is the row view of record tables.
var recordRowViewClass = objc.LazyClass("BQUIRecordGridRowView", "BQUIGridRowView", nil, func() []objc.Method {
	gridRowViewClass() // the superclass must exist first

	return recordRowMethods()
})

// rowViewClass returns the reuse identifier and the class of t's row
// views: a cell-selecting table's rows draw the cell selection
// (cellselect_darwin.go), a record table's take their record's band.
func (t *Table) rowViewClass() (rowID, class objc.ID) {
	_, record := t.src.(RecordSource)

	switch {
	case t.opts.CellSelection && record:
		return identifierString(&cellRecordRowViewNS, cellRecordRowViewID), cellRecordRowViewClass()
	case t.opts.CellSelection:
		return identifierString(&cellRowViewNS, cellRowViewID), cellRowViewClass()
	case record:
		return identifierString(&recordRowViewNS, recordRowViewID), recordRowViewClass()
	default:
		return identifierString(&rowViewNS, rowViewID), gridRowClass()
	}
}
