package dag

import "testing"

// tightGraph is a → b → c plus t → c, with t Tight when tight is set.
func tightGraph(t *testing.T, tight bool) *Graph {
	t.Helper()

	var f Flags
	if tight {
		f = Tight
	}

	g, err := NewGraph(
		[]Node{{Parent: -1, Key: 1}, {Parent: -1, Key: 2}, {Parent: -1, Key: 3}, {Parent: -1, Key: 4, Flags: f}},
		[]Edge{{0, 1}, {1, 2}, {3, 2}},
	)
	if err != nil {
		t.Fatal(err)
	}

	return g
}

func tightLayout(t *testing.T, g *Graph, c *Cache) Layout {
	t.Helper()

	sizes := make([]Size, g.Len())
	for i := range sizes {
		sizes[i] = Size{W: 10, H: 10}
	}

	l, err := g.Layout(Input{Dir: TopToBottom, Spacing: Spacing{NodeGap: 5, LayerGap: 5}, Sizes: sizes}, c)
	if err != nil {
		t.Fatal(err)
	}

	return l
}

func TestTightSource(t *testing.T) {
	t.Parallel()

	for _, tight := range []bool{true, false} {
		l := tightLayout(t, tightGraph(t, tight), nil)

		want := int32(0)
		if tight {
			want = 1
		}

		if l.Layer[3] != want || l.Layer[2] != 2 || l.Layer[0] != 0 {
			t.Errorf("tight %v: layers %v, want the source in %d", tight, l.Layer, want)
		}

		if tight && l.Rects[3].Y >= l.Rects[2].Y {
			t.Errorf("tight source at y %v, not above its reader at %v", l.Rects[3].Y, l.Rects[2].Y)
		}
	}
}

// TestTightCacheKey lays out the same graph with and without Tight through
// one cache: the second layout must not reuse the first's layers.
func TestTightCacheKey(t *testing.T) {
	t.Parallel()

	c := NewCache()
	a := tightLayout(t, tightGraph(t, false), c)
	b := tightLayout(t, tightGraph(t, true), c)

	if a.Layer[3] != 0 || b.Layer[3] != 1 {
		t.Errorf("through one cache: layers %v then %v", a.Layer, b.Layer)
	}
}
