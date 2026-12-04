package dag

import (
	"math/rand/v2"
	"testing"
)

// planShape is the Execution graph fixture's 13 stages and 12 edges, by
// stage position.
func planShape() ([]Node, []Edge) {
	nodes := make([]Node, 13)
	for i := range nodes {
		nodes[i].Parent = -1
	}

	return nodes, []Edge{{0, 2}, {1, 3}, {3, 4}, {2, 5}, {5, 6}, {4, 7}, {7, 8}, {6, 8}, {8, 9}, {9, 10}, {10, 11}, {11, 12}}
}

// syntheticShape is the plan package's crossed test plan: layers of ten,
// each node reading the mirrored node of the layer before.
func syntheticShape(n int) ([]Node, []Edge) {
	nodes := make([]Node, n)

	var edges []Edge

	for i := range nodes {
		nodes[i].Parent = -1
		if i >= 10 {
			edges = append(edges, Edge{int32((i/10-1)*10 + 9 - i%10), int32(i)})
		}
	}

	return nodes, edges
}

// flatN is n top-level nodes and m edges between random ranks.
func flatN(r *rand.Rand, n, m int) ([]Node, []Edge) {
	nodes := make([]Node, n)
	for i := range nodes {
		nodes[i] = Node{Parent: -1, Key: uint64(i)}
	}

	rank := r.Perm(n)
	edges := make([]Edge, m)

	for i := range edges {
		a, b := r.IntN(n), r.IntN(n-1)
		if b >= a {
			b++
		}

		edges[i] = Edge{int32(rank[min(a, b)]), int32(rank[max(a, b)])}
	}

	return nodes, edges
}

func flatNodes(n int) []Node {
	nodes := make([]Node, n)
	for i := range nodes {
		nodes[i] = Node{Parent: -1, Key: uint64(i)}
	}

	return nodes
}

// adversarial shapes: a complete bipartite graph, a star, a chain and one
// wide layer, all near the caps.
func adversarial() map[string][]Edge {
	var bip, star, chain []Edge

	for a := range int32(63) {
		for b := range int32(63) {
			bip = append(bip, Edge{a, 63 + b})
		}
	}

	for i := int32(1); i < MaxNodes; i++ {
		star = append(star, Edge{0, i})
		chain = append(chain, Edge{i - 1, i})
	}

	return map[string][]Edge{"bipartite": bip, "star": star, "chain": chain, "wide": nil}
}

func benchLayout(b *testing.B, nodes []Node, edges []Edge, in Input, c *Cache) {
	b.Helper()

	g := mustGraph(b, nodes, edges)
	if c != nil {
		cachedLayout(b, g, in, c)
	}

	b.ReportAllocs()

	for b.Loop() {
		if _, err := g.Layout(in, c); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLayout(b *testing.B) {
	nodes, edges := planShape()
	b.Run("plan13", func(b *testing.B) { benchLayout(b, nodes, edges, uniform(13, TopToBottom), nil) })

	nodes, edges = syntheticShape(200)
	b.Run("flat200", func(b *testing.B) { benchLayout(b, nodes, edges, uniform(200, TopToBottom), nil) })

	fn, fe := flatN(rng(1), MaxNodes, MaxEdges)
	fin := uniform(MaxNodes, TopToBottom)
	b.Run("flatCap/cold", func(b *testing.B) { benchLayout(b, fn, fe, fin, nil) })
	b.Run("flatCap/warm", func(b *testing.B) { benchLayout(b, fn, fe, fin, NewCache()) })
	b.Run("flatCap/dirSwitch", func(b *testing.B) { benchDirSwitch(b, fn, fe, fin) })

	for i, sz := range lineageSizes {
		lg := lineageGraph(rng(uint64(i)), sz.stmts, sz.ctes)
		in := lineageInput(lg)
		b.Run("lineage"+sz.name+"/cold", func(b *testing.B) { benchLayout(b, lg.nodes, lg.edges, in, nil) })
		b.Run("lineage"+sz.name+"/warm", func(b *testing.B) { benchLayout(b, lg.nodes, lg.edges, in, NewCache()) })
		b.Run("lineage"+sz.name+"/toggle", func(b *testing.B) { benchToggle(b, lg, in) })
	}

	cn, ce := compound(rng(2), MaxNodes, MaxEdges, 8, true)
	cin := randomInput(rng(3), MaxNodes, LeftToRight)
	b.Run("compoundCap/cold", func(b *testing.B) { benchLayout(b, cn, ce, cin, nil) })
	b.Run("compoundCap/warm", func(b *testing.B) { benchLayout(b, cn, ce, cin, NewCache()) })
	b.Run("compoundCap/dirSwitch", func(b *testing.B) { benchDirSwitch(b, cn, ce, cin) })
	b.Run("compoundCap/expandOne", func(b *testing.B) { benchExpandOne(b, cn, ce, cin, topGroups(cn)) })

	lc := lineageGraph(rng(9), 124, 12)
	lin := lineageInput(lc)
	b.Run("lineageCap/cold", func(b *testing.B) { benchLayout(b, lc.nodes, lc.edges, lin, nil) })
	b.Run("lineageCap/warm", func(b *testing.B) { benchLayout(b, lc.nodes, lc.edges, lin, NewCache()) })
	b.Run("lineageCap/dirSwitch", func(b *testing.B) { benchDirSwitch(b, lc.nodes, lc.edges, lin) })
	b.Run("lineageCap/expandOne", func(b *testing.B) { benchExpandOne(b, lc.nodes, lc.edges, lin, lc.boxes) })

	for name, edges := range adversarial() {
		b.Run("adversarial/"+name, func(b *testing.B) {
			benchLayout(b, flatNodes(MaxNodes), edges, uniform(MaxNodes, TopToBottom), nil)
		})
	}
}

// benchDirSwitch alternates the direction with a warm cache: every
// ordering hits and only the geometry runs.
func benchDirSwitch(b *testing.B, nodes []Node, edges []Edge, in Input) {
	g := mustGraph(b, nodes, edges)
	c := NewCache()
	cachedLayout(b, g, in, c)

	b.ReportAllocs()

	for b.Loop() {
		in.Dir ^= 1
		if _, err := g.Layout(in, c); err != nil {
			b.Fatal(err)
		}
	}
}

// benchToggle expands one more box, or collapses it again, on every
// iteration with a shared cache: the cost of a click on a box. Each box's
// first expansion misses; later ones hit.
func benchToggle(b *testing.B, lg *lineage, in Input) {
	g := mustGraph(b, lg.nodes, lg.edges)
	c := NewCache()
	cachedLayout(b, g, in, c)

	b.ReportAllocs()

	i := 0
	for b.Loop() {
		box := lg.boxes[i%len(lg.boxes)]
		in.Collapsed[box] = !in.Collapsed[box]
		i++

		if _, err := g.Layout(in, c); err != nil {
			b.Fatal(err)
		}
	}
}

// topGroups is the top-level nodes of a compound graph, the groups a
// view with everything collapsed shows.
func topGroups(nodes []Node) []int32 {
	var out []int32

	for i, n := range nodes {
		if n.Parent < 0 {
			out = append(out, int32(i))
		}
	}

	return out
}

// benchExpandOne measures expanding one collapsed group whose ordering is
// not cached yet, the cost of the first click on a box: each iteration
// lays the graph out with every candidate collapsed into a new cache
// (untimed), then expands the next candidate that has an ordered level
// (timed). Candidates that are leaves or trivial levels are skipped.
func benchExpandOne(b *testing.B, nodes []Node, edges []Edge, in Input, candidates []int32) {
	g := mustGraph(b, nodes, edges)

	var boxes []int32

	for _, c := range candidates {
		if c < int32(g.Len()) && !trivial(len(g.kidsOf(c)), len(g.edgesOf(c))/2, g.flags[c]) {
			boxes = append(boxes, c)
		}
	}

	if len(boxes) == 0 {
		b.Fatal("no group with an ordered level")
	}

	in.Collapsed = make([]bool, len(nodes))
	for _, c := range boxes {
		in.Collapsed[c] = true
	}

	b.ReportAllocs()

	for i := range b.N {
		b.StopTimer()

		box := boxes[i%len(boxes)]
		c := NewCache()
		cachedLayout(b, g, in, c)
		in.Collapsed[box] = false

		b.StartTimer()

		if _, err := g.Layout(in, c); err != nil {
			b.Fatal(err)
		}

		b.StopTimer()

		in.Collapsed[box] = true

		if c.Stats().Misses == 0 {
			b.Fatal("expanding did not order a new level")
		}

		b.StartTimer()
	}
}

func BenchmarkNewGraph(b *testing.B) {
	fn, fe := flatN(rng(1), MaxNodes, MaxEdges)
	cn, ce := compound(rng(2), MaxNodes, MaxEdges, 8, true)

	lc := lineageGraph(rng(9), 124, 12)

	for name, c := range map[string]testCase{"flatCap": {nodes: fn, edges: fe}, "compoundCap": {nodes: cn, edges: ce}, "lineageCap": {nodes: lc.nodes, edges: lc.edges}} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				if _, err := NewGraph(c.nodes, c.edges); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkCrossings(b *testing.B) {
	r := rng(5)
	segs := make([]Segment, MaxEdges)

	for i := range segs {
		segs[i] = Segment{Layer: r.Int32N(20), A: r.Int32N(100), B: r.Int32N(100)}
	}

	b.Run("4000", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			Crossings(segs)
		}
	})
}

func BenchmarkCull(b *testing.B) {
	cn, ce := compound(rng(2), MaxNodes, MaxEdges, 8, true)
	cin := randomInput(rng(3), MaxNodes, LeftToRight)
	l := mustLayout(b, mustGraph(b, cn, ce), cin)
	view := Rect{l.Width / 2, l.Height / 2, 1200, 800}
	dst := make([]int32, 0, MaxNodes)

	b.Run("NodesIn", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			dst = l.NodesIn(view, dst[:0])
		}
	})

	b.Run("Hit", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			l.Hit(Point{view.X + 600, view.Y + 400})
		}
	})

	// Empty canvas in the margin: no leaf matches, every group is tried.
	b.Run("HitMiss", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			l.Hit(Point{1, 1})
		}
	})
}
