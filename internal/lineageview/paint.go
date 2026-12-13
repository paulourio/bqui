package lineageview

import (
	"math"
	"slices"
	"unsafe"

	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
)

// Paint lists what to draw in one dirty rectangle, in drawing order:
// the expanded groups (frames, lanes, expanded boxes), then the routes,
// then the leaves and collapsed boxes. Groups and leaves are each sorted
// by depth, then by element index, which is the order dag.Hit breaks
// ties in, so the element a click reaches is the one drawn on top. Its
// slices are reused from one PaintList to the next.
type Paint struct {
	Groups, Leaves, Routes []int32
	// Back marks elements that a hidden Back route points at and that
	// carry no ↻ of their own; the canvas badges them ↻.
	Back []bool

	// The routes between two lanes of laneScene's layout whose routes
	// start at laneKey (laneLen of them), and the lane table they came
	// from: reused until the scene or the layout changes.
	laneRoutes []int32
	lane       []int32
	laneScene  *Scene
	laneKey    *dag.Route
	laneLen    int
}

// routeSlop inflates the dirty rectangle for routes: half the widest
// stroke plus the arrow head.
const routeSlop = 4

// PaintList fills p for dirty in lay. It allocates only to grow p.
func PaintList(sc *Scene, lay *dag.Layout, dirty dag.Rect, p *Paint) {
	p.Groups = lay.GroupsIn(dirty, p.Groups[:0])
	p.Leaves = lay.NodesIn(dirty, p.Leaves[:0])

	byDepth := func(a, b int32) int {
		if da, db := sc.Depth[a], sc.Depth[b]; da != db {
			return int(da) - int(db)
		}

		return int(a - b)
	}

	slices.SortFunc(p.Groups, byDepth)
	slices.SortFunc(p.Leaves, byDepth)

	wide := dag.Rect{X: dirty.X - routeSlop, Y: dirty.Y - routeSlop, W: dirty.W + 2*routeSlop, H: dirty.H + 2*routeSlop}
	p.Routes = p.Routes[:0]

	// The ends' box holds every route but one between two lanes, whose
	// elbow runs past it: those few are checked again with routeBox.
	p.Routes = lay.RoutesIn(wide, p.Routes)
	p.Routes = slices.DeleteFunc(p.Routes, func(k int32) bool { return lay.Routes[k].Back })
	n := len(p.Routes)

	for _, k := range p.laneRoutesOf(sc, lay) {
		if !meets(wide, endsBox(lay.Routes[k])) && meets(wide, routeBox(sc, lay, lay.Routes[k])) {
			p.Routes = append(p.Routes, k)
		}
	}

	if len(p.Routes) > n {
		slices.Sort(p.Routes) // in route order, as drawn
	}

	p.Back = BackTargets(sc, lay, p.Back)
}

// laneRoutesOf lists the routes of lay that join two lanes (and are no
// Back route), worked out once per scene and layout and kept in p.
func (p *Paint) laneRoutesOf(sc *Scene, lay *dag.Layout) []int32 {
	key := unsafe.SliceData(lay.Routes)
	if p.laneScene == sc && p.laneKey == key && p.laneLen == len(lay.Routes) {
		return p.laneRoutes
	}

	p.lane = sc.lanes(p.lane)
	p.laneRoutes = p.laneRoutes[:0]

	for k, rt := range lay.Routes {
		if la, lb := p.lane[rt.From], p.lane[rt.To]; !rt.Back && la >= 0 && lb >= 0 && la != lb {
			p.laneRoutes = append(p.laneRoutes, int32(k))
		}
	}

	p.laneScene, p.laneKey, p.laneLen = sc, key, len(lay.Routes)

	return p.laneRoutes
}

// routeBox bounds what route rt draws: its ends' box, and for a Lane
// route the elbow too, which runs past the lanes it joins (up to the far
// side of the frame that holds them).
func routeBox(sc *Scene, lay *dag.Layout, rt dag.Route) dag.Rect {
	box := endsBox(rt)

	la, lb, ok := sc.siblingLanes(rt)
	if !ok {
		return box
	}

	far := laneFar(lay, la, lb)
	if f := sc.D.Parent(la); f >= 0 && int(f) < len(lay.Rects) {
		far = max(far, end(lay.Rects[f], lay.Dir))
	}

	if lay.Dir == dag.TopToBottom {
		box.W = max(box.W, far-box.X)
	} else {
		box.H = max(box.H, far-box.Y)
	}

	return box
}

// endsBox is the box of route rt's two ends, which holds its curve.
func endsBox(rt dag.Route) dag.Rect {
	return dag.Rect{X: min(rt.A.X, rt.B.X), Y: min(rt.A.Y, rt.B.Y), W: math.Abs(rt.A.X - rt.B.X), H: math.Abs(rt.A.Y - rt.B.Y)}
}

// meets reports whether a and b overlap, edges included.
func meets(a, b dag.Rect) bool {
	return a.X <= b.X+b.W && b.X <= a.X+a.W && a.Y <= b.Y+b.H && b.Y <= a.Y+a.H
}

// end is r's far side on the order axis of a layout in direction dir:
// its right side top to bottom, its bottom left to right.
func end(r dag.Rect, dir dag.Dir) float64 {
	if dir == dag.TopToBottom {
		return r.X + r.W
	}

	return r.Y + r.H
}

// laneFar is the far side on the order axis of lanes la and lb.
func laneFar(lay *dag.Layout, la, lb int32) float64 {
	return max(end(lay.Rects[la], lay.Dir), end(lay.Rects[lb], lay.Dir))
}

// siblingLanes are the lanes a Lane route joins (EdgeStyle).
func (sc *Scene) siblingLanes(r dag.Route) (la, lb int32, ok bool) {
	if EdgeStyle(sc, r) != Lane {
		return -1, -1, false
	}

	return sc.laneOf(r.From), sc.laneOf(r.To), true
}

// BackTargets marks the elements a Back route ends at, unless the node
// already carries ↻ (FlagLoop): the canvas draws ↻ there instead of an
// edge running against the layers.
func BackTargets(sc *Scene, lay *dag.Layout, dst []bool) []bool {
	dst = slices.Grow(dst[:0], sc.Len())[:sc.Len()]
	clear(dst)

	for _, r := range lay.Routes {
		if !r.Back {
			continue
		}

		if n := sc.Node(r.To); n == nil || n.Flags&lineage.FlagLoop == 0 {
			dst[r.To] = true
		}
	}

	return dst
}

// ShowText reports whether labels are drawn at magnification mag and
// interface scale scale: not when they would be under 5 pt on screen.
func ShowText(mag, scale float64) bool { return TitleSize*scale*mag >= 5 }

// Style is how a route is drawn.
type Style uint8

// Route styles.
const (
	Plain    Style = iota
	Version        // table or temp version to its next version: dashed
	Dynamic        // into or out of a dynamic box: grey dashed
	Lane           // between sibling lanes: a dashed elbow outside them
	Variable       // out of a script variable's version: dashed, in the variable colour
)

// EdgeStyle is route r's style.
func EdgeStyle(sc *Scene, r dag.Route) Style {
	a, b := sc.Node(r.From), sc.Node(r.To)

	switch {
	case a != nil && a.Kind == lineage.KindVar:
		return Variable
	case a != nil && a.Kind == lineage.KindDynamic || b != nil && b.Kind == lineage.KindDynamic:
		return Dynamic
	case a != nil && b != nil && isTable(a.Kind) && isTable(b.Kind):
		return Version
	}

	la, lb := sc.laneOf(r.From), sc.laneOf(r.To)
	if la >= 0 && lb >= 0 && la != lb && sc.D.Parent(la) == sc.D.Parent(lb) {
		return Lane
	}

	return Plain
}

func isTable(k lineage.NodeKind) bool { return k == lineage.KindTable || k == lineage.KindTemp }

// laneOf is the innermost lane holding element i, or -1.
func (sc *Scene) laneOf(i int32) int32 {
	for i = sc.D.Parent(i); i >= 0; i = sc.D.Parent(i) {
		if sc.IsLane(i) {
			return i
		}
	}

	return -1
}

// lanes maps each element to the innermost lane holding it, or -1, in
// dst (reused); parents come before their members.
func (sc *Scene) lanes(dst []int32) []int32 {
	out := slices.Grow(dst[:0], sc.D.Len())[:sc.D.Len()]

	for i := range out {
		switch p := sc.D.Parent(int32(i)); {
		case p < 0:
			out[i] = -1
		case sc.IsLane(p):
			out[i] = p
		default:
			out[i] = out[p]
		}
	}

	return out
}

// curveSteps is how many segments approximate one route's curve.
const curveSteps = 16

// Curve appends to dst the points of a route's curve from a to b: a cubic
// whose control points sit halfway along the layer axis, so the curve
// leaves and enters its nodes square to their sides.
func Curve(a, b dag.Point, dir dag.Dir, dst []dag.Point) []dag.Point {
	c1, c2 := dag.Point{X: (a.X + b.X) / 2, Y: a.Y}, dag.Point{X: (a.X + b.X) / 2, Y: b.Y}
	if dir == dag.TopToBottom {
		c1, c2 = dag.Point{X: a.X, Y: (a.Y + b.Y) / 2}, dag.Point{X: b.X, Y: (a.Y + b.Y) / 2}
	}

	for k := range curveSteps + 1 {
		t := float64(k) / curveSteps
		u := 1 - t
		w0, w1, w2, w3 := u*u*u, 3*u*u*t, 3*u*t*t, t*t*t
		dst = append(dst, dag.Point{
			X: w0*a.X + w1*c1.X + w2*c2.X + w3*b.X,
			Y: w0*a.Y + w1*c1.Y + w2*c2.Y + w3*b.Y,
		})
	}

	return dst
}

// Arrow is the open arrow head at b, pointing along the layer axis: one
// wing end, the tip and the other wing end, as a polyline.
func Arrow(b dag.Point, dir dag.Dir, size float64) [3]dag.Point {
	if dir == dag.TopToBottom {
		return [3]dag.Point{{X: b.X - size/2, Y: b.Y - size}, b, {X: b.X + size/2, Y: b.Y - size}}
	}

	return [3]dag.Point{{X: b.X - size, Y: b.Y - size/2}, b, {X: b.X - size, Y: b.Y + size/2}}
}

// LaneElbow is Lane route rt's path in lay: out of its start across the
// order axis to out past the far side of both lanes it joins, along to
// its end's level, and into its end, so the run between the levels lies
// outside every lane it joins. out is at most the frame inset
// (GeomAt(s).Inset): PaintList culls up to the frame's far side.
func LaneElbow(sc *Scene, lay *dag.Layout, rt dag.Route, out float64) []dag.Point {
	la, lb, ok := sc.siblingLanes(rt)
	if !ok {
		return Elbow(rt.A, rt.B, lay.Dir, out)
	}

	at := laneFar(lay, la, lb) + out
	a, b := rt.A, rt.B

	if lay.Dir == dag.TopToBottom {
		return []dag.Point{a, {X: at, Y: a.Y}, {X: at, Y: b.Y}, b}
	}

	return []dag.Point{a, {X: a.X, Y: at}, {X: b.X, Y: at}, b}
}

// Elbow is a Lane route's path from its two ends alone: out of a across
// the order axis by out, along to b's level, and into b. It knows no
// lane, so the run can cross the lane of the end farther along the order
// axis; LaneElbow runs outside both.
func Elbow(a, b dag.Point, dir dag.Dir, out float64) []dag.Point {
	if dir == dag.TopToBottom {
		x := max(a.X, b.X) + out

		return []dag.Point{a, {X: x, Y: a.Y}, {X: x, Y: b.Y}, b}
	}

	y := max(a.Y, b.Y) + out

	return []dag.Point{a, {X: a.X, Y: y}, {X: b.X, Y: y}, b}
}
