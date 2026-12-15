//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// Cell selection (TableOptions.CellSelection). The rows of the selected
// rectangle stay the NSTableView's row selection, so everything that reads
// selected rows keeps working; the table keeps the columns, as display
// indexes, in cellRange. A click on a cell, a drag, Shift-click and the
// arrow keys go through trackCells and cellKey; a click on the row header,
// ⌘A and selections made in code select whole rows (an inactive cellRange).
// Selected rows draw an accent tint over their selected columns, with the
// focus cell outlined, and keep their text colours (cellRowViewClass).

// cellRange is a table's selected rectangle when active: rows
// anchorRow..focusRow and display columns anchor..focus. The zero value
// selects whole rows.
type cellRange struct {
	anchorRow, focusRow int
	anchor, focus       int
	active              bool
}

// rowRange tracks whole-row visual selection (V / ModeVisualLine).
type rowRange struct {
	anchor, focus int
	active        bool
}

// colSpan is the selected display columns, ascending.
func (r cellRange) colSpan() (lo, hi int) { return min(r.anchor, r.focus), max(r.anchor, r.focus) }

// Mouse event types and the tracking run-loop mode.
const (
	eventLeftMouseDragged = uint64(6)
	eventTrackingMode     = "NSEventTrackingRunLoopMode"
)

// Key codes of the arrow keys.
const (
	keyLeft  = 123
	keyRight = 124
	keyDown  = 125
	keyUp    = 126
)

// Selection look: the tint over selected cells and the focus outline.
const (
	cellSelectionFill    = 0.25
	cellFocusLineWidth   = 2.0
	tableHorizScrollStep = 60.0
)

// Reuse identifiers of the row views of cell-selecting tables, without
// and with records.
const (
	cellRowViewID       = "BQUICellGridRow"
	cellRecordRowViewID = "BQUICellRecordGridRow"
)

// cellRowViewClass is the row view of cell-selecting grids: a grid row
// that draws its selection over the selected columns only. isEmphasized
// stays false so the cells keep their text colours on the tint (white text
// would vanish on the unselected cells of a selected row). AppKit reads
// isEmphasized several times per cell, so it is NSObject's isProxy (NO)
// rather than a Go callback, which allocates on every call.
var cellRowViewClass = objc.LazyClass("BQUICellGridRowView", "BQUIGridRowView", nil, func() []objc.Method {
	gridRowViewClass() // the superclass must exist first

	return cellRowMethods()
})

// cellRecordRowViewClass is cellRowViewClass for record tables.
var cellRecordRowViewClass = objc.LazyClass("BQUICellRecordGridRowView", "BQUIRecordGridRowView", nil,
	func() []objc.Method {
		recordRowViewClass() // the superclass must exist first

		return cellRowMethods()
	})

func cellRowMethods() []objc.Method {
	return []objc.Method{
		{Sel: "drawSelectionInRect:", Fn: func(self objc.ID, _ objc.SEL) { drawCellSelection(self) }},
		{Sel: "isEmphasized", Fn: objc.Native{Class: "NSObject", Sel: "isProxy"}},
	}
}

// rowTable returns the table whose row view is rv.
func rowTable(rv objc.ID) (*Table, bool) {
	return tableByView.Get(objc.Msg(rv, "superview"))
}

// drawCellSelection fills a selected row's selected columns (or the whole
// row) with the tint and outlines the focus cell.
func drawCellSelection(rv objc.ID) {
	t, ok := rowTable(rv)
	if !ok {
		return
	}

	b := objc.Send[Rect](rv, "bounds")
	accent := SystemColor("controlAccentColor")

	r := t.cellSel
	if !r.active {
		FillRoundedRect(b, 0, objc.Msg(accent, "colorWithAlphaComponent:", cellSelectionFill))

		return
	}

	lo, hi := t.cellSpanRect(r)
	if hi <= lo {
		return
	}

	FillRoundedRect(MakeRect(lo, b.Origin.Y, hi-lo, b.Size.Height), 0,
		objc.Msg(accent, "colorWithAlphaComponent:", cellSelectionFill))

	if int(objc.Send[int64](t.View, "rowForView:", rv)) != r.focusRow {
		return
	}

	if r.focus < 0 || r.focus >= t.columnCount() {
		return
	}

	c := objc.Send[Rect](t.View, "rectOfColumn:", int64(r.focus))
	inset := cellFocusLineWidth / 2
	StrokeRoundedRect(MakeRect(c.Origin.X+inset, b.Origin.Y+inset, c.Size.Width-2*inset, b.Size.Height-2*inset),
		0, cellFocusLineWidth, accent)
}

// cellSpanRect is the x range the selected columns cover.
func (t *Table) cellSpanRect(r cellRange) (x0, x1 float64) {
	lo, hi := r.colSpan()
	n := t.columnCount()

	if lo < 0 || hi >= n {
		return 0, 0
	}

	a := objc.Send[Rect](t.View, "rectOfColumn:", int64(lo))
	z := objc.Send[Rect](t.View, "rectOfColumn:", int64(hi))

	return a.Origin.X, z.Origin.X + z.Size.Width
}

func (t *Table) columnCount() int {
	return int(objc.Send[int64](t.View, "numberOfColumns"))
}

// displayColumnID is the ID of the column at display index i ("" if none).
func (t *Table) displayColumnID(i int) string {
	cols := objc.Msg(t.View, "tableColumns")
	if i < 0 || uint64(i) >= objc.Send[uint64](cols, "count") {
		return ""
	}

	return t.columnID(objc.Msg(cols, "objectAtIndex:", uint64(i)))
}

// isRowHeader reports whether display column i is the row header.
func (t *Table) isRowHeader(i int) bool {
	return t.opts.RowHeader != "" && t.displayColumnID(i) == t.opts.RowHeader
}

// selectable reports whether display column i can hold selected cells.
func (t *Table) selectable(i int) bool {
	if i < 0 || i >= t.columnCount() || t.isRowHeader(i) {
		return false
	}

	col := objc.Msg(objc.Msg(t.View, "tableColumns"), "objectAtIndex:", uint64(i))

	return !objc.Send[bool](col, "isHidden")
}

// stepColumn moves from display column i by dir (±1) to the next
// selectable column; i itself when there is none.
func (t *Table) stepColumn(i, dir int) int {
	for j := i + dir; j >= 0 && j < t.columnCount(); j += dir {
		if t.selectable(j) {
			return j
		}
	}

	return i
}

// firstSelectable is the first selectable display column (-1: none).
func (t *Table) firstSelectable() int {
	for i := range t.columnCount() {
		if t.selectable(i) {
			return i
		}
	}

	return -1
}

// lastSelectable is the last selectable display column (-1: none).
func (t *Table) lastSelectable() int {
	for i := t.columnCount() - 1; i >= 0; i-- {
		if t.selectable(i) {
			return i
		}
	}

	return -1
}

// stepColumnN moves from display column i by delta selectable columns,
// clamping at the first or last selectable column.
func (t *Table) stepColumnN(i, delta int) int {
	if delta == 0 {
		return i
	}

	dir, steps := 1, delta
	if delta < 0 {
		dir, steps = -1, -delta
	}

	cur := i
	for range steps {
		next := t.stepColumn(cur, dir)
		if next == cur {
			break
		}

		cur = next
	}

	return cur
}

// clampColumn keeps a column reached by a drag off the row header.
func (t *Table) clampColumn(i, from int) int {
	if t.selectable(i) {
		return i
	}

	if i < from {
		return t.stepColumn(i, 1)
	}

	return t.stepColumn(i, -1)
}

// setCellRange selects r: its rows in the NSTableView, its columns here,
// and redraws the selected rows.
func (t *Table) setCellRange(r cellRange) {
	t.rowSel = rowRange{}
	t.cellSel = r
	lo, hi := min(r.anchorRow, r.focusRow), max(r.anchorRow, r.focusRow)

	t.cellTracking = true // else SelectRows starts over with whole rows
	t.SelectRows(lo, hi)
	t.cellTracking = false

	t.redrawSelection()
}

// wholeRows switches the selection to whole rows (rows stay as they are).
func (t *Table) wholeRows() {
	if t.cellSel.active {
		t.cellSel = cellRange{}
		t.redrawSelection()
	}
}

// redrawSelection redraws the selected rows' highlight and cell fills.
func (t *Table) redrawSelection() {
	if !t.opts.CellSelection || t.View == objc.Nil {
		return
	}

	rowRect := unionRect(objc.Send[Rect](t.View, "visibleRect"), objc.Send[Rect](t.View, "preparedContentRect"))
	rows := objc.Send[nsRange](t.View, "rowsInRect:", rowRect)

	for r := rows.Location; r < rows.Location+rows.Length; r++ {
		rv := objc.Msg(t.View, "rowViewAtRow:makeIfNecessary:", int64(r), false) //nolint:gosec // a row index
		if rv != objc.Nil && objc.Send[bool](rv, "isSelected") {
			objc.Msg(rv, "setNeedsDisplay:", true)
			syncRowFills(rv)
		}
	}
}

// cellAt is the row and display column under a window point, clamped to
// the table's rows and selectable columns (from: the anchor column a drag
// started at).
func (t *Table) cellAt(event objc.ID, from int) (row, col int) {
	at := objc.Send[Point](t.View, "convertPoint:fromView:", objc.Send[Point](event, "locationInWindow"), objc.Nil)
	b := objc.Send[Rect](t.View, "bounds")
	at.X = min(max(at.X, b.Origin.X), b.Origin.X+b.Size.Width-1)
	at.Y = min(max(at.Y, b.Origin.Y), b.Origin.Y+b.Size.Height-1)

	row = int(objc.Send[int64](t.View, "rowAtPoint:", at))
	if row < 0 {
		row = t.Rows() - 1
	}

	col = int(objc.Send[int64](t.View, "columnAtPoint:", at))
	if col < 0 {
		col = t.columnCount() - 1
	}

	return row, t.clampColumn(col, from)
}

// cellMouseDown handles a mouse-down in a cell-selecting table and
// reports whether it did (else AppKit's mouseDown: runs): a single click
// or Shift-click on a cell, then the drag to the mouse-up. A ⌘-click
// goes to AppKit, which adds or removes its line, and so selects whole
// lines: a cell selection is one rectangle.
func (t *Table) cellMouseDown(event objc.ID) bool {
	const others = ModControl | ModOption | ModCommand

	mods := objc.Send[uint64](event, "modifierFlags")
	if !t.opts.CellSelection || objc.Send[int64](event, "clickCount") != 1 {
		return false
	}

	if mods&ModCommand != 0 {
		t.wholeRows()
	}

	if mods&others != 0 {
		return false
	}

	at := objc.Send[Point](t.View, "convertPoint:fromView:", objc.Send[Point](event, "locationInWindow"), objc.Nil)
	row := int(objc.Send[int64](t.View, "rowAtPoint:", at))
	col := int(objc.Send[int64](t.View, "columnAtPoint:", at))

	if row < 0 || col < 0 {
		return false
	}

	if t.isRowHeader(col) {
		t.wholeRows()

		return false // AppKit selects and drags whole rows
	}

	if !t.selectable(col) {
		return false
	}

	objc.Msg(objc.Msg(t.View, "window"), "makeFirstResponder:", t.View)

	r := cellRange{anchorRow: row, focusRow: row, anchor: col, focus: col, active: true}
	if mods&ModShift != 0 && t.cellSel.active && t.Rows() > t.cellSel.anchorRow {
		r.anchorRow, r.anchor = t.cellSel.anchorRow, t.cellSel.anchor
	}

	t.setCellRange(r)
	t.trackCells(r)

	return true
}

// trackCells follows a drag from r's anchor until the mouse goes up,
// scrolling the table when the pointer leaves it.
func (t *Table) trackCells(r cellRange) {
	const mask = uint64(1)<<eventLeftMouseUp | uint64(1)<<eventLeftMouseDragged

	app := SharedApplication()
	until := objc.Msg(objc.Cls("NSDate"), "distantFuture")
	mode := objc.StaticString(eventTrackingMode)

	for {
		ev := objc.Msg(app, "nextEventMatchingMask:untilDate:inMode:dequeue:", mask, until, mode, true)
		if ev == objc.Nil || objc.Send[uint64](ev, "type") == eventLeftMouseUp {
			return
		}

		objc.Msg(t.View, "autoscroll:", ev)

		row, col := t.cellAt(ev, r.anchor)
		if row < 0 || (row == r.focusRow && col == r.focus) {
			continue
		}

		r.focusRow, r.focus = row, col
		t.setCellRange(r)
	}
}

// cellKey moves the focus cell with the arrow keys (Shift extends the
// rectangle) and reports whether it handled the key. In whole-row mode
// ←/→ start a cell selection on the selected row; ↑/↓ stay AppKit's.
func (t *Table) cellKey(event objc.ID) bool {
	const others = ModControl | ModOption | ModCommand

	mods := objc.Send[uint64](event, "modifierFlags")
	if !t.opts.CellSelection || mods&others != 0 || t.Rows() == 0 {
		return false
	}

	var dRow, dCol int

	switch objc.Send[uint16](event, "keyCode") {
	case keyLeft:
		dCol = -1
	case keyRight:
		dCol = 1
	case keyUp:
		dRow = -1
	case keyDown:
		dRow = 1
	default:
		return false
	}

	if !t.cellSel.active && (dRow != 0 || t.firstSelectable() < 0) {
		return false
	}

	return t.StepCell(dRow, dCol, mods&ModShift != 0)
}

// revealFocus scrolls the focus cell into view.
func (t *Table) revealFocus() {
	objc.Msg(t.View, "scrollRowToVisible:", int64(t.cellSel.focusRow))
	objc.Msg(t.View, "scrollColumnToVisible:", int64(t.cellSel.focus))
	t.syncVisibleColumns(false)
}

// StepCell moves the table selection by (dRow, dCol), keeping the destination
// visible. On cell-selecting tables it moves or extends the cell rectangle;
// from whole-row mode, dCol != 0 or extend activates cell selection (or
// scrolls horizontally when no selectable column exists). On row-only tables,
// dRow moves the selected row and dCol scrolls horizontally.
func (t *Table) StepCell(dRow, dCol int, extend bool) bool {
	if t == nil || t.View == objc.Nil || (dRow == 0 && dCol == 0) {
		return false
	}

	rows := t.Rows()
	if rows == 0 {
		return false
	}

	if !t.opts.CellSelection {
		moved := false
		if dRow != 0 {
			moved = t.stepWholeRow(dRow, rows) || moved
		}

		if dCol != 0 {
			moved = t.scrollHoriz(float64(dCol)*tableHorizScrollStep) || moved
		}

		return moved
	}

	if t.cellSel.active {
		return t.stepActiveCell(dRow, dCol, rows, extend)
	}

	if dCol == 0 && !extend {
		return t.stepWholeRow(dRow, rows)
	}

	return t.activateAndStepCell(dRow, dCol, rows, extend)
}

// sanitizeActiveCell clamps the active cell range's rows to [0, rows-1] and
// ensures both focus and anchor point to selectable columns. When no
// selectable column remains it switches back to whole-row selection and
// returns false.
func (t *Table) sanitizeActiveCell(rows int) (cellRange, bool) {
	r := t.cellSel
	r.focusRow = min(max(r.focusRow, 0), rows-1)
	r.anchorRow = min(max(r.anchorRow, 0), rows-1)

	if !t.selectable(r.focus) {
		first := t.firstSelectable()
		if first < 0 {
			t.wholeRows()

			return cellRange{}, false
		}

		r.focus, r.anchor = first, first
	} else if !t.selectable(r.anchor) {
		r.anchor = r.focus
	}

	return r, true
}

func (t *Table) stepActiveCell(dRow, dCol, rows int, extend bool) bool {
	r, ok := t.sanitizeActiveCell(rows)
	if !ok {
		return t.stepWholeRow(dRow, rows)
	}

	r.focusRow = min(max(r.focusRow+dRow, 0), rows-1)
	r.focus = t.stepColumnN(r.focus, dCol)
	if !extend {
		r.anchorRow, r.anchor = r.focusRow, r.focus
	}

	t.setCellRange(r)
	t.revealFocus()

	return true
}

func (t *Table) activateAndStepCell(dRow, dCol, rows int, extend bool) bool {
	col := t.firstSelectable()
	if col < 0 {
		moved := false
		if dRow != 0 {
			moved = t.stepWholeRow(dRow, rows) || moved
		}

		if dCol != 0 {
			moved = t.scrollHoriz(float64(dCol)*tableHorizScrollStep) || moved
		}

		return moved
	}

	curRow := max(int(objc.Send[int64](t.View, "selectedRow")), 0)
	curRow = min(curRow, rows-1)
	targetRow := min(max(curRow+dRow, 0), rows-1)

	targetCol := col
	if dCol > 1 {
		targetCol = t.stepColumnN(col, dCol-1)
	}

	anchorRow, anchorCol := targetRow, targetCol
	if extend {
		anchorRow, anchorCol = curRow, col
	}

	t.setCellRange(cellRange{
		anchorRow: anchorRow,
		focusRow:  targetRow,
		anchor:    anchorCol,
		focus:     targetCol,
		active:    true,
	})
	t.revealFocus()

	return true
}

func (t *Table) stepWholeRow(dRow, rows int) bool {
	if dRow == 0 || rows <= 0 {
		return false
	}

	cur := int(objc.Send[int64](t.View, "selectedRow"))

	var target int
	if cur < 0 {
		if dRow > 0 {
			target = min(dRow-1, rows-1)
		} else {
			target = max(rows+dRow, 0)
		}
	} else {
		target = min(max(cur+dRow, 0), rows-1)
	}

	t.SelectRows(target, target)
	objc.Msg(t.View, "scrollRowToVisible:", int64(target))

	return true
}

func (t *Table) scrollClipToX(x float64) bool {
	if t.Scroll == objc.Nil {
		return false
	}

	clip := objc.Msg(t.Scroll, "contentView")
	if clip == objc.Nil {
		return false
	}

	bounds := objc.Send[Rect](clip, "bounds")
	want := MakeRect(x, bounds.Origin.Y, bounds.Size.Width, bounds.Size.Height)
	constrained := objc.Send[Rect](clip, "constrainBoundsRect:", want)
	if constrained.Origin.X == bounds.Origin.X {
		return false
	}

	objc.Msg(clip, "scrollToPoint:", constrained.Origin)
	objc.Msg(t.Scroll, "reflectScrolledClipView:", clip)
	t.syncVisibleColumns(false)

	return true
}

func (t *Table) scrollHoriz(delta float64) bool {
	if t.Scroll == objc.Nil || delta == 0 {
		return false
	}

	clip := objc.Msg(t.Scroll, "contentView")
	if clip == objc.Nil {
		return false
	}

	bounds := objc.Send[Rect](clip, "bounds")

	return t.scrollClipToX(bounds.Origin.X + delta)
}

func (t *Table) scrollHorizEdge(end bool) bool {
	if t.Scroll == objc.Nil {
		return false
	}

	clip := objc.Msg(t.Scroll, "contentView")
	if clip == objc.Nil {
		return false
	}

	targetX := 0.0
	if end {
		cb := objc.Send[Rect](clip, "bounds")
		doc := objc.Send[Rect](t.View, "bounds")
		targetX = max(0, doc.Size.Width-cb.Size.Width)
	}

	return t.scrollClipToX(targetX)
}

// JumpRow moves the table selection to 0-based row (clamped to 0..Rows()-1),
// optionally extending the active cell selection while preserving or
// sanitizing the active column.
func (t *Table) JumpRow(row int, extend bool) bool {
	if t == nil || t.View == objc.Nil {
		return false
	}

	rows := t.Rows()
	if rows == 0 {
		return false
	}

	return t.jumpToRow(min(max(row, 0), rows-1), extend, rows)
}

// JumpRowEdge jumps to the first (when !end) or last (when end) row (gg/G),
// optionally extending the selection rectangle.
func (t *Table) JumpRowEdge(end, extend bool) bool {
	if t == nil || t.View == objc.Nil {
		return false
	}

	rows := t.Rows()
	if rows == 0 {
		return false
	}

	targetRow := 0
	if end {
		targetRow = rows - 1
	}

	return t.jumpToRow(targetRow, extend, rows)
}

func (t *Table) jumpToRow(targetRow int, extend bool, rows int) bool {
	if !t.opts.CellSelection || (!t.cellSel.active && !extend) {
		t.SelectRows(targetRow, targetRow)
		objc.Msg(t.View, "scrollRowToVisible:", int64(targetRow))

		return true
	}

	if !t.cellSel.active {
		col := t.firstSelectable()
		if col < 0 {
			t.SelectRows(targetRow, targetRow)
			objc.Msg(t.View, "scrollRowToVisible:", int64(targetRow))

			return true
		}

		curRow := min(max(int(objc.Send[int64](t.View, "selectedRow")), 0), rows-1)
		t.setCellRange(cellRange{
			anchorRow: curRow,
			focusRow:  targetRow,
			anchor:    col,
			focus:     col,
			active:    true,
		})
		t.revealFocus()

		return true
	}

	r, ok := t.sanitizeActiveCell(rows)
	if !ok {
		t.SelectRows(targetRow, targetRow)
		objc.Msg(t.View, "scrollRowToVisible:", int64(targetRow))

		return true
	}

	r.focusRow = targetRow
	if !extend {
		r.anchorRow, r.anchor = r.focusRow, r.focus
	}

	t.setCellRange(r)
	t.revealFocus()

	return true
}

// JumpColEdge jumps to the first (when !end) or last (when end) selectable
// column (0/$), or scrolls horizontally on row-only tables, optionally
// extending the selection rectangle.
func (t *Table) JumpColEdge(end, extend bool) bool {
	if t == nil || t.View == objc.Nil {
		return false
	}

	rows := t.Rows()
	if rows == 0 {
		return false
	}

	if !t.opts.CellSelection {
		return t.scrollHorizEdge(end)
	}

	targetCol := t.firstSelectable()
	if end {
		targetCol = t.lastSelectable()
	}

	if targetCol < 0 {
		return t.scrollHorizEdge(end)
	}

	if !t.cellSel.active {
		curRow := min(max(int(objc.Send[int64](t.View, "selectedRow")), 0), rows-1)
		anchorCol := targetCol
		if extend {
			anchorCol = t.firstSelectable()
		}

		t.setCellRange(cellRange{
			anchorRow: curRow,
			focusRow:  curRow,
			anchor:    anchorCol,
			focus:     targetCol,
			active:    true,
		})
		t.revealFocus()

		return true
	}

	r, ok := t.sanitizeActiveCell(rows)
	if !ok {
		return t.scrollHorizEdge(end)
	}

	r.focus = targetCol
	if !extend {
		r.anchorRow, r.anchor = r.focusRow, r.focus
	}

	t.setCellRange(r)
	t.revealFocus()

	return true
}

// PageMove moves vertically by halfPages half-viewports (Ctrl+D / Ctrl+U),
// keeping the target visible and optionally extending the cell selection.
func (t *Table) PageMove(halfPages int, extend bool) bool {
	if t == nil || t.View == objc.Nil || halfPages == 0 {
		return false
	}

	rows := t.Rows()
	if rows == 0 {
		return false
	}

	step := max(visibleTableRows(t.View)/2, 1)
	delta := clampDelta(halfPages, step, rows)

	return t.StepCell(delta, 0, extend)
}

// CollapseCellSelection collapses a multi-cell selection rectangle back to its
// focus cell. It is a no-op when cell selection is inactive or already a
// single cell.
func (t *Table) CollapseCellSelection() {
	if t == nil || t.View == objc.Nil || !t.opts.CellSelection || !t.cellSel.active {
		return
	}

	r := t.cellSel
	if r.anchorRow == r.focusRow && r.anchor == r.focus {
		return
	}

	r.anchorRow, r.anchor = r.focusRow, r.focus
	t.setCellRange(r)
	t.revealFocus()
}

// EnsureActiveCell ensures a 1x1 active cell selection at the current focus
// cell (or the current row and first selectable column when whole rows were
// selected) without advancing to the next column.
func (t *Table) EnsureActiveCell() bool {
	if t == nil || t.View == objc.Nil || !t.opts.CellSelection {
		return false
	}

	rows := t.Rows()
	if rows == 0 {
		return false
	}

	if t.cellSel.active {
		if r, ok := t.sanitizeActiveCell(rows); ok {
			r.anchorRow, r.anchor = r.focusRow, r.focus
			t.setCellRange(r)
			t.revealFocus()

			return true
		}
	}

	col := t.firstSelectable()
	if col < 0 {
		return false
	}

	curRow := min(max(int(objc.Send[int64](t.View, "selectedRow")), 0), rows-1)
	if t.rowSel.active {
		curRow = min(max(t.rowSel.focus, 0), rows-1)
	}

	t.setCellRange(cellRange{
		anchorRow: curRow,
		focusRow:  curRow,
		anchor:    col,
		focus:     col,
		active:    true,
	})
	t.revealFocus()

	return true
}

// StartRowVisual enters whole-row visual selection (V) anchored at the current
// focus row.
func (t *Table) StartRowVisual() bool {
	if t == nil || t.View == objc.Nil {
		return false
	}

	rows := t.Rows()
	if rows == 0 {
		return false
	}

	curRow := min(max(int(objc.Send[int64](t.View, "selectedRow")), 0), rows-1)
	if t.cellSel.active {
		curRow = min(max(t.cellSel.focusRow, 0), rows-1)
	} else if t.rowSel.active {
		curRow = min(max(t.rowSel.focus, 0), rows-1)
	}

	t.wholeRows()
	t.rowSel = rowRange{anchor: curRow, focus: curRow, active: true}
	t.SelectRows(curRow, curRow)
	objc.Msg(t.View, "scrollRowToVisible:", int64(curRow))

	return true
}

// StepRowVisual moves the focus end of a whole-row visual selection by dRow.
func (t *Table) StepRowVisual(dRow int) bool {
	if t == nil || t.View == objc.Nil {
		return false
	}

	rows := t.Rows()
	if rows == 0 {
		return false
	}

	if !t.rowSel.active && !t.StartRowVisual() {
		return false
	}

	anchor := min(max(t.rowSel.anchor, 0), rows-1)
	focus := min(max(t.rowSel.focus+dRow, 0), rows-1)
	t.rowSel = rowRange{anchor: anchor, focus: focus, active: true}
	t.wholeRows()
	t.SelectRows(min(anchor, focus), max(anchor, focus))
	objc.Msg(t.View, "scrollRowToVisible:", int64(focus))

	return true
}

// JumpRowVisual jumps the focus end of a whole-row visual selection to row.
func (t *Table) JumpRowVisual(row int) bool {
	if t == nil || t.View == objc.Nil {
		return false
	}

	rows := t.Rows()
	if rows == 0 {
		return false
	}

	if !t.rowSel.active && !t.StartRowVisual() {
		return false
	}

	anchor := min(max(t.rowSel.anchor, 0), rows-1)
	focus := min(max(row, 0), rows-1)
	t.rowSel = rowRange{anchor: anchor, focus: focus, active: true}
	t.wholeRows()
	t.SelectRows(min(anchor, focus), max(anchor, focus))
	objc.Msg(t.View, "scrollRowToVisible:", int64(focus))

	return true
}

// JumpRowEdgeVisual jumps the focus end of a whole-row visual selection to the
// first (!end) or last (end) row.
func (t *Table) JumpRowEdgeVisual(end bool) bool {
	if t == nil || t.View == objc.Nil {
		return false
	}

	rows := t.Rows()
	if rows == 0 {
		return false
	}

	if end {
		return t.JumpRowVisual(rows - 1)
	}

	return t.JumpRowVisual(0)
}

// PageMoveRowVisual steps the focus end of a whole-row visual selection by
// halfPages half-viewports.
func (t *Table) PageMoveRowVisual(halfPages int) bool {
	if t == nil || t.View == objc.Nil || halfPages == 0 {
		return false
	}

	rows := t.Rows()
	if rows == 0 {
		return false
	}

	step := max(visibleTableRows(t.View)/2, 1)
	delta := clampDelta(halfPages, step, rows)

	return t.StepRowVisual(delta)
}

// RowVisualActive reports whether whole-row visual selection (V) is active.
func (t *Table) RowVisualActive() bool {
	return t != nil && t.rowSel.active
}

// CollapseRowVisual exits whole-row visual selection back to its focus row.
func (t *Table) CollapseRowVisual() {
	if t == nil || t.View == objc.Nil || !t.rowSel.active {
		return
	}

	focus := t.rowSel.focus
	t.rowSel = rowRange{}

	if rows := t.Rows(); rows > 0 {
		focus = min(max(focus, 0), rows-1)
		t.SelectRows(focus, focus)
		objc.Msg(t.View, "scrollRowToVisible:", int64(focus))
	}
}

// ActiveCell returns the focused 0-based row (-1 if none) and selectable column
// ID ("" if none) for keyboard actions and context menus.
func (t *Table) ActiveCell() (row int, colID string) {
	if t == nil || t.View == objc.Nil {
		return -1, ""
	}

	rows := t.Rows()
	if rows == 0 {
		return -1, ""
	}

	if t.opts.CellSelection && t.cellSel.active {
		row = min(max(t.cellSel.focusRow, 0), rows-1)
		if t.selectable(t.cellSel.focus) {
			colID = t.displayColumnID(t.cellSel.focus)
		}

		return row, colID
	}

	if t.rowSel.active {
		row = min(max(t.rowSel.focus, 0), rows-1)
	} else {
		row = int(objc.Send[int64](t.View, "selectedRow"))
	}

	if col := t.firstSelectable(); col >= 0 {
		colID = t.displayColumnID(col)
	}

	return row, colID
}

// PopUpContextMenu opens opts.Menu for the active row and column anchored at
// that cell in the table view.
func (t *Table) PopUpContextMenu() bool {
	if t == nil || t.View == objc.Nil || t.opts.Menu == nil {
		return false
	}

	row, colID := t.ActiveCell()
	items := t.opts.Menu(row, colID)
	if len(items) == 0 {
		return false
	}

	pt := Point{X: 16, Y: 16}
	if row >= 0 && row < t.Rows() {
		objc.Msg(t.View, "scrollRowToVisible:", int64(row))
		rr := objc.Send[Rect](t.View, "rectOfRow:", int64(row))
		x := rr.Origin.X + 24
		if colID != "" {
			if ci := int(objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(colID))); ci >= 0 {
				objc.Msg(t.View, "scrollColumnToVisible:", int64(ci))
				cr := objc.Send[Rect](t.View, "rectOfColumn:", int64(ci))
				x = cr.Origin.X + 8
			}
		}

		pt = Point{X: x, Y: rr.Origin.Y + rr.Size.Height}
	}

	PopUpMenuAt(t.View, pt, items)

	return true
}

// PopUpColumnHeaderMenu opens opts.HeaderMenu for the active column anchored at
// its column header cell.
func (t *Table) PopUpColumnHeaderMenu() bool {
	if t == nil || t.View == objc.Nil || t.opts.HeaderMenu == nil {
		return false
	}

	colIdx := t.firstSelectable()
	if t.opts.CellSelection && t.cellSel.active && t.selectable(t.cellSel.focus) {
		colIdx = t.cellSel.focus
	}

	if colIdx < 0 {
		return false
	}

	colID := t.displayColumnID(colIdx)
	if colID == "" {
		return false
	}

	items := t.opts.HeaderMenu(colID)
	if len(items) == 0 {
		return false
	}

	objc.Msg(t.View, "scrollColumnToVisible:", int64(colIdx))
	if header := objc.Msg(t.View, "headerView"); header != objc.Nil {
		hr := objc.Send[Rect](header, "headerRectOfColumn:", int64(colIdx))
		PopUpMenuAt(header, Point{X: hr.Origin.X + 4, Y: hr.Origin.Y + hr.Size.Height}, items)

		return true
	}

	cr := objc.Send[Rect](t.View, "rectOfColumn:", int64(colIdx))
	PopUpMenuAt(t.View, Point{X: cr.Origin.X + 4, Y: 4}, items)

	return true
}

// selectionDidChange follows a change of the selected rows: OnSelect, and
// the cell rectangle is kept only while the rows still hold its focus row
// (any other change selects whole rows).
func (t *Table) selectionDidChange() {
	if t.quietSelection {
		return
	}

	selectionChanges++

	if t.opts.OnSelect != nil {
		// Run after AppKit finishes delivering the selection change.
		t.later(func() { t.opts.OnSelect(t.SelectedRows()) })
	}

	if !t.opts.CellSelection || t.cellTracking || !t.cellSel.active {
		return
	}

	if !objc.Send[bool](t.View, "isRowSelected:", int64(t.cellSel.focusRow)) {
		t.wholeRows()
	}
}

// selectionChanges counts the selection changes tables were told of
// (tests).
var selectionChanges int

// cellSelected reports whether a cell view's cell is selected: its row is,
// and in a cell selection its column too.
func cellSelected(row, cell objc.ID) bool {
	if row == objc.Nil || !objc.Send[bool](row, "isSelected") {
		return false
	}

	t, ok := rowTable(row)
	if !ok || !t.opts.CellSelection || !t.cellSel.active {
		return true
	}

	col := int(objc.Send[int64](t.View, "columnForView:", cell))
	lo, hi := t.cellSel.colSpan()

	return col >= lo && col <= hi
}

// SelectedColumns returns the IDs of a cell selection's columns in display
// order (row header and hidden columns left out), or nil when the
// selection is whole rows.
func (t *Table) SelectedColumns() []string {
	if !t.opts.CellSelection || !t.cellSel.active {
		return nil
	}

	lo, hi := t.cellSel.colSpan()

	var ids []string

	for i := lo; i <= hi; i++ {
		if t.selectable(i) {
			ids = append(ids, t.displayColumnID(i))
		}
	}

	return ids
}

// SelectCells selects the rectangle from (anchorRow, anchor) to
// (focusRow, focus), columns by ID (tests and smoke checks).
func (t *Table) SelectCells(anchorRow int, anchor string, focusRow int, focus string) {
	a := int(objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(anchor)))
	f := int(objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(focus)))

	if !t.opts.CellSelection || a < 0 || f < 0 {
		return
	}

	t.setCellRange(cellRange{anchorRow: anchorRow, focusRow: focusRow, anchor: a, focus: f, active: true})
}
