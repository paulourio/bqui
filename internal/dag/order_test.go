package dag

import (
	"slices"
	"testing"
)

func bruteCrossings(segs []Segment) int {
	n := 0

	for i := range segs {
		for j := i + 1; j < len(segs); j++ {
			a, b := segs[i], segs[j]
			if a.Layer == b.Layer && (a.A-b.A)*(a.B-b.B) < 0 {
				n++
			}
		}
	}

	return n
}

func TestCrossingsMatchesPairCount(t *testing.T) {
	t.Parallel()

	r := rng(1)

	for c := range 2000 {
		segs := make([]Segment, r.IntN(80))
		span := int32(1 + r.IntN(8)) // small ranges force ties in A and B

		for i := range segs {
			segs[i] = Segment{Layer: r.Int32N(3), A: r.Int32N(span), B: r.Int32N(span)}
		}

		orig := slices.Clone(segs)
		if got, want := Crossings(segs), bruteCrossings(segs); got != want {
			t.Fatalf("case %d: %d crossings, want %d", c, got, want)
		}

		if !slices.Equal(segs, orig) {
			t.Fatal("Crossings changed its input")
		}
	}
}

func TestOrderTrivialLevels(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		nodes []Node
		edges []Edge
	}{
		{"lanes", []Node{{Parent: -1, Flags: Lanes}, {Parent: 0}, {Parent: 0}, {Parent: 0}}, []Edge{{3, 1}, {2, 1}}},
		{"one member", []Node{{Parent: -1}, {Parent: 0}}, nil},
		{"no edges", []Node{{Parent: -1}, {Parent: -1}, {Parent: -1}}, nil},
	}

	for _, c := range cases {
		g := mustGraph(t, c.nodes, c.edges)
		cache := NewCache()
		l := cachedLayout(t, g, uniform(len(c.nodes), TopToBottom), cache)

		if s := cache.Stats(); s != (CacheStats{}) {
			t.Errorf("%s: trivial levels touched the cache: %+v", c.name, s)
		}

		for _, s := range append([]int32{g.n}, g.kids...) {
			if s < g.n && !g.group[s] {
				continue
			}

			for i, k := range g.kidsOf(s) {
				if l.Layer[k] != 0 || l.Order[k] != int32(i) {
					t.Errorf("%s: member %d at layer %d order %d, want 0 and %d", c.name, k, l.Layer[k], l.Order[k], i)
				}
			}
		}

		if l.Stats.Crossings != 0 {
			t.Errorf("%s: %d crossings", c.name, l.Stats.Crossings)
		}
	}
}

// TestLayering checks the longest-path layering and that the result
// depends only on the level's edges, never on geometry or direction.
func TestLayering(t *testing.T) {
	t.Parallel()

	for seed := range uint64(200) {
		r := rng(seed)
		n := 2 + r.IntN(60)
		nodes, edges := flatDAG(r, n, 4)
		g := mustGraph(t, nodes, edges)

		want := make([]int32, n)
		for changed := true; changed; { // relax to the longest path
			changed = false

			for _, e := range edges {
				if want[e.To] < want[e.From]+1 {
					want[e.To], changed = want[e.From]+1, true
				}
			}
		}

		a := mustLayout(t, g, uniform(n, TopToBottom))
		b := mustLayout(t, g, randomInput(r, n, LeftToRight))

		if !slices.Equal(a.Layer, want) || !slices.Equal(a.Layer, b.Layer) || !slices.Equal(a.Order, b.Order) {
			t.Fatalf("seed %d: layers %v, want %v", seed, a.Layer, want)
		}

		if a.Stats.Crossings != b.Stats.Crossings || a.Stats.Crossings != flatCrossings(g, a) {
			t.Fatalf("seed %d: crossings %d %d", seed, a.Stats.Crossings, b.Stats.Crossings)
		}
	}
}

// TestSweepCrossings checks the count the sweeps minimise, on each of its
// paths (a comparison sort up to smallLevel edges, counting sorts above,
// and no sort for edges already in order), against the brute-force pair
// count, on random orderings of the layers of random levels with long and
// backward edges.
func TestSweepCrossings(t *testing.T) {
	t.Parallel()

	for seed := range uint64(300) {
		r := rng(seed + 7000)
		k := 2 + r.IntN(300)
		_, edges := flatDAG(r, k, 1+r.IntN(4))

		pairs := make([]int32, 0, 2*len(edges))
		for _, e := range edges {
			pairs = append(pairs, e.From, e.To)
		}

		if r.IntN(3) == 0 && len(pairs) > 0 { // a backward edge
			pairs = append(pairs, pairs[1], pairs[0])
		}

		o := newOrderer(k, len(pairs)/2)
		o.adjacency(k, pairs)
		nl := o.assignLayers(k)
		o.bucket(k, nl)

		for round := range 6 {
			for j := range nl {
				row := o.lay[o.lstart[j]:o.lstart[j+1]]
				r.Shuffle(len(row), func(a, b int) { row[a], row[b] = row[b], row[a] })
			}

			o.refreshPos(0, nl)

			if round%2 == 1 { // edges listed in order: the path with no sort
				sortPairs(o, pairs)
			}

			segs := make([]Segment, 0, len(pairs)/2)
			for i := 0; i < len(pairs); i += 2 {
				u, v := pairs[i], pairs[i+1]
				segs = append(segs, Segment{o.layer[u], o.pos[u], o.pos[v]})
			}

			if got, want := o.crossings(k, pairs), bruteCrossings(segs); got != want {
				t.Fatalf("seed %d, %d members, %d edges: %d crossings, want %d", seed, k, len(segs), got, want)
			}
		}
	}
}

// sortPairs orders the edge pairs by their source's place in lay, then
// by their target's position.
func sortPairs(o *orderer, pairs []int32) {
	key := func(i int) [2]int32 {
		u, v := pairs[2*i], pairs[2*i+1]
		return [2]int32{o.lstart[o.layer[u]] + o.pos[u], o.pos[v]}
	}

	idx := make([]int, len(pairs)/2)
	for i := range idx {
		idx[i] = i
	}

	slices.SortFunc(idx, func(a, b int) int {
		ka, kb := key(a), key(b)
		if ka[0] != kb[0] {
			return int(ka[0] - kb[0])
		}

		return int(ka[1] - kb[1])
	})

	sorted := make([]int32, 0, len(pairs))
	for _, i := range idx {
		sorted = append(sorted, pairs[2*i], pairs[2*i+1])
	}

	copy(pairs, sorted)
}

// flatCrossings counts a flat layout's crossings over its level edges.
func flatCrossings(g *Graph, l Layout) int {
	var segs []Segment

	for i := 0; i < len(g.lvl); i += 2 {
		u, v := g.lvl[i], g.lvl[i+1]
		segs = append(segs, Segment{l.Layer[u], l.Order[u], l.Order[v]})
	}

	return bruteCrossings(segs)
}
