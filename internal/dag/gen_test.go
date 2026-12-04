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

// anyParents is n nodes whose parents are arbitrary earlier nodes, not
// pre-order: a group's members need not follow it contiguously. Nesting
// reaches maxDepth levels, past MaxDepth when maxDepth is larger, and
// about one node in six has Lanes.
func anyParents(r *rand.Rand, n, maxDepth int) []Node {
	nodes := make([]Node, n)
	depth := make([]int, n)

	for i := range nodes {
		p := int32(-1)
		if i > 0 && r.IntN(3) != 0 {
			if p = int32(r.IntN(i)); depth[p] >= maxDepth {
				p = -1
			}
		}

		depth[i] = 1
		if p >= 0 {
			depth[i] = depth[p] + 1
		}

		nodes[i] = Node{Parent: p, Key: uint64(r.Uint32())}
		if r.IntN(6) == 0 {
			nodes[i].Flags = Lanes
		}
	}

	return nodes
}

// arbitraryCase is a graph from anyParents with nesting up to 21 levels,
// random edges (cycles included) and a random collapsed set; one case in
// three has no gaps and no insets, so rectangles touch everywhere.
func arbitraryCase(seed uint64) testCase {
	r := rng(seed ^ 0xabcdef)
	n := 1 + r.IntN(150)
	nodes := anyParents(r, n, 4+r.IntN(18))

	edges := make([]Edge, r.IntN(3*n+1))
	for i := range edges {
		edges[i] = Edge{int32(r.IntN(n)), int32(r.IntN(n))}
	}

	in := randomInput(r, n, Dir(r.IntN(2)))
	if r.IntN(3) == 0 {
		in.Spacing, in.Insets = Spacing{}, nil
	}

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

	l, err := g.Layout(in, nil)
	if err != nil {
		t.Fatal(err)
	}

	return l
}

// lineage is a lineage-like graph: source tables at the top level, one
// statement box per statement holding its CTEs and a final query, a
// written table per statement that later statements may read, IF frames
// (Lanes) with one lane per branch, and loop frames.
type lineage struct {
	nodes []Node
	edges []Edge
	boxes []int32 // statement box of each statement
}

func (b *lineage) add(parent int32, key uint64, f Flags) int32 {
	b.nodes = append(b.nodes, Node{Parent: parent, Key: key, Flags: f})

	return int32(len(b.nodes) - 1)
}

func lineageGraph(r *rand.Rand, stmts, ctes int) *lineage {
	b := &lineage{}

	var tables []int32
	for i := range stmts/2 + 2 {
		tables = append(tables, b.add(-1, 1_000_000+uint64(i), 0))
	}

	for s := 0; s < stmts; {
		switch {
		case s+2 <= stmts && r.IntN(5) == 0:
			frame := b.add(-1, 2_000_000+uint64(s), Lanes)
			l1, l2 := b.add(frame, 2_100_000+uint64(s), 0), b.add(frame, 2_200_000+uint64(s), 0)
			tables = b.statement(r, l1, s, ctes, tables)
			tables = b.statement(r, l2, s+1, ctes, tables)
			s += 2
		case r.IntN(8) == 0:
			loop := b.add(-1, 3_000_000+uint64(s), 0)
			tables = b.statement(r, loop, s, ctes, tables)
			s++
		default:
			tables = b.statement(r, -1, s, ctes, tables)
			s++
		}
	}

	return b
}

// statement adds box s under parent: ctes CTEs reading tables or earlier
// CTEs, a final query reading the last CTEs, and a written table.
func (b *lineage) statement(r *rand.Rand, parent int32, s, ctes int, tables []int32) []int32 {
	key := 10_000_000 + uint64(s)*1000
	box := b.add(parent, key, 0)
	b.boxes = append(b.boxes, box)

	members := make([]int32, ctes)
	for i := range members {
		members[i] = b.add(box, key+uint64(i)+1, 0)

		for range 1 + r.IntN(2) {
			if i > 0 && r.IntN(2) == 0 {
				b.edges = append(b.edges, Edge{members[r.IntN(i)], members[i]})
			} else {
				b.edges = append(b.edges, Edge{tables[r.IntN(len(tables))], members[i]})
			}
		}
	}

	final := b.add(box, key+999, 0)
	for _, m := range members[max(0, ctes-2):] {
		b.edges = append(b.edges, Edge{m, final})
	}

	written := b.add(-1, 20_000_000+uint64(s), 0)
	b.edges = append(b.edges, Edge{final, written})

	return append(tables, written)
}

// lineageSizes are the lineage benchmark shapes: statements × CTEs.
var lineageSizes = []struct {
	name        string
	stmts, ctes int
}{{"S", 1, 3}, {"M", 10, 5}, {"L", 40, 10}}

// lineageInput lays a lineage graph out left to right with the boxes
// collapsed and frames and lanes expanded.
func lineageInput(b *lineage) Input {
	n := len(b.nodes)
	in := Input{
		Dir:       LeftToRight,
		Spacing:   Spacing{NodeGap: 16, LayerGap: 48, Margin: 24},
		Sizes:     make([]Size, n),
		Insets:    make([]Insets, n),
		Collapsed: make([]bool, n),
	}

	for i := range n {
		in.Sizes[i] = Size{W: 120 + float64(i%7)*10, H: 28}
		in.Insets[i] = Insets{Top: 24, Left: 8, Bottom: 8, Right: 8}
	}

	for _, box := range b.boxes {
		in.Collapsed[box] = true
	}

	return in
}
