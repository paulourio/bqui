package dag

import (
	"fmt"
	"reflect"
	"testing"
)

// projected builds by hand the graph a collapsed layout should equal: the
// hidden nodes removed, collapsed groups turned into leaves, and every
// edge end moved to the shown node that stands for it. Edges keep their
// input positions, so Route.First stays comparable. It returns the new
// graph's nodes, edges and input, and each old node's new index (-1 when
// hidden).
func projected(c testCase) ([]Node, []Edge, Input, []int32) {
	n := len(c.nodes)
	idx, rep := make([]int32, n), make([]int32, n)
	shown, open := make([]bool, n), make([]bool, n)

	var nodes []Node

	in := c.in
	in.Sizes, in.Insets, in.Collapsed = nil, nil, nil

	for i, nd := range c.nodes {
		p := nd.Parent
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

		if p >= 0 {
			nd.Parent = idx[p]
		}

		idx[i] = int32(len(nodes))
		nodes = append(nodes, nd)
		in.Sizes = append(in.Sizes, c.in.Sizes[i])
		in.Insets = append(in.Insets, c.in.Insets[i])
	}

	edges := make([]Edge, len(c.edges))
	for e, ed := range c.edges {
		edges[e] = Edge{idx[rep[ed.From]], idx[rep[ed.To]]}
	}

	return nodes, edges, in, idx
}

// TestCollapseProjection checks that collapsing groups lays out exactly
// like a graph built without their members, with their edges rewired to
// the groups.
func TestCollapseProjection(t *testing.T) {
	t.Parallel()

	for seed := range uint64(300) {
		c := randomCompoundCase(seed, seed%2 == 0)
		g := mustGraph(t, c.nodes, c.edges)
		got := mustLayout(t, g, c.in)
		name := fmt.Sprintf("seed %d", seed)
		checkLayout(t, name, g, c.in, got)

		pn, pe, pin, idx := projected(c)
		pg := mustGraph(t, pn, pe)
		want := mustLayout(t, pg, pin)

		if got.Width != want.Width || got.Height != want.Height || got.Stats.Levels != want.Stats.Levels ||
			got.Stats.Crossings != want.Stats.Crossings || got.Stats.Back != want.Stats.Back {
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
}

// TestExpandNoRebuild toggles groups on one Graph and compares each view
// with a fresh Graph laid out in the same state.
func TestExpandNoRebuild(t *testing.T) {
	t.Parallel()

	for seed := range uint64(40) {
		c := randomCompoundCase(seed, false)
		g := mustGraph(t, c.nodes, c.edges)
		r := rng(seed + 1000)

		for step := range 8 {
			c.in.Collapsed = randomCollapsed(r, len(c.nodes))
			got := mustLayout(t, g, c.in)
			want := mustLayout(t, mustGraph(t, c.nodes, c.edges), c.in)

			if !reflect.DeepEqual(got, want) {
				t.Fatalf("seed %d step %d: toggled layout differs from a fresh graph's", seed, step)
			}
		}
	}
}
