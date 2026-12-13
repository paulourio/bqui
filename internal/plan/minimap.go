package plan

import "math"

// Minimap is the geometry of a scaled-down overview of a laid-out graph:
// map coordinates start at the overview's top-left corner, document
// coordinates at the graph's.
type Minimap struct {
	// Scale maps document lengths to map lengths.
	Scale float64
	// Width and Height are the overview's size, padding included.
	Width, Height float64
	// Pad is the margin around the scaled graph.
	Pad float64
	// docW and docH are the graph's size.
	docW, docH float64
}

// Rect is an axis-aligned rectangle (origin at its top-left corner).
type Rect struct{ X, Y, W, H float64 }

// NewMinimap fits a docW × docH graph into at most maxW × maxH, keeping its
// aspect ratio, with pad on every side. A graph smaller than the box is
// never enlarged. An empty graph or box, or a size that is NaN or
// infinite, gives the zero Minimap.
func NewMinimap(docW, docH, maxW, maxH, pad float64) Minimap {
	for _, v := range [...]float64{docW, docH, maxW, maxH, pad} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return Minimap{}
		}
	}

	innerW, innerH := maxW-2*pad, maxH-2*pad
	if docW <= 0 || docH <= 0 || innerW <= 0 || innerH <= 0 {
		return Minimap{}
	}

	s := min(innerW/docW, innerH/docH, 1)

	return Minimap{Scale: s, Width: docW*s + 2*pad, Height: docH*s + 2*pad, Pad: pad, docW: docW, docH: docH}
}

// ToMap converts a document point to map coordinates.
func (m Minimap) ToMap(p Point) Point {
	return Point{X: m.Pad + p.X*m.Scale, Y: m.Pad + p.Y*m.Scale}
}

// ToMapRect converts a document rectangle to map coordinates.
func (m Minimap) ToMapRect(r Rect) Rect {
	o := m.ToMap(Point{X: r.X, Y: r.Y})

	return Rect{X: o.X, Y: o.Y, W: r.W * m.Scale, H: r.H * m.Scale}
}

// ToDoc converts a map point to document coordinates.
func (m Minimap) ToDoc(p Point) Point {
	if m.Scale <= 0 {
		return Point{}
	}

	return Point{X: (p.X - m.Pad) / m.Scale, Y: (p.Y - m.Pad) / m.Scale}
}

// Viewport is the visible document rectangle in map coordinates, cut to
// the graph.
func (m Minimap) Viewport(visible Rect) Rect {
	x0, y0 := max(visible.X, 0), max(visible.Y, 0)
	x1, y1 := min(visible.X+visible.W, m.docW), min(visible.Y+visible.H, m.docH)

	return m.ToMapRect(Rect{X: x0, Y: y0, W: max(x1-x0, 0), H: max(y1-y0, 0)})
}

// PanTo returns the visible area's new document origin that centers it on
// the map point p, kept inside the graph.
func (m Minimap) PanTo(p Point, visibleW, visibleH float64) Point {
	c := m.ToDoc(p)

	return Point{
		X: min(max(c.X-visibleW/2, 0), max(m.docW-visibleW, 0)),
		Y: min(max(c.Y-visibleH/2, 0), max(m.docH-visibleH, 0)),
	}
}

// Overflows reports whether a visible document rectangle misses part of a
// docW × docH graph (the minimap is worth showing). Sub-point differences
// from rounding do not count.
func Overflows(docW, docH float64, visible Rect) bool {
	const slack = 0.5

	return visible.X > slack || visible.Y > slack ||
		visible.X+visible.W < docW-slack || visible.Y+visible.H < docH-slack
}

// ScaledOrigin is the visible area's document origin after the graph is
// laid out again ratio times larger (ratio < 1: smaller): the same point
// of the graph stays at the top left, kept inside the new docW × docH
// graph so that shrinking it while scrolled to the far edge does not
// leave blank space past it.
func ScaledOrigin(origin Point, ratio, docW, docH, visibleW, visibleH float64) Point {
	return Point{
		X: min(max(origin.X*ratio, 0), max(docW-visibleW, 0)),
		Y: min(max(origin.Y*ratio, 0), max(docH-visibleH, 0)),
	}
}
