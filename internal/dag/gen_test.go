package dag

import (
	"math/rand/v2"
	"testing"
)

// testCase is a generated graph with one view of it.
type testCase struct {
	nodes []Node
	edges []Edge
	in    Input
}

func rng(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, 0x646167)) }

// flatDAG is n top-level nodes with up to fanIn inputs each, from a random
// topological rank: mostly near ranks, some far (long edges), and about
// one node in ten isolated.
func flatDAG(r *rand.Rand, n, fanIn int) ([]Node, []Edge) {
	nodes := make([]Node, n)
	rank := r.Perm(n) // node at each rank
	var edges []Edge

	for i := range nodes {
		nodes[i] = Node{Parent: -1, Key: uint64(i + 1)}
	}

	for at := 1; at < n; at++ {
		if r.IntN(10) == 0 {
			continue
		}

		for range r.IntN(fanIn + 1) {
			from := at - 1 - r.IntN(min(at, 6))
			if r.IntN(8) == 0 {
				from = r.IntN(at)
			}

			edges = append(edges, Edge{From: int32(rank[from]), To: int32(rank[at])})
		}
	}

	return nodes, edges
}

// compound is n nodes nested in pre-order (each group's members follow it
// contiguously) up to maxDepth levels, with random Lanes groups. With
// acyclic set, every edge runs from a lower to a higher index, so no level
// gets a cycle after lifting; otherwise directions are random.
func compound(r *rand.Rand, n, m, maxDepth int, acyclic bool) ([]Node, []Edge) {
	nodes := make([]Node, n)
	var open []int32

	for i := range nodes {
		for len(open) > 0 && r.IntN(4) == 0 {
			open = open[:len(open)-1]
		}

		parent := int32(-1)
		if len(open) > 0 {
			parent = open[len(open)-1]
		}

		nodes[i] = Node{Parent: parent, Key: uint64(r.Uint32())}
		if len(open) < maxDepth-1 && r.IntN(5) == 0 {
			if r.IntN(4) == 0 {
				nodes[i].Flags = Lanes
			}

			open = append(open, int32(i))
		}
	}

	edges := make([]Edge, 0, m)
	for range m {
		a, b := int32(r.IntN(n)), int32(r.IntN(n))
		if acyclic && a > b {
			a, b = b, a
		}

		edges = append(edges, Edge{From: a, To: b})
	}

	return nodes, edges
}

// randomInput gives random sizes (a title size for groups), insets and
// spacing.
func randomInput(r *rand.Rand, n int, dir Dir) Input {
	in := Input{
		Dir:     dir,
		Spacing: Spacing{NodeGap: float64(r.IntN(40)), LayerGap: float64(r.IntN(60)), Margin: float64(r.IntN(30))},
		Sizes:   make([]Size, n),
		Insets:  make([]Insets, n),
	}

	for i := range n {
		in.Sizes[i] = Size{W: 20 + r.Float64()*200, H: 10 + r.Float64()*80}
		in.Insets[i] = Insets{Top: r.Float64() * 30, Left: r.Float64() * 10, Bottom: r.Float64() * 10, Right: r.Float64() * 10}
	}

	return in
}

// uniform gives every node the plan's node size and spacing.
func uniform(n int, dir Dir) Input {
	in := Input{Dir: dir, Spacing: Spacing{NodeGap: 36, LayerGap: 56, Margin: 24}, Sizes: make([]Size, n)}
	for i := range in.Sizes {
		in.Sizes[i] = Size{190, 58}
	}

	return in
}

func randomCompoundCase(seed uint64, acyclic bool) testCase {
	r := rng(seed)
	n := 1 + r.IntN(120)
	nodes, edges := compound(r, n, r.IntN(2*n+1), 1+r.IntN(6), acyclic)
	in := randomInput(r, n, Dir(r.IntN(2)))
	in.Collapsed = randomCollapsed(r, n)

	return testCase{nodes, edges, in}
}

// randomCollapsed collapses about one node in four (leaves ignore it).
func randomCollapsed(r *rand.Rand, n int) []bool {
	c := make([]bool, n)
	for i := range c {
		c[i] = r.IntN(4) == 0
	}

	return c
}

func mustGraph(t testing.TB, nodes []Node, edges []Edge) *Graph {
	t.Helper()

	g, err := NewGraph(nodes, edges)
	if err != nil {
		t.Fatal(err)
	}

	return g
}

func mustLayout(t testing.TB, g *Graph, in Input) Layout {
	t.Helper()

	l, err := g.Layout(in)
	if err != nil {
		t.Fatal(err)
	}

	return l
}
