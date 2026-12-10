//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// virtualCols reports whether horizontal column virtualization is active.
// Narrow tables (<= wideColThreshold) keep AppKit's stock column creation.
func (t *Table) virtualCols() bool { return len(t.cols) > wideColThreshold }

// skipOffscreenColumn reports whether col is outside the currently
// materialized horizontal viewport window of a wide table.
func (t *Table) skipOffscreenColumn(col objc.ID) bool {
	if !t.virtualCols() {
		return false
	}

	if t.visColEnd <= t.visColStart {
		_, _, t.visColStart, t.visColEnd = t.targetVisibleCols()
	}

	ci, ok := t.colDisplayIdx[col]

	return ok && (ci < t.visColStart || ci >= t.visColEnd)
}

func (t *Table) rebuildDisplayIndex() {
	cols := objc.Msg(t.View, "tableColumns")
	n := int(objc.Send[uint64](cols, "count")) //nolint:gosec // bounded by table column count
	t.colDisplayIdx = make(map[objc.ID]int, n)

	for i := range n {
		t.colDisplayIdx[objc.Msg(cols, "objectAtIndex:", uint64(i))] = i
	}
}

func (t *Table) visibleColumnRange() (start, end int) {
	n := len(t.cols)
	if n == 0 {
		return 0, 0
	}

	vis := objc.Send[Rect](t.View, "visibleRect")
	if vis.Size.Width <= 0 {
		return 0, min(n, initialVisibleCols)
	}

	rng := objc.Send[nsRange](t.View, "columnsInRect:", vis)
	if rng.Length == 0 {
		return 0, min(n, initialVisibleCols)
	}

	start = min(int(rng.Location), n)          //nolint:gosec // bounded by column count
	end = min(int(rng.Location+rng.Length), n) //nolint:gosec // bounded by column count

	return start, end
}

func (t *Table) targetVisibleCols() (visStart, visEnd, wantStart, wantEnd int) {
	n := len(t.cols)
	visStart, visEnd = t.visibleColumnRange()
	wantStart = max(0, visStart-colOverscan)
	wantEnd = min(n, visEnd+colOverscan)

	return visStart, visEnd, wantStart, wantEnd
}

func (t *Table) needsColumnWindowUpdate(visStart, visEnd, wantStart, wantEnd int) bool {
	n := len(t.cols)
	if t.visColEnd <= t.visColStart {
		return true
	}

	if visStart < t.visColStart || visEnd > t.visColEnd {
		return true
	}

	if t.visColStart > 0 && visStart < t.visColStart+colHysteresis {
		return true
	}

	if t.visColEnd < n && visEnd > t.visColEnd-colHysteresis {
		return true
	}

	return (t.visColEnd - t.visColStart) > (wantEnd-wantStart)+colOverscan
}

// syncVisibleColumns populates newly visible columns and clears far-offscreen
// columns for live rows when a wide table scrolls, resizes, or reorders.
func (t *Table) syncVisibleColumns(force bool) {
	if !t.virtualCols() || t.clearingCols || t.syncingCols || t.View == objc.Nil {
		return
	}

	visStart, visEnd, wantStart, wantEnd := t.targetVisibleCols()
	if !force && !t.needsColumnWindowUpdate(visStart, visEnd, wantStart, wantEnd) {
		return
	}

	oldStart, oldEnd := t.visColStart, t.visColEnd
	t.visColStart, t.visColEnd = wantStart, wantEnd

	if t.Rows() == 0 {
		return
	}

	rowRect := unionRect(objc.Send[Rect](t.View, "visibleRect"), objc.Send[Rect](t.View, "preparedContentRect"))
	rows := objc.Send[nsRange](t.View, "rowsInRect:", rowRect)
	if rows.Length == 0 {
		return
	}

	t.syncingCols = true
	defer func() { t.syncingCols = false }()

	objc.WithPool(func() {
		colSet := diffColumnSet(oldStart, oldEnd, wantStart, wantEnd, force)
		if objc.Send[uint64](colSet, "count") == 0 {
			return
		}

		rowSet := objc.Msg(objc.Cls("NSIndexSet"), "indexSetWithIndexesInRange:", rows)
		objc.Msg(t.View, "reloadDataForRowIndexes:columnIndexes:", rowSet, colSet)
	})
	t.redrawRecordRows(false) // the rules follow the materialized columns
}

func diffColumnSet(oldStart, oldEnd, wantStart, wantEnd int, force bool) objc.ID {
	set := objc.Msg(objc.Cls("NSMutableIndexSet"), "indexSet")
	addRange := func(a, b int) {
		if b > a {
			objc.Msg(set, "addIndexesInRange:", nsRange{Location: uint64(a), Length: uint64(b - a)}) //nolint:gosec // checked b > a >= 0
		}
	}

	if force || oldEnd <= wantStart || wantEnd <= oldStart {
		addRange(oldStart, oldEnd)
		addRange(wantStart, wantEnd)

		return set
	}

	addRange(min(oldStart, wantStart), max(oldStart, wantStart))
	addRange(min(oldEnd, wantEnd), max(oldEnd, wantEnd))

	return set
}

func unionRect(a, b Rect) Rect {
	if a.Size.Width <= 0 || a.Size.Height <= 0 {
		return b
	}

	if b.Size.Width <= 0 || b.Size.Height <= 0 {
		return a
	}

	minX := min(a.Origin.X, b.Origin.X)
	minY := min(a.Origin.Y, b.Origin.Y)
	maxX := max(a.Origin.X+a.Size.Width, b.Origin.X+b.Size.Width)
	maxY := max(a.Origin.Y+a.Size.Height, b.Origin.Y+b.Size.Height)

	return MakeRect(minX, minY, maxX-minX, maxY-minY)
}
