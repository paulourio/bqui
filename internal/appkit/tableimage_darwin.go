//go:build darwin

package appkit

import (
	"math"

	"github.com/paulourio/bqui/internal/objc"
)

// VisibleImage is a picture of the table as it shows: the column titles
// over the rows in view, cut to where the columns and rows end, so the
// empty space past the last column or row is left out. A row partly
// scrolled out of view is left out too, unless no whole row is in view;
// a column partly in view shows the part in view. size is in points
// (zero: nothing in view). draw draws the picture at the origin of the
// current flipped context (RenderImage's), on the table's background
// and without the selection highlight; it captures the views as they
// are when it runs. Main thread; cost proportional to the rows in view.
func (t *Table) VisibleImage() (size Size, draw func()) {
	a := t.visibleArea()
	if a.width <= 0 || a.headerH+a.rows.Size.Height <= 0 {
		return Size{}, func() {}
	}

	size = Size{Width: a.width, Height: a.headerH + a.rows.Size.Height}

	return size, func() {
		FillRect(MakeRect(0, 0, size.Width, size.Height), objc.Msg(t.View, "backgroundColor"))

		t.withoutSelection(a.first, a.last, func() {
			if a.headerH > 0 {
				drawViewPart(a.header, a.headerRect, MakeRect(0, 0, a.width, a.headerH))
			}

			if a.rows.Size.Height > 0 {
				drawViewPart(t.View, a.rows, MakeRect(0, a.headerH, a.width, a.rows.Size.Height))
				// The vertical lines are not the table's subviews.
				t.fillGridLines(a.rows, func(r Rect) Rect {
					return MakeRect(r.Origin.X-a.rows.Origin.X, r.Origin.Y-a.rows.Origin.Y+a.headerH, r.Size.Width, r.Size.Height)
				})
			}
		})
	}
}

// visibleArea is the part of the table VisibleImage draws: rows, in the
// table's coordinates, holds table rows first to last (none when last <
// first); headerRect, in the header view's, the column titles above
// them.
type visibleArea struct {
	width, headerH float64
	header         objc.ID
	headerRect     Rect
	rows           Rect
	first, last    int
}

func (t *Table) visibleArea() visibleArea {
	vis := objc.Send[Rect](t.View, "visibleRect")
	a := visibleArea{first: 0, last: -1}

	// A header floating over the rows (scroll view content insets) hides
	// the rows under it.
	a.header = objc.Msg(t.View, "headerView")
	if a.header != objc.Nil && !objc.Send[bool](a.header, "isHiddenOrHasHiddenAncestor") {
		hb := objc.Send[Rect](a.header, "bounds")
		a.headerH = hb.Size.Height

		in := objc.Send[Rect](a.header, "convertRect:toView:", hb, t.View)
		if bottom := min(in.Origin.Y+in.Size.Height, maxY(vis)); bottom > vis.Origin.Y {
			vis.Size.Height -= bottom - vis.Origin.Y
			vis.Origin.Y = bottom
		}
	}

	right := 0.0
	for i := range objc.Send[int64](t.View, "numberOfColumns") {
		right = max(right, maxX(objc.Send[Rect](t.View, "rectOfColumn:", i)))
	}

	x0 := vis.Origin.X
	a.width = min(maxX(vis), right) - x0

	if a.width <= 0 {
		return visibleArea{last: -1}
	}

	if a.header != objc.Nil && a.headerH > 0 {
		// The header scrolls with the table: map the left edge across.
		hx := objc.Send[Rect](t.View, "convertRect:toView:", MakeRect(x0, vis.Origin.Y, a.width, 1), a.header).Origin.X
		a.headerRect = MakeRect(hx, objc.Send[Rect](a.header, "bounds").Origin.Y, a.width, a.headerH)
	}

	a.rows = MakeRect(x0, vis.Origin.Y, a.width, 0)

	n := objc.Send[int64](t.View, "numberOfRows")
	if n == 0 {
		return a
	}

	y0, y1 := vis.Origin.Y, min(maxY(vis), maxY(objc.Send[Rect](t.View, "rectOfRow:", n-1)))
	if y1 <= y0 {
		return a
	}

	first := objc.Send[int64](t.View, "rowAtPoint:", Point{X: x0, Y: y0})
	last := objc.Send[int64](t.View, "rowAtPoint:", Point{X: x0, Y: math.Nextafter(y1, y0)})

	if first < 0 || last < first {
		return a
	}

	rowRect := func(r int64) Rect { return objc.Send[Rect](t.View, "rectOfRow:", r) }

	const slack = 0.5 // points: a row cut by less still counts as whole

	if rowRect(first).Origin.Y < y0-slack && first < last {
		first++
	}

	if maxY(rowRect(last)) > y1+slack && last > first {
		last--
	}

	y0, y1 = max(y0, rowRect(first).Origin.Y), min(y1, maxY(rowRect(last)))
	a.rows = MakeRect(x0, y0, a.width, y1-y0)
	a.first, a.last = int(first), int(last)

	return a
}

// withoutSelection runs fn with the row views of rows first to last shown
// unselected, then selects again those that were: a picture of the
// results is not about the rows the user last clicked. The table's
// selection does not change, so no selection callback runs.
func (t *Table) withoutSelection(first, last int, fn func()) {
	var selected []objc.ID

	for r := first; r <= last; r++ {
		rv := objc.Msg(t.View, "rowViewAtRow:makeIfNecessary:", int64(r), false)
		if rv != objc.Nil && objc.Send[bool](rv, "isSelected") {
			objc.Msg(rv, "setSelected:", false)
			selected = append(selected, rv)
		}
	}

	defer func() {
		for _, rv := range selected {
			objc.Msg(rv, "setSelected:", true)
		}
	}()

	fn()
}

// drawViewPart draws the part src of view v (and its subviews), in v's
// coordinates, into dst of the current flipped context.
func drawViewPart(v objc.ID, src, dst Rect) {
	rep := objc.Msg(v, "bitmapImageRepForCachingDisplayInRect:", src)
	if rep == objc.Nil {
		return
	}

	objc.Msg(v, "cacheDisplayInRect:toBitmapImageRep:", src, rep)
	objc.Msg(rep, "drawInRect:fromRect:operation:fraction:respectFlipped:hints:",
		dst, Rect{}, uint64(nsCompositingOperationSourceOver), 1.0, true, objc.Nil)
}

func maxX(r Rect) float64 { return r.Origin.X + r.Size.Width }
func maxY(r Rect) float64 { return r.Origin.Y + r.Size.Height }
