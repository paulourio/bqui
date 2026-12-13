package lineageview

import (
	"math"

	"github.com/paulourio/bqui/internal/dag"
)

// Capture picks the anchor of a view showing visible of lay: the drawn
// leaf or collapsed box nearest the visible area's top-left corner, else
// the innermost expanded group in view, and its offset from that
// corner. It returns the anchor's key, its
// enclosing group's key (0 at the top level) and the offset; key 0 when
// nothing is in view.
func Capture(sc *Scene, lay *dag.Layout, visible dag.Rect) (key, up uint64, off dag.Point) {
	best, bestD := int32(-1), math.Inf(1)

	for _, i := range lay.NodesIn(visible, nil) {
		r := lay.Rects[i]
		dx, dy := max(r.X, visible.X)-visible.X, max(r.Y, visible.Y)-visible.Y

		if d := dx*dx + dy*dy; d < bestD || d == bestD && i < best {
			best, bestD = i, d
		}
	}

	if best < 0 {
		// No leaf in view (zoomed into a big box, or over a gap): the
		// innermost group in view keeps its place instead.
		for _, g := range lay.GroupsIn(visible, nil) {
			if best < 0 || sc.Depth[g] > sc.Depth[best] || sc.Depth[g] == sc.Depth[best] && g > best {
				best = g
			}
		}
	}

	if best < 0 {
		return 0, 0, dag.Point{}
	}

	if p := sc.D.Parent(best); p >= 0 {
		up = sc.Key(p)
	}

	r := lay.Rects[best]

	return sc.Key(best), up, dag.Point{X: r.X - visible.X, Y: r.Y - visible.Y}
}

// edgeSlop is how close, in layout points, the visible area's top or
// left must be to the drawing's for the view to count as showing that
// edge (Hold).
const edgeSlop = 1

// Hold records in v what a relayout keeps of a view showing visible of
// lay: the anchor (Capture), and which of the drawing's top and left
// edges are in view.
func (v *View) Hold(sc *Scene, lay *dag.Layout, visible dag.Rect) {
	v.Anchor, v.AnchorUp, v.AnchorOff = Capture(sc, lay, visible)
	v.PinTop, v.PinLeft = visible.Y <= edgeSlop, visible.X <= edgeSlop
}

// Restore gives the scroll origin that puts v's anchor at its captured
// offset in lay, clamped to the drawing for a visibleW × visibleH view
// (in layout points). An anchor that is gone, or hidden in a collapsed
// box, falls back to the visible element that stands for it, then to
// its group, then to the origin. A pinned edge (PinTop, PinLeft) stays
// at the origin on its axis whatever the anchor. A view size that is not
// a finite length reads as 0, and a NaN offset as the origin.
func Restore(sc *Scene, lay *dag.Layout, v *View, visibleW, visibleH float64) dag.Point {
	i := shownElem(sc, lay, v.Anchor)
	off := v.AnchorOff

	if i < 0 {
		i = shownElem(sc, lay, v.AnchorUp)
		off = dag.Point{}
	}

	if i < 0 {
		return dag.Point{}
	}

	r := lay.Rects[i]
	at := dag.Point{
		X: clampScroll(r.X-off.X, lay.Width-length(visibleW)),
		Y: clampScroll(r.Y-off.Y, lay.Height-length(visibleH)),
	}

	if v.PinLeft {
		at.X = 0
	}

	if v.PinTop {
		at.Y = 0
	}

	return at
}

// shownElem is the drawn element with key, or the collapsed group that
// hides it; -1 when there is none.
func shownElem(sc *Scene, lay *dag.Layout, key uint64) int32 {
	if key == 0 {
		return -1
	}

	i := sc.Index(key)
	for i >= 0 && !lay.Visible(i) {
		i = sc.D.Parent(i)
	}

	return i
}

// Fit sizes the canvas for a w × h drawing laid out in direction dir and
// shown in a visibleW × visibleH view (layout points). The canvas is at
// least the view, so a click anywhere on the view's background lands on
// the canvas. Where the view is wider than a top-to-bottom drawing, or
// taller than a left-to-right one, the drawing is centred across its
// layers; along the layers it starts at the top or left edge. off is the
// drawing's origin on the canvas, in whole points so lines stay sharp.
// A size that is negative, NaN or infinite reads as 0.
func Fit(w, h, visibleW, visibleH float64, dir dag.Dir) (size dag.Size, off dag.Point) {
	w, h, visibleW, visibleH = length(w), length(h), length(visibleW), length(visibleH)
	size = dag.Size{W: max(w, visibleW), H: max(h, visibleH)}

	if dir == dag.TopToBottom {
		off.X = math.Floor((size.W - w) / 2)
	} else {
		off.Y = math.Floor((size.H - h) / 2)
	}

	return size, off
}

// length is x when it is a finite length (≥ 0), else 0.
func length(x float64) float64 {
	if x >= 0 && !math.IsInf(x, 1) {
		return x
	}

	return 0
}

// usableScale reports a finite positive scale.
func usableScale(s float64) bool { return s > 0 && !math.IsInf(s, 1) }

// clampScroll keeps a scroll coordinate within [0, hi] (0 when hi < 0:
// the drawing is smaller than the view).
func clampScroll(x, hi float64) float64 {
	if !(x > 0) || !(hi > 0) { // NaN too
		return 0
	}

	return min(x, hi)
}
