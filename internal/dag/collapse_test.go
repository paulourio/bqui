package dag

import (
	"fmt"
	"reflect"
	"testing"
)

// projected builds by hand the graph a collapsed layout should equal: the
// hidden nodes removed, collapsed groups turned into leaves, and every
// edge end moved to the shown node that stands for it. Edges keep their
// input positions, so Route.First stays comparable. Parents come from g,
// after depth capping. It returns the new graph's nodes, edges and input,
// and each old node's new index (-1 when hidden).
func projected(g *Graph, c testCase) ([]Node, []Edge, Input, []int32) {
	n := len(c.nodes)
	idx, rep := make([]int32, n), make([]int32, n)
	shown, open := make([]bool, n), make([]bool, n)

	var nodes []Node

	in := c.in
	in.Sizes, in.Insets, in.Collapsed = nil, nil, nil

	for i, nd := range c.nodes {
		p := g.Parent(int32(i))
		shown[i] = p < 0 || (shown[p] && open[p])
		open[i] = !c.in.Collapsed[i]
		idx[i], rep[i] = -1, int32(i)

		if !shown[i] {
			rep[i] = rep[p]
			if shown[p] {
				rep[i] = p
			}

			continue
		}

		nd.Parent = -1
		if p >= 0 {
			nd.Parent = idx[p]
		}

		idx[i] = int32(len(nodes))
		nodes = append(nodes, nd)
		in.Sizes = append(in.Sizes, c.in.Sizes[i])
		in.Insets = append(in.Insets, insetsOf(c.in, int32(i)))
	}

	edges := make([]Edge, len(c.edges))
	for e, ed := range c.edges {
		edges[e] = Edge{idx[rep[ed.From]], idx[rep[ed.To]]}
	}

	return nodes, edges, in, idx
}

// TestCollapseProjection checks that collapsing groups lays out exactly
// like a graph built without their members, with their edges rewired to
// the groups, on pre-order graphs and on arbitrary nesting past MaxDepth.
func TestCollapseProjection(t *testing.T) {
	t.Parallel()

	for seed := range uint64(300) {
		checkProjection(t, fmt.Sprintf("seed %d", seed), randomCompoundCase(seed, seed%2 == 0))
	}

	for seed := range uint64(600) {
		checkProjection(t, fmt.Sprintf("arbitrary seed %d", seed), arbitraryCase(seed))
	}
}

func checkProjection(t *testing.T, name string, c testCase) {
	t.Helper()

	g := mustGraph(t, c.nodes, c.edges)
	got := mustLayout(t, g, c.in)
	checkLayout(t, name, g, c.in, got)

	pn, pe, pin, idx := projected(g, c)
	want := mustLayout(t, mustGraph(t, pn, pe), pin)

	if got.Width != want.Width || got.Height != want.Height || got.Stats != want.Stats {
		t.Fatalf("%s: size or stats %v×%v %+v, projected %v×%v %+v", name, got.Width, got.Height, got.Stats, want.Width, want.Height, want.Stats)
	}

	for i, j := range idx {
		if j < 0 {
			if got.Layer[i] != -1 || got.Order[i] != -1 || got.Rects[i] != (Rect{}) {
				t.Fatalf("%s: hidden node %d has layer %d order %d rect %+v", name, i, got.Layer[i], got.Order[i], got.Rects[i])
			}

			continue
		}

		if got.Rects[i] != want.Rects[j] || got.Layer[i] != want.Layer[j] || got.Order[i] != want.Order[j] {
			t.Fatalf("%s: node %d at %+v, projected node %d at %+v", name, i, got.Rects[i], j, want.Rects[j])
		}
	}

	if len(got.Routes) != len(want.Routes) {
		t.Fatalf("%s: %d routes, projected %d", name, len(got.Routes), len(want.Routes))
	}

	for k, r := range got.Routes {
		w := want.Routes[k]
		if idx[r.From] != w.From || idx[r.To] != w.To || r.A != w.A || r.B != w.B || r.First != w.First || r.Count != w.Count || r.Back != w.Back {
			t.Fatalf("%s: route %+v, projected %+v", name, r, w)
		}
	}
}

// TestToggleReusesGraph lays out one Graph with every group expanded,
// which orders every level, then collapses and expands groups at random
// on it. Each toggle must take every ordering it needs from the cache
// (hits grow by the levels it lays out, misses not at all), allocate no
// more than the fully expanded layout, leave the Graph unchanged, and
// equal a fresh Graph's layout. A toggle that rebuilt the graph or its
// levels allocates more and fails. Not parallel: AllocsPerRun counts
// every goroutine's allocations.
func TestToggleReusesGraph(t *testing.T) {
	for seed := range uint64(40) {
		c := arbitraryCase(seed)
		g := mustGraph(t, c.nodes, c.edges)
		pristine := mustGraph(t, c.nodes, c.edges)
		cache := NewCache()

		c.in.Collapsed = nil
		cachedLayout(t, g, c.in, cache)
		expanded := testing.AllocsPerRun(5, func() { _, _ = g.Layout(c.in, cache) })

		r := rng(seed + 1000)
		for step := range 10 {
			c.in.Collapsed = randomCollapsed(r, len(c.nodes))
			before := cache.Stats()
			got := cachedLayout(t, g, c.in, cache)

			if s := cache.Stats(); s.Misses != before.Misses || s.Hits != before.Hits+nonTrivial(g, got) {
				t.Fatalf("seed %d step %d: cache %+v then %+v, want %d more hits and no miss", seed, step, before, s, nonTrivial(g, got))
			}

			if a := testing.AllocsPerRun(5, func() { _, _ = g.Layout(c.in, cache) }); a > expanded {
				t.Fatalf("seed %d step %d: a toggle allocates %v times, the expanded layout %v", seed, step, a, expanded)
			}

			if want := mustLayout(t, mustGraph(t, c.nodes, c.edges), c.in); !reflect.DeepEqual(got, want) {
				t.Fatalf("seed %d step %d: toggled layout differs from a fresh graph's", seed, step)
			}
		}

		if !reflect.DeepEqual(g, pristine) {
			t.Fatalf("seed %d: Layout changed the Graph", seed)
		}
	}
}
