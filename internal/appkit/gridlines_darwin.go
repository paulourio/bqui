//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// Vertical grid lines. AppKit draws a table's vertical grid lines
// (gridStyleMask) with one separator view per column, a subview of the
// table as tall as the table. On every layout pass, which every scroll
// step that brings in rows runs, -[NSTableView _updateSeparatorPositions]
// sorts all of the table's subviews with a comparator that searches the
// separator list, so a frame's cost grows with the column count: on a
// 120-column grid it took about 12% of the main thread while scrolling
// and tripled the slowest small scroll steps.
//
// Grids draw the same lines themselves instead, in one view over the
// scroll view's clip view: above the rows, as AppKit's separators are,
// and below the header, its backdrop and the scrollers. It draws a line
// of the table's grid colour, one point wide, one point left of every
// column after the first, down the part of the table in view, as AppKit
// does. The lines do not move when the grid scrolls down or up, so the
// view redraws only when the grid scrolls sideways or its columns change.

var (
	// gridLinesClass is the lines view. It never takes a click: hitTest:
	// answers nil, so events go to the table under it.
	gridLinesClass = objc.LazyClass("BQUIGridLinesView", "NSView", nil, func() []objc.Method {
		return []objc.Method{
			{Sel: "drawRect:", Fn: func(self objc.ID, _ objc.SEL) {
				gridLinesDraws++
				drawGridLines(self)
			}},
			{Sel: "isFlipped", Fn: func(objc.ID, objc.SEL) bool { return true }},
			{Sel: "hitTest:", Fn: func(objc.ID, objc.SEL) objc.ID { return objc.Nil }},
		}
	})

	// gridScrollClass is a grid's scroll view. NSScrollView lays out only
	// the subviews it knows (tile) and adds its header and backdrop views
	// after the table's own set-up, so the lines view is fitted to the
	// clip view and put back just above it here.
	gridScrollClass = objc.LazyClass("BQUIGridScrollView", "NSScrollView", nil, func() []objc.Method {
		return []objc.Method{
			{Sel: "tile", Fn: func(self objc.ID, cmd objc.SEL) {
				objc.SendSuperOf[objc.ID](self, objc.Cls("NSScrollView"), cmd)
				placeGridLines(self)
			}},
			{Sel: "didAddSubview:", Fn: func(self objc.ID, cmd objc.SEL, sub objc.ID) {
				objc.SendSuperIDs(self, objc.Cls("NSScrollView"), cmd, sub)

				if lines, ok := gridLinesViews.Get(self); ok && sub != lines {
					placeGridLines(self)
				}
			}},
		}
	})

	gridLinesViews objc.Registry[objc.ID] // grid scroll view → its lines view

	// gridLinesDraws counts the lines views' drawRect: calls (tests).
	gridLinesDraws int
)

// windowAbove is NSWindowAbove.
const windowAbove = int64(1)

// newGridScroll returns an autoreleased grid scroll view with its lines
// view.
func newGridScroll() (scroll, lines objc.ID) {
	scroll = objc.Msg(objc.Msg(objc.Msg(gridScrollClass(), "alloc"), "init"), "autorelease")
	lines = objc.Msg(objc.Msg(gridLinesClass(), "alloc"), "init")
	gridLinesViews.Bind(scroll, lines)
	objc.Msg(scroll, "addSubview:", lines) // placed by didAddSubview: once the clip view is in
	objc.Release(lines)                    // the scroll view keeps it
	placeGridLines(scroll)

	return scroll, lines
}

// placeGridLines fits scroll's lines view to its clip view and keeps it
// just above it.
func placeGridLines(scroll objc.ID) {
	lines, ok := gridLinesViews.Get(scroll)
	if !ok {
		return
	}

	clip := objc.Msg(scroll, "contentView")
	if clip == objc.Nil {
		return
	}

	if f := objc.Send[Rect](clip, "frame"); objc.Send[Rect](lines, "frame") != f {
		objc.Msg(lines, "setFrame:", f)
		objc.Msg(lines, "setNeedsDisplay:", true)
	}

	subs := objc.Msg(scroll, "subviews")
	if i := objc.Send[uint64](subs, "indexOfObjectIdenticalTo:", clip); i+1 >= objc.Send[uint64](subs, "count") ||
		objc.Msg(subs, "objectAtIndex:", i+1) != lines {
		objc.Msg(scroll, "addSubview:positioned:relativeTo:", lines, windowAbove, clip)
	}
}

// redrawGridLines redraws the lines after the columns changed.
func (t *Table) redrawGridLines() {
	if t.lines != objc.Nil {
		objc.Msg(t.lines, "setNeedsDisplay:", true)
	}
}

// syncGridLines redraws the lines when the part of the table in view
// moved under them (a sideways scroll, a resize), not when the grid only
// scrolls down or up past them. It runs on every scroll step, so it reads
// only rects without arguments, which the objc bridge returns without
// allocating on arm64; the lines view's own moves come through tile.
func (t *Table) syncGridLines() {
	if t.lines == objc.Nil {
		return
	}

	area := t.gridLinesArea()
	clip := objc.Send[Rect](objc.Msg(t.Scroll, "contentView"), "bounds")

	// The table is the clip view's document, at its origin: the area's
	// top, less the clip view's scroll offset, is where it sits in view.
	key := gridLinesKey{x: area.Origin.X, top: area.Origin.Y - clip.Origin.Y, size: area.Size}

	if key != t.linesKey {
		t.linesKey = key
		objc.Msg(t.lines, "setNeedsDisplay:", true)
	}
}

// gridLinesKey is what the lines view's drawing depends on beyond the
// columns and its own frame: the table's left edge in view, and where and
// how large the part in view is in the clip view.
type gridLinesKey struct {
	x, top float64
	size   Size
}

// gridLinesArea is the part of the table in view, in its coordinates. Its
// visible rect also covers the space above the first row under a header
// that floats over the rows; AppKit's lines stop at the first row.
func (t *Table) gridLinesArea() Rect {
	return intersect(objc.Send[Rect](t.View, "visibleRect"), objc.Send[Rect](t.View, "bounds"))
}

// drawGridLines draws the lines of the table under self.
func drawGridLines(self objc.ID) {
	tv := objc.Msg(objc.Msg(self, "superview"), "documentView")

	t, ok := tableByView.Get(tv)
	if !ok {
		return
	}

	t.fillGridLines(t.gridLinesArea(), func(r Rect) Rect { return objc.Send[Rect](self, "convertRect:fromView:", r, tv) })
}

// fillGridLines fills the vertical grid lines that cross area, a rect in
// the table's coordinates, each mapped by to into the current context.
func (t *Table) fillGridLines(area Rect, to func(Rect) Rect) {
	if area.Size.Width <= 0 || area.Size.Height <= 0 {
		return
	}

	// A line sits one point left of its column, so the column just past
	// the area's right edge may still draw inside it.
	probe := MakeRect(area.Origin.X, area.Origin.Y, area.Size.Width+1, area.Size.Height)

	rng := objc.Send[nsRange](t.View, "columnsInRect:", probe)
	if rng.Length == 0 {
		return
	}

	cols := objc.Msg(t.View, "tableColumns")
	objc.Msg(objc.Msg(t.View, "gridColor"), "setFill")

	for i := max(rng.Location, 1); i < rng.Location+rng.Length; i++ {
		if objc.Send[bool](objc.Msg(cols, "objectAtIndex:", i), "isHidden") {
			continue
		}

		x := objc.Send[Rect](t.View, "rectOfColumn:", int64(i)).Origin.X - 1 //nolint:gosec // a column index
		if x+1 <= area.Origin.X || x >= maxX(area) {
			continue
		}

		objc.Msg(objc.Cls("NSBezierPath"), "fillRect:", to(MakeRect(x, area.Origin.Y, 1, area.Size.Height)))
	}
}

// intersect is the overlap of a and b (empty if none).
func intersect(a, b Rect) Rect {
	x0, y0 := max(a.Origin.X, b.Origin.X), max(a.Origin.Y, b.Origin.Y)
	x1, y1 := min(maxX(a), maxX(b)), min(maxY(a), maxY(b))

	if x1 <= x0 || y1 <= y0 {
		return Rect{}
	}

	return MakeRect(x0, y0, x1-x0, y1-y0)
}
