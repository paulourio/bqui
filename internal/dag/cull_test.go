package dag

import (
	"fmt"
	"math"
	"slices"
	"testing"
)

// bruteCull answers NodesIn, GroupsIn, RoutesIn and Hit by scanning
// everything.
func bruteCull(g *Graph, l Layout, r Rect) (nodes, groups, routes []int32) {
	for i := range g.n {
		if !l.Visible(i) || !meets(r, l.Rects[i]) {
			continue
		}

		if g.group[i] && l.Visible(g.kidsOf(i)[0]) {
			groups = append(groups, i)
		} else {
			nodes = append(nodes, i)
		}
	}

	for k, rt := range l.Routes {
		box := Rect{min(rt.A.X, rt.B.X), min(rt.A.Y, rt.B.Y), math.Abs(rt.A.X - rt.B.X), math.Abs(rt.A.Y - rt.B.Y)}
		if meets(r, box) {
			routes = append(routes, int32(k))
		}
	}

	return nodes, groups, routes
}

func bruteHit(g *Graph, l Layout, p Point) int32 {
	hit, depth := int32(-1), uint8(0)

	for i := range g.n {
		r := l.Rects[i]
		if l.Visible(i) && p.X >= r.X && p.X <= r.X+r.W && p.Y >= r.Y && p.Y <= r.Y+r.H && g.depth[i] >= depth {
			hit, depth = i, g.depth[i]
		}
	}

	return hit
}

func sorted(s []int32) []int32 { return slices.Sorted(slices.Values(s)) }

func TestCull(t *testing.T) {
	t.Parallel()

	for seed := range uint64(60) {
		c := randomCompoundCase(seed, false)
		g := mustGraph(t, c.nodes, c.edges)
		l := mustLayout(t, g, c.in)
		r := rng(seed + 500)
		name := fmt.Sprintf("seed %d", seed)

		var nodes, groups, routes []int32

		for range 20 { // 1,200 rectangles and points in all
			q := Rect{r.Float64() * l.Width, r.Float64() * l.Height, r.Float64() * l.Width / 3, r.Float64() * l.Height / 3}
			wn, wg, wr := bruteCull(g, l, q)
			nodes, groups, routes = l.NodesIn(q, nodes[:0]), l.GroupsIn(q, groups[:0]), l.RoutesIn(q, routes[:0])

			if !slices.Equal(sorted(nodes), wn) || !slices.Equal(sorted(groups), wg) || !slices.Equal(routes, wr) {
				t.Fatalf("%s rect %+v: nodes %v groups %v routes %v, want %v %v %v", name, q, nodes, groups, routes, wn, wg, wr)
			}

			if !slices.IsSortedFunc(nodes, func(a, b int32) int { return cmpStart(l, a, b) }) {
				t.Fatalf("%s: NodesIn not ordered along the layer axis", name)
			}

			// A random point, and two corners of a random node, where
			// rectangles touch.
			c := l.Rects[r.IntN(len(l.Rects))]
			for _, p := range []Point{{r.Float64() * l.Width, r.Float64() * l.Height}, {c.X, c.Y}, {c.X + c.W, c.Y + c.H}} {
				if got, want := l.Hit(p), bruteHit(g, l, p); got != want {
					t.Fatalf("%s: Hit(%v) = %d, want %d", name, p, got, want)
				}
			}
		}
	}
}

func cmpStart(l Layout, a, b int32) int {
	x, _ := l.layerSpan(l.Rects[a])
	y, _ := l.layerSpan(l.Rects[b])

	switch {
	case x < y:
		return -1
	case x > y:
		return 1
	default:
		return 0
	}
}

func TestCullAllocs(t *testing.T) {
	b := lineageGraph(rng(4), 40, 10)
	g := mustGraph(t, b.nodes, b.edges)
	in := lineageInput(b)
	clear(in.Collapsed)
	l := mustLayout(t, g, in)

	view := Rect{l.Width / 3, 0, 1200, 800}
	dst := make([]int32, 0, g.Len()+len(l.Routes))

	allocs := testing.AllocsPerRun(100, func() {
		dst = l.NodesIn(view, dst[:0])
		dst = l.GroupsIn(view, dst[:0])
		dst = l.RoutesIn(view, dst[:0])
		l.Hit(Point{view.X + 100, 300})
	})

	if allocs != 0 {
		t.Errorf("%v allocations per query round with a sized dst", allocs)
	}

	if len(l.NodesIn(view, nil)) == 0 {
		t.Error("the view should hold nodes")
	}
}
