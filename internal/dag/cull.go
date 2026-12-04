package dag

import (
	"cmp"
	"math"
	"slices"
	"sort"
)

// cullIndex finds what meets a rectangle without a pass over every node.
type cullIndex struct {
	leaves []int32   // shown leaves and collapsed groups, by layer-axis start
	starts []float64 // layer-axis start of each entry of leaves
	span   float64   // largest layer-axis extent among leaves
	groups []int32   // shown expanded groups, outer first (depth, then index)
	depth  []uint8   // the graph's nesting depth of each node, shared
}

// buildCull indexes the shown nodes of a finished layout.
func (p *placer) buildCull() {
	idx := &p.out.cull
	idx.depth = p.g.depth

	for i := range p.g.n {
		switch {
		case !p.shown[i]:
		case p.expanded[i]:
			idx.groups = append(idx.groups, i)
		default:
			idx.leaves = append(idx.leaves, i)
			idx.span = max(idx.span, p.ext[i].l)
		}
	}

	start := func(i int32) float64 { l0, _ := p.out.layerSpan(p.out.Rects[i]); return l0 }

	slices.SortFunc(idx.leaves, func(a, b int32) int {
		if c := cmp.Compare(start(a), start(b)); c != 0 {
			return c
		}

		return cmp.Compare(a, b)
	})

	idx.starts = make([]float64, len(idx.leaves))
	for k, i := range idx.leaves {
		idx.starts[k] = start(i)
	}

	slices.SortStableFunc(idx.groups, func(a, b int32) int { return cmp.Compare(p.g.depth[a], p.g.depth[b]) })
}

// layerSpan is r's interval along the layer axis.
func (l *Layout) layerSpan(r Rect) (lo, hi float64) {
	if l.Dir == LeftToRight {
		return r.X, r.X + r.W
	}

	return r.Y, r.Y + r.H
}

// meets reports whether two rectangles share a point, edges included.
func meets(a, b Rect) bool {
	return a.X <= b.X+b.W && b.X <= a.X+a.W && a.Y <= b.Y+b.H && b.Y <= a.Y+a.H
}

// Visible reports whether node i is drawn: false inside a collapsed group.
func (l *Layout) Visible(i int32) bool { return l.Layer[i] >= 0 }

// NodesIn appends to dst the visible leaves and collapsed groups that meet
// r, ordered by their start along the layer axis. It allocates nothing
// when dst has room. r must be finite: an infinite r such as
// {-Inf, -Inf, +Inf, +Inf} meets nothing, since -Inf + Inf is NaN.
func (l *Layout) NodesIn(r Rect, dst []int32) []int32 {
	for k, end := l.leafRange(r); k < end; k++ {
		if i := l.cull.leaves[k]; meets(r, l.Rects[i]) {
			dst = append(dst, i)
		}
	}

	return dst
}

// leafRange bounds the leaves whose layer-axis interval may meet r's.
func (l *Layout) leafRange(r Rect) (from, end int) {
	idx := &l.cull
	lo, hi := l.layerSpan(r)
	// starts[k]+span, not lo-span: the same sum meets() compares, so a
	// point on a leaf's far edge is not lost to rounding.
	from = sort.Search(len(idx.starts), func(k int) bool { return idx.starts[k]+idx.span >= lo })
	end = sort.Search(len(idx.starts), func(k int) bool { return idx.starts[k] > hi })

	return max(from, 0), max(end, from)
}

// GroupsIn appends to dst the visible expanded groups that meet r, outer
// groups first. It allocates nothing when dst has room.
func (l *Layout) GroupsIn(r Rect, dst []int32) []int32 {
	for _, g := range l.cull.groups {
		if meets(r, l.Rects[g]) {
			dst = append(dst, g)
		}
	}

	return dst
}

// RoutesIn appends to dst the indices of the routes whose A–B bounding
// box meets r. A curve drawn between A and B with control points inside
// that box stays inside it; the caller inflates r by the stroke width. It
// allocates nothing when dst has room.
func (l *Layout) RoutesIn(r Rect, dst []int32) []int32 {
	for k, rt := range l.Routes {
		box := Rect{min(rt.A.X, rt.B.X), min(rt.A.Y, rt.B.Y), math.Abs(rt.A.X - rt.B.X), math.Abs(rt.A.Y - rt.B.Y)}
		if meets(r, box) {
			dst = append(dst, i32(k))
		}
	}

	return dst
}

// Hit returns the innermost visible element containing p, edges
// included: a leaf or a collapsed group, else the deepest expanded group
// (its title bar and padding belong to it), or -1 on empty canvas. Where
// rectangles touch at p, the deeper element wins, and between elements
// of one depth, leaves and groups alike, the larger node index wins. The
// package defines no paint order: a view whose clicks must reach what it
// shows on top paints the elements of each depth in node index order. It
// allocates nothing: a binary search finds the leaves near p along the
// layer axis, and the groups are scanned deepest first, stopping above
// the depth already found.
func (l *Layout) Hit(p Point) int32 {
	at, best := Rect{X: p.X, Y: p.Y}, int32(-1)

	for k, end := l.leafRange(at); k < end; k++ {
		if i := l.cull.leaves[k]; meets(at, l.Rects[i]) {
			best = l.inner(best, i)
		}
	}

	for _, g := range slices.Backward(l.cull.groups) {
		if best >= 0 && l.cull.depth[g] < l.cull.depth[best] {
			break
		}

		if meets(at, l.Rects[g]) {
			best = l.inner(best, g)
		}
	}

	return best
}

// inner applies Hit's tie rule: the deeper node, then the larger index.
func (l *Layout) inner(a, b int32) int32 {
	if a < 0 {
		return b
	}

	da, db := l.cull.depth[a], l.cull.depth[b]
	if db > da || (db == da && b > a) {
		return b
	}

	return a
}
