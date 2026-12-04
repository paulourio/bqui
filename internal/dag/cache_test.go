package dag

import (
	"reflect"
	"slices"
	"sync"
	"testing"
)

func cachedLayout(t testing.TB, g *Graph, in Input, c *Cache) Layout {
	t.Helper()

	l, err := g.Layout(in, c)
	if err != nil {
		t.Fatal(err)
	}

	return l
}

// nonTrivial counts the levels a layout orders for real: the shown
// expanded groups and the top level, less the trivial ones.
func nonTrivial(g *Graph, l Layout) int {
	n := 0

	for s := range g.n + 1 {
		kids := g.kidsOf(s)
		if len(kids) == 0 || l.Layer[kids[0]] < 0 {
			continue
		}

		flags := Flags(0)
		if s < g.n {
			flags = g.flags[s]
		}

		if !trivial(len(kids), len(g.edgesOf(s))/2, flags) {
			n++
		}
	}

	return n
}

func TestCacheHitsMisses(t *testing.T) {
	t.Parallel()

	b := lineageGraph(rng(7), 10, 5)
	g := mustGraph(t, b.nodes, b.edges)
	in := lineageInput(b)
	c := NewCache()

	cold := cachedLayout(t, g, in, c)
	levels := nonTrivial(g, cold)

	if levels < 1 {
		t.Fatalf("no ordered level (%d)", levels)
	}

	want := CacheStats{Misses: levels, Entries: levels}
	if s := c.Stats(); s.Hits != want.Hits || s.Misses != want.Misses || s.Entries != want.Entries {
		t.Fatalf("cold: %+v, want %d misses", s, levels)
	}

	if warm := cachedLayout(t, g, in, c); !reflect.DeepEqual(warm, cold) || c.Stats().Hits != levels {
		t.Fatalf("warm: %+v", c.Stats())
	}

	in.Dir = TopToBottom
	cachedLayout(t, g, in, c)

	if s := c.Stats(); s.Hits != 2*levels || s.Misses != levels || s.Entries != levels {
		t.Fatalf("direction switch: %+v", s)
	}

	const k = 18.0 / 13
	for i := range in.Sizes {
		in.Sizes[i].W *= k
		in.Sizes[i].H *= k
	}

	in.Spacing = Spacing{in.Spacing.NodeGap * k, in.Spacing.LayerGap * k, in.Spacing.Margin * k}
	cachedLayout(t, g, in, c)

	if s := c.Stats(); s.Hits != 3*levels || s.Misses != levels {
		t.Fatalf("new interface size: %+v", s)
	}

	box := b.boxes[0]
	in.Collapsed[box] = false
	cachedLayout(t, g, in, c)

	if s := c.Stats(); s.Misses != levels+1 || s.Hits != 4*levels {
		t.Fatalf("expanding box %d: %+v, want exactly one more miss", box, s)
	}

	// The first CTE now also feeds the final query (box+1 → box+6): only
	// the box's own level changes.
	edges := slices.Concat(b.edges, []Edge{{box + 1, box + 6}})
	g2 := mustGraph(t, b.nodes, edges)
	cachedLayout(t, g2, in, c)

	if s := c.Stats(); s.Misses != levels+2 || s.Hits != 5*levels {
		t.Fatalf("one box edited: %+v, want exactly one more miss", s)
	}
}

// pairGraph is two top-level nodes keyed key and key+1 joined by an edge:
// one ordered level per distinct key.
func pairGraph(t *testing.T, key uint64) *Graph {
	t.Helper()

	return mustGraph(t, []Node{{Parent: -1, Key: key}, {Parent: -1, Key: key + 1}}, []Edge{{0, 1}})
}

func TestCacheEntryCap(t *testing.T) {
	t.Parallel()

	c := NewCache()
	in := uniform(2, TopToBottom)
	graphs := make([]*Graph, MaxCacheEntries+1)

	for i := range graphs {
		graphs[i] = pairGraph(t, uint64(10*i))
	}

	for _, g := range graphs[:MaxCacheEntries] {
		cachedLayout(t, g, in, c)
	}

	cachedLayout(t, graphs[0], in, c) // graph 0 is now the most recently used

	if s := c.Stats(); s.Entries != MaxCacheEntries || s.Evictions != 0 {
		t.Fatalf("control at the cap: %+v", s)
	}

	cachedLayout(t, graphs[MaxCacheEntries], in, c)

	if s := c.Stats(); s.Entries != MaxCacheEntries || s.Evictions != 1 {
		t.Fatalf("over the cap: %+v", s)
	}

	before := c.Stats()
	cachedLayout(t, graphs[0], in, c)
	cachedLayout(t, graphs[1], in, c)

	if s := c.Stats(); s.Hits != before.Hits+1 || s.Misses != before.Misses+1 {
		t.Errorf("graph 0 must hit and graph 1, the least recently used, must miss: %+v then %+v", before, s)
	}
}

func TestCacheIntsCap(t *testing.T) {
	t.Parallel()

	if MaxCacheInts < 2*MaxNodes+1 {
		t.Fatalf("MaxCacheInts %d cannot hold one level of MaxNodes members", MaxCacheInts)
	}

	// MaxNodes members and one edge: two layers, so MaxNodes+3 ints.
	const per = MaxNodes + 3

	fit := MaxCacheInts / per
	nodes := make([]Node, MaxNodes)

	for i := range nodes {
		nodes[i] = Node{Parent: -1, Key: uint64(i)}
	}

	c := NewCache()
	in := uniform(MaxNodes, TopToBottom)

	for i := range fit + 1 {
		if i == fit {
			if s := c.Stats(); s.Ints != fit*per || s.Evictions != 0 || s.Entries != fit {
				t.Fatalf("control, %d levels: %+v", fit, s)
			}
		}

		cachedLayout(t, mustGraph(t, nodes, []Edge{{0, int32(i + 1)}}), in, c)
	}

	if s := c.Stats(); s.Evictions != 1 || s.Entries != fit || s.Ints != fit*per {
		t.Errorf("over the cap: %+v", s)
	}
}

func TestCacheConcurrent(t *testing.T) {
	t.Parallel()

	type job struct {
		g    *Graph
		in   Input
		want Layout
	}

	var jobs []job

	for i, sz := range lineageSizes {
		b := lineageGraph(rng(uint64(i)), sz.stmts, sz.ctes)
		g := mustGraph(t, b.nodes, b.edges)
		in := lineageInput(b)
		clear(in.Collapsed)
		jobs = append(jobs, job{g, in, mustLayout(t, g, in)})
	}

	cc := randomCompoundCase(3, false)
	g := mustGraph(t, cc.nodes, cc.edges)
	jobs = append(jobs, job{g, cc.in, mustLayout(t, g, cc.in)})

	c := NewCache()

	var wg sync.WaitGroup

	for w := range 8 {
		wg.Go(func() {
			for round := range 20 {
				j := jobs[(w+round)%len(jobs)]
				if l, err := j.g.Layout(j.in, c); err != nil || !reflect.DeepEqual(l, j.want) {
					t.Errorf("worker %d round %d: cached layout differs (%v)", w, round, err)
				}
			}
		})
	}

	wg.Wait()

	if s := c.Stats(); s.Hits == 0 {
		t.Errorf("no hits: %+v", s)
	}
}

func TestWarmEqualsCold(t *testing.T) {
	t.Parallel()

	c := NewCache()

	for seed := range uint64(100) {
		cc := randomCompoundCase(seed, false)
		g := mustGraph(t, cc.nodes, cc.edges)
		cold := mustLayout(t, g, cc.in)
		cachedLayout(t, g, cc.in, c)

		if warm := cachedLayout(t, g, cc.in, c); !reflect.DeepEqual(warm, cold) {
			t.Fatalf("seed %d: warm layout differs from the uncached one", seed)
		}
	}
}

// TestCacheGuardMismatch forces a level onto another level's key with
// other member and edge counts (review finding 6). The guard turns the
// lookup into a miss, and the new ordering must replace the old entry so
// that later calls hit.
func TestCacheGuardMismatch(t *testing.T) {
	t.Parallel()

	a := mustGraph(t, []Node{{Parent: -1}, {Parent: -1}, {Parent: -1}}, []Edge{{0, 1}, {1, 2}})
	b := mustGraph(t, []Node{{Parent: -1}, {Parent: -1}, {Parent: -1}, {Parent: -1}}, []Edge{{0, 1}, {1, 2}})
	b.hash[b.n] = a.hash[a.n]

	c := NewCache()
	cachedLayout(t, a, uniform(3, TopToBottom), c)

	want := mustLayout(t, b, uniform(4, TopToBottom))
	for range 3 {
		if l := cachedLayout(t, b, uniform(4, TopToBottom), c); !reflect.DeepEqual(l, want) {
			t.Fatal("layout through a mismatched entry differs from the uncached one")
		}
	}

	// b's ordering: 4 members, 3 layers (lay 4 + lstart 4).
	if s := c.Stats(); s.Misses != 2 || s.Hits != 2 || s.Entries != 1 || s.Ints != 8 {
		t.Errorf("stats %+v: want b to replace a's entry once, then hit", s)
	}
}
