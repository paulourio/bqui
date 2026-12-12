//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// reloadInPlace shows the source's current rows in the row and cell views
// already on screen, and reports false when it cannot (no row views yet,
// or row views of another kind); the caller then sends reloadData.
//
// reloadData empties AppKit's reuse queue and drops every row view, so
// each reload made a new cell for every visible cell: about 900 cells and
// 190 ms on a large window (Mini, macOS 27), whatever the column count.
// Reloading the rows on screen in place reuses the cells (5 ms). Rows off
// screen have no views: AppKit asks for them when they scroll in.
//
// It keeps reloadData's effects that callers see: the row count is read
// again and the selection is cleared without a selection change notice,
// at once; the rows are filled again at the table's next layout
// (finishReload), so reloads in one turn of the main loop fill them once
// and none fills a row the screen does not draw. oldStart and oldEnd are
// the column window the rows were filled for.
func (t *Table) reloadInPlace(oldStart, oldEnd int) bool {
	rows := t.preparedRows()
	if rows.Length == 0 {
		return false
	}

	rowID, _ := t.rowViewClass()

	first := objc.Msg(t.View, "rowViewAtRow:makeIfNecessary:", int64(rows.Location), false) //nolint:gosec // a row index
	if first == objc.Nil || objc.Msg(first, "identifier") != rowID {
		return false
	}

	if objc.Send[uint64](objc.Msg(t.View, "selectedRowIndexes"), "count") > 0 {
		t.quietSelection = true
		objc.Msg(t.View, "deselectAll:", objc.Nil)
		t.quietSelection = false
	}

	objc.Msg(t.View, "noteNumberOfRowsChanged")

	if !t.reload.pending {
		t.reload.start, t.reload.end = oldStart, oldEnd
	} else if oldEnd > oldStart {
		t.reload.start, t.reload.end = min(t.reload.start, oldStart), max(t.reload.end, oldEnd)
	}

	t.reload.pending = true
	objc.Msg(t.View, "setNeedsLayout:", true)

	return true
}

// pendingReload is an in-place reload waiting for the table's layout: the
// column window the rows on screen were filled for.
type pendingReload struct {
	pending    bool
	start, end int
}

// finishReload fills the rows on screen again for a pending in-place
// reload: each row view's separator and record band, then its cells. The
// table's layout calls it before AppKit lays the rows out.
func (t *Table) finishReload() {
	if !t.reload.pending {
		return
	}

	t.reload.pending = false

	rows := t.preparedRows()
	if rows.Length == 0 {
		return
	}

	for r := rows.Location; r < rows.Location+rows.Length; r++ {
		if rv := objc.Msg(t.View, "rowViewAtRow:makeIfNecessary:", int64(r), false); rv != objc.Nil { //nolint:gosec // a row index
			t.prepareRowView(rv, int(r)) //nolint:gosec // a row index
		}
	}

	cols := nsRange{Length: uint64(len(t.cols))}
	if t.virtualCols() {
		// The columns of the old window lose their views, the new window's
		// get them.
		start, end := t.visColStart, t.visColEnd
		if t.reload.end > t.reload.start {
			start, end = min(start, t.reload.start), min(max(end, t.reload.end), len(t.cols))
		}

		cols = nsRange{Location: uint64(start), Length: uint64(max(end-start, 0))} //nolint:gosec // column indexes
	}

	objc.WithPool(func() {
		objc.Msg(t.View, "reloadDataForRowIndexes:columnIndexes:",
			objc.Msg(objc.Cls("NSIndexSet"), "indexSetWithIndexesInRange:", rows),
			objc.Msg(objc.Cls("NSIndexSet"), "indexSetWithIndexesInRange:", cols))
	})
}

// preparedRows returns the rows AppKit keeps views for: those on screen
// and those it prepared beyond them.
func (t *Table) preparedRows() nsRange {
	rect := unionRect(objc.Send[Rect](t.View, "visibleRect"), objc.Send[Rect](t.View, "preparedContentRect"))

	return objc.Send[nsRange](t.View, "rowsInRect:", rect)
}
